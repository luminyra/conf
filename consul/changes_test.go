package consul

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/conf"
)

// fakeKV is a Consul agent holding one key, answering blocking queries.
type fakeKV struct {
	mu      sync.Mutex
	index   uint64
	value   string // empty means missing
	status  int    // non-zero forces this status
	changed chan struct{}
	queries []string
	tokens  []string
}

func newFakeKV(value string) *fakeKV {
	return &fakeKV{index: 10, value: value, changed: make(chan struct{})}
}

func (f *fakeKV) set(value string, index uint64, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.value, f.index, f.status = value, index, status
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fakeKV) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.queries = append(f.queries, r.URL.RawQuery)
	f.tokens = append(f.tokens, r.Header.Get("X-Consul-Token"))
	wait := f.changed
	blocking := r.URL.Query().Get("index") == strconv.FormatUint(f.index, 10)
	f.mu.Unlock()
	if blocking {
		select {
		case <-wait:
		case <-r.Context().Done():
			return
		case <-time.After(changesWait):
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	w.Header().Set("X-Consul-Index", strconv.FormatUint(f.index, 10))
	if f.value == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Write([]byte(f.value))
}

func shortTiming(t *testing.T) {
	wait, minB, maxB := changesWait, changesMinBackoff, changesMaxBackoff
	changesWait, changesMinBackoff, changesMaxBackoff = time.Second, 10*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { changesWait, changesMinBackoff, changesMaxBackoff = wait, minB, maxB })
}

// expect waits for one notification and fails on timeout.
func expect(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("no notification: %s", what)
	}
}

// quiet fails if a notification arrives within d.
func quiet(t *testing.T, ch <-chan struct{}, d time.Duration, what string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("unexpected notification: %s", what)
	case <-time.After(d):
	}
}

func TestChanges(t *testing.T) {
	shortTiming(t)
	kv := newFakeKV(`{"workers":3}`)
	srv := httptest.NewServer(kv)
	defer srv.Close()

	notified := make(chan struct{}, 16)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	trigger := Changes(KVConfig{Addr: srv.URL, Key: "app/config", Token: "secret"})
	go func() { done <- trigger(ctx, func() { notified <- struct{}{} }) }()

	expect(t, notified, "start")
	quiet(t, notified, 100*time.Millisecond, "nothing changed")
	kv.set(`{"workers":4}`, 11, 0)
	expect(t, notified, "value changed")
	kv.set("", 12, 0)
	expect(t, notified, "key deleted")
	kv.set("", 12, http.StatusInternalServerError)
	expect(t, notified, "agent failing")
	quiet(t, notified, 100*time.Millisecond, "still failing")
	kv.set(`{"workers":5}`, 3, 0) // index went backwards, as after a restore
	expect(t, notified, "agent recovered")
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Changes = %v", err)
	}

	kv.mu.Lock()
	defer kv.mu.Unlock()
	if kv.queries[0] != "" || kv.queries[1] != "index=10&wait=1s" {
		t.Fatalf("queries = %q", kv.queries[:2])
	}
	for _, tok := range kv.tokens {
		if tok != "secret" {
			t.Fatalf("token header = %q", tok)
		}
	}
}

func TestChangesInvalid(t *testing.T) {
	for _, cfg := range []KVConfig{
		{},
		{Key: "k", Addr: "ftp://x"},
		{Key: "k", Timeout: -1},
	} {
		if err := Changes(cfg)(t.Context(), func() {}); err == nil {
			t.Errorf("Changes(%+v) = nil, want an error", cfg)
		}
	}
}

func TestChangesStopsWhileBackingOff(t *testing.T) {
	shortTiming(t)
	changesMinBackoff, changesMaxBackoff = time.Hour, time.Hour
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("no index header"))
	}))
	defer srv.Close()
	notified := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- Changes(KVConfig{Addr: srv.URL, Key: "k"})(ctx, func() { notified <- struct{}{} }) }()
	expect(t, notified, "failure")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestChangesStopsDuringQuery(t *testing.T) {
	shortTiming(t)
	kv := newFakeKV("{}")
	srv := httptest.NewServer(kv)
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	started := make(chan struct{}, 1)
	go func() {
		done <- Changes(KVConfig{Addr: srv.URL, Key: "k"})(ctx, func() { started <- struct{}{} })
	}()
	expect(t, started, "start")
	time.Sleep(50 * time.Millisecond) // the blocking query is in flight
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestChangesLive(t *testing.T) {
	shortTiming(t)
	kv := newFakeKV(`{"workers":3}`)
	srv := httptest.NewServer(kv)
	defer srv.Close()
	cfg := KVConfig{Addr: srv.URL, Key: "app/config"}
	live, err := conf.Watch[settings](conf.Reload{
		Sources:  []conf.Source{KV(cfg, json.Unmarshal)},
		Triggers: []conf.Trigger{Changes(cfg)},
		Debounce: -1,
	})
	if err != nil {
		t.Fatal(err)
	}
	changed := make(chan int, 4)
	live.OnChange(func(_, new *settings) { changed <- new.Workers })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go live.Run(ctx)

	time.Sleep(100 * time.Millisecond)
	kv.set(`{"workers":7}`, 11, 0)
	select {
	case n := <-changed:
		if n != 7 || live.Get().Workers != 7 {
			t.Fatalf("workers = %d", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the configuration did not reload")
	}
}

func TestShortClientTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Changes(KVConfig{Key: "k", Client: &http.Client{Timeout: time.Minute}})(ctx, func() {}); err == nil {
		t.Error("timeout shorter than blocking query")
	}
}
