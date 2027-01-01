// hosting/protocol.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

// Package hosting lets a vice run the multi-controller server for its own sims
// and reach other people's. Both go through a relay: every vice makes an
// outgoing SSH connection to it, so nobody needs an open port. A host asks the
// relay to list it, which the relay allows only for members of a Discord server
// with a certain role. Controllers ask for the list and open a channel to a
// host, which the relay passes on to the host's vice.
package hosting

import (
	"errors"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// Global requests from vice to the relay.
	hostRequest = "vice-host@1" // payload: Discord access token; reply: host ID, or why not
	listRequest = "vice-list@1" // reply: hostList as JSON

	// Channels: joinChannel from a controller to the relay, with the host's ID
	// as the extra data, and controllerChannel from the relay to the host.
	joinChannel       = "vice-join@1"
	controllerChannel = "vice-controller@1"

	keepaliveRequest  = "keepalive@openssh.com"
	keepaliveInterval = 10 * time.Second
	dialTimeout       = 5 * time.Second
)

type hostList struct {
	Hosts []string // IDs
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
