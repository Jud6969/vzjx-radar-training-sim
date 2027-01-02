// hosting/relay.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Limits that keep one address, or a flood of them, from using up the relay.
const (
	maxConns           = 400
	maxConnsPerAddress = 12
	maxChannelsPerConn = 8
	handshakeTimeout   = 10 * time.Second
)

// Authority logs users in. Its errors are for the user: ErrLoginNeeded, a
// NotAllowedError, or a problem that may pass. VATSIM is the real one.
type Authority interface {
	LoginURL() string
	LogIn(ctx context.Context, code string) (user User, token string, err error)
	Check(ctx context.Context, token string) (user User, newToken string, err error)
}

// Relay is the server that connects controllers to hosts. cmd/vicerelay runs it.
type Relay struct {
	config *ssh.ServerConfig
	auth   Authority
	lg     *slog.Logger

	mu        sync.Mutex
	hosts     map[string]*relayHost // by ID; at most one
	conns     int
	addresses map[string]int // connections by IP address
}

type relayHost struct {
	conn ssh.Conn
	user User
}

func NewRelay(key ssh.Signer, auth Authority, lg *slog.Logger) *Relay {
	// Anyone may connect, to join sims. Hosting is checked by hostRequest.
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(key)
	return &Relay{
		config:    config,
		auth:      auth,
		lg:        lg,
		hosts:     make(map[string]*relayHost),
		addresses: make(map[string]int),
	}
}

func (r *Relay) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return err
		}
		address, _, _ := net.SplitHostPort(c.RemoteAddr().String())
		if !r.admit(address) {
			c.Close()
			continue
		}
		go func() {
			defer r.release(address)
			defer c.Close()
			defer func() {
				if p := recover(); p != nil {
					r.lg.Error("panic", "error", p)
				}
			}()
			r.serveConn(c)
		}()
	}
}

func (r *Relay) admit(address string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conns >= maxConns || r.addresses[address] >= maxConnsPerAddress {
		return false
	}
	r.conns++
	r.addresses[address]++
	return true
}

func (r *Relay) release(address string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.conns--
	if r.addresses[address]--; r.addresses[address] == 0 {
		delete(r.addresses, address)
	}
}

func (r *Relay) serveConn(c net.Conn) {
	c.SetDeadline(time.Now().Add(handshakeTimeout))
	conn, channels, requests, err := ssh.NewServerConn(c, r.config)
	if err != nil {
		return
	}
	c.SetDeadline(time.Time{})
	defer conn.Close()
	go keepAlive(conn)

	go r.serveChannels(channels)

	hostID := ""
	defer func() { r.removeHost(hostID, conn) }()
	for req := range requests {
		switch req.Type {
		case listRequest:
			list, _ := json.Marshal(r.list())
			req.Reply(true, list)
		case loginURLRequest:
			req.Reply(true, []byte(r.auth.LoginURL()))
		case loginRequest, checkRequest:
			user, token, err := r.check(req.Type, string(req.Payload))
			if err != nil {
				req.Reply(false, makeRefusal(err))
				continue
			}
			reply, _ := json.Marshal(loginReply{User: user, Token: token})
			req.Reply(true, reply)
		case hostRequest:
			if hostID != "" {
				req.Reply(false, makeRefusal(errors.New("Already hosting")))
				continue
			}
			user, _, err := r.check(req.Type, string(req.Payload))
			if err == nil && !user.Staff {
				err = NotAllowedError("Only vZJX Training Staff can start sessions")
			}
			if err == nil {
				hostID, err = r.addHost(conn, user)
			}
			if err != nil {
				req.Reply(false, makeRefusal(err))
				continue
			}
			req.Reply(true, []byte(hostID))
		case oldHostRequest:
			req.Reply(false, []byte("This version is too old to host. Get the latest one."))
		default:
			if req.WantReply {
				req.Reply(req.Type == keepaliveRequest, nil)
			}
		}
	}
}

// check returns who sent a request, given its payload, and the token that they
// should use from now on.
func (r *Relay) check(request, payload string) (User, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	f := r.auth.Check
	if request == loginRequest {
		f = r.auth.LogIn
	}
	user, token, err := f(ctx, payload)
	if err != nil {
		r.lg.Info("refused", "request", request, "user", user.ID, "name", user.Name, "reason", err)
	} else if request == loginRequest {
		r.lg.Info("logged in", "user", user.ID, "name", user.Name, "staff", user.Staff)
	}
	return user, token, err
}

func (r *Relay) list() hostList {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := hostList{Hosts: []string{}}
	for id := range r.hosts {
		l.Hosts = append(l.Hosts, id)
	}
	slices.Sort(l.Hosts)
	return l
}

// addHost lists a host and returns its ID. Only one person can host at a time.
func (r *Relay) addHost(conn ssh.Conn, user User) (string, error) {
	var b [8]byte
	rand.Read(b[:])
	id := hex.EncodeToString(b[:])

	// A user who starts a new session has just ended their last one, whose
	// connection may take a moment to close.
	for wait := time.Now().Add(3 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		own, other := r.tryAddHost(id, conn, user)
		if other {
			return "", errors.New("Someone else is hosting. Only one shared session can run at a time.")
		} else if !own {
			return id, nil
		} else if time.Now().After(wait) {
			return "", errors.New("Your last session is still closing. Try again in half a minute.")
		}
	}
}

// tryAddHost lists a host unless there is one already, and reports whether that
// one is the user's own or someone else's.
func (r *Relay) tryAddHost(id string, conn ssh.Conn, user User) (own, other bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.hosts {
		return h.user.ID == user.ID, h.user.ID != user.ID
	}
	r.hosts[id] = &relayHost{conn: conn, user: user}
	r.lg.Info("hosting started", "host", id, "user", user.ID, "name", user.Name)
	return false, false
}

func (r *Relay) removeHost(id string, conn ssh.Conn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, ok := r.hosts[id]; ok && h.conn == conn {
		delete(r.hosts, id)
		r.lg.Info("hosting stopped", "host", id, "user", h.user.ID, "name", h.user.Name)
	}
}

func (r *Relay) serveChannels(channels <-chan ssh.NewChannel) {
	slots := make(chan struct{}, maxChannelsPerConn)
	for nc := range channels {
		if nc.ChannelType() != joinChannel {
			nc.Reject(ssh.UnknownChannelType, "unknown channel type")
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			nc.Reject(ssh.ResourceShortage, "too many channels")
			continue
		}
		go func() {
			defer func() { <-slots }()
			r.join(nc)
		}()
	}
}

func (r *Relay) join(nc ssh.NewChannel) {
	r.mu.Lock()
	h := r.hosts[string(nc.ExtraData())]
	r.mu.Unlock()
	if h == nil {
		nc.Reject(ssh.ConnectionFailed, "host is gone")
		return
	}

	host, requests, err := h.conn.OpenChannel(controllerChannel, nil)
	if err != nil {
		nc.Reject(ssh.ConnectionFailed, "host is unavailable")
		return
	}
	defer host.Close()
	go ssh.DiscardRequests(requests)

	controller, requests, err := nc.Accept()
	if err != nil {
		return
	}
	defer controller.Close()
	go ssh.DiscardRequests(requests)

	done := make(chan struct{}, 2)
	pipe := func(to, from ssh.Channel) {
		io.Copy(to, from)
		done <- struct{}{}
	}
	go pipe(host, controller)
	go pipe(controller, host)
	<-done
}
