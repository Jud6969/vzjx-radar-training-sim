// hosting/live_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"errors"
	"net"
	"net/rpc"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/mmp/vice/aviation/db"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/scenario"
	"github.com/mmp/vice/server"
	"github.com/mmp/vice/sim"
	"github.com/mmp/vice/util"
	"github.com/mmp/vice/wx"
)

// TestLive hosts a sim through the real relay and joins it over the internet.
// It needs a host key and nobody else hosting, so it only runs when asked:
//
//	VICE_LIVE_HOSTING=1 go test -v -run TestLive ./hosting
func TestLive(t *testing.T) {
	if os.Getenv("VICE_LIVE_HOSTING") == "" {
		t.Skip("VICE_LIVE_HOSTING isn't set")
	}
	address := net.JoinHostPort(server.ViceServerAddress, strconv.Itoa(server.ViceServerPort))
	if a := os.Getenv("VICE_LIVE_ADDRESS"); a != "" {
		address = a // e.g. a forwarded port, to test without the relay's firewall
	}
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
	dialRelay := func() (*rpc.Client, error) { return dial(net.DialTimeout("tcp", address, 5*time.Second)) }

	if c, err := dialRelay(); err == nil {
		c.Close()
		t.Fatal("something is serving before hosting started")
	}

	wx.Init()
	db.InitDB()
	var e util.ErrorLogger
	tables := scenario.Load(util.GetResourcesFS(), &e, lg)
	if e.HaveErrors() {
		t.Fatal(e.String())
	}

	start := time.Now()
	h, err := Start(tables, lg)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	t.Logf("hosting after %v", time.Since(start))

	if h2, err := Start(tables, lg); !errors.Is(err, ErrBusy) {
		if h2 != nil {
			h2.Close()
		}
		t.Fatalf("second host: got %v, expected ErrBusy", err)
	}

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

	friend, err := dialRelay()
	if err != nil {
		t.Fatal(err)
	}
	var running map[string]*server.RunningSim
	if err := friend.Call(server.GetRunningSimsRPC, 0, &running); err != nil || running[req.NewSimName] == nil {
		t.Fatalf("friend doesn't see the sim: %v %v", running, err)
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
	start = time.Now()
	for friend, err = dialRelay(); err != nil; friend, err = dialRelay() {
		if time.Since(start) > 40*time.Second {
			t.Fatalf("relay didn't come back: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("relay back after %v", time.Since(start))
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
	for start = time.Now(); ; time.Sleep(200 * time.Millisecond) {
		c, err := dialRelay()
		if err != nil {
			t.Logf("relay stopped serving after %v: %v", time.Since(start), err)
			break
		}
		c.Close()
		if time.Since(start) > 5*time.Second {
			t.Fatal("relay still serves after hosting stopped")
		}
	}
}
