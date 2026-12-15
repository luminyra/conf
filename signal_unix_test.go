//go:build unix

package conf

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func TestSignal(t *testing.T) {
	// Protect the process even if the first SIGHUP precedes the trigger.
	guard := make(chan os.Signal, 1)
	signal.Notify(guard, syscall.SIGHUP)
	defer signal.Stop(guard)
	ctx, cancel := context.WithCancel(t.Context())
	notified := make(chan struct{}, 1)
	done := make(chan error)
	defer cancel()
	go func() {
		done <- Signal(syscall.SIGHUP)(ctx, func() {
			select {
			case notified <- struct{}{}:
			default:
			}
		})
	}()
	deadline := time.After(5 * time.Second)
	// signal.Notify may not be in place yet; send until the trigger sees one.
	for sent := false; !sent; {
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		select {
		case <-notified:
			sent = true
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatal("Signal did not notify")
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
