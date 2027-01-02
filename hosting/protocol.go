// hosting/protocol.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

// Package hosting lets a vice run the multi-controller server for its own sims
// and reach other people's. Both go through a relay: every vice makes an
// outgoing SSH connection to it, so nobody needs an open port. A host asks the
// relay to list it, which the relay allows only for Training Staff. Controllers ask for the list and open a channel to a
// host, which the relay passes on to the host's vice. The relay also logs users in
// with VATSIM; see VATSIM.
package hosting

import (
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// Global requests from vice to the relay.
	// If one fails, the reply is a refusal as JSON.
	listRequest     = "vice-list@1"      // reply: hostList as JSON
	loginURLRequest = "vice-login-url@1" // reply: web page to log in on
	loginRequest    = "vice-login@1"     // payload: code from VATSIM; reply: loginReply as JSON
	checkRequest    = "vice-check@1"     // payload: token; reply: loginReply as JSON
	hostRequest     = "vice-host@2"      // payload: token; reply: host ID

	// Older versions, which logged in with Discord, show the reply as is.
	oldHostRequest = "vice-host@1"

	// Channels: joinChannel from a controller to the relay, with the host's ID
	// as the extra data, and controllerChannel from the relay to the host.
	joinChannel       = "vice-join@1"
	controllerChannel = "vice-controller@1"

	keepaliveRequest  = "keepalive@openssh.com"
	keepaliveInterval = 10 * time.Second
	dialTimeout       = 5 * time.Second
	// checkTimeout is how long the relay takes at most to check a login.
	checkTimeout = 15 * time.Second
)

type hostList struct {
	Hosts []string // IDs
}

// loginReply is the relay's answer to a user who may use the program.
type loginReply struct {
	User  User
	Token string // for next time
}

// refusal is why the relay refused a request.
type refusal struct {
	Message     string
	LoginNeeded bool `json:",omitempty"`
	NotAllowed  bool `json:",omitempty"`
}

// errRefused is the relay's reason for refusing a request if it is neither
// ErrLoginNeeded nor a NotAllowedError.
type errRefused string

func (e errRefused) Error() string { return string(e) }

func makeRefusal(err error) []byte {
	b, _ := json.Marshal(refusal{
		Message:     err.Error(),
		LoginNeeded: errors.Is(err, ErrLoginNeeded),
		NotAllowed:  errors.As(err, new(NotAllowedError)),
	})
	return b
}

func parseRefusal(b []byte) error {
	var r refusal
	if err := json.Unmarshal(b, &r); err != nil || r.Message == "" {
		return errRefused("The relay server doesn't know this version of the sim. Get the latest one.")
	} else if r.LoginNeeded {
		return ErrLoginNeeded
	} else if r.NotAllowed {
		return NotAllowedError(r.Message)
	}
	return errRefused(r.Message)
}

// keepAlive closes conn when the other end stops answering, which a dropped
// network otherwise hides for a long time. It returns once conn is closed.
func keepAlive(conn ssh.Conn) {
	for {
		time.Sleep(keepaliveInterval)
		timeout := time.AfterFunc(keepaliveInterval, func() { conn.Close() })
		_, _, err := conn.SendRequest(keepaliveRequest, true, nil)
		timeout.Stop()
		if err != nil {
			conn.Close()
			return
		}
	}
}

// channelConn makes a net.Conn of an SSH channel. Channels have no deadlines;
// this one closes if a read or write is still going at its deadline.
type channelConn struct {
	ssh.Channel
	local, remote net.Addr

	mu          sync.Mutex
	read, write time.Time
}

func (c *channelConn) LocalAddr() net.Addr  { return c.local }
func (c *channelConn) RemoteAddr() net.Addr { return c.remote }

func (c *channelConn) SetDeadline(t time.Time) error {
	return errors.Join(c.SetReadDeadline(t), c.SetWriteDeadline(t))
}

func (c *channelConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.read = t
	return nil
}

func (c *channelConn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.write = t
	return nil
}

func (c *channelConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	deadline := c.read
	c.mu.Unlock()
	return c.until(deadline, c.Channel.Read, b)
}

func (c *channelConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	deadline := c.write
	c.mu.Unlock()
	return c.until(deadline, c.Channel.Write, b)
}

func (c *channelConn) until(deadline time.Time, op func([]byte) (int, error), b []byte) (int, error) {
	if !deadline.IsZero() {
		timer := time.AfterFunc(time.Until(deadline), func() { c.Channel.Close() })
		defer timer.Stop()
	}
	return op(b)
}
