// hosting/live_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mmp/vice/server"
)

// TestLive checks the real relay, including that it asks Discord:
//
//	VICE_LIVE_RELAY=1 go test -v -run TestLive ./hosting
func TestLive(t *testing.T) {
	if os.Getenv("VICE_LIVE_RELAY") == "" {
		t.Skip("VICE_LIVE_RELAY isn't set")
	}
	c := dialRelay(t, net.JoinHostPort(server.ViceServerAddress, strconv.Itoa(server.ViceServerPort)))
	start := time.Now()
	hosts, err := c.Hosts()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d hosts, answered in %v", len(hosts), time.Since(start))

	ok, reply, err := c.conn.SendRequest(hostRequest, true, []byte("not-a-token"))
	if err != nil || ok || !strings.HasPrefix(string(reply), errLogin) {
		t.Fatalf("made-up token: %v %q %v", ok, reply, err)
	}
	t.Logf("made-up token refused: %s", reply)
}
