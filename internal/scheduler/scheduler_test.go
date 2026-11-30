package scheduler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fake is a controllable Lifecycle. By default its running state is unknown
// and it is not held.
type fake struct {
	mu          sync.Mutex
	current     string
	up          bool
	activations []string
	deacts      int
	activateErr error
	gate        chan struct{} // if non-nil, Activate blocks until closed or a value is sent

	// Running state. When known is false it is unknown; when known is true,
	// Ready also needs running.
	running, known bool
	// loadingUntil models a variant that is still loading: Ready stays false
	// until then. Activate clears it, as a restart reloads the variant.
	loadingUntil time.Time
	held         atomic.Bool // Held; may be flipped while a test runs
}

func (f *fake) Activate(ctx context.Context, v string) error {
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activations = append(f.activations, v)
	if f.activateErr != nil {
		f.up = false
		return f.activateErr
	}
	f.current, f.up, f.running = v, true, true
	f.loadingUntil = time.Time{}
	return nil
}

func (f *fake) Deactivate(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deacts++
	f.up, f.running = false, false
	return nil
}

// runningLocked reports whether the backend is running, as far as the fake
// knows. f.mu must be held.
func (f *fake) runningLocked() bool { return f.up && (!f.known || f.running) }

func (f *fake) readyLocked() bool { return f.runningLocked() && !time.Now().Before(f.loadingUntil) }

// WaitReady returns at once when the backend is ready or not running, and polls
// while it is running but the variant is still loading.
func (f *fake) WaitReady(ctx context.Context) error {
	for {
		f.mu.Lock()
		ready, running := f.readyLocked(), f.runningLocked()
		f.mu.Unlock()
		if ready {
			return nil
		}
		if !running {
			return errors.New("not ready")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func (f *fake) Ready(context.Context) bool { f.mu.Lock(); defer f.mu.Unlock(); return f.readyLocked() }

func (f *fake) Current() (string, error) { f.mu.Lock(); defer f.mu.Unlock(); return f.current, nil }

func (f *fake) Running(context.Context) (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running, f.known
}

func (f *fake) Held() bool { return f.held.Load() }

func (f *fake) setReady(ready bool) { f.mu.Lock(); defer f.mu.Unlock(); f.up = ready }

func (f *fake) setRunning(running bool) { f.mu.Lock(); defer f.mu.Unlock(); f.running = running }

// loadFor makes the variant take d to finish loading, starting now.
func (f *fake) loadFor(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loadingUntil = time.Now().Add(d)
}

func (f *fake) acts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.activations...)
}

// newRunning returns a backend that is running and ready on variant large.
func newRunning() *fake { return &fake{current: "large", up: true, running: true, known: true} }

// stuck returns a backend that is up but never becomes ready on its own, like
// an inference server whose engine has stopped and that only reloads it when
// a request arrives. Only a restart (Activate) brings it back.
func stuck() *fake {
	f := newRunning()
	f.loadingUntil = time.Now().Add(time.Hour)
	return f
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newGroup(members map[string]Member, maxWait time.Duration) *Group {
	return New(Options{Name: "gpu0", MaxWaiters: 16, MaxWait: maxWait, Refresh: time.Hour, Members: members, Logger: quiet()})
}

func TestDetectAndFastPath(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, time.Second)
	g.Detect(context.Background())
	if s := g.State(); s.Active != (Key{"a", "large"}) || !s.Ready {
		t.Fatalf("state = %+v", s)
	}
	rel, waited, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil || waited != 0 {
		t.Fatalf("Acquire = %v, waited %s", err, waited)
	}
	if g.State().InFlight != 1 {
		t.Fatal("in-flight not counted")
	}
	rel()
	rel() // second call is a no-op
	if g.State().InFlight != 0 {
		t.Fatal("in-flight not released")
	}
	if len(a.acts()) != 0 {
		t.Fatalf("fast path activated: %v", a.acts())
	}
}

func TestHeldBackendIsNeverStarted(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, time.Second)
	g.Detect(context.Background())
	a.held.Store(true)

	_, _, err := g.Acquire(context.Background(), Key{"a", "small"})
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("Acquire = %v, want ErrHeld", err)
	}
	if acts := a.acts(); len(acts) != 0 {
		t.Fatalf("activated a held backend: %v", acts)
	}
	if s := g.State(); s.Active != (Key{"a", "large"}) || !s.Ready || s.Switching {
		t.Fatalf("a refused switch changed the state: %+v", s)
	}

	// Released: the same request now switches normally.
	a.held.Store(false)
	rel, _, err := g.Acquire(context.Background(), Key{"a", "small"})
	if err != nil {
		t.Fatalf("Acquire after release = %v", err)
	}
	rel()
	if acts := a.acts(); len(acts) != 1 || acts[0] != "small" {
		t.Fatalf("activations = %v", acts)
	}
}

// A hold that appears while requests wait behind an in-flight one turns them
// away when the switch would run, instead of starting the backend.
func TestHoldAppearingWhileQueuedRefusesTheSwitch(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, 5*time.Second)
	g.Detect(context.Background())

	relLarge, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		rel, _, err := g.Acquire(context.Background(), Key{"a", "small"})
		if err == nil {
			rel()
		}
		got <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for g.State().Waiting == 0 {
		if time.Now().After(deadline) {
			t.Fatal("request never queued")
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.held.Store(true)
	relLarge()
	select {
	case err := <-got:
		if !errors.Is(err, ErrHeld) {
			t.Fatalf("queued request = %v, want ErrHeld", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued request was never answered")
	}
	if acts := a.acts(); len(acts) != 0 {
		t.Fatalf("activated a held backend: %v", acts)
	}
}

func TestSwitchWaitsForInFlight(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, 5*time.Second)
	g.Detect(context.Background())

	relLarge, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		rel, _, err := g.Acquire(context.Background(), Key{"a", "small"})
		if err == nil {
			rel()
		}
		got <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if len(a.acts()) != 0 {
		t.Fatal("switched while a request was in flight")
	}
	// A new request for the current variant must queue behind the switch.
	sameDone := make(chan error, 1)
	go func() {
		rel, _, err := g.Acquire(context.Background(), Key{"a", "large"})
		if err == nil {
			rel()
		}
		sameDone <- err
	}()
	time.Sleep(50 * time.Millisecond)
	select {
	case <-sameDone:
		t.Fatal("request for the current variant jumped the pending switch")
	default:
	}
	relLarge()
	if err := <-got; err != nil {
		t.Fatalf("small: %v", err)
	}
	if err := <-sameDone; err != nil {
		t.Fatalf("large after switch back: %v", err)
	}
	if acts := a.acts(); len(acts) != 2 || acts[0] != "small" || acts[1] != "large" {
		t.Fatalf("activations = %v, want [small large]", acts)
	}
}

func TestWaitersForSameVariantShareOneSwitch(t *testing.T) {
	a := &fake{current: "large", up: true, gate: make(chan struct{})}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, 5*time.Second)
	g.Detect(context.Background())

	var wg sync.WaitGroup
	var ok atomic.Int32
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, _, err := g.Acquire(context.Background(), Key{"a", "small"})
			if err == nil {
				ok.Add(1)
				time.Sleep(10 * time.Millisecond)
				rel()
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(a.gate)
	wg.Wait()
	if ok.Load() != 8 {
		t.Fatalf("%d of 8 granted", ok.Load())
	}
	if acts := a.acts(); len(acts) != 1 {
		t.Fatalf("activations = %v, want one", acts)
	}
}

func TestSwitchAcrossBackendsDeactivatesPrevious(t *testing.T) {
	a := &fake{current: "x", up: true}
	b := &fake{}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}, "b": {Lifecycle: b}}, 5*time.Second)
	g.Detect(context.Background())
	rel, _, err := g.Acquire(context.Background(), Key{"b", "y"})
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if a.deacts != 1 || len(b.acts()) != 1 {
		t.Fatalf("a deactivations=%d, b activations=%v", a.deacts, b.acts())
	}
}

func TestSwitchFailureFailsWaitersAndRecovers(t *testing.T) {
	a := &fake{current: "large", up: true, activateErr: errors.New("boom")}
	var switches atomic.Int32
	g := New(Options{Name: "gpu0", MaxWaiters: 4, MaxWait: time.Second, Refresh: time.Hour,
		Members: map[string]Member{"a": {Lifecycle: a}}, Logger: quiet(),
		Observer: Observer{Switch: func(string, Key, Key, time.Duration, error) { switches.Add(1) }}})
	g.Detect(context.Background())
	_, _, err := g.Acquire(context.Background(), Key{"a", "small"})
	if !errors.Is(err, ErrSwitch) {
		t.Fatalf("err = %v, want ErrSwitch", err)
	}
	if s := g.State(); s.Ready || s.Switching || s.Waiting != 0 {
		t.Fatalf("state after failure = %+v", s)
	}
	// The next request retries the switch.
	a.mu.Lock()
	a.activateErr = nil
	a.mu.Unlock()
	rel, _, err := g.Acquire(context.Background(), Key{"a", "small"})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	rel()
	if switches.Load() != 2 {
		t.Fatalf("observer saw %d switches", switches.Load())
	}
}

func TestQueueTimeout(t *testing.T) {
	a := &fake{current: "large", up: true, gate: make(chan struct{})}
	defer close(a.gate)
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, 60*time.Millisecond)
	g.Detect(context.Background())
	_, _, err := g.Acquire(context.Background(), Key{"a", "small"})
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("err = %v, want ErrTimeout", err)
	}
	if g.State().Waiting != 0 {
		t.Fatal("timed-out waiter left in the queue")
	}
}

func TestCancelledWaiterLeavesQueue(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, 5*time.Second)
	g.Detect(context.Background())
	relLarge, _, _ := g.Acquire(context.Background(), Key{"a", "large"})

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, _, err := g.Acquire(ctx, Key{"a", "small"})
		errc <- err
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	relLarge()
	time.Sleep(30 * time.Millisecond)
	if acts := a.acts(); len(acts) != 0 {
		t.Fatalf("switched for an abandoned request: %v", acts)
	}
	if s := g.State(); s.Waiting != 0 || s.InFlight != 0 {
		t.Fatalf("state = %+v", s)
	}
}

func TestQueueFull(t *testing.T) {
	a := &fake{current: "large", up: true, gate: make(chan struct{})}
	defer close(a.gate)
	g := New(Options{Name: "g", MaxWaiters: 1, MaxWait: time.Second, Refresh: time.Hour,
		Members: map[string]Member{"a": {Lifecycle: a}}, Logger: quiet()})
	g.Detect(context.Background())
	go func() { _, _, _ = g.Acquire(context.Background(), Key{"a", "small"}) }()
	time.Sleep(30 * time.Millisecond)
	if _, _, err := g.Acquire(context.Background(), Key{"a", "medium"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("err = %v, want ErrQueueFull", err)
	}
}

func TestUnknownBackend(t *testing.T) {
	g := newGroup(map[string]Member{"a": {Lifecycle: &fake{}}}, time.Second)
	if _, _, err := g.Acquire(context.Background(), Key{"zzz", "v"}); err == nil {
		t.Fatal("unknown backend accepted")
	}
}

func TestMarkUnreadyRechecksWithoutRestart(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, time.Second)
	g.Detect(context.Background())
	g.MarkUnready(Key{"a", "large"})
	if g.State().Ready {
		t.Fatal("MarkUnready ignored")
	}
	rel, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if acts := a.acts(); len(acts) != 0 {
		t.Fatalf("restarted a backend that was actually up: %v", acts)
	}
}

func TestDownBackendIsRestarted(t *testing.T) {
	a := &fake{current: "large", up: false}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, time.Second)
	g.Detect(context.Background())
	if g.State().Active.Backend != "" {
		t.Fatal("down backend detected as active")
	}
	rel, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if acts := a.acts(); len(acts) != 1 || acts[0] != "large" {
		t.Fatalf("activations = %v", acts)
	}
}

func TestRefreshTracksReadiness(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := newGroup(map[string]Member{"a": {Lifecycle: a}}, time.Second)
	g.Detect(context.Background())
	a.setReady(false)
	g.refreshOnce(context.Background())
	if g.State().Ready {
		t.Fatal("refresh did not notice the backend went down")
	}
	a.setReady(true)
	g.refreshOnce(context.Background())
	if !g.State().Ready {
		t.Fatal("refresh did not notice the backend came back")
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	a := &fake{current: "large", up: true}
	g := New(Options{Name: "g", MaxWaiters: 1, MaxWait: time.Second, Refresh: 5 * time.Millisecond,
		Members: map[string]Member{"a": {Lifecycle: a}}, Logger: quiet()})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { g.Run(ctx); close(done) }()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop")
	}
	if !g.State().Ready {
		t.Fatal("Run never detected the active backend")
	}
}

func TestConcurrentMixedLoad(t *testing.T) {
	a := &fake{current: "v0", up: true}
	g := New(Options{Name: "g", MaxWaiters: 1000, MaxWait: 10 * time.Second, Refresh: time.Hour,
		Members: map[string]Member{"a": {Lifecycle: a}}, Logger: quiet()})
	g.Detect(context.Background())
	var wg sync.WaitGroup
	var maxInflightWrong atomic.Bool
	variants := []string{"v0", "v1", "v2"}
	for i := range 300 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := Key{"a", variants[i%3]}
			rel, _, err := g.Acquire(context.Background(), k)
			if err != nil {
				t.Errorf("Acquire: %v", err)
				return
			}
			if cur, _ := a.Current(); cur != k.Variant {
				maxInflightWrong.Store(true)
			}
			time.Sleep(time.Millisecond)
			rel()
		}(i)
	}
	wg.Wait()
	if maxInflightWrong.Load() {
		t.Fatal("a request ran while a different variant was active")
	}
	if s := g.State(); s.InFlight != 0 || s.Waiting != 0 || s.Switching {
		t.Fatalf("final state = %+v", s)
	}
}

func TestKeyString(t *testing.T) {
	if (Key{}).String() != "none" || (Key{"a", "b"}).String() != "a/b" || (Key{"a", ""}).String() != "a" {
		t.Fatal("Key.String")
	}
}

func TestSameVariantStillLoadingIsAwaitedNotRestarted(t *testing.T) {
	f := newRunning()
	g := newGroup(map[string]Member{"a": {Lifecycle: f}}, 5*time.Second)
	g.Detect(context.Background())
	// A deploy restarted the backend: it is up but loading for a while.
	g.MarkUnready(Key{"a", "large"})
	f.loadFor(150 * time.Millisecond)
	rel, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if acts := f.acts(); len(acts) != 0 {
		t.Fatalf("restarted a backend that was still loading: %v", acts)
	}
}

func TestDetectAdoptsBackendStillStarting(t *testing.T) {
	f := newRunning()
	f.loadFor(150 * time.Millisecond)
	g := newGroup(map[string]Member{"a": {Lifecycle: f}}, 5*time.Second)
	g.Detect(context.Background())
	if s := g.State(); s.Active != (Key{"a", "large"}) || s.Ready {
		t.Fatalf("state = %+v, want a/large not ready", s)
	}
	rel, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if acts := f.acts(); len(acts) != 0 {
		t.Fatalf("restarted a backend that was still starting: %v", acts)
	}
}

func TestUpButNeverReadyIsRestartedAfterStartupGrace(t *testing.T) {
	s := stuck()
	g := newGroup(map[string]Member{"a": {Lifecycle: s, StartupGrace: 100 * time.Millisecond}}, 5*time.Second)
	g.Detect(context.Background()) // adopted as starting: active, not ready
	start := time.Now()
	rel, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	rel()
	if d := time.Since(start); d < 100*time.Millisecond {
		t.Fatalf("restarted after %s, before the startup grace", d)
	}
	if acts := s.acts(); len(acts) != 1 || acts[0] != "large" {
		t.Fatalf("activations = %v, want one restart of large", acts)
	}
	if st := g.State(); !st.Ready || st.Switching {
		t.Fatalf("state = %+v, want ready", st)
	}
}

func TestHoldDuringStartupGracePreventsRestart(t *testing.T) {
	s := stuck()
	g := newGroup(map[string]Member{"a": {Lifecycle: s, StartupGrace: 100 * time.Millisecond}}, 5*time.Second)
	g.Detect(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		s.held.Store(true) // another process takes the hardware meanwhile
	}()
	_, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("err = %v, want ErrHeld", err)
	}
	if acts := s.acts(); len(acts) != 0 {
		t.Fatalf("restarted a held backend: %v", acts)
	}
}

func TestSameVariantStoppedIsRestarted(t *testing.T) {
	f := newRunning()
	g := newGroup(map[string]Member{"a": {Lifecycle: f}}, 5*time.Second)
	g.Detect(context.Background())
	g.MarkUnready(Key{"a", "large"})
	f.setRunning(false) // not running and not coming back on its own; Activate brings it back
	rel, _, err := g.Acquire(context.Background(), Key{"a", "large"})
	if err != nil {
		t.Fatal(err)
	}
	rel()
	if acts := f.acts(); len(acts) != 1 {
		t.Fatalf("stopped backend not restarted exactly once: %v", acts)
	}
}

func TestDetectIsDeterministic(t *testing.T) {
	for range 20 {
		members := map[string]Member{
			"zeta":  {Lifecycle: &fake{current: "z", up: true}},
			"alpha": {Lifecycle: &fake{current: "a", up: true}},
			"mid":   {Lifecycle: &fake{current: "m", up: true}},
		}
		g := newGroup(members, time.Second)
		g.Detect(context.Background())
		if got := g.State().Active; got != (Key{"alpha", "a"}) {
			t.Fatalf("detected %v, want alpha/a (first by name)", got)
		}
	}
}

func TestSwitchCancelledWithGroupContext(t *testing.T) {
	a := &fake{current: "large", up: true, gate: make(chan struct{})} // Activate blocks until ctx ends
	ctx, cancel := context.WithCancel(context.Background())
	g := New(Options{Name: "g", MaxWaiters: 4, MaxWait: 10 * time.Second, Refresh: time.Hour,
		Members: map[string]Member{"a": {Lifecycle: a}}, Logger: quiet(), Context: ctx})
	g.Detect(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, _, err := g.Acquire(context.Background(), Key{"a", "small"})
		errc <- err
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrSwitch) {
			t.Fatalf("err = %v, want ErrSwitch", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("switch was not cancelled with the group context")
	}
}
