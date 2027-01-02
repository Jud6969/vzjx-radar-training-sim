// hosting/hosting_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/rpc"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/scenario"
	"github.com/mmp/vice/server"
	"github.com/mmp/vice/sim"
	"github.com/mmp/vice/util"
	"github.com/mmp/vice/wx"

	"golang.org/x/crypto/ssh"
)

// fakeAuthority lets tokens and codes that start with "ok" in, each as its own
// user. They are Training Staff unless it is "ok student".
type fakeAuthority struct{}

func (fakeAuthority) LoginURL() string { return vatsimSandboxURL + "/oauth/authorize?client_id=1" }

func (fakeAuthority) LogIn(_ context.Context, code string) (User, string, error) {
	if code == "stranger" {
		return User{}, "", NotAllowedError("not on the roster")
	}
	return User{ID: code, Staff: true}, code, nil
}

func (fakeAuthority) Check(_ context.Context, token string) (User, string, error) {
	if !strings.HasPrefix(token, "ok") {
		return User{}, "", ErrLoginNeeded
	}
	return User{ID: token, Staff: token != "ok student"}, token + "+", nil
}

// startRelay runs a relay with a fakeAuthority and returns its address.
func startRelay(t *testing.T) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go NewRelay(key, fakeAuthority{}, slog.New(slog.NewTextHandler(io.Discard, nil))).Serve(l)

	realKey := relayHostKey
	relayHostKey = string(ssh.MarshalAuthorizedKey(key.PublicKey()))
	t.Cleanup(func() { relayHostKey = realKey })
	return l.Addr().String()
}

func dialRelay(t *testing.T, address string) *Client {
	t.Helper()
	c, err := Dial(t.Context(), address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// echoHost hosts with the given token and echoes what controllers send.
func echoHost(t *testing.T, address, token string) (c *Client, id string) {
	t.Helper()
	c = dialRelay(t, address)
	controllers := c.conn.HandleChannelOpen(controllerChannel)
	ok, reply, err := c.conn.SendRequest(hostRequest, true, []byte(token))
	if err != nil || !ok {
		t.Fatalf("host request: %v %s %v", ok, reply, err)
	}
	go func() {
		for nc := range controllers {
			if ch, requests, err := nc.Accept(); err == nil {
				go ssh.DiscardRequests(requests)
				go func() {
					defer ch.Close()
					io.Copy(ch, ch)
				}()
			}
		}
	}()
	return c, string(reply)
}

func expectHosts(t *testing.T, c *Client, want ...string) {
	t.Helper()
	slices.Sort(want)
	var got []string
	for range 50 {
		var err error
		if got, err = c.Hosts(); err != nil {
			t.Fatal(err)
		}
		if slices.Equal(got, want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("hosts are %v, expected %v", got, want)
}

func expectEcho(t *testing.T, conn net.Conn, message string) {
	t.Helper()
	if _, err := io.WriteString(conn, message); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, len(message))
	if _, err := io.ReadFull(conn, b); err != nil || string(b) != message {
		t.Fatalf("got %q, %v", b, err)
	}
}

func TestRelay(t *testing.T) {
	address := startRelay(t)
	friend := dialRelay(t, address)
	expectHosts(t, friend)

	// Without permission, neither hosting nor making up a host works.
	ok, reply, err := friend.conn.SendRequest(hostRequest, true, []byte("bad"))
	if err != nil || ok || parseRefusal(reply) != ErrLoginNeeded {
		t.Fatalf("bad token: %v %q %v", ok, reply, err)
	}
	if _, err := friend.Join("nobody"); err == nil {
		t.Fatal("joined a host that doesn't exist")
	}
	if _, _, err := friend.conn.OpenChannel(controllerChannel, nil); err == nil {
		t.Fatal("the relay took a controller channel")
	}
	expectHosts(t, friend)

	// One host at a time, whom several can join.
	hostA, a := echoHost(t, address, "ok A")
	expectHosts(t, friend, a)
	other := dialRelay(t, address)
	ok, reply, err = other.conn.SendRequest(hostRequest, true, []byte("ok B"))
	if err != nil || ok || !strings.HasPrefix(parseRefusal(reply).Error(), "Someone else is hosting") {
		t.Fatalf("second host: %v %q %v", ok, reply, err)
	}
	conn, err := friend.Join(a)
	if err != nil {
		t.Fatal(err)
	}
	conn2, err := other.Join(a)
	if err != nil {
		t.Fatal(err)
	}
	expectEcho(t, conn, "first")
	expectEcho(t, conn2, strings.Repeat("second", 100000))

	// The same user can host again right as their last session closes, and
	// those who were in it lose their connection.
	time.AfterFunc(200*time.Millisecond, func() { hostA.Close() })
	hostA2, a2 := echoHost(t, address, "ok A")
	expectHosts(t, friend, a2)
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("still connected to a session that closed")
	}

	// Once nobody hosts, someone else can.
	hostA2.Close()
	expectHosts(t, friend)
	_, b := echoHost(t, address, "ok B")
	expectHosts(t, friend, b)
}

func TestRelayLimitsConnections(t *testing.T) {
	address := startRelay(t)
	for range maxConnsPerAddress {
		dialRelay(t, address)
	}
	if c, err := Dial(t.Context(), address); err == nil {
		c.Close()
		t.Fatal("more connections than one address may have")
	}
}

func TestChannelDeadline(t *testing.T) {
	address := startRelay(t)
	_, id := echoHost(t, address, "ok")
	conn, err := dialRelay(t, address).Join(id)
	if err != nil {
		t.Fatal(err)
	}
	// A deadline that passes between operations must not close the connection.
	conn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
	expectEcho(t, conn, "x")
	time.Sleep(100 * time.Millisecond)
	conn.SetDeadline(time.Time{})
	expectEcho(t, conn, "y")

	conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	done := make(chan error, 1)
	go func() {
		_, err := conn.Read(make([]byte, 1))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read succeeded with nothing sent")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read still going after its deadline")
	}
}

// TestHost hosts a real sim and joins it through a relay.
func TestHost(t *testing.T) {
	if testing.Short() {
		t.Skip("loads all scenarios")
	}
	address := startRelay(t)
	relay := dialRelay(t, address)

	// Not t.TempDir, which fails the test on Windows as the log stays open.
	dir, err := os.MkdirTemp("", "vice-live-")
	if err != nil {
		t.Fatal(err)
	}
	lg := log.New(true, "info", dir)

	dial := func(conn net.Conn, err error) (*rpc.Client, error) {
		if err != nil {
			return nil, err
		}
		cc, err := util.MakeCompressedConn(conn)
		if err != nil {
			return nil, err
		}
		c := rpc.NewClientWithCodec(util.MakeMessagepackClientCodec(cc))
		var running map[string]*server.RunningSim
		if err := c.Call(server.ConnectRPC, server.ViceRPCVersion, &running); err != nil {
			c.Close()
			return nil, err
		}
		return c, nil
	}
	dialHost := func() (*rpc.Client, error) {
		ids, err := relay.Hosts()
		if err != nil {
			return nil, err
		} else if len(ids) != 1 {
			return nil, errors.New("no host")
		}
		return dial(relay.Join(ids[0]))
	}

	wx.Init()
	db.InitDB()
	var e util.ErrorLogger
	tables := scenario.Load(util.GetResourcesFS(), &e, lg)
	if e.HaveErrors() {
		t.Fatal(e.String())
	}

	if _, err := start(t.Context(), address, "bad", tables, lg); !errors.Is(err, ErrLoginNeeded) {
		t.Fatalf("bad token: got %v", err)
	}
	if _, err := start(t.Context(), address, "ok student", tables, lg); !errors.As(err, new(NotAllowedError)) {
		t.Fatalf("not Training Staff: got %v", err)
	}
	h, err := start(t.Context(), address, "ok", tables, lg)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()

	host, err := dial(h.Dial())
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()

	req := server.MakeNewSimRequest()
	req.Initials, req.RequirePassword, req.Password = "AA", true, "secret"
	for _, facility := range util.SortedMapKeys(tables.Catalogs) {
		if avail := wx.FacilityTimeIntervals(facility); len(avail) > 0 {
			req.Facility, req.StartTime = facility, avail[0].Start()
			break
		}
	}
	var catalog *scenario.Catalog
	req.GroupName, catalog = util.FirstSortedMapEntry(tables.Catalogs[req.Facility])
	req.ScenarioName = catalog.DefaultScenario
	spec := catalog.Scenarios[req.ScenarioName]
	req.LaunchConfig = spec.LaunchConfig
	if !slices.Contains(spec.TrafficSources, req.LaunchConfig.TrafficSource) {
		req.LaunchConfig.TrafficSource = spec.TrafficSources[0]
	}
	var created server.NewSimResult
	if err := host.Call(server.NewSimRPC, &req, &created); err != nil {
		t.Fatal(err)
	}

	join := func(c *rpc.Client, tcw sim.TCW, password string) (string, error) {
		var r server.NewSimResult
		err := c.Call(server.ConnectToSimRPC, &server.JoinSimRequest{SimName: req.NewSimName, TCW: tcw,
			Initials: "BB", Password: password, JoiningAsRelief: true}, &r)
		return r.ControllerToken, err
	}
	// The server answers a state update request once there is a new one, about
	// every second, and signs off a controller that stops asking.
	poll := func(c *rpc.Client, token string, n int) {
		t.Helper()
		for range n {
			var u server.SimStateUpdate
			if err := c.Call(server.GetStateUpdateRPC, token, &u); err != nil {
				t.Fatal(err)
			}
			if len(u.Tracks) == 0 {
				t.Error("no tracks in state update")
			}
		}
	}
	ping := func(name string, c *rpc.Client) {
		t.Helper()
		var total, worst time.Duration
		const n = 40
		for range n {
			var r map[string]*server.RunningSim
			start := time.Now()
			if err := c.Call(server.GetRunningSimsRPC, 0, &r); err != nil {
				t.Fatal(err)
			}
			d := time.Since(start)
			total, worst = total+d, max(worst, d)
		}
		t.Logf("%s: round trip average %v, worst %v", name, total/n, worst)
	}

	friend, err := dialHost()
	if err != nil {
		t.Fatal(err)
	}
	var running map[string]*server.RunningSim
	if err := friend.Call(server.GetRunningSimsRPC, 0, &running); err != nil || running[req.NewSimName] == nil {
		t.Fatalf("friend doesn't see the sim: %v %v", running, err)
	}
	if err := friend.Call(server.NewSimRPC, &req, new(server.NewSimResult)); err == nil {
		t.Fatal("someone other than the host created a sim")
	}
	if _, err := join(friend, created.UserTCW, "wrong"); err == nil {
		t.Fatal("joined with the wrong password")
	}
	token, err := join(friend, created.UserTCW, "secret")
	if err != nil {
		t.Fatal(err)
	}
	if n := h.Controllers(); n != 2 {
		t.Fatalf("%d controllers, expected 2", n)
	}
	ping("host", host)
	ping("friend", friend)
	for range 8 {
		poll(host, created.ControllerToken, 1)
		poll(friend, token, 1)
	}

	// The host's network drops for a moment.
	h.mu.Lock()
	h.relay.Close()
	h.mu.Unlock()
	friend.Close()
	began := time.Now()
	for friend, err = dialHost(); err != nil; friend, err = dialHost() {
		if time.Since(began) > 20*time.Second {
			t.Fatalf("relay didn't come back: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("relay back after %v", time.Since(began))
	if token, err = join(friend, created.UserTCW, "secret"); err != nil {
		t.Fatal(err)
	}
	poll(friend, token, 2)
	if err := host.Call(server.GetRunningSimsRPC, 0, &running); err != nil {
		t.Fatalf("the drop ended the host's own connection: %v", err)
	}

	h.Close()
	if err := friend.Call(server.GetRunningSimsRPC, 0, &running); err == nil {
		t.Error("friend's connection still works after hosting stopped")
	}
	expectHosts(t, relay)
	if c, err := h.Dial(); err == nil {
		c.Close()
		t.Error("the server still listens after hosting stopped")
	}
}
