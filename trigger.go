package conf

import (
	"context"
	"crypto/sha256"
	"os"
	"os/signal"
	"time"
)

// Trigger tells a [Live] configuration when to reload. [Live.Run] runs each
// trigger on its own goroutine with a context that ends when Run stops; the
// trigger calls notify whenever the configuration may have changed and
// returns when ctx is done. notify never blocks, and calls that arrive
// before the reload starts count as one.
//
// A trigger only says when to reload: the sources read the configuration.
// It may notify when nothing changed, since a reload that loads an equal
// configuration changes nothing, and it should notify once when it starts
// watching, so that a change made after the first load and before the
// trigger started is not missed. An error it returns stops it and is
// reported to the [Live.OnError] functions.
//
// [Poll], [Signal] and [Every] are the triggers this package provides; the
// consul submodule watches a Consul KV entry.
type Trigger func(ctx context.Context, notify func()) error

// Poll returns a [Trigger] that reads the file at path every interval and
// notifies when its contents change, including when it appears or
// disappears. An interval of zero or less means one second.
//
// Poll compares contents, not modification times, so it sees every change
// whatever the file system's time resolution, and it follows symbolic
// links, so it sees a Kubernetes ConfigMap or Secret volume swap its data.
// It reads the whole file each time: use it for configuration files, not
// for large data.
func Poll(path string, interval time.Duration) Trigger {
	if interval <= 0 {
		interval = time.Second
	}
	return func(ctx context.Context, notify func()) error {
		last := fingerprint(path)
		notify()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
			}
			if now := fingerprint(path); now != last {
				last = now
				notify()
			}
		}
	}
}

// state is what [Poll] compares: the file's digest, or why it could not be
// read.
type state struct {
	sum [sha256.Size]byte
	err string
}

func fingerprint(path string) state {
	data, err := os.ReadFile(path)
	if err != nil {
		return state{err: err.Error()}
	}
	return state{sum: sha256.Sum256(data)}
}

// Signal returns a [Trigger] that notifies each time the process receives
// one of sigs, such as syscall.SIGHUP, the signal operators send to make a
// daemon read its configuration again. While it runs, those signals no
// longer have their default effect. Signal panics if sigs is empty.
func Signal(sigs ...os.Signal) Trigger {
	if len(sigs) == 0 {
		panic("conf: Signal without signals")
	}
	return func(ctx context.Context, notify func()) error {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, sigs...)
		defer signal.Stop(ch)
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-ch:
				notify()
			}
		}
	}
}

// Every returns a [Trigger] that notifies every interval, for a source that
// cannot report its changes, such as a document behind a plain HTTP URL.
// A reload that loads an equal configuration changes nothing, so a short
// interval costs only the reading. Every panics if interval is not
// positive.
func Every(interval time.Duration) Trigger {
	if interval <= 0 {
		panic("conf: Every with a non-positive interval")
	}
	return func(ctx context.Context, notify func()) error {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				notify()
			}
		}
	}
}
