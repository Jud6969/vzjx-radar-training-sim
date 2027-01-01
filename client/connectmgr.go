// client/connectmgr.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package client

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/rpc"
	"strconv"
	"time"

	"github.com/mmp/vice/log"
	"github.com/mmp/vice/platform/audio"
	"github.com/mmp/vice/scenario"
	"github.com/mmp/vice/server"
	"github.com/mmp/vice/sim"
	"github.com/mmp/vice/util"

	"github.com/brunoga/deep"
)

type ConnectionManager struct {
	// localOnly suppresses showing other people's sims; the facility
	// engineering tool works only against local scenarios.
	localOnly bool

	LocalServer *Server
	// RemoteServer is the server of the multi-controller sim that the user is
	// in, or nil. Reports go to it, so nobody else's vice gets any.
	RemoteServer *Server

	remotes remotes

	// localManager is the local server's SimManager. The client reads its
	// scenarios from it: they are the remote server's as well, since a
	// server with the same RPC version has the same resources.
	localManager *server.SimManager
	// catalogs is the client's own copy of the scenarios' catalogs: the new
	// sim dialog changes the launch configurations in it.
	catalogs map[string]map[string]*scenario.Catalog

	// An overlay directory changes the resources of this vice and its local
	// server, not those of the remote server. With one set, remoteScenarios
	// holds the remote server's scenarios, loaded from the resources without
	// the overlay the first time they are needed, and remoteCatalogs the
	// client's copy of their catalogs.
	remoteScenarios *scenario.Tables
	remoteCatalogs  map[string]map[string]*scenario.Catalog

	// navTraces holds the traces that the local sim finished and that
	// Update has yet to look at; navTraceUploads holds the ones that Update
	// passed on for uploadNavTraces to send.
	navTraces       chan []byte
	navTraceUploads chan navTraceUpload

	client              *ControlClient
	connectionStartTime time.Time
	ttsEnabled          func() bool // Evaluated per command so the user's setting can change at runtime
	reportsEnabled      func() bool // Evaluated per report, like ttsEnabled
	reporterID          string      // server.STTLogArgs.ReporterID

	// benchmarkedModel is the speech recognition model that this
	// configuration last sent a benchmark of. Update writes it when
	// startSTTBenchmark's goroutine sends a model on sttBenchmarked.
	benchmarkedModel    *string
	sttBenchmarkStarted bool
	sttBenchmarked      chan string

	onNewClient func(*ControlClient)
	onError     func(error)
}

func MakeServerManager(relayAddress string, ttsEnabled, reportsEnabled func() bool, reporterID string,
	benchmarkedModel *string, lg *log.Logger, onNewClient func(*ControlClient),
	onError func(error)) (*ConnectionManager, util.ErrorLogger) {
	cm := &ConnectionManager{
		remotes:          remotes{address: relayAddress, hosts: make(map[string]*remoteHost)},
		ttsEnabled:       ttsEnabled,
		reportsEnabled:   reportsEnabled,
		reporterID:       reporterID,
		benchmarkedModel: benchmarkedModel,
		sttBenchmarked:   make(chan string, 1),
		navTraces:        make(chan []byte, maxQueuedNavTraces),
		navTraceUploads:  make(chan navTraceUpload, maxQueuedNavTraces),
		onNewClient:      onNewClient,
		onError:          onError,
	}
	go uploadNavTraces(cm.navTraceUploads, lg)
	errorLogger := cm.launchLocalServer(server.ViceWeatherAddress, lg)
	return cm, errorLogger
}

// MakeLocalServerManager is MakeServerManager without the connection to the
// public vice server: the facility engineering tool works entirely against
// the scenarios on the local disk, so attempting (and periodically retrying)
// a network connection would be pure noise.
func MakeLocalServerManager(ttsEnabled func() bool, lg *log.Logger,
	onNewClient func(*ControlClient), onError func(error)) (*ConnectionManager, util.ErrorLogger) {
	cm := &ConnectionManager{
		localOnly:      true,
		ttsEnabled:     ttsEnabled,
		reportsEnabled: func() bool { return false },
		onNewClient:    onNewClient,
		onError:        onError,
	}
	errorLogger := cm.launchLocalServer("", lg)
	return cm, errorLogger
}

func (cm *ConnectionManager) launchLocalServer(serverAddress string, lg *log.Logger) util.ErrorLogger {
	config := server.LaunchConfig{
		ServerAddress: serverAddress,
		IsLocal:       true,
	}
	if !cm.localOnly {
		config.UploadNavTrace = cm.queueNavTrace
	}
	localManager, rpcPort, errorLogger := server.LaunchServerAsync(config, lg)

	if !errorLogger.HaveErrors() {
		cm.localManager = localManager
		cm.catalogs = deep.MustCopy(localManager.Scenarios().Catalogs)

		// The local server is in this process, so the connection is always
		// TCP, even in the browser, where Go's network exists only inside
		// the program.
		hostname := net.JoinHostPort("localhost", strconv.Itoa(rpcPort))
		var client *RPCClient
		conn, err := net.Dial("tcp", hostname)
		if err == nil {
			client, err = makeRPCClient(conn, hostname, lg)
		}
		if err != nil {
			errorLogger.Error(err)
		} else {
			var running map[string]*server.RunningSim
			if err := client.CallWithTimeout(server.ConnectRPC, server.ViceRPCVersion, &running); err != nil {
				errorLogger.Error(err)
			} else {
				cm.LocalServer = &Server{
					RPCClient:   client,
					name:        "Local (Single controller)",
					runningSims: running,
				}
			}
		}
	}

	return errorLogger
}

// maxQueuedNavTraces bounds how many finished traces wait in each of
// ConnectionManager's queues.
const maxQueuedNavTraces = 32

// navTraceUpload is a trace and the connection to send it on.
type navTraceUpload struct {
	remote *RPCClient
	trace  []byte
}

// queueNavTrace queues the trace of an aircraft that the user commanded in
// the local sim for Update to send. The local server's sim calls it from its
// own goroutine. If the queue is full, the trace is dropped.
func (cm *ConnectionManager) queueNavTrace(trace []byte) {
	select {
	case cm.navTraces <- trace:
	default:
	}
}

// sendNavTraces passes the queued traces to uploadNavTraces if the user
// allows reports and vice is connected to the remote server, and drops them
// otherwise.
func (cm *ConnectionManager) sendNavTraces() {
	for {
		select {
		case trace := <-cm.navTraces:
			if cm.RemoteServer == nil || !cm.reportsEnabled() {
				continue
			}
			select {
			case cm.navTraceUploads <- navTraceUpload{remote: cm.RemoteServer.RPCClient, trace: trace}:
			default:
			}
		default:
			return
		}
	}
}

// uploadNavTraces sends traces to the remote server one at a time, waiting a
// second after each reply, so that uploads take little of the network. It
// runs on its own goroutine because net/rpc writes a request to the socket
// before Go returns, which on a slow connection would stall the GUI.
func uploadNavTraces(uploads <-chan navTraceUpload, lg *log.Logger) {
	defer lg.CatchAndReportCrash()

	for u := range uploads {
		if err := u.remote.CallWithTimeout(server.ReportNavTraceRPC, &server.NavTraceUpload{Trace: u.trace}, nil); err != nil {
			lg.Infof("Uploading nav trace: %v", err)
		}
		time.Sleep(time.Second)
	}
}

func (cm *ConnectionManager) LoadLocalSim(s *sim.Sim, initials string, lg *log.Logger) (*ControlClient, error) {
	if cm.LocalServer == nil {
		return nil, errors.New("no local server to run the sim")
	}

	var result server.NewSimResult
	req := server.AddLocalRequest{Sim: s, Initials: initials}
	if err := cm.LocalServer.Call(server.AddLocalRPC, &req, &result); err != nil {
		return nil, TryDecodeError(err)
	}

	c, err := cm.makeControlClient(&result, cm.LocalServer, initials, lg)
	if err != nil {
		return nil, err
	}
	cm.client = c
	cm.connectionStartTime = time.Now()
	cm.RemoteServer = nil

	return cm.client, nil
}

func (cm *ConnectionManager) CreateNewSim(config server.NewSimRequest, initials string, srv *Server, lg *log.Logger) error {
	var result server.NewSimResult

	if err := srv.CallWithTimeout(server.NewSimRPC, config, &result); err != nil {
		err = TryDecodeError(err)
		if isConnectionError(err) {
			cm.dropServer(srv.RPCClient)
		}
		return err
	}
	return cm.handleSuccessfulConnection(result, srv, initials, lg)
}

// handleSuccessfulConnection handles the common logic for setting up a client
// connection after a successful RPC call to create or join a sim
func (cm *ConnectionManager) handleSuccessfulConnection(result server.NewSimResult, srv *Server,
	initials string, lg *log.Logger) error {
	c, err := cm.makeControlClient(&result, srv, initials, lg)
	if err != nil {
		// The server signed the user on, but the client cannot show the sim.
		if result.ControllerToken != "" {
			if err := srv.CallWithTimeout(server.SignOffRPC, result.ControllerToken, nil); err != nil {
				lg.Errorf("Error signing off from sim: %v", err)
			}
		}
		return err
	}

	if cm.client != nil {
		cm.client.Disconnect()
	}

	cm.client = c
	cm.connectionStartTime = time.Now()
	if srv != cm.LocalServer {
		cm.RemoteServer = srv
	} else {
		cm.RemoteServer = nil
	}

	// STT reports go to the server that runs the sim, unless it is local.
	if cm.RemoteServer != nil {
		cm.client.SetRemoteServer(cm.RemoteServer.RPCClient)
	}

	if cm.onNewClient != nil {
		cm.onNewClient(cm.client)
	}
	return nil
}

// makeControlClient returns the client for a sim on srv that the user just
// signed on to. Most of the sim's state that is fixed once it starts is its
// static state, which the client builds from srv's scenarios the way that
// the server did, given what the sim was created from.
func (cm *ConnectionManager) makeControlClient(result *server.NewSimResult, srv *Server, initials string,
	lg *log.Logger) (*ControlClient, error) {
	scenarios := cm.scenarios(srv, lg)
	if scenarios == nil {
		return nil, ErrNoScenarioForSim
	}
	config, err := scenarios.NewSimConfiguration(result.Selection, lg)
	if err != nil {
		lg.Errorf("%v", err)
		return nil, ErrNoScenarioForSim
	}
	common := sim.CommonState{
		StaticState:    sim.MakeStaticState(*config),
		SimDescription: result.SimDescription,
		VFRRunways:     result.VFRRunways,
	}
	return NewControlClient(makeSimState(common, result), scenarios.Resources, result.ControllerToken,
		cm.ttsEnabled, cm.reportsEnabled, cm.reporterID, initials, srv.RPCClient, lg), nil
}

// scenarios returns the scenarios that srv creates sims from, as the client
// loaded them from its own resources. They are the local server's, unless
// there is an overlay directory and srv is the remote server.
func (cm *ConnectionManager) scenarios(srv *Server, lg *log.Logger) *scenario.Tables {
	if cm.localManager == nil {
		return nil
	}
	if srv == cm.LocalServer || !util.HaveResourcesOverlay() {
		return cm.localManager.Scenarios()
	}

	if cm.remoteScenarios == nil {
		var e util.ErrorLogger
		scenarios := scenario.Load(util.BaseResourcesFS(), &e, lg)
		if e.HaveErrors() {
			// The overlay also changes the aviation database, which the
			// scenarios are checked against, so this can fail.
			lg.Errorf("scenarios without the overlay directory: %s", e.String())
			return cm.localManager.Scenarios()
		}
		cm.remoteScenarios = scenarios
		cm.remoteCatalogs = deep.MustCopy(scenarios.Catalogs)
	}
	return cm.remoteScenarios
}

// Resources returns the file system that holds the resources that srv has,
// which this vice has as well.
func (cm *ConnectionManager) Resources(srv *Server, lg *log.Logger) fs.StatFS {
	if scenarios := cm.scenarios(srv, lg); scenarios != nil {
		return scenarios.Resources
	}
	return util.GetResourcesFS()
}

// ScenarioCatalogs returns the scenarios that sims can be created from on
// srv, by facility and then by scenario group.
func (cm *ConnectionManager) ScenarioCatalogs(srv *Server, lg *log.Logger) map[string]map[string]*scenario.Catalog {
	if scenarios := cm.scenarios(srv, lg); scenarios != nil && scenarios == cm.remoteScenarios {
		return cm.remoteCatalogs
	}
	return cm.catalogs
}

func (cm *ConnectionManager) Connected() bool {
	return cm.client != nil
}

// Client returns the client for the sim the user is connected to, or nil if
// there is none.
func (cm *ConnectionManager) Client() *ControlClient {
	return cm.client
}

func (cm *ConnectionManager) ConnectionStartTime() time.Time {
	if cm.client == nil {
		return time.Time{}
	} else {
		return cm.connectionStartTime
	}
}

func (cm *ConnectionManager) ClientIsLocal() bool {
	return cm.LocalServer != nil && cm.client != nil && cm.client.RPCClient() == cm.LocalServer.RPCClient
}

func (cm *ConnectionManager) Disconnect() {
	if cm.client != nil {
		cm.client.Disconnect()
		cm.client = nil
		cm.RemoteServer = nil
		if cm.onNewClient != nil {
			cm.onNewClient(nil)
		}
	}
}

func (cm *ConnectionManager) ConnectToSim(config server.JoinSimRequest, initials string, srv *Server, lg *log.Logger) error {
	var result server.NewSimResult
	if err := srv.CallWithTimeout(server.ConnectToSimRPC, config, &result); err != nil {
		err = TryDecodeError(err)
		if isConnectionError(err) {
			cm.dropServer(srv.RPCClient)
		}
		return err
	}
	return cm.handleSuccessfulConnection(result, srv, initials, lg)
}

func (cm *ConnectionManager) Update(p audio.Engine, lg *log.Logger) {
	cm.updateRemotes()
	cm.sendNavTraces()
	cm.startSTTBenchmark(lg)

	if cm.client != nil {
		client := cm.client
		client.GetUpdates(p,
			func(err error) {
				client.PostEvent(sim.Event{
					Type:        sim.StatusMessageEvent,
					WrittenText: "Error getting update from server: " + err.Error(),
				})
				if err == server.ErrRPCTimeout || util.IsRPCServerError(err) {
					// Disconnect (and its sign-off attempt) first: for a
					// multi-controller sim cm.client shares this connection with
					// the remote server, which dropServer then closes.
					if cm.client != nil {
						cm.client.Disconnect()
						cm.client = nil
					}
					cm.RemoteServer = nil
					cm.dropServer(client.RPCClient())
					if cm.onNewClient != nil {
						cm.onNewClient(nil)
					}
					if cm.onError != nil {
						cm.onError(server.ErrServerDisconnected)
					}
				} else if cm.onError != nil {
					cm.onError(err)
				}
			})
	}
}

///////////////////////////////////////////////////////////////////////////
// Server

// This is the client-side representation of a server (perhaps could be better-named...)
type Server struct {
	*RPCClient

	name        string
	runningSims map[string]*server.RunningSim
}

type serverConnection struct {
	Server *Server
	Err    error
}

func (s *Server) Close() error {
	return s.RPCClient.Close()
}

func getClient(hostname string, lg *log.Logger) (*RPCClient, error) {
	conn, err := util.DialServer(context.Background(), hostname)
	if err != nil {
		return nil, err
	}
	return makeRPCClient(conn, hostname, lg)
}

func makeRPCClient(conn net.Conn, hostname string, lg *log.Logger) (*RPCClient, error) {
	cc, err := util.MakeCompressedConn(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}

	codec := util.MakeMessagepackClientCodec(cc)
	codec = util.MakeLoggingClientCodec(hostname, codec, lg)
	return &RPCClient{rpc.NewClientWithCodec(codec)}, nil
}

func BroadcastMessage(hostname, msg, password string, lg *log.Logger) {
	client, err := getClient(hostname, lg)
	if err != nil {
		lg.Errorf("unable to get client for broadcast: %v", err)
		return
	}

	err = client.CallWithTimeout(server.BroadcastRPC, &server.BroadcastMessage{
		Password: password,
		Message:  msg,
	}, nil)

	if err != nil {
		lg.Errorf("broadcast error: %v", err)
	}
}

// ScenarioReload is an in-flight request for the local server to re-read the
// scenario and facility configuration files from disk. Loading them takes
// long enough to be worth not blocking a frame on, so the caller starts one
// with ConnectionManager.ReloadScenarios and polls Done until it can take
// the Result.
type ScenarioReload struct {
	cm     *ConnectionManager
	call   *rpc.Call
	result server.ReloadScenariosResult
}

// ReloadScenarios starts a scenario reload. Sims that are already running
// keep the scenario they were created with; the reloaded scenarios apply to
// sims created afterward.
func (cm *ConnectionManager) ReloadScenarios() *ScenarioReload {
	r := &ScenarioReload{cm: cm}
	r.call = cm.LocalServer.Go(server.ReloadScenariosRPC, 0, &r.result, nil)
	return r
}

func (r *ScenarioReload) Done() bool {
	select {
	case <-r.call.Done:
		return true
	default:
		return false
	}
}

// Result returns the outcome of a finished reload, adopting the reloaded
// scenario list if it validated. A non-empty Errors in the result means
// nothing changed on the server.
func (r *ScenarioReload) Result() (server.ReloadScenariosResult, error) {
	if err := r.call.Error; err != nil {
		return r.result, TryDecodeError(err)
	}
	if len(r.result.Errors) == 0 {
		r.cm.catalogs = deep.MustCopy(r.cm.localManager.Scenarios().Catalogs)
	}
	return r.result, nil
}

// VFRTrafficRun is an in-flight request for the server to record a scenario's
// peak VFR traffic. The caller starts one with Server.RecordPeakVFRTraffic and
// polls Done until it can take the Result.
type VFRTrafficRun struct {
	call   *rpc.Call
	result sim.VFRTrafficRecording
}

// RecordPeakVFRTraffic starts recording the peak VFR traffic of the scenario
// that req gives. It doesn't affect the sims that are running.
func (s *Server) RecordPeakVFRTraffic(req server.NewSimRequest) *VFRTrafficRun {
	r := &VFRTrafficRun{}
	r.call = s.Go(server.RecordPeakVFRTrafficRPC, &req, &r.result, nil)
	return r
}

// Done reports whether the recording is finished.
func (r *VFRTrafficRun) Done() bool {
	select {
	case <-r.call.Done:
		return true
	default:
		return false
	}
}

// Result returns the outcome of a finished run.
func (r *VFRTrafficRun) Result() (sim.VFRTrafficRecording, error) {
	return r.result, TryDecodeError(r.call.Error)
}
