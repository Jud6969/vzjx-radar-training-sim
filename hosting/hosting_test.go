// hosting/hosting_test.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package hosting

import (
	"net"
	"testing"
	"time"
)

func TestDeadlineConn(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := &deadlineConn{Conn: a}

	// A deadline that passes between operations must not close the connection.
	c.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
	go b.Read(make([]byte, 1))
	if _, err := c.Write([]byte{1}); err != nil {
		t.Fatalf("write before the deadline: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	go b.Write([]byte{1})
	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Fatalf("read without a deadline: %v", err)
	}

	// One that passes during a read must end it.
	c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	done := make(chan error, 1)
	go func() {
		_, err := c.Read(make([]byte, 1))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read succeeded with nothing sent")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read still going after its deadline")
	}
}
