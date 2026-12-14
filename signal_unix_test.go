//go:build unix

package conf

import (
	"context"
	"syscall"
	"testing"
	"time"
)

func TestSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	notified := make(chan struct{}, 1)
	done := make(chan error)
	ready := make(chan struct{})
	go func() {
		close(ready)
		done <- Signal(syscall.SIGHUP)(ctx, func() { notified <- struct{}{} })
	}()
	<-ready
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
