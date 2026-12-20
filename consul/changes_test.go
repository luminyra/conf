package consul

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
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

// expect checks that exactly one notification is pending once every
// goroutine in the bubble is blocked.
func expect(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	synctest.Wait()
	select {
	case <-ch:
	default:
		t.Fatalf("no notification: %s", what)
	}
}

// quiet fails if a notification arrives within d.
func quiet(t *testing.T, ch <-chan struct{}, d time.Duration, what string) {
	t.Helper()
	time.Sleep(d)
	synctest.Wait()
	select {
	case <-ch:
		t.Fatalf("unexpected notification: %s", what)
	default:
	}
}

// watch runs Changes against handler on an in-memory server and returns
// the notifications and a stop function that cancels it and checks its
// result. Call it inside a synctest bubble.
func watch(t *testing.T, handler http.Handler, cfg KVConfig) (<-chan struct{}, func()) {
	srv := httptest.NewTestServer(t, handler)
	cfg.Addr, cfg.Client = srv.URL, srv.Client()
	notified := make(chan struct{}, 16)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- Changes(cfg)(ctx, func() { notified <- struct{}{} }) }()
	return notified, func() {
		t.Helper()
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Changes = %v", err)
		}
	}
}

func TestChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kv := newFakeKV(`{"workers":3}`)
		notified, stop := watch(t, kv, KVConfig{Key: "app/config", Token: "secret"})
		expect(t, notified, "start")
		quiet(t, notified, 10*time.Minute, "nothing changed")
		kv.set(`{"workers":4}`, 11, 0)
		expect(t, notified, "value changed")
		time.Sleep(changesMinGap)
		kv.set("", 12, 0)
		expect(t, notified, "key deleted")
		time.Sleep(changesMinGap)
		kv.set("", 12, http.StatusInternalServerError)
		expect(t, notified, "agent failing")
		quiet(t, notified, time.Minute, "still failing")
		kv.set(`{"workers":5}`, 3, 0) // index went backwards, as after a restore
		quiet(t, nil, changesMaxBackoff, "")
		expect(t, notified, "agent recovered")
		stop()

		kv.mu.Lock()
		defer kv.mu.Unlock()
		if kv.queries[0] != "" || kv.queries[1] != "index=10&wait=5m0s" {
			t.Fatalf("queries = %q", kv.queries[:2])
		}
		for _, tok := range kv.tokens {
			if tok != "secret" {
				t.Fatalf("token header = %q", tok)
			}
		}
	})
}

// An agent that answers blocking queries at once with the same index must
// not make Changes spin: queries stay changesMinGap apart.
func TestChangesSpacesEarlyAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			mu    sync.Mutex
			times []time.Time
		)
		notified, stop := watch(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			times = append(times, time.Now())
			mu.Unlock()
			w.Header().Set("X-Consul-Index", "7")
		}), KVConfig{Key: "k"})
		expect(t, notified, "start")
		quiet(t, notified, 10*time.Second, "index unchanged")
		stop()
		mu.Lock()
		defer mu.Unlock()
		if len(times) < 5 || len(times) > 12 {
			t.Fatalf("%d queries in 10s", len(times))
		}
		for i := 1; i < len(times); i++ {
			if gap := times[i].Sub(times[i-1]); gap < changesMinGap {
				t.Fatalf("query %d came %s after the previous one", i, gap)
			}
		}
	})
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
	synctest.Test(t, func(t *testing.T) {
		notified, stop := watch(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte("no index header"))
		}), KVConfig{Key: "k"})
		expect(t, notified, "failure")
		stop()
	})
}

func TestChangesStopsDuringQuery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kv := newFakeKV("{}")
		notified, stop := watch(t, kv, KVConfig{Key: "k"})
		expect(t, notified, "start")
		time.Sleep(time.Minute) // the blocking query is in flight
		stop()
	})
}

func TestChangesLive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kv := newFakeKV(`{"workers":3}`)
		srv := httptest.NewTestServer(t, kv)
		cfg := KVConfig{Addr: srv.URL, Key: "app/config", Client: srv.Client()}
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
		done := make(chan struct{})
		go func() { live.Run(ctx); close(done) }()

		time.Sleep(time.Minute)
		kv.set(`{"workers":7}`, 11, 0)
		synctest.Wait()
		select {
		case n := <-changed:
			if n != 7 || live.Get().Workers != 7 {
				t.Fatalf("workers = %d", n)
			}
		default:
			t.Fatal("the configuration did not reload")
		}
		cancel()
		<-done
	})
}

func TestShortClientTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Changes(KVConfig{Key: "k", Client: &http.Client{Timeout: time.Minute}})(ctx, func() {}); err == nil {
		t.Error("timeout shorter than blocking query")
	}
}
