// hosting/hosting.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

// Package hosting runs the shared multi-controller server inside vice on the
// host's PC and makes it reachable through a relay machine. The host's PC only
// makes an outgoing SSH connection, so it needs no open port. The relay listens
// for controllers only while that connection is up, so the shared server exists
// from when the host creates a sim until hosting stops.
package hosting

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/mmp/vice/log"
	"github.com/mmp/vice/scenario"
	"github.com/mmp/vice/server"

	"golang.org/x/crypto/ssh"
)

const (
	// relayUser can do nothing on the relay but listen on the shared
	// server's port.
	relayUser = "vicetunnel"
	// relayHostKey is the relay's public key. Anything else that answers at
	// its address is refused.
	relayHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIIxJmoBvSRUcPQlpeqMYZgGv65dbwz5VhejvitNb+wRl"

	// keyFileName is the private key that allows hosting, in vice's
	// configuration directory. It isn't part of the program: a PC without it
	// can join sims but not host them.
	keyFileName = "host-key"

	dialTimeout       = 5 * time.Second
	keepaliveInterval = 10 * time.Second
	retryDelay        = 3 * time.Second
)

var (
	ErrNoKey = errors.New("This PC isn't set up to host: it has no host key")
	ErrBusy  = errors.New("The server address is in use. Someone else may have just started hosting; " +
		"wait a few seconds and try again.")
)

func keyFile() (string, error) {
	dir, err := log.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, keyFileName), nil
}

// CanHost reports whether this PC has the key that hosting needs.
func CanHost() bool {
	path, err := keyFile()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}

// Host is a running shared server and its connection to the relay.
type Host struct {
	server *server.SharedServer
	local  net.Listener
	config *ssh.ClientConfig
	lg     *log.Logger

	mu     sync.Mutex
	relay  *ssh.Client
	closed chan struct{}
	once   sync.Once
}

// Start runs the shared server with the given scenarios and opens it to other
// controllers. It returns once they can connect.
func Start(tables *scenario.Tables, lg *log.Logger) (*Host, error) {
	path, err := keyFile()
	if err != nil {
		return nil, err
	}
	pem, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoKey
	} else if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(relayHostKey))
	if err != nil {
		return nil, err
	}

	h := &Host{
		config: &ssh.ClientConfig{
			User:              relayUser,
			Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback:   ssh.FixedHostKey(hostKey),
			HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
			Timeout:           dialTimeout,
		},
		lg:     lg,
		closed: make(chan struct{}),
	}

	// Connect before starting the server so that a failure leaves nothing
	// behind.
	relay, listener, err := h.connect()
	if err != nil {
		return nil, err
	}
	h.relay = relay

	// The host's own vice connects directly rather than through the relay.
	if h.local, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		relay.Close()
		return nil, err
	}
	if h.server, err = server.MakeSharedServer(tables, lg); err != nil {
		h.local.Close()
		relay.Close()
		return nil, err
	}

	go func() {
		defer lg.CatchAndReportCrash()
		h.server.Serve(h.local)
	}()
	go func() {
		defer lg.CatchAndReportCrash()
		h.serveRelay(relay, listener)
	}()

	lg.Infof("hosting the shared server")
	return h, nil
}

// connect connects to the relay and has it listen for controllers.
func (h *Host) connect() (*ssh.Client, net.Listener, error) {
	relay, err := ssh.Dial("tcp", net.JoinHostPort(server.ViceServerAddress, "22"), h.config)
	if err != nil {
		return nil, nil, fmt.Errorf("Unable to reach the relay server: %w", err)
	}
	listener, err := relay.Listen("tcp", net.JoinHostPort("0.0.0.0", strconv.Itoa(server.ViceServerPort)))
	if err != nil {
		h.lg.Warnf("relay refused to listen: %v", err)
		relay.Close()
		return nil, nil, ErrBusy
	}
	return relay, listener, nil
}

// serveRelay serves the controllers that come in through the relay. If the
// connection to it drops, it connects again until hosting stops.
func (h *Host) serveRelay(relay *ssh.Client, listener net.Listener) {
	for {
		go h.keepAlive(relay)
		err := h.server.Serve(relayListener{listener})
		relay.Close()

		for relay = nil; relay == nil; {
			select {
			case <-h.closed:
				return
			case <-time.After(retryDelay):
			}
			h.lg.Warnf("lost the relay connection, reconnecting: %v", err)
			relay, listener, err = h.connect()
		}

		h.mu.Lock()
		h.relay = relay
		h.mu.Unlock()
		select {
		case <-h.closed:
			// Close ran while this was connecting and didn't see relay.
			relay.Close()
			return
		default:
		}
	}
}

// keepAlive closes the relay connection if the relay stops answering, which a
// dropped network otherwise hides for a long time.
func (h *Host) keepAlive(relay *ssh.Client) {
	for {
		select {
		case <-h.closed:
			return
		case <-time.After(keepaliveInterval):
		}
		timeout := time.AfterFunc(keepaliveInterval, func() { relay.Close() })
		_, _, err := relay.SendRequest("keepalive@openssh.com", true, nil)
		timeout.Stop()
		if err != nil {
			relay.Close()
			return
		}
	}
}

// Dial connects to the server directly, for the host's own vice.
func (h *Host) Dial() (net.Conn, error) {
	return net.DialTimeout("tcp", h.local.Addr().String(), dialTimeout)
}

// Controllers returns how many controllers are signed on to the server's sims.
func (h *Host) Controllers() int {
	return h.server.Controllers()
}

// Close stops the server, its sims, and the connection to the relay, which
// then stops listening.
func (h *Host) Close() {
	h.once.Do(func() {
		close(h.closed)
		h.mu.Lock()
		h.relay.Close()
		h.mu.Unlock()
		h.local.Close()
		h.server.Stop()
		h.lg.Infof("stopped hosting the shared server")
	})
}

// relayListener gives the connections that come through the relay deadlines,
// which the SSH package's connections don't support.
type relayListener struct {
	net.Listener
}

func (l relayListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &deadlineConn{Conn: c}, nil
}

// deadlineConn is a connection that closes if a read or write is still going
// at its deadline.
type deadlineConn struct {
	net.Conn

	mu          sync.Mutex
	read, write time.Time
}

func (c *deadlineConn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read, c.write = t, t
	return nil
}

func (c *deadlineConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read = t
	return nil
}

func (c *deadlineConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.write = t
	return nil
}

func (c *deadlineConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	deadline := c.read
	c.mu.Unlock()
	return c.until(deadline, c.Conn.Read, b)
}

func (c *deadlineConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	deadline := c.write
	c.mu.Unlock()
	return c.until(deadline, c.Conn.Write, b)
}

func (c *deadlineConn) until(deadline time.Time, op func([]byte) (int, error), b []byte) (int, error) {
	if !deadline.IsZero() {
		timer := time.AfterFunc(time.Until(deadline), func() { c.Conn.Close() })
		defer timer.Stop()
	}
	return op(b)
}
