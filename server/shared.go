// server/shared.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package server

import (
	"net"
	"net/rpc"

	"github.com/mmp/vice/log"
	"github.com/mmp/vice/scenario"
)

// SharedServer is a multi-controller server that runs inside the host's vice
// (see package hosting). Unlike LaunchServer's, it can be stopped.
type SharedServer struct {
	sm  *SimManager
	rpc *rpc.Server
	lg  *log.Logger
}

// MakeSharedServer returns a server for sims made from the given scenarios.
func MakeSharedServer(tables *scenario.Tables, lg *log.Logger) (*SharedServer, error) {
	config := LaunchConfig{ServerAddress: ViceWeatherAddress, NoHTTPServer: true}
	sm := NewSimManager(config, tables, lg)
	r, err := makeRPCServer(sm)
	if err != nil {
		return nil, err
	}
	return &SharedServer{sm: sm, rpc: r, lg: lg}, nil
}

// Serve serves the host, who connects to l, until l fails or is closed.
func (s *SharedServer) Serve(l net.Listener) error {
	for {
		conn, err := l.Accept()
		if err != nil {
			return err
		}
		serveConn(s.rpc, conn, false, s.lg)
	}
}

// ServeJoiner serves the connection of a controller other than the host, who can
// join sims but not create them, on its own goroutine.
func (s *SharedServer) ServeJoiner(conn net.Conn) {
	serveConn(joinerRPC{s.rpc}, conn, false, s.lg)
}

type joinerRPC struct {
	*rpc.Server
}

func (j joinerRPC) ServeCodec(codec rpc.ServerCodec) {
	j.Server.ServeCodec(joinerCodec{codec})
}

// joinerCodec makes calls to methods that only the host may use fail.
type joinerCodec struct {
	rpc.ServerCodec
}

func (c joinerCodec) ReadRequestHeader(r *rpc.Request) error {
	err := c.ServerCodec.ReadRequestHeader(r)
	if err == nil && (r.ServiceMethod == NewSimRPC || r.ServiceMethod == BroadcastRPC) {
		r.ServiceMethod = "SimManager.OnlyForTheHost"
	}
	return err
}

// Controllers returns how many controllers are signed on.
func (s *SharedServer) Controllers() int {
	s.sm.mu.Lock(s.lg)
	defer s.sm.mu.Unlock(s.lg)

	n := 0
	for _, ss := range s.sm.sessionsByName {
		n += len(ss.connectionsByToken)
	}
	return n
}

// Stop ends the server's sims.
func (s *SharedServer) Stop() {
	s.sm.stopped.Store(true)
}
