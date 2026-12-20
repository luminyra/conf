package conf

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// ErrRestart reports that a reload changed a field tagged reload:"restart".
// A [Live] configuration keeps the field's old value, applies the rest, and
// reports a [*FieldError] with the source "reload" that wraps ErrRestart.
var ErrRestart = errors.New("changed, but the change takes effect only after a restart")

// errRunning reports a second concurrent [Live.Run].
var errRunning = errors.New("conf: Live.Run is already running")

// Reload selects what a [Live] configuration reads and when it reads it
// again. Pass it to [Watch].
type Reload struct {
	// Sources are the layers of the configuration, applied in order after
	// the default tags, as [Load] applies them. Every reload applies them
	// all again.
	Sources []Source
	// Triggers say when to reload, such as [Poll] for a file, [Signal] for
	// SIGHUP or consul.Changes for a Consul KV entry. [Live.Run] runs them.
	Triggers []Trigger
	// Debounce is how long a reload waits after a trigger fires, so that
	// the notifications that arrive meanwhile, such as an editor writing a
	// file twice, cause one reload. Zero means 100ms; a negative value
	// reloads at once.
	Debounce time.Duration
}

// Live is a configuration that reloads while the program runs. [Live.Get]
// returns the current configuration; a reload replaces it with a new one,
// as a whole, only when the new one loads and validates without error.
// Until then, the program keeps running on the last good configuration.
//
// Create one with [Watch] or [Program.Watch], then run [Live.Run] for as
// long as it should reload, such as with srv.Worker("conf", live.Run).
//
// The methods of Live are safe for concurrent use.
type Live[T any] struct {
	current  atomic.Pointer[T]
	load     func(fix func(reflect.Value) []error) (T, error)
	restart  []field
	pending  map[string]any // proposed restart values from the last successful reload
	triggers []Trigger
	debounce time.Duration
	running  atomic.Bool

	mu       sync.Mutex // serializes reloads
	handlers sync.Mutex // guards changes and errors
	changes  []func(old, new *T)
	errors   []func(error)
}

// Watch loads a configuration of type T from the sources of r, as [Load]
// does, and returns it as a [Live] configuration that reloads when one of
// the triggers of r fires. If the first load fails, Watch returns its error
// and no Live.
func Watch[T any](r Reload) (*Live[T], error) {
	return watch[T](slices.Clone(r.Sources), slices.Clone(r.Triggers), r.Debounce, nil)
}

// watch implements [Watch] and [Program.Watch]. finish, when not nil,
// completes each error that loading returns.
func watch[T any](sources []Source, triggers []Trigger, debounce time.Duration, finish func(error) error) (*Live[T], error) {
	if finish == nil {
		finish = func(err error) error { return err }
	}
	switch {
	case debounce == 0:
		debounce = 100 * time.Millisecond
	case debounce < 0:
		debounce = 0
	}
	l := &Live[T]{
		load: func(fix func(reflect.Value) []error) (T, error) {
			cfg, err := load[T](sources, fix)
			return cfg, finish(err)
		},
		triggers: triggers,
		debounce: debounce,
	}
	cfg, err := l.load(nil)
	if err != nil {
		return nil, err
	}
	if t := reflect.TypeFor[T](); t.Kind() == reflect.Struct {
		for _, f := range fieldsOf(t) {
			if f.restart {
				l.restart = append(l.restart, f)
			}
		}
	}
	l.current.Store(&cfg)
	return l, nil
}

// Get returns the current configuration. The configuration it points to
// never changes: a reload replaces it with a new one. Do not modify it, and
// read it once per unit of work, such as a request, so that the work sees
// one consistent configuration. Get does not allocate or lock.
func (l *Live[T]) Get() *T { return l.current.Load() }

// OnChange registers fn to run after each reload that changes the
// configuration, with the previous configuration and the new one, which
// [Live.Get] already returns. Functions run one at a time, in the order
// they were registered, on the goroutine that reloads; a reload waits for
// them, so a slow one delays the next reload. fn must not call
// [Live.Reload].
func (l *Live[T]) OnChange(fn func(old, new *T)) {
	l.handlers.Lock()
	defer l.handlers.Unlock()
	l.changes = append(l.changes, fn)
}

// OnError registers fn to receive the problems of each reload: an error
// that rejected the new configuration, a [*FieldError] wrapping
// [ErrRestart] for a field whose change awaits a restart, and the error of
// a trigger that stopped. Without such a function, Live logs them with
// [slog.Default] at level Warn.
func (l *Live[T]) OnError(fn func(error)) {
	l.handlers.Lock()
	defer l.handlers.Unlock()
	l.errors = append(l.errors, fn)
}

// Reload loads the configuration again, at once, and replaces the current
// one if it loads without error and differs from it. It returns the error
// that rejected the new configuration, which it also reports to the
// [Live.OnError] functions; the current configuration then stays in place.
// A field tagged reload:"restart" keeps its old value, and its change is
// reported, not returned. Reloads run one at a time. Use Reload to reload
// on demand, such as from an admin endpoint; triggers call it through
// [Live.Run].
func (l *Live[T]) Reload() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	old := l.current.Load()
	pending := make(map[string]any)
	var notices []error
	cfg, err := l.load(func(rv reflect.Value) []error {
		notices = l.keep(reflect.ValueOf(old).Elem(), rv, pending)
		return nil
	})
	if err != nil {
		l.report(err)
		return err
	}
	l.pending = pending
	for _, n := range notices {
		l.report(n)
	}
	if same(reflect.ValueOf(old).Elem(), reflect.ValueOf(&cfg).Elem()) {
		return nil
	}
	l.current.Store(&cfg)
	l.handlers.Lock()
	changes := slices.Clip(l.changes)
	l.handlers.Unlock()
	for _, fn := range changes {
		fn(old, &cfg)
	}
	return nil
}

// keep sets each field tagged reload:"restart" in next to its value in old,
// and returns a notice for each newly proposed change.
func (l *Live[T]) keep(old, next reflect.Value, pending map[string]any) []error {
	var notices []error
	for _, f := range l.restart {
		was, now := old.FieldByIndex(f.index), next.FieldByIndex(f.index)
		if same(was, now) {
			continue
		}
		pending[f.path] = now.Interface()
		now.Set(was)
		if previous, ok := l.pending[f.path]; ok && same(reflect.ValueOf(previous), reflect.ValueOf(pending[f.path])) {
			continue
		}
		notices = append(notices, &FieldError{Path: f.path, Source: "reload", Err: ErrRestart})
	}
	return notices
}

// report passes err to the OnError functions, or logs it without them.
func (l *Live[T]) report(err error) {
	l.handlers.Lock()
	handlers := slices.Clip(l.errors)
	l.handlers.Unlock()
	if len(handlers) == 0 {
		slog.Default().Warn("conf: reload", "error", err)
		return
	}
	for _, fn := range handlers {
		fn(err)
	}
}

// Run runs the triggers and reloads each time one fires, until ctx is done;
// then it stops the triggers, waits for them and returns nil. Notifications
// that arrive within the debounce interval cause one reload. A trigger that
// returns an error stops; Run reports the error to the [Live.OnError]
// functions and goes on with the others. Run returns an error at once if
// another Run is running. Its signature fits srv.Worker.
func (l *Live[T]) Run(ctx context.Context) error {
	if !l.running.CompareAndSwap(false, true) {
		return errRunning
	}
	defer l.running.Store(false)

	kick := make(chan struct{}, 1)
	notify := func() {
		select {
		case kick <- struct{}{}:
		default:
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel()
		wg.Wait()
	}()
	for _, trigger := range l.triggers {
		wg.Go(func() {
			if err := trigger(ctx, notify); err != nil && ctx.Err() == nil {
				l.report(&FieldError{Source: "trigger", Err: err})
			}
		})
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-kick:
		}
		if l.debounce > 0 {
			t := time.NewTimer(l.debounce)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil
			case <-t.C:
			}
			select {
			case <-kick:
			default:
			}
		}
		_ = l.Reload() // reported to OnError
	}
}
