// hosting/host.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/mmp/vice/log"
	"github.com/mmp/vice/scenario"
	"github.com/mmp/vice/server"

	"golang.org/x/crypto/ssh"
)

const (
	retryDelay = 3 * time.Second
	// After the relay refuses to list this host again, e.g. since someone else
	// started hosting while the connection was down.
	refusedRetryDelay = 30 * time.Second
)

// Host is a running multi-controller server and its connection to the relay.
type Host struct {
	address string
	token   string
	server  *server.SharedServer
	local   net.Listener
	lg      *log.Logger

	ctx    context.Context
	cancel context.CancelFunc

	mu    sync.Mutex
	relay *Client
	id    string
}

// Start runs a server with the given scenarios that others can reach through
// the relay at address. The user must have logged in. If their login has expired
// since, Start has them log in again, which can take as long as they do; it
// calls waiting with whether that is what it is waiting for.
func Start(ctx context.Context, address string, tables *scenario.Tables, openBrowser func(url string) error,
	waiting func(login bool), lg *log.Logger) (*Host, error) {
	if l := loadLogin(); l != nil {
		if h, err := start(ctx, address, l.Token, tables, lg); !errors.Is(err, ErrLoginNeeded) {
			return h, err
		}
		forgetLogin()
	}

	waiting(true)
	if _, err := Login(ctx, address, false, openBrowser); err != nil {
		return nil, err
	}
	waiting(false)
	l := loadLogin()
	if l == nil {
		return nil, errors.New("Unable to save the login")
	}
	return start(ctx, address, l.Token, tables, lg)
}

func start(ctx context.Context, address, token string, tables *scenario.Tables, lg *log.Logger) (*Host, error) {
	h := &Host{address: address, token: token, lg: lg}
	h.ctx, h.cancel = context.WithCancel(context.Background())

	// Connect before starting the server so that a failure leaves nothing
	// behind.
	controllers, err := h.connect(ctx)
	if err != nil {
		return nil, err
	}

	// The host's own vice connects directly rather than through the relay.
	if h.local, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		h.relay.Close()
		return nil, err
	}
	if h.server, err = server.MakeSharedServer(tables, lg); err != nil {
		h.local.Close()
		h.relay.Close()
		return nil, err
	}

	go func() {
		defer lg.CatchAndReportCrash()
		h.server.Serve(h.local)
	}()
	go func() {
		defer lg.CatchAndReportCrash()
		h.serve(controllers)
	}()

	lg.Infof("hosting as %s", h.id)
	return h, nil
}

// connect connects to the relay and has it list this host. It returns the
// channels that controllers open.
func (h *Host) connect(ctx context.Context) (<-chan ssh.NewChannel, error) {
	relay, err := Dial(ctx, h.address)
	if err != nil {
		return nil, err
	}
	controllers := relay.conn.HandleChannelOpen(controllerChannel)

	timeout := time.AfterFunc(20*time.Second, func() { relay.Close() })
	defer timeout.Stop()
	id, err := relay.request(hostRequest, h.token)
	if err != nil {
		relay.Close()
		return nil, err
	}
	relay.KeepAlive()

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		relay.Close()
		return nil, h.ctx.Err()
	}
	h.relay, h.id = relay, id
	return controllers, nil
}

// serve serves the controllers that come in through the relay. If the
// connection to it drops, it connects again until hosting stops.
func (h *Host) serve(controllers <-chan ssh.NewChannel) {
	for {
		for nc := range controllers {
			ch, requests, err := nc.Accept()
			if err != nil {
				continue
			}
			go ssh.DiscardRequests(requests)
			h.mu.Lock()
			conn := h.relay.channelConn(ch)
			h.mu.Unlock()
			h.server.ServeJoiner(conn)
		}

		delay := retryDelay
		for controllers = nil; controllers == nil; {
			select {
			case <-h.ctx.Done():
				return
			case <-time.After(delay):
			}
			var err error
			if controllers, err = h.connect(h.ctx); err != nil {
				h.lg.Warnf("reconnecting to the relay: %v", err)
				if errors.As(err, new(errRefused)) || errors.As(err, new(NotAllowedError)) ||
					errors.Is(err, ErrLoginNeeded) {
					delay = refusedRetryDelay
				}
			}
		}
		h.lg.Infof("hosting again as %s", h.ID())
	}
}

// ID returns the ID that the relay lists this host under. It changes when the
// host has to connect to the relay again.
func (h *Host) ID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.id
}

// Dial connects to the server directly, for the host's own vice.
func (h *Host) Dial() (net.Conn, error) {
	return net.DialTimeout("tcp", h.local.Addr().String(), dialTimeout)
}

// Controllers returns how many controllers are signed on to the server's sims.
func (h *Host) Controllers() int {
	return h.server.Controllers()
}

// Close stops the server, its sims, and the connection to the relay, which then
// no longer lists this host.
func (h *Host) Close() {
	h.cancel()
	h.mu.Lock()
	h.relay.Close()
	h.mu.Unlock()
	h.local.Close()
	h.server.Stop()
	h.lg.Infof("stopped hosting")
}
