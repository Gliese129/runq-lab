package rfs

import (
	"io"
	"net"
	"sync"
	"time"
)

// SSH channel connections do not implement deadlines. net/http needs a read
// deadline to interrupt its background read when finishing a response. A pipe
// supplies those semantics; closing it releases both pumps and the SSH channel.
type deadlineListener struct{ net.Listener }

func (l deadlineListener) Accept() (net.Conn, error) {
	remote, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return newDeadlineConn(remote), nil
}

type deadlineConn struct {
	net.Conn
	remote net.Conn
	pump   net.Conn
	sent   chan struct{} // everything written has gone to remote
	once   sync.Once
}

// closeGrace is how long Close waits for the last write to leave. A peer that
// takes nothing must not hold its connection open.
const closeGrace = time.Second

func newDeadlineConn(remote net.Conn) *deadlineConn {
	front, pump := net.Pipe()
	conn := &deadlineConn{Conn: front, remote: remote, pump: pump, sent: make(chan struct{})}
	go func() { _, _ = io.Copy(pump, remote); _ = conn.Close() }()
	go func() { _, _ = io.Copy(remote, pump); close(conn.sent); _ = conn.Close() }()
	return conn
}

// Close ends the connection once what was written has left. A write returns
// when the pump took it, not when remote did: closing remote at once would
// cut off a server that answers and closes.
func (c *deadlineConn) Close() error {
	c.once.Do(func() {
		_ = c.Conn.Close() // the pump sees the end after the last bytes
		grace := time.NewTimer(closeGrace)
		defer grace.Stop()
		select {
		case <-c.sent:
		case <-grace.C:
		}
		_ = c.pump.Close()
		_ = c.remote.Close()
	})
	return nil
}
func (c *deadlineConn) LocalAddr() net.Addr  { return c.remote.LocalAddr() }
func (c *deadlineConn) RemoteAddr() net.Addr { return c.remote.RemoteAddr() }
