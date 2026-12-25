package rfs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// ── Config ──────────────────────────────────────────────────────────────────

// SSHConfig holds the parameters needed to establish an SSH connection.
// Populated from the target config (see internal/config.TargetConfig).
type SSHConfig struct {
	// OpenSSH is set for user targets. Native SSH remains for injected transports.
	OpenSSH *OpenSSHConfig
	Host    string // original OpenSSH alias; native transports use host[:port]
	User    string
	// AuthMethods are tried in order. Convention (RQ-45): ssh-agent first
	// (the daemon never touches key plaintext), key file second. Build
	// with ResolveAuthMethods.
	AuthMethods []ssh.AuthMethod
	// HostKeyCallback: nil = known_hosts verification per HostKeyPolicy
	// (the daemon default). `runq connect` passes a TOFU callback with a
	// human on the other end. InsecureIgnoreHostKey never appears in this
	// codebase.
	HostKeyCallback ssh.HostKeyCallback

	// HostKeyPolicy applies when HostKeyCallback is nil: HostKeyStrict
	// (zero value) or HostKeyAcceptNew — the ssh_config
	// `StrictHostKeyChecking accept-new` passthrough (RQ-74). Resolve with
	// ResolveHostKeyPolicy against the target's ssh alias.
	HostKeyPolicy string

	// IdleTimeout controls how long a connection survives with no in-flight
	// operations before sshConn tears it down. Zero means never idle-close.
	// Callers that want the "look like a normal SSH user" behavior MUST set
	// this (the daemon does; see backend.NewSSHBackend).
	IdleTimeout time.Duration

	// MaxSessions caps the number of concurrent SSH sessions (Exec calls).
	// sftp runs on its own subsystem and does NOT consume a session slot.
	// Default: 3.
	MaxSessions int

	// OperationTimeout bounds connection setup and each file operation.
	OperationTimeout time.Duration
}

// addr returns Host with ":22" appended if no port is present.
func (c SSHConfig) addr() string {
	if _, _, err := net.SplitHostPort(c.Host); err != nil {
		return c.Host + ":22"
	}
	return c.Host
}

// livenessCheckAfter: on reuse, probe the connection only when it has been
// quiet for at least this long — recent successful traffic implies healthy,
// and probing every call would add a round trip to every operation.
const livenessCheckAfter = 30 * time.Second

// livenessTimeout bounds the keepalive probe. A half-open TCP connection
// (network partition) can block SendRequest for minutes; we declare the
// connection dead after this and close its transport before redialing.
const livenessTimeout = 5 * time.Second

// errClosed is returned for operations on a Close()d connection manager.
var errClosed = errors.New("ssh connection manager closed")

// errSessionSlotWait marks a caller whose time ran out before it got a session
// slot. Nothing reached the network, so it says nothing about reachability.
var errSessionSlotWait = errors.New("waiting for a local SSH session slot")

// ── SFTP channels ───────────────────────────────────────────────────────────

// sftpChannel is one SFTP subsystem on the shared transport. pkg/sftp cannot
// cancel a single request, so a caller that runs out of time retires the
// channel instead: new work goes to a fresh channel, requests already in flight
// finish normally, and the channel closes once the last live holder is done.
// All fields except client are guarded by sshConn.mu.
type sftpChannel struct {
	client  *sftp.Client
	live    int  // operations and open file handles still being waited on
	retired bool // takes no new work
	closed  bool
}

func (ch *sftpChannel) drainedLocked() bool {
	if !ch.retired || ch.live != 0 || ch.closed {
		return false
	}
	ch.closed = true
	return true
}

// close must not hold up the caller: a channel stuck enough to be retired may
// also be slow to close.
func (ch *sftpChannel) close() { go func() { _ = ch.client.Close() }() }

// ── Connection manager ──────────────────────────────────────────────────────

// setupAttempt publishes one shared setup result when done closes. A nil
// error tells waiters to re-check the current transport/channel under mu.
type setupAttempt struct {
	done chan struct{}
	err  error
}

func newSetupAttempt() *setupAttempt { return &setupAttempt{done: make(chan struct{})} }

func (c *sshConn) awaitSetup(ctx context.Context, attempt *setupAttempt) error {
	select {
	case <-attempt.done:
		if err := ctx.Err(); err != nil {
			return err
		}
		return attempt.err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return errClosed
	}
}

// sshConn is a lazy, reconnecting SSH connection manager.
//
// Design invariants:
//   - ONE persistent connection: dial on first use, reuse while healthy.
//   - Liveness: a reused connection that has been quiet is probed with a
//     keepalive; a dead one is torn down and redialed transparently.
//   - sftp.Client rides on the same connection (its own SSH subsystem); see
//     sftpChannel for how one stuck operation is retired without disturbing
//     its siblings.
//   - Ownership of cancellation: a caller's deadline ends that caller's own
//     work. Only the manager closes the shared transport, and only on evidence
//     about the transport itself: a failed liveness probe, a dead master, or a
//     cancelled operation the transport never acknowledged (ownCall).
//   - Session concurrency bounded by sessionSem (cap = MaxSessions);
//     acquisition respects ctx cancellation and manager shutdown.
//   - Idle teardown: after IdleTimeout with ZERO in-flight operations
//     (active == 0), the watcher closes the connection. In-flight streams
//     (logs -f, large SFTP copies) hold active > 0 and are never cut.
type sshConn struct {
	mu              sync.Mutex
	connecting      *setupAttempt // one dial or idle probe, shared by all waiters
	dialCancel      context.CancelFunc
	client          *sshTransport
	sftp            *sftpChannel  // accepts new work; nil until (re)opened
	sftpOpening     *setupAttempt // non-nil while a replacement channel opens
	lastUsed        time.Time
	active          int    // in-flight operations; idle teardown requires active == 0
	generation      uint64 // of the newest published transport; survives its loss
	contactObserver func(generation uint64, err error)

	cfg        SSHConfig
	sessionSem chan struct{} // cap = MaxSessions

	closeOnce sync.Once
	watchOnce sync.Once
	done      chan struct{} // closed by Close() to stop idle watcher + waiters
}

// newSSHConn creates a connection manager. Does NOT dial.
func newSSHConn(cfg SSHConfig) *sshConn {
	maxCnt := cfg.MaxSessions
	if maxCnt <= 0 {
		maxCnt = 3
	}
	return &sshConn{
		cfg:        cfg,
		lastUsed:   time.Now(),
		sessionSem: make(chan struct{}, maxCnt),
		done:       make(chan struct{}),
	}
}

// ── Operation tracking ──────────────────────────────────────────────────────

// beginOp marks an operation in flight. Every public SSHFS operation is
// bracketed by beginOp/endOpErr; for handle-returning operations (Open,
// ExecStream) the bracket extends to the handle's Close, so the idle watcher
// can never cut a live stream.
//
// Deliberately does NOT touch lastUsed: lastUsed means "last moment the
// transport PROVED itself alive", and merely attempting an operation proves
// nothing. If beginOp refreshed it, a stream of failing calls against a dead
// connection would keep resetting the quiet-time clock and the keepalive
// probe in getConn would never fire — the connection could never self-heal.
func (c *sshConn) beginOp() *contactOp {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active++
	return &contactOp{generation: c.generation}
}

// contactOp is the generation one operation's outcome speaks for: the newest
// when it began, then the transport it reached. Owned by that operation.
type contactOp struct{ generation uint64 }

// usedTransport binds the operation to client (nil: it never reached one). A
// transport this operation failed to set up was never published and has no
// generation of its own.
func (op *contactOp) usedTransport(client *sshTransport) {
	if client != nil && client.generation > op.generation {
		op.generation = client.generation
	}
}

// endOpErr marks an operation finished. lastUsed is refreshed only when the
// outcome proves the current transport worked: success, or a REMOTE verdict like
// not-exist/permission (the server answered — that IS a live round trip).
// Transport-level failures leave lastUsed alone, letting quiet time
// accumulate until getConn's keepalive probe fires and heals the connection.
//
// An outcome from an older generation than the newest transport is not
// published: it describes a connection that has already been replaced. One that
// slips past this check while a newer transport comes up still carries its
// generation, so the observer can discard it.
func (c *sshConn) endOpErr(op *contactOp, err error) {
	// Remote filesystem verdicts prove contact just as successful commands do.
	var status *sftp.StatusError
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) ||
		(errors.As(err, &status) && status.Code != 6 && status.Code != 7) {
		err = nil
	}
	c.mu.Lock()
	c.active--
	current := op.generation == c.generation
	if err == nil && current {
		c.lastUsed = time.Now()
	}
	observe := c.contactObserver
	c.mu.Unlock()
	if observe != nil && current && !errors.Is(err, context.Canceled) && !errors.Is(err, errClosed) && !errors.Is(err, errSessionSlotWait) {
		observe(op.generation, err)
	}
}

// ── Connection acquisition ──────────────────────────────────────────────────

// getConn returns a live *sshTransport, dialing or redialing as needed.
// Thread-safe. On reuse after a quiet period, the connection's liveness is
// verified first — a dead connection is torn down and redialed instead of
// poisoning every future call.
func (c *sshConn) timeout() time.Duration {
	if c.cfg.OperationTimeout > 0 {
		return c.cfg.OperationTimeout
	}
	return 10 * time.Second
}

// Network I/O never holds mu. A cancelled setup closes the actual transport;
// waiters can cancel independently without abandoning a handshake goroutine.
func (c *sshConn) getConn() (*sshTransport, error) { return c.getConnContext(context.Background()) }
func (c *sshConn) getConnContext(parent context.Context) (*sshTransport, error) {
	ctx, cancel := context.WithTimeout(parent, c.timeout())
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		select {
		case <-c.done:
			c.mu.Unlock()
			return nil, errClosed
		default:
		}
		if client := c.client; client != nil && c.connecting == nil {
			if client.masterExited() {
				c.mu.Unlock()
				c.invalidate(client)
				continue
			}
			// The monotonic clock can pause during sleep. Check wall time too,
			// so the first operation after a long sleep verifies the old route.
			now := time.Now()
			if now.Sub(c.lastUsed) <= livenessCheckAfter && now.Round(0).Sub(c.lastUsed) <= livenessCheckAfter {
				c.mu.Unlock()
				return client, nil
			}
			c.connecting = newSetupAttempt()
			go c.verifyIdle(client)
		}
		if attempt := c.connecting; attempt != nil {
			c.mu.Unlock()
			if err := c.awaitSetup(ctx, attempt); err != nil {
				return nil, err
			}
			continue
		}
		attempt := newSetupAttempt()
		c.connecting = attempt
		dialCtx, stop := context.WithCancel(ctx)
		c.dialCancel = stop
		c.mu.Unlock()
		client, err := dialSSH(dialCtx, c.cfg)
		var sc *sftp.Client
		if err == nil {
			sc, err = sshCall(dialCtx, client, func() (*sftp.Client, error) { return client.NewSFTP() })
		}
		stop()
		c.mu.Lock()
		select {
		case <-c.done:
			if err == nil {
				err = errClosed
			}
		default:
		}
		if err == nil {
			c.generation++
			client.generation = c.generation
			c.client = client
			c.sftp = &sftpChannel{client: sc}
			c.sftpOpening = nil // any pending open belongs to the old transport
			c.lastUsed = time.Now()
			c.startIdleWatcher()
		} else if ctx.Err() == nil {
			// Share a failed handshake, never the dialer's own cancellation.
			// Later calls can still dial as soon as this attempt is over.
			attempt.err = err
		}
		c.dialCancel = nil
		c.connecting = nil
		close(attempt.done)
		c.mu.Unlock()
		if err != nil && client != nil {
			_ = client.Close()
		}
		return client, err
	}
}

// verifyIdle belongs to the manager. Each caller can leave the wait without
// ending the probe. On failure the next live waiter dials before doing work.
func (c *sshConn) verifyIdle(client *sshTransport) {
	if err := client.probe(context.Background()); err != nil {
		c.invalidate(client)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client == client {
		c.lastUsed = time.Now()
	}
	close(c.connecting.done)
	c.connecting = nil
}

func (c *sshConn) invalidate(client *sshTransport) {
	c.mu.Lock()
	if c.client == client {
		c.client = nil
		c.sftp = nil
	}
	c.mu.Unlock()
	_ = client.Close()
}

// getSFTPContext returns the channel that accepts new work, counted as held by
// the caller; every successful return pairs with releaseSFTP. A retired channel
// is replaced on demand, on the same transport. On failure the transport is
// returned when one was reached, so the outcome can be attributed to it.
func (c *sshConn) getSFTPContext(ctx context.Context) (*sshTransport, *sftpChannel, error) {
	for {
		client, err := c.getConnContext(ctx)
		if err != nil {
			return client, nil, err
		}
		c.mu.Lock()
		if c.client != client {
			c.mu.Unlock()
			continue // replaced meanwhile: take the current transport
		}
		if ch := c.sftp; ch != nil {
			ch.live++
			c.mu.Unlock()
			return client, ch, nil
		}
		opening := c.sftpOpening
		if opening == nil {
			opening = c.openSFTPLocked(client)
		}
		c.mu.Unlock()
		if err := c.awaitSetup(ctx, opening); err != nil {
			c.mu.Lock()
			same := c.client == client
			c.mu.Unlock()
			if same || ctx.Err() != nil {
				return client, nil, err
			}
		}
	}
}

// openSFTPLocked opens a replacement channel. It belongs to the manager rather
// than to whichever caller arrived first, so that caller's deadline cannot
// fail the open for the others.
func (c *sshConn) openSFTPLocked(client *sshTransport) *setupAttempt {
	o := newSetupAttempt()
	c.sftpOpening = o
	go func() {
		setup, stop := context.WithTimeout(context.Background(), c.timeout())
		defer stop()
		sc, err := sshCall(setup, client, func() (*sftp.Client, error) { return client.NewSFTP() })
		if err != nil {
			// A subsystem that will not open may mean the transport is gone.
			// Ask before deciding: a live transport keeps its other sessions.
			if setup.Err() != nil || client.probe(context.Background()) != nil {
				c.invalidate(client)
			}
		}
		c.mu.Lock()
		if c.sftpOpening == o {
			c.sftpOpening = nil
		}
		stale := err == nil && c.client != client
		if err == nil && !stale {
			c.sftp = &sftpChannel{client: sc}
		}
		o.err = err
		close(o.done)
		c.mu.Unlock()
		if stale {
			_ = sc.Close()
		}
	}()
	return o
}

// retireSFTP stops new work on ch. What is still in flight on it carries on;
// the channel closes when the last holder lets go.
func (c *sshConn) retireSFTP(ch *sftpChannel) {
	c.mu.Lock()
	ch.retired = true
	if c.sftp == ch {
		c.sftp = nil
	}
	drained := ch.drainedLocked()
	c.mu.Unlock()
	if drained {
		ch.close()
	}
}

// releaseSFTP ends one hold. Closing a retired channel here is also what stops
// operations whose callers already gave up on it.
func (c *sshConn) releaseSFTP(ch *sftpChannel) {
	c.mu.Lock()
	ch.live--
	drained := ch.drainedLocked()
	c.mu.Unlock()
	if drained {
		ch.close()
	}
}

// abortGrace is how long cancelled work may take to settle before the manager
// treats the silence as evidence about the transport.
func (c *sshConn) abortGrace() time.Duration {
	return min(c.timeout(), livenessTimeout)
}

// ownCall runs one caller's work on the shared transport. When ctx ends, abort
// stops that work alone (nil when there is nothing to stop). Work that still
// has not settled after abortGrace shows the transport is not responding, and
// only then does the manager close it. A value produced during the wait is
// returned beside ctx's error, so the caller can release it.
func ownCall[T any](ctx context.Context, c *sshConn, client *sshTransport, abort func(), fn func() (T, error)) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	return settleCall(ctx, c, client, abort, fn)
}

// settleCall always runs fn. In particular, a command that already started
// needs Wait even if cancellation arrived between Start and Wait.
func settleCall[T any](ctx context.Context, c *sshConn, client *sshTransport, abort func(), fn func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() { v, e := fn(); done <- result{v, e} }()
	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
	}
	if abort != nil {
		abort()
	}
	grace := time.NewTimer(c.abortGrace())
	defer grace.Stop()
	select {
	case r := <-done:
		return r.value, ctx.Err()
	case <-grace.C:
		c.invalidate(client)
		r := <-done
		return r.value, ctx.Err()
	}
}

// newSession returns a session on the shared transport. On failure client is
// the transport it reached, if any, so the outcome can be attributed to it.
func (c *sshConn) newSession(parent context.Context) (sess *sshSession, client *sshTransport, release func(), err error) {
	ctx, cancel := context.WithTimeout(parent, c.timeout())
	defer cancel()
	select {
	case c.sessionSem <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, nil, fmt.Errorf("%w: %w", errSessionSlotWait, ctx.Err())
	case <-c.done:
		return nil, nil, nil, errClosed
	}
	var once sync.Once
	release = func() { once.Do(func() { <-c.sessionSem }) }
	// select picks at random when both are ready: a slot won with the deadline
	// already gone has still reached nothing.
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, nil, fmt.Errorf("%w: %w", errSessionSlotWait, err)
	}
	client, err = c.getConnContext(ctx)
	if err != nil {
		release()
		return nil, client, nil, err
	}
	setup, stop := context.WithTimeout(ctx, c.timeout())
	defer stop()
	sess, err = ownCall(setup, c, client, nil, func() (*sshSession, error) { return client.NewSession() })
	if err != nil {
		if sess != nil {
			_ = sess.Close()
		}
		// A refused channel is the server answering; running out of time is the
		// caller's budget (ownCall already judged the transport). Anything else
		// is the transport failing.
		var rejection *ssh.OpenChannelError
		if setup.Err() == nil && !errors.As(err, &rejection) {
			c.invalidate(client)
		}
		release()
		return nil, client, nil, err
	}
	return sess, client, release, nil
}

// ── Idle watcher ────────────────────────────────────────────────────────────

// startIdleWatcher launches the goroutine that tears down the connection
// after IdleTimeout with no in-flight operations. Must be called with mu
// held. Only the first call spawns; the watcher survives teardown/redial
// cycles. No-op when IdleTimeout <= 0.
func (c *sshConn) startIdleWatcher() {
	if c.cfg.IdleTimeout <= 0 {
		return
	}
	c.watchOnce.Do(func() {
		ticker := time.NewTicker(max(c.cfg.IdleTimeout/2, time.Millisecond))
		go func() {
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					c.mu.Lock()
					if c.client != nil && c.active == 0 && time.Since(c.lastUsed) > c.cfg.IdleTimeout {
						c.teardownLocked()
					}
					c.mu.Unlock()
				case <-c.done:
					return
				}
			}
		}()
	})
}

// teardownLocked closes sftp then client, nils both. Must be called with mu
// held. Order matters: sftp rides on the ssh conn. Best-effort cleanup.
func (c *sshConn) teardownLocked() {
	// Close SSH first: it releases outstanding SFTP requests, including Close.
	if c.client != nil {
		_ = c.client.Close()
	}
	c.client = nil
	c.sftp = nil
}

// ── Shutdown ────────────────────────────────────────────────────────────────

// Close stops the idle watcher, unblocks session waiters, and tears down the
// connection. Safe to call multiple times.
func (c *sshConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		c.mu.Lock()
		if c.dialCancel != nil {
			c.dialCancel()
		}
		c.teardownLocked()
		c.mu.Unlock()
	})
	return nil
}

// CloseTransport cancels current I/O while allowing a later operation to reconnect.
func (c *sshConn) CloseTransport() {
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client != nil {
		c.invalidate(client)
	}
}
