package rfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// One caller's deadline ends that caller's work. The transport, and everyone
// else's work on it, carries on: the daemon's 30s background passes must not be
// able to break a submission that happens to be running at the same moment.

func bothTransports(t *testing.T, run func(*testing.T, *faultSSH, *SSHFS)) {
	t.Helper()
	for _, system := range []bool{false, true} {
		name := "native"
		if system {
			name = "openssh"
		}
		t.Run(name, func(t *testing.T) {
			f := newFaultSSH(t)
			cfg := f.cfg
			if system {
				cfg = systemTestConfig(t, f)
			}
			cfg.OperationTimeout = 2 * time.Second
			fs := NewSSHFS(cfg)
			t.Cleanup(func() { _ = fs.Close() })
			run(t, f, fs)
		})
	}
}

func currentTransport(fs *SSHFS) *sshTransport {
	fs.conn.mu.Lock()
	defer fs.conn.mu.Unlock()
	return fs.conn.client
}

func TestExecDeadlineSparesOtherSessions(t *testing.T) {
	bothTransports(t, func(t *testing.T, _ *faultSSH, fs *SSHFS) {
		if _, err := fs.Home(); err != nil {
			t.Fatal(err)
		}
		transport := currentTransport(fs)
		sibling := make(chan error, 1)
		go func() {
			_, _, code, err := fs.Exec(context.Background(), testSlowCommand)
			if err == nil && code != 0 {
				err = errors.New("sibling exit code changed")
			}
			sibling <- err
		}()
		time.Sleep(50 * time.Millisecond)

		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		started := time.Now()
		_, _, _, err := fs.Exec(ctx, testHangCommand)
		if !errors.Is(err, ErrExecInterrupted) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("own deadline must read as interrupted and expired: %v", err)
		}
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("deadline took %v to settle", elapsed)
		}
		if err := <-sibling; err != nil {
			t.Fatalf("another caller's deadline broke this command: %v", err)
		}
		if currentTransport(fs) != transport {
			t.Fatal("transport was replaced")
		}
		if _, _, code, err := fs.Exec(context.Background(), "exit 7"); err != nil || code != 7 {
			t.Fatalf("transport unusable afterwards: code=%d err=%v", code, err)
		}
	})
}

// A lost Start acknowledgement is still an unknown outcome. User cancellation
// must not turn that outcome into a connection failure.
func TestCancellationDuringStartIsNotFailedContact(t *testing.T) {
	f := newFaultSSH(t)
	f.mode.Store(faultExecAck)
	fs := NewSSHFS(f.cfg)
	defer fs.Close()
	var log contactLog
	fs.SetContactObserver(log.observe)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, _, _, err := fs.Exec(ctx, "submit-once"); result <- err }()
	waitForCommand(t, f)
	cancel()
	if err := <-result; !errors.Is(err, ErrExecInterrupted) || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected unknown outcome and cancellation: %v", err)
	}
	if got := log.all(); len(got) != 0 || f.execRequests.Load() != 1 {
		t.Fatalf("cancelled start changed contact or replayed: log=%v executions=%d", got, f.execRequests.Load())
	}
}

func waitForCommand(t *testing.T, f *faultSSH) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for f.execRequests.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("command never arrived")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Cancelling or closing a stream must release its session even if the reader
// stopped partway through a line. A blocked local pipe says nothing about SSH.
func TestCancelledStreamReleasesUnreadOutput(t *testing.T) {
	run := func(t *testing.T, fs *SSHFS, closeReader bool) {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		var log contactLog
		fs.SetContactObserver(log.observe)
		stream, err := fs.ExecStream(ctx, testStreamCommand)
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		old := currentTransport(fs)
		var first [1]byte
		if _, err := io.ReadFull(stream, first[:]); err != nil {
			t.Fatal(err)
		}
		if closeReader {
			_ = stream.Close()
		} else {
			cancel()
		}
		deadline := time.Now().Add(time.Second)
		for len(fs.conn.sessionSem) != 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if len(fs.conn.sessionSem) != 0 || currentTransport(fs) != old {
			t.Fatal("unread output held a session slot or replaced its transport")
		}
		if got := log.all(); len(got) != 0 {
			t.Fatalf("ending the stream changed reachability: %v", got)
		}
	}
	bothTransports(t, func(t *testing.T, _ *faultSSH, fs *SSHFS) {
		t.Run("cancel", func(t *testing.T) { run(t, fs, false) })
		t.Run("close", func(t *testing.T) { run(t, fs, true) })
	})
}

func TestStreamCloseAfterEOFPreservesContact(t *testing.T) {
	bothTransports(t, func(t *testing.T, _ *faultSSH, fs *SSHFS) {
		contact := make(chan error, 1)
		fs.SetContactObserver(func(_ uint64, err error) { contact <- err })
		stream, err := fs.ExecStream(t.Context(), "true")
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(io.Discard, stream)
		_ = stream.Close()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-contact:
			if err != nil {
				t.Fatalf("completed stream reported failed contact: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("closing a completed stream lost the remote verdict")
		}
	})
}

// Force cancellation in the narrow interval after Start and before Wait.
// The remote command was accepted but never returned an exit status.
func TestCancellationBetweenStartAndWaitHasUnknownOutcome(t *testing.T) {
	bothTransports(t, func(t *testing.T, f *faultSSH, fs *SSHFS) {
		sess, client, release, err := fs.conn.newSession(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		defer sess.Close()
		if err := sess.Start(testHangCommand); err != nil {
			t.Fatal(err)
		}
		waitForCommand(t, f)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		code, err := fs.conn.waitCommand(ctx, client, sess)
		if code != -1 || !errors.Is(err, ErrExecInterrupted) || !errors.Is(err, context.Canceled) {
			t.Fatalf("command lost its verdict: code=%d err=%v", code, err)
		}
		if currentTransport(fs) != client || f.execRequests.Load() != 1 {
			t.Fatal("interruption replaced the transport or changed the number of submissions")
		}
	})
}

func TestSFTPDeadlineSparesOtherRequests(t *testing.T) {
	bothTransports(t, func(t *testing.T, _ *faultSSH, fs *SSHFS) {
		if _, err := fs.Home(); err != nil {
			t.Fatal(err)
		}
		transport := currentTransport(fs)
		fs.conn.mu.Lock()
		first := fs.conn.sftp
		fs.conn.mu.Unlock()

		entered, proceed := make(chan struct{}), make(chan struct{})
		sibling := make(chan error, 1)
		go func() {
			_, err := sftpOpContext(fs, context.Background(), func(sc *sftp.Client) (string, error) {
				close(entered)
				<-proceed
				return sc.Getwd()
			})
			sibling <- err
		}()
		<-entered

		stuck := make(chan struct{})
		defer close(stuck)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, err := sftpOpContext(fs, ctx, func(*sftp.Client) (bool, error) { <-stuck; return true, nil })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("own deadline: %v", err)
		}

		// New work moves to a fresh channel at once, on the same transport.
		if _, err := fs.Home(); err != nil {
			t.Fatalf("next request failed: %v", err)
		}
		fs.conn.mu.Lock()
		second := fs.conn.sftp
		firstClosed := first.closed
		fs.conn.mu.Unlock()
		if second == first || firstClosed {
			t.Fatalf("expected a fresh channel beside the retired one: closed=%v", firstClosed)
		}

		// The request already in flight still gets its answer...
		close(proceed)
		if err := <-sibling; err != nil {
			t.Fatalf("another caller's deadline broke this request: %v", err)
		}
		if currentTransport(fs) != transport {
			t.Fatal("transport was replaced")
		}
		// ...and only then does the retired channel close.
		fs.conn.mu.Lock()
		firstClosed = first.closed
		fs.conn.mu.Unlock()
		if !firstClosed {
			t.Fatal("drained channel stayed open")
		}
	})
}

// A hung transport is still detected: work that cannot even be aborted is the
// evidence that lets the manager close the connection.
func TestUnacknowledgedCancelClosesTransport(t *testing.T) {
	bothTransports(t, func(t *testing.T, _ *faultSSH, fs *SSHFS) {
		if _, err := fs.Home(); err != nil {
			t.Fatal(err)
		}
		transport := currentTransport(fs)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := ownCall(ctx, fs.conn, transport, nil, func() (bool, error) { return false, transport.Wait() })
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("own deadline: %v", err)
		}
		if currentTransport(fs) != nil {
			t.Fatal("unresponsive transport stayed published")
		}
		if _, err := fs.Home(); err != nil {
			t.Fatalf("did not reconnect: %v", err)
		}
	})
}

// A dead transport shows up as a lost SFTP channel. Finding that out must lead
// to a reconnect, not a stream of failures against the same dead master.
func TestLostChannelOnDeadTransportReconnects(t *testing.T) {
	bothTransports(t, func(t *testing.T, _ *faultSSH, fs *SSHFS) {
		if _, err := fs.Home(); err != nil {
			t.Fatal(err)
		}
		dead := currentTransport(fs)
		_ = dead.Close()
		_, _ = fs.Home() // may report the loss
		if _, err := fs.Home(); err != nil {
			t.Fatalf("no recovery after losing the transport: %v", err)
		}
		if currentTransport(fs) == dead {
			t.Fatal("dead transport stayed published")
		}
	})
}

// Losing an OpenSSH channel can surface as a failed write to its process.
// Unrecognized, the dead channel would stay in use and fail every request.
func TestWritingToAGoneChannelProcessIsALoss(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	_, werr := w.Write([]byte("x"))
	if werr == nil {
		t.Fatal("writing to a pipe nobody reads succeeded")
	}
	_ = w.Close()
	_, closed := w.Write([]byte("x"))
	for _, err := range []error{werr, closed} {
		if !sftpChannelLost(fmt.Errorf("failed to send packet: %w", err)) || !sftpHandleLost(err) {
			t.Errorf("%v is not taken as a lost channel", err)
		}
	}
	if sftpHandleLost(os.ErrNotExist) || sftpHandleLost(io.EOF) {
		t.Error("an answer about a file is taken as a lost channel")
	}
}

func TestChannelCloseEndsRequestsLeftBehind(t *testing.T) {
	f := newFaultSSH(t)
	f.mode.Store(faultFile)
	fs := NewSSHFS(f.cfg)
	defer fs.Close()
	if _, err := fs.conn.getConn(); err != nil {
		t.Fatal(err)
	}
	fs.conn.mu.Lock()
	ch := fs.conn.sftp
	fs.conn.mu.Unlock()
	ended := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := sftpOpContext(fs, ctx, func(sc *sftp.Client) (string, error) {
		defer close(ended)
		return sc.Getwd() // never answered: the server froze
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("own deadline: %v", err)
	}
	select {
	case <-ended:
	case <-time.After(2 * time.Second):
		t.Fatal("request left behind outlived its channel")
	}
	fs.conn.mu.Lock()
	closed := ch.closed
	fs.conn.mu.Unlock()
	if !closed {
		t.Fatal("channel not closed")
	}
}
