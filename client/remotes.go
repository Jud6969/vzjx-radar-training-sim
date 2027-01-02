// client/remotes.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package client

import (
	"context"
	"errors"
	"net/rpc"
	"sync/atomic"
	"time"

	"github.com/mmp/vice/hosting"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/server"
	"github.com/mmp/vice/util"
)

const (
	// hostEmptyLimit is how long this vice keeps hosting with nobody signed
	// on, which gives a controller who lost the connection time to come back.
	hostEmptyLimit = 30 * time.Second
	// remotesUnusedLimit is how long the connections for the list of sims
	// stay open once nothing shows the list.
	remotesUnusedLimit = 15 * time.Second
	hostListInterval   = 3 * time.Second
	relayRetryInterval = 5 * time.Second
)

// remotes is what the ConnectionManager knows about other people's servers and
// the one that this vice hosts. Except for what goes through its channels, only
// the main thread uses it.
type remotes struct {
	address string // of the relay

	relay        *hosting.Client
	relayChan    chan relayResult // non-nil while connecting
	relayAttempt time.Time
	relayErr     error

	listChan chan listResult // non-nil while asking
	lastList time.Time

	hosts    map[string]*remoteHost // by host ID
	lastUsed time.Time              // when UpdateRunningSims was last called

	// The server that this vice hosts, if any, and when its last controller
	// left, or zero if it has any.
	host       *hosting.Host
	hosted     *remoteHost
	emptySince time.Time
}

type relayResult struct {
	relay *hosting.Client
	err   error
}

type listResult struct {
	hosts []string
	err   error
}

// remoteHost is someone's server.
type remoteHost struct {
	server      *Server
	serverChan  chan *serverConnection // non-nil while connecting
	otherVice   bool                   // it runs an incompatible version
	call        *rpc.Call              // non-nil while asking for its sims
	sims        map[string]*server.RunningSim
	lastRequest time.Time
}

func (h *remoteHost) close() {
	if ch := h.serverChan; ch != nil {
		go func() {
			if conn := <-ch; conn.Server != nil {
				conn.Server.Close()
			}
		}()
		h.serverChan = nil
	}
	if h.server != nil {
		h.server.Close()
		h.server = nil
	}
}

// update takes in what arrived from the host and asks it for its sims again if
// it's time to. It returns false if the connection is gone.
func (h *remoteHost) update() bool {
	select {
	case conn := <-h.serverChan:
		h.serverChan = nil
		if conn.Err != nil {
			if conn.Err.Error() != server.ErrRPCVersionMismatch.Error() {
				return false
			}
			h.otherVice = true
		} else {
			h.server, h.sims = conn.Server, conn.Server.runningSims
		}
	default:
	}
	if h.server == nil {
		return true
	}

	if h.call != nil {
		select {
		case <-h.call.Done:
			if h.call.Error != nil {
				return false
			}
			h.sims = *h.call.Reply.(*map[string]*server.RunningSim)
			h.call = nil
		default:
			return time.Since(h.lastRequest) < 15*time.Second
		}
	}
	if time.Since(h.lastRequest) > 2*time.Second {
		h.lastRequest = time.Now()
		sims := make(map[string]*server.RunningSim)
		h.call = h.server.Go(server.GetRunningSimsRPC, 0, &sims, nil)
	}
	return true
}

// UpdateRunningSims keeps the list of sims on other people's servers up to
// date. Call it every frame that the list is shown.
func (cm *ConnectionManager) UpdateRunningSims(lg *log.Logger) {
	r := &cm.remotes
	r.lastUsed = time.Now()

	select {
	case res := <-r.relayChan:
		r.relayChan = nil
		r.relay, r.relayErr = res.relay, res.err
		r.lastList = time.Time{}
	default:
	}
	if r.relay == nil {
		if r.relayChan == nil && time.Since(r.relayAttempt) > relayRetryInterval {
			r.relayAttempt = time.Now()
			ch := make(chan relayResult, 1)
			r.relayChan = ch
			go func() {
				relay, err := hosting.Dial(context.Background(), r.address)
				if err != nil {
					lg.Warnf("%v", err)
				} else {
					relay.KeepAlive()
				}
				ch <- relayResult{relay, err}
			}()
		}
	} else {
		cm.updateHosts(lg)
	}

	for id, h := range r.hosts {
		if !h.update() {
			h.close()
			delete(r.hosts, id)
		}
	}
	if r.hosted != nil {
		r.hosted.update()
	}
}

// updateHosts asks the relay who is hosting, connects to those who are new, and
// forgets those who left.
func (cm *ConnectionManager) updateHosts(lg *log.Logger) {
	r := &cm.remotes
	relay := r.relay

	if r.listChan == nil {
		if time.Since(r.lastList) > hostListInterval {
			r.lastList = time.Now()
			ch := make(chan listResult, 1)
			r.listChan = ch
			go func() {
				hosts, err := relay.Hosts()
				ch <- listResult{hosts, err}
			}()
		}
		return
	}

	var res listResult
	select {
	case res = <-r.listChan:
		r.listChan = nil
	default:
		return
	}
	if res.err != nil {
		lg.Warnf("relay: %v", res.err)
		cm.closeRelay()
		r.relayErr = res.err
		return
	}

	listed := make(map[string]bool)
	for _, id := range res.hosts {
		if r.host != nil && r.host.ID() == id {
			continue
		}
		listed[id] = true
		if r.hosts[id] == nil {
			r.hosts[id] = &remoteHost{
				serverChan: connectToServer(func() (*RPCClient, error) {
					conn, err := relay.Join(id)
					if err != nil {
						return nil, err
					}
					return makeRPCClient(conn, "host "+id, lg)
				}),
			}
		}
	}
	for id, h := range r.hosts {
		if !listed[id] && !cm.inUse(h) {
			h.close()
			delete(r.hosts, id)
		}
	}
}

// inUse reports whether the user is in a sim on h.
func (cm *ConnectionManager) inUse(h *remoteHost) bool {
	return cm.client != nil && h.server != nil && cm.client.RPCClient() == h.server.RPCClient
}

func (cm *ConnectionManager) closeRelay() {
	r := &cm.remotes
	for id, h := range r.hosts {
		h.close()
		delete(r.hosts, id)
	}
	if r.relay != nil {
		r.relay.Close()
		r.relay = nil
	}
	r.listChan = nil
}

// updateRemotes closes connections that are no longer needed and stops hosting
// once everybody has left.
func (cm *ConnectionManager) updateRemotes() {
	r := &cm.remotes

	if time.Since(r.lastUsed) > remotesUnusedLimit && r.relay != nil {
		used := false
		for id, h := range r.hosts {
			if cm.inUse(h) {
				used = true
			} else {
				h.close()
				delete(r.hosts, id)
			}
		}
		if !used {
			cm.closeRelay()
		}
	}

	if r.host == nil {
		return
	}
	if r.host.Controllers() > 0 {
		r.emptySince = time.Time{}
	} else if r.emptySince.IsZero() {
		r.emptySince = time.Now()
	} else if time.Since(r.emptySince) > hostEmptyLimit {
		cm.StopHosting()
	}
}

// dropServer closes the connection to srv and forgets it, unless it is the
// local server. If someone still hosts it, UpdateRunningSims connects again.
func (cm *ConnectionManager) dropServer(srv *RPCClient) {
	r := &cm.remotes
	if r.hosted != nil && r.hosted.server != nil && r.hosted.server.RPCClient == srv {
		cm.StopHosting()
		return
	}
	for id, h := range r.hosts {
		if h.server != nil && h.server.RPCClient == srv {
			h.close()
			delete(r.hosts, id)
		}
	}
}

// RelayError returns why the list of other people's sims is unavailable, or nil
// if it is available or not known yet.
func (cm *ConnectionManager) RelayError() error {
	if cm.remotes.relay != nil {
		return nil
	}
	return cm.remotes.relayErr
}

// IncompatibleHosts returns how many people are hosting with a version of vice
// whose sims this one can't join.
func (cm *ConnectionManager) IncompatibleHosts() int {
	n := 0
	for _, h := range cm.remotes.hosts {
		if h.otherVice {
			n++
		}
	}
	return n
}

// RunningSims returns the sims on everyone's servers by name.
func (cm *ConnectionManager) RunningSims() map[string]*server.RunningSim {
	all := make(map[string]*server.RunningSim)
	cm.forEachSim(func(name string, _ *Server, sim *server.RunningSim) { all[name] = sim })
	return all
}

// SimServer returns the server with the sim that RunningSims gives the name, or
// nil if it is gone.
func (cm *ConnectionManager) SimServer(name string) *Server {
	var found *Server
	cm.forEachSim(func(n string, srv *Server, _ *server.RunningSim) {
		if n == name {
			found = srv
		}
	})
	return found
}

// forEachSim calls f for each sim on everyone's servers. Sim names are random,
// so two hosts hardly ever use the same one; if they do, only one is given.
func (cm *ConnectionManager) forEachSim(f func(name string, srv *Server, sim *server.RunningSim)) {
	seen := make(map[string]bool)
	add := func(h *remoteHost) {
		if h == nil || h.server == nil {
			return
		}
		for name, sim := range h.sims {
			if !seen[name] {
				seen[name] = true
				f(name, h.server, sim)
			}
		}
	}
	add(cm.remotes.hosted)
	for _, h := range util.SortedMap(cm.remotes.hosts) {
		add(h)
	}
}

///////////////////////////////////////////////////////////////////////////
// Hosting

// HostedServer returns the server that this vice hosts, or nil if it isn't
// hosting.
func (cm *ConnectionManager) HostedServer() *Server {
	if cm.remotes.hosted == nil {
		return nil
	}
	return cm.remotes.hosted.server
}

// HostingStart is an attempt to start hosting. The user may have to log in to
// Discord first, so it goes on in the background: poll Done, and then call
// Finish. Call Cancel to give up instead.
type HostingStart struct {
	cm     *ConnectionManager
	lg     *log.Logger
	cancel context.CancelFunc
	login  atomic.Bool
	done   chan struct{}
	host   *hosting.Host
	err    error
}

// SomeoneElseHosts reports whether someone else is hosting, in which case this
// vice can't: only one shared session can run at a time.
func (cm *ConnectionManager) SomeoneElseHosts() bool {
	return len(cm.remotes.hosts) > 0
}

// StartHosting starts hosting, and ends the session that this vice hosted
// before. openBrowser opens a web page for the user.
func (cm *ConnectionManager) StartHosting(openBrowser func(url string) error, lg *log.Logger) *HostingStart {
	ctx, cancel := context.WithCancel(context.Background())
	s := &HostingStart{cm: cm, lg: lg, cancel: cancel, done: make(chan struct{})}
	if !cm.mayStartSessions {
		s.err = ErrMayNotStartSessions
		close(s.done)
		return s
	}
	scenarios := cm.scenarios(nil, lg)
	if scenarios == nil {
		s.err = ErrNoScenarioForSim
		close(s.done)
		return s
	}
	cm.StopHosting()
	address := cm.remotes.address
	go func() {
		defer lg.CatchAndReportCrash()
		defer close(s.done)
		s.host, s.err = hosting.Start(ctx, address, scenarios, openBrowser, s.login.Store, lg)
	}()
	return s
}

// WaitingForLogin reports whether the user has to log in to Discord in their
// browser for hosting to start.
func (s *HostingStart) WaitingForLogin() bool {
	return s.login.Load()
}

func (s *HostingStart) Done() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Finish takes over the server once Done reports true. After it returns nil,
// HostedServer returns the server.
func (s *HostingStart) Finish() error {
	s.cancel()
	if s.err != nil {
		return s.err
	}
	cm, host := s.cm, s.host

	conn := <-connectToServer(func() (*RPCClient, error) {
		c, err := host.Dial()
		if err != nil {
			return nil, err
		}
		return makeRPCClient(c, "hosted", s.lg)
	})
	if conn.Err != nil {
		host.Close()
		return conn.Err
	}
	cm.remotes.host = host
	cm.remotes.hosted = &remoteHost{server: conn.Server}
	cm.remotes.emptySince = time.Time{}
	return nil
}

// Cancel gives up on hosting.
func (s *HostingStart) Cancel() {
	s.cancel()
	go func() {
		<-s.done
		if s.host != nil {
			s.host.Close()
		}
	}()
}

// StopHosting stops this vice's server, if it is hosting, which disconnects
// everyone from its sims.
func (cm *ConnectionManager) StopHosting() {
	r := &cm.remotes
	if r.host == nil {
		return
	}
	if cm.inUse(r.hosted) {
		cm.Disconnect()
	}
	r.hosted.close()
	r.host.Close()
	r.host, r.hosted = nil, nil
}

// connectToServer connects to a server with dial in the background.
func connectToServer(dial func() (*RPCClient, error)) chan *serverConnection {
	ch := make(chan *serverConnection, 1)
	go func() {
		client, err := dial()
		if err != nil {
			ch <- &serverConnection{Err: err}
			return
		}
		var running map[string]*server.RunningSim
		if err := client.CallWithTimeout(server.ConnectRPC, server.ViceRPCVersion, &running); err != nil {
			// Close the dialed client; otherwise its connection stays open.
			client.Close()
			ch <- &serverConnection{Err: err}
			return
		}
		ch <- &serverConnection{
			Server: &Server{
				RPCClient:   client,
				name:        "Network (Multi-controller)",
				runningSims: running,
			},
		}
	}()
	return ch
}

// isConnectionError reports whether err, from a call to a server, means that
// the connection to it is no good.
func isConnectionError(err error) bool {
	return err == server.ErrRPCTimeout || err == server.ErrRPCVersionMismatch || errors.Is(err, rpc.ErrShutdown)
}
