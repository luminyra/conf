package stored

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Follower keeps the settings that a service works with in memory, as a T, and
// follows the changes that this and other replicas make in the database.
//
// Set the fields before the first call and do not change them after. The
// methods are safe for concurrent use.
type Follower[T any] struct {
	// Revision returns a number that every change of the settings counts up in
	// its transaction, such as that of a table with one row.
	Revision func(ctx context.Context) (int64, error)
	// Load reads all settings, as of one moment, and makes of them what the
	// service works with. old is what is in use, nil at first: what has not
	// changed can be taken over from it, and what cannot be used can stay as
	// it was there. Load must not change old, and what it returns must not
	// change after.
	//
	// An error leaves all of old in use, and Load is called again. Return one
	// only when the database cannot be read. A row that is there and cannot be
	// used, as its JSON does not parse or its secrets do not open, is no error:
	// keep what old has of it, or leave it out, log which it is, and go on with
	// the others. Else one bad row holds back the changes of all, such as a key
	// that was revoked, and stops the next start.
	Load func(ctx context.Context, old *T) (*T, error)
	// Every is how often Run looks for a change. Zero is a second.
	Every time.Duration
	// Timeout bounds one look, with what is loaded. Zero is 10 seconds.
	Timeout time.Duration
	// Logger is told when the settings cannot be read, once, and when they can
	// be again. Nil is slog.Default().
	Logger *slog.Logger

	mu      sync.Mutex // held while the settings are read and taken over.
	failing bool
	now     atomic.Pointer[followed[T]]
}

type followed[T any] struct {
	revision int64
	value    *T
}

// Get returns the settings in use, or nil before they were loaded. Read them
// once per unit of work, such as a request, and do not change them.
func (f *Follower[T]) Get() *T {
	if now := f.now.Load(); now != nil {
		return now.value
	}
	return nil
}

// InUse numbers what Get returns; ok is false before it returns anything.
func (f *Follower[T]) InUse() (revision int64, ok bool) {
	now := f.now.Load()
	if now == nil {
		return 0, false
	}
	return now.revision, true
}

// Refresh loads the settings if they have changed. An error leaves those in
// use. Call it at the start of the service, which should not begin its work
// without settings.
func (f *Follower[T]) Refresh(ctx context.Context) error {
	timeout := f.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now.Load()
	// The revision comes first: a change between the two reads is loaded again.
	revision, err := f.Revision(ctx)
	if err != nil {
		return fmt.Errorf("stored: revision: %w", err)
	}
	var old *T
	if now != nil {
		if now.revision == revision {
			return nil
		}
		old = now.value
	}
	next, err := f.Load(ctx, old)
	if err != nil {
		return fmt.Errorf("stored: load: %w", err)
	}
	f.now.Store(&followed[T]{revision: revision, value: next})
	return nil
}

// Changed is Refresh right after a change that this replica committed, so that
// it holds at once for who made it. It outlives the request of ctx, and leaves
// what it cannot read to Run.
func (f *Follower[T]) Changed(ctx context.Context) { f.look(context.WithoutCancel(ctx)) }

// Run looks for changes until ctx ends, which is no error. It suits
// srv.Worker.
func (f *Follower[T]) Run(ctx context.Context) error {
	every := f.Every
	if every <= 0 {
		every = time.Second
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			f.look(ctx)
		}
	}
}

func (f *Follower[T]) look(ctx context.Context) {
	err := f.Refresh(ctx)
	if ctx.Err() != nil {
		return
	}
	f.mu.Lock()
	was := f.failing
	f.failing = err != nil
	f.mu.Unlock()
	logger := f.Logger
	if logger == nil {
		logger = slog.Default()
	}
	switch {
	case err != nil && !was:
		logger.ErrorContext(ctx, "the settings cannot be read; those from before stay in use", slog.Any("error", err))
	case err == nil && was:
		logger.InfoContext(ctx, "the settings can be read again")
	}
}
