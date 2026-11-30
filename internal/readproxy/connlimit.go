package readproxy

// Accepted-connection budget for the W3 read-only collection entry.
//
// Go's net/http has no built-in cap on the number of accepted connections;
// this wrapper enforces one BEFORE any accepted connection reaches the HTTP
// handler: an over-budget connection is closed FOR REAL at the kernel level
// and NEVER returned to the HTTP server (no server-side connection, no
// handler goroutine, no response bytes) — the accept loop simply continues
// for later legitimate connections. The slot accounting decrements on real
// close, and totalAccepted increments exactly once AFTER the real close.
// The application-level counter is explicitly NOT the kernel listen backlog
// and NOT site RSS.
//
// Scope note: this budget belongs to the default-OFF W3 isolation
// alternative only; it is not a general deployment prerequisite and makes
// no claim about kernel queues or host memory.
import (
	"errors"
	"net"
	"sync"
)

// trackedListener wraps a net.Listener with an accepted-connection budget:
// over-budget connections are closed for real and never handed to the HTTP
// server; activeOpen counts connections not yet closed (slow headers, idle
// keep-alive and in-flight requests all occupy a slot).
type trackedListener struct {
	net.Listener
	cap           int
	mu            sync.Mutex
	activeOpen    int
	totalAccepted int64
	closed        bool
}

// Close marks the listener closed and closes the underlying listener; a
// concurrent Accept returns promptly with a closed-listener error (nothing
// was accepted, nothing to close or count).
func (l *trackedListener) Close() error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	return l.Listener.Close()
}

func (l *trackedListener) stats() (active int, total int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.activeOpen, l.totalAccepted
}

// Accept implements net.Listener with the budget check applied BEFORE the
// connection is handed to the HTTP layer. Standard blocking Accept: an
// over-budget connection is closed FOR REAL and the loop continues — no
// virtual conn, no channel, no residue.
func (l *trackedListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			l.mu.Lock()
			closed := l.closed
			l.mu.Unlock()
			if closed {
				return nil, errors.New("listener closed")
			}
			return nil, err
		}

		// Same-lock section: closed-race check, budget check and slot
		// accounting are decided under ONE lock hold — concurrent Accepts
		// cannot exceed the cap, and a listener Close that wins the race
		// closes the just-accepted conn instead of handing it over.
		l.mu.Lock()
		if l.closed {
			// Closed race: the accepted conn is closed (never handed to
			// HTTP) and NOT counted.
			l.mu.Unlock()
			_ = c.Close()
			return nil, errors.New("listener closed")
		}
		if l.activeOpen >= l.cap {
			l.mu.Unlock()
			// Over budget: close the REAL connection FIRST, then count
			// exactly once AFTER the real close; continue the accept loop —
			// nothing is handed to the HTTP server (no server-side conn, no
			// handler goroutine).
			_ = c.Close()
			l.mu.Lock()
			l.totalAccepted++
			l.mu.Unlock()
			continue
		}
		l.activeOpen++
		l.mu.Unlock()
		return &budgetedConn{Conn: c, l: l}, nil
	}
}

// budgetedConn decrements the active slot at most once after the
// underlying Close returns, and guarantees the underlying Close executes
// at most once with a consistent error across concurrent/repeated callers.
type budgetedConn struct {
	net.Conn
	l        *trackedListener
	once     sync.Once
	closeErr error
}

func (c *budgetedConn) Close() error {
	// Real close FIRST inside sync.Once; the active slot is decremented
	// exactly once AFTER the underlying close returns, and concurrent or
	// repeated callers share the same closeErr.
	c.once.Do(func() {
		c.closeErr = c.Conn.Close()
		c.l.mu.Lock()
		if c.l.activeOpen > 0 {
			c.l.activeOpen--
		}
		c.l.mu.Unlock()
	})
	return c.closeErr
}
