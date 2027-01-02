// hosting/client.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

// relayHostKey is the relay's public key. Anything else that answers at its
// address is refused.
var relayHostKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIKkJ9LHORHaNg1N/8AH5UrIar1cJnnrcW58Q8ty0aLMD"

// Client is a connection to the relay.
type Client struct {
	conn *ssh.Client
}

// Dial connects to the relay at address.
func Dial(ctx context.Context, address string) (*Client, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(relayHostKey))
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("Unable to reach the relay server: %w", err)
	}
	c.SetDeadline(time.Now().Add(dialTimeout))
	conn, channels, requests, err := ssh.NewClientConn(c, address, &ssh.ClientConfig{
		User:              "vice",
		HostKeyCallback:   ssh.FixedHostKey(key),
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
	})
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("Unable to connect to the relay server: %w", err)
	}
	c.SetDeadline(time.Time{})
	return &Client{conn: ssh.NewClient(conn, channels, requests)}, nil
}

// KeepAlive closes the connection when the relay stops answering. A host calls
// it after its host request: the relay answers requests in order, and checking
// the login can take longer than the keepalive allows.
func (c *Client) KeepAlive() {
	go keepAlive(c.conn)
}

// request sends a request and returns the reply, or why the relay refused it.
func (c *Client) request(name, payload string) (string, error) {
	ok, reply, err := c.conn.SendRequest(name, true, []byte(payload))
	if err != nil {
		return "", errors.New("Lost the connection to the relay server")
	} else if !ok {
		return "", parseRefusal(reply)
	}
	return string(reply), nil
}

// Hosts returns the IDs of the hosts that are running.
func (c *Client) Hosts() ([]string, error) {
	timeout := time.AfterFunc(dialTimeout, func() { c.Close() })
	defer timeout.Stop()
	ok, reply, err := c.conn.SendRequest(listRequest, true, nil)
	if err != nil {
		return nil, err
	} else if !ok {
		return nil, errors.New("The relay server refused to list the hosts")
	}
	var l hostList
	if err := json.Unmarshal(reply, &l); err != nil {
		return nil, err
	}
	return l.Hosts, nil
}

// Join connects to the server of the host with the given ID.
func (c *Client) Join(id string) (net.Conn, error) {
	ch, requests, err := c.conn.OpenChannel(joinChannel, []byte(id))
	if err != nil {
		return nil, err
	}
	go ssh.DiscardRequests(requests)
	return c.channelConn(ch), nil
}

func (c *Client) channelConn(ch ssh.Channel) net.Conn {
	return &channelConn{Channel: ch, local: c.conn.LocalAddr(), remote: c.conn.RemoteAddr()}
}

func (c *Client) Close() error {
	return c.conn.Close()
}
