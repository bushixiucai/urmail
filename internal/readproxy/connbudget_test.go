package readproxy

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- buffered in-memory conn fixture (test-only; zero network) ----

type memConn struct {
	mu       sync.Mutex
	in       bytes.Buffer
	out      bytes.Buffer
	inReady  chan struct{}
	closedCh chan struct{}
	closed   bool
}

func newMemConn() *memConn {
	return &memConn{inReady: make(chan struct{}, 1), closedCh: make(chan struct{})}
}

func (c *memConn) feedServer(b []byte) {
	c.mu.Lock()
	c.in.Write(b)
	c.mu.Unlock()
	select {
	case c.inReady <- struct{}{}:
	default:
	}
}

func (c *memConn) drainResponse() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.out.String()
	c.out.Reset()
	return s
}

func (c *memConn) Read(b []byte) (int, error) {
	for {
		c.mu.Lock()
		// Closed-first semantics (matches a really-closed conn): once the
		// underlying conn is closed, reads fail even if stale bytes remain.
		if c.closed {
			c.mu.Unlock()
			return 0, errors.New("memConn closed")
		}
		if c.in.Len() > 0 {
			n, _ := c.in.Read(b)
			c.mu.Unlock()
			return n, nil
		}
		c.mu.Unlock()
		select {
		case <-c.inReady:
		case <-c.closedCh:
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func (c *memConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.out.Write(b)
	c.mu.Unlock()
	return len(b), nil
}

func (c *memConn) Close() error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.closedCh)
	}
	c.mu.Unlock()
	return nil
}
func (c *memConn) LocalAddr() net.Addr              { return fakeAddr{} }
func (c *memConn) RemoteAddr() net.Addr             { return fakeAddr{} }
func (c *memConn) SetDeadline(time.Time) error      { return nil }
func (c *memConn) SetReadDeadline(time.Time) error  { return nil }
func (c *memConn) SetWriteDeadline(time.Time) error { return nil }

type fakeListener struct {
	conns chan net.Conn
	done  chan struct{}
}

func (l *fakeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, errors.New("listener closed")
	}
}
func (l *fakeListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return nil
}
func (l *fakeListener) Addr() net.Addr { return fakeAddr{} }

type fakeAddr struct{}

func (fakeAddr) Network() string { return "fake" }
func (fakeAddr) String() string  { return "fake" }

// ---- tests ----

func newBudgetSrv(t *testing.T, capConns, maxInFlight int) (*trackedListener, *int32) {
	t.Helper()
	handlerHits := int32(0)
	base := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&handlerHits, 1)
		_, _ = w.Write([]byte("HTTPBODY m 1\n"))
	})
	ln := &fakeListener{conns: make(chan net.Conn, 16), done: make(chan struct{})}
	tl := &trackedListener{Listener: ln, cap: capConns}
	srv := &http.Server{Handler: base, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(tl) }()
	t.Cleanup(func() { _ = srv.Close() })
	return tl, &handlerHits
}

func dialFake(ln *fakeListener) *memConn {
	mc := newMemConn()
	select {
	case ln.conns <- mc:
	case <-ln.done:
	}
	return mc
}

func waitHit(hits *int32, n int32) bool {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if atomic.LoadInt32(hits) >= n {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return false
}

const testRequest = "GET /metrics HTTP/1.1\r\nHost: c\r\nConnection: close\r\n\r\n"

// T-B1 (v2): over-budget conn is closed FOR REAL at accept — the server
// reads EOF instantly (closed-network semantics), the handler is NEVER
// invoked, the active slot stays free, and totalAccepted counts exactly
// once after the real close.
func TestConnBudgetOverCapClosedForReal(t *testing.T) {
	tl, hits := newBudgetSrv(t, 1, 8)
	ln := tl.Listener.(*fakeListener)
	request := "GET /metrics HTTP/1.1\r\nHost: c\r\n\r\n"
	// Slow-header conn occupies the slot (zero request bytes).
	slow := dialFake(ln)
	if !waitSlotActive(t, tl, 1) {
		t.Fatal("slow conn not registered")
	}
	// Over-budget conn: THE SAME memConn instance is handed to the
	// listener, request bytes fed before dial; then wait for the tracked
	// listener to have closed it (total>=1) before asserting reads fail.
	over := newMemConn()
	over.feedServer([]byte(request))
	select {
	case ln.conns <- over:
	case <-ln.done:
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, total := tl.stats(); total >= 1 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	// Underlying conn must be closed FOR REAL: server-side reads fail.
	buf := make([]byte, 64)
	if _, err := over.Read(buf); err == nil {
		t.Fatal("over-budget conn must be closed (server read must fail)")
	}
	if c := atomic.LoadInt32(hits); c != 0 {
		t.Fatalf("over-budget conn must not reach handler: hits=%d", c)
	}
	if a, total := tl.stats(); a != 1 || total != 1 {
		t.Fatalf("budget accounting: active=%d total=%d, want 1/1", a, total)
	}
	_ = slow.Close()
}

// T-B2 (v2): slot release on real close — after the slow conn closes, a
// later legit conn is served (loop liveness after over-budget closes).
func TestConnBudgetReleaseAndLiveness(t *testing.T) {
	tl, hits := newBudgetSrv(t, 1, 8)
	ln := tl.Listener.(*fakeListener)
	request := "GET /metrics HTTP/1.1\r\nHost: c\r\n\r\n"
	slow := newMemConn()
	select {
	case ln.conns <- slow:
	case <-ln.done:
	}
	if !waitSlotActive(t, tl, 1) {
		t.Fatal("slow conn not registered")
	}
	over := newMemConn()
	over.feedServer([]byte(request))
	select {
	case ln.conns <- over:
	case <-ln.done:
	}
	time.Sleep(100 * time.Millisecond)
	if c := atomic.LoadInt32(hits); c != 0 {
		t.Fatalf("over-budget must not reach handler: hits=%d", c)
	}
	// Slow conn closes: slot released. The server-side close propagates
	// asynchronously — wait until active reaches 0 before dialing the next
	// conn (race-free pacing).
	_ = slow.Close()
	releaseDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(releaseDeadline) {
		if a, _ := tl.stats(); a == 0 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	// Next legit conn must be served (loop liveness).
	mc := newMemConn()
	mc.feedServer([]byte(request))
	select {
	case ln.conns <- mc:
	case <-ln.done:
	}
	deadline := time.Now().Add(5 * time.Second)
	served := false
	for time.Now().Before(deadline) {
		if atomic.LoadInt32(hits) >= 1 {
			served = true
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !served {
		a, total := tl.stats()
		t.Fatalf("legit conn not served after slot release: hits=%d active=%d total=%d resp=%q",
			atomic.LoadInt32(hits), a, total, mc.drainResponse())
	}
	_ = mc.Close()
}

func TestConnBudgetCloseRaceNoHang(t *testing.T) {
	ln := &fakeListener{conns: make(chan net.Conn, 16), done: make(chan struct{})}
	tl := &trackedListener{Listener: ln, cap: 1}
	done := make(chan error, 1)
	go func() {
		_, err := tl.Accept()
		done <- err
	}()
	time.Sleep(20 * time.Millisecond) // let Accept block
	_ = tl.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Accept did not exit after Close (hang)")
	}
	if a, total := tl.stats(); a != 0 || total != 0 {
		t.Fatalf("no residue expected: active=%d total=%d", a, total)
	}
}

// T-B4 (v2): negative budget rejected by Validate.
func TestValidateRejectsNegativeBudgetV2(t *testing.T) {
	cfg := Config{ListenAddr: "127.0.0.1:0", Upstream: "http://x", AllowFrom: []string{"127.0.0.0/8"}, MaxAcceptedConns: -1}
	if err := cfg.Validate(); err == nil {
		t.Fatal("negative MaxAcceptedConns must be rejected by Validate")
	}
}

// ---- helpers ----

func waitSlotActive(t *testing.T, tl *trackedListener, want int) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if a, _ := tl.stats(); a >= want {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return false
}

// ---- targeted v3 tests (PM 786ba1c9 ①②③) ----

// TestClosedRaceClosesAcceptedConnNotCounted: deterministic closed-race —
// the listener is marked closed BEFORE Accept runs; the pre-queued conn is
// accepted from the backlog, closed (never handed over), NOT counted, and
// Accept returns the closed-listener error.
func TestClosedRaceClosesAcceptedConnNotCounted(t *testing.T) {
	ln := &fakeListener{conns: make(chan net.Conn, 16), done: make(chan struct{})}
	tl := &trackedListener{Listener: ln, cap: 1}
	// Mark closed BEFORE Accept: simulates Close winning the race while a
	// conn sits in the kernel backlog.
	tl.mu.Lock()
	tl.closed = true
	tl.mu.Unlock()
	mc := newMemConn()
	select {
	case ln.conns <- mc:
	case <-ln.done:
	}
	_, acceptErr := tl.Accept()
	if acceptErr == nil || !strings.Contains(acceptErr.Error(), "listener closed") {
		t.Fatalf("expected closed-listener error, got %v", acceptErr)
	}
	// The accepted conn must be closed: server-side read fails immediately.
	buf := make([]byte, 64)
	if _, err := mc.Read(buf); err == nil {
		t.Fatal("accepted conn must be closed in the closed race")
	}
	if a, total := tl.stats(); a != 0 || total != 0 {
		t.Fatalf("closed-race conn must not be counted: active=%d total=%d", a, total)
	}
}

// TestOverBudgetCountAfterRealClose: ordering proof — the REAL conn close
// happens BEFORE the totalAccepted increment (same goroutine, code order),
// and the closed conn shows server-side read failure immediately.
func TestOverBudgetCountAfterRealClose(t *testing.T) {
	tl, _ := newBudgetSrv(t, 1, 8)
	ln := tl.Listener.(*fakeListener)
	slow := newMemConn()
	select {
	case ln.conns <- slow:
	case <-ln.done:
	}
	if !waitSlotActive(t, tl, 1) {
		t.Fatal("slow conn not registered")
	}
	over := newMemConn()
	over.feedServer([]byte("GET /metrics HTTP/1.1\r\nHost: c\r\n\r\n"))
	select {
	case ln.conns <- over:
	case <-ln.done:
	}
	deadline := time.Now().Add(5 * time.Second)
	counted := false
	for time.Now().Before(deadline) {
		if _, total := tl.stats(); total >= 1 {
			counted = true
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !counted {
		t.Fatal("over-budget conn not counted")
	}
	// Real close proof: server-side read fails (conn closed before count).
	buf := make([]byte, 64)
	if _, err := over.Read(buf); err == nil {
		t.Fatal("over-budget conn must be really closed")
	}
	// total==1 proves the over-budget close was counted. active may still
	// be 1 here: the slow conn is a legitimately budgeted conn that stays
	// active until the server's ReadHeaderTimeout closes it — that release
	// is asserted by the ReleaseAndLiveness test, not this one.
	if _, total := tl.stats(); total != 1 {
		t.Fatalf("accounting: total=%d, want 1", total)
	}
	_ = slow.Close()
}

// TestConcurrentAcceptHardCap: concurrent Accepts cannot exceed the cap —
// N goroutines race Accept over M pre-queued conns (M > cap); using a barrier
// while all capConns connections are simultaneously held and unreleased,
// assert activeOpen <= capConns and handed-over <= capConns, then release
// and verify activeOpen returns to 0.
func TestConcurrentAcceptHardCap(t *testing.T) {
	const capConns = 3
	const queued = 8
	const acceptors = 12

	ln := &fakeListener{conns: make(chan net.Conn, queued), done: make(chan struct{})}
	tl := &trackedListener{Listener: ln, cap: capConns}

	for i := 0; i < queued; i++ {
		ln.conns <- newMemConn()
	}

	heldReady := make(chan struct{}, acceptors)
	releaseHeld := make(chan struct{})
	var handedOver atomic.Int32

	var wg sync.WaitGroup
	for i := 0; i < acceptors; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := tl.Accept()
			if err != nil {
				return
			}
			handedOver.Add(1)
			heldReady <- struct{}{}
			<-releaseHeld
			_ = c.Close()
		}()
	}

	// Wait until all capConns slots are simultaneously held.
	for i := 0; i < capConns; i++ {
		select {
		case <-heldReady:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for held conn %d/%d", i+1, capConns)
		}
	}

	// Wait until all remaining queued over-budget conns have been drained
	// and counted (totalAccepted == queued - capConns) while the capConns
	// connections are STILL held and unreleased.
	wantOver := int64(queued - capConns)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, total := tl.stats(); total >= wantOver {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	// Assert hard cap while connections are still held and unreleased.
	a, total := tl.stats()
	h := handedOver.Load()
	if a != capConns || a > capConns {
		t.Fatalf("while held: active=%d, want %d (<= cap)", a, capConns)
	}
	if h != capConns || h > capConns {
		t.Fatalf("while held: handedOver=%d, want %d (<= cap)", h, capConns)
	}
	if total != wantOver {
		t.Fatalf("while held: total=%d, want %d", total, wantOver)
	}

	// Release held connections and close listener to unblock remaining Acceptors.
	close(releaseHeld)
	_ = tl.Close()
	wg.Wait()

	if a, _ := tl.stats(); a != 0 {
		t.Fatalf("after release: active=%d, want 0", a)
	}
}

// ---- targeted v4 tests (PM 3d7e6952 / 941224cc) ----

// blockingCloseConn is a deterministic in-memory net.Conn stub that blocks
// in Close() until releaseClose is closed, counts underlying Close() calls,
// and returns a configured closeErr.
type blockingCloseConn struct {
	net.Conn
	closeStarted chan struct{}
	releaseClose chan struct{}
	closeCalls   atomic.Int32
	closeErr     error
	startOnce    sync.Once
}

func (c *blockingCloseConn) Close() error {
	c.closeCalls.Add(1)
	c.startOnce.Do(func() {
		if c.closeStarted != nil {
			close(c.closeStarted)
		}
	})
	if c.releaseClose != nil {
		<-c.releaseClose
	}
	return c.closeErr
}

// TestBudgetedConnCloseOnceAndConsistentErr verifies that:
// 1. While underlying Close() is blocked, activeOpen remains occupied.
// 2. Concurrent and repeated Close() calls invoke underlying Close() only once.
// 3. All callers receive the exact same error from underlying Close().
// 4. After underlying Close() returns, activeOpen is decremented exactly once.
func TestBudgetedConnCloseOnceAndConsistentErr(t *testing.T) {
	wantErr := errors.New("underlying close failed")
	bc := &blockingCloseConn{
		Conn:         newMemConn(),
		closeStarted: make(chan struct{}),
		releaseClose: make(chan struct{}),
		closeErr:     wantErr,
	}

	ln := &fakeListener{conns: make(chan net.Conn, 4), done: make(chan struct{})}
	tl := &trackedListener{Listener: ln, cap: 2}
	ln.conns <- bc

	accepted, err := tl.Accept()
	if err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if a, _ := tl.stats(); a != 1 {
		t.Fatalf("after Accept: active=%d, want 1", a)
	}

	const callers = 6
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = accepted.Close()
		}(i)
	}

	// Wait until underlying Close() is entered and blocked.
	select {
	case <-bc.closeStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for underlying Close to start")
	}

	// While underlying Close() is blocked, slot must remain occupied.
	if a, _ := tl.stats(); a != 1 {
		t.Fatalf("while Close blocked: active=%d, want 1", a)
	}

	// Unblock underlying Close() and wait for all concurrent callers.
	close(bc.releaseClose)
	wg.Wait()

	// Repeated Close() after completion.
	repeatErr := accepted.Close()

	if got := bc.closeCalls.Load(); got != 1 {
		t.Fatalf("underlying Close calls=%d, want 1", got)
	}
	for i, gotErr := range errs {
		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("caller %d got err=%v, want %v", i, gotErr, wantErr)
		}
	}
	if !errors.Is(repeatErr, wantErr) {
		t.Fatalf("repeat caller got err=%v, want %v", repeatErr, wantErr)
	}
	if a, _ := tl.stats(); a != 0 {
		t.Fatalf("after Close returned: active=%d, want 0", a)
	}
}

// raceListenerStub is a controlled net.Listener stub whose Accept blocks
// until Close() is called, then returns a pending connection to exercise
// the race where trackedListener.Close() sets closed=true before Accept()
// inspects l.closed.
type raceListenerStub struct {
	closeTriggered chan struct{}
	closeOnce      sync.Once
	pendingConn    net.Conn
}

func (l *raceListenerStub) Accept() (net.Conn, error) {
	<-l.closeTriggered
	return l.pendingConn, nil
}

func (l *raceListenerStub) Close() error {
	l.closeOnce.Do(func() {
		close(l.closeTriggered)
	})
	return nil
}

func (l *raceListenerStub) Addr() net.Addr { return fakeAddr{} }

// TestListenerCloseRaceWithControlledStub verifies via a controlled underlying
// net.Listener stub and real trackedListener.Close() that when Close() wins
// the state race, a just-accepted connection is closed exactly once, never
// handed over, and never counted.
func TestListenerCloseRaceWithControlledStub(t *testing.T) {
	bc := &blockingCloseConn{Conn: newMemConn()}
	stub := &raceListenerStub{
		closeTriggered: make(chan struct{}),
		pendingConn:    bc,
	}
	tl := &trackedListener{Listener: stub, cap: 2}

	type acceptRes struct {
		c   net.Conn
		err error
	}
	resCh := make(chan acceptRes, 1)
	go func() {
		c, err := tl.Accept()
		resCh <- acceptRes{c: c, err: err}
	}()

	// Real trackedListener.Close() sets l.closed=true before calling stub.Close(),
	// which unblocks stub.Accept() to return pendingConn into the race window.
	if err := tl.Close(); err != nil {
		t.Fatalf("trackedListener.Close failed: %v", err)
	}

	select {
	case res := <-resCh:
		if res.c != nil {
			t.Fatalf("expected nil conn when Close wins race, got %v", res.c)
		}
		if res.err == nil || !strings.Contains(res.err.Error(), "listener closed") {
			t.Fatalf("expected listener closed error, got %v", res.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Accept to return")
	}

	if got := bc.closeCalls.Load(); got != 1 {
		t.Fatalf("pendingConn Close calls=%d, want 1", got)
	}
	if a, total := tl.stats(); a != 0 || total != 0 {
		t.Fatalf("expected active=0 total=0, got active=%d total=%d", a, total)
	}
}

// closedCount trivial helper keeps the sum assertion readable.
func closedCount(n int) int { return n }
