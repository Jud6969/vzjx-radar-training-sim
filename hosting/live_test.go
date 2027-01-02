// hosting/live_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mmp/vice/server"
)

// TestLive checks the real relay:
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

	if _, err := c.request(hostRequest, "not-a-token"); !errors.Is(err, ErrLoginNeeded) {
		t.Fatalf("made-up token: %v", err)
	}
	if url, err := c.request(loginURLRequest, ""); err != nil || !strings.HasPrefix(url, vatsimURL+"/") {
		t.Fatalf("login page: %q %v", url, err)
	}
	if _, err := c.request(loginRequest, "not-a-code"); err == nil {
		t.Fatal("made-up code worked")
	}
}
