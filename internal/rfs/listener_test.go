package rfs

import (
	"bytes"
	"io"
	"net"
	"sync"
	"testing"
	"time"
)

// slowConn takes its time over a write, and loses it when closed meanwhile —
// as an ssh channel does.
type slowConn struct {
	net.Conn
	delay  time.Duration
	mu     sync.Mutex
	got    bytes.Buffer
	closed chan struct{}
	once   sync.Once
}

func (c *slowConn) Read([]byte) (int, error) { <-c.closed; return 0, io.EOF }
func (c *slowConn) Write(b []byte) (int, error) {
	select {
	case <-time.After(c.delay):
	case <-c.closed:
		return 0, net.ErrClosed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got.Write(b)
}
func (c *slowConn) Close() error { c.once.Do(func() { close(c.closed) }); return nil }

// A server that answers and closes at once must not lose its answer.
func TestCloseLetsTheLastWriteLeave(t *testing.T) {
	remote := &slowConn{delay: 50 * time.Millisecond, closed: make(chan struct{})}
	conn := newDeadlineConn(remote)
	if _, err := io.WriteString(conn, "HTTP/1.0 200 OK\r\n\r\nanswer"); err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	remote.mu.Lock()
	defer remote.mu.Unlock()
	if got := remote.got.String(); got != "HTTP/1.0 200 OK\r\n\r\nanswer" {
		t.Fatalf("the peer got %q", got)
	}
	select {
	case <-remote.closed:
	default:
		t.Fatal("the connection stayed open")
	}
}

// A peer that takes nothing does not keep the connection open.
func TestCloseGivesUpOnAStuckPeer(t *testing.T) {
	remote := &slowConn{delay: time.Hour, closed: make(chan struct{})}
	conn := newDeadlineConn(remote)
	if _, err := io.WriteString(conn, "x"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_ = conn.Close()
	if took := time.Since(start); took > closeGrace+2*time.Second {
		t.Fatalf("Close took %s", took)
	}
	select {
	case <-remote.closed:
	case <-time.After(time.Second):
		t.Fatal("the connection stayed open")
	}
}
