package conf

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type liveServer struct {
	Addr    string        `json:"addr" default:":8080" reload:"restart"`
	Timeout time.Duration `json:"timeout" default:"1s"`
}

type liveConfig struct {
	Server  liveServer `json:"server"`
	Workers int        `json:"workers" default:"1"`
	Tags    []string   `json:"tags"`
	Debug   bool       `json:"debug" reload:"restart"` // no other conf tag
	TLS     struct {
		Cert string `json:"cert"`
		Key  string `json:"key"`
	} `json:"tls" reload:"restart"`
}

func (c liveConfig) Validate() error {
	if c.Workers < 0 {
		return errors.New("workers must not be negative")
	}
	return nil
}

// recorder collects what a Live reports.
type recorder struct {
	mu      sync.Mutex
	changes [][2]liveConfig
	errs    []error
}

func (r *recorder) attach(l *Live[liveConfig]) {
	l.OnChange(func(old, new *liveConfig) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.changes = append(r.changes, [2]liveConfig{*old, *new})
	})
	l.OnError(func(err error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.errs = append(r.errs, err)
	})
}

func (r *recorder) counts() (changes, errs int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.changes), len(r.errs)
}

func rewrite(t testing.TB, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWatchReload(t *testing.T) {
	path := writeFile(t, "app.json", `{"workers": 2, "tags": ["a"]}`)
	live, err := Watch[liveConfig](Reload{Sources: []Source{File(path, decodeJSON)}})
	if err != nil {
		t.Fatal(err)
	}
	var rec recorder
	rec.attach(live)
	first := live.Get()
	if first.Workers != 2 || first.Server.Addr != ":8080" {
		t.Fatalf("first load = %+v", *first)
	}

	t.Run("change", func(t *testing.T) {
		rewrite(t, path, `{"workers": 4, "tags": ["a", "b"]}`)
		if err := live.Reload(); err != nil {
			t.Fatal(err)
		}
		got := live.Get()
		if got.Workers != 4 || !slices.Equal(got.Tags, []string{"a", "b"}) {
			t.Fatalf("after reload = %+v", *got)
		}
		if first.Workers != 2 {
			t.Fatal("reload modified the previous configuration")
		}
		if c, e := rec.counts(); c != 1 || e != 0 {
			t.Fatalf("changes, errors = %d, %d; want 1, 0", c, e)
		}
		if old, new := rec.changes[0][0], rec.changes[0][1]; old.Workers != 2 || new.Workers != 4 {
			t.Fatalf("OnChange got old %d, new %d", old.Workers, new.Workers)
		}
	})

	t.Run("unchanged", func(t *testing.T) {
		before := live.Get()
		if err := live.Reload(); err != nil {
			t.Fatal(err)
		}
		if live.Get() != before {
			t.Fatal("an equal configuration replaced the current one")
		}
		if c, _ := rec.counts(); c != 1 {
			t.Fatalf("OnChange ran for an equal configuration")
		}
	})

	t.Run("rejected", func(t *testing.T) {
		before := live.Get()
		rewrite(t, path, `{"workers": -1}`)
		err := live.Reload()
		fe, ok := errors.AsType[*FieldError](err)
		if !ok || fe.Source != "validate" {
			t.Fatalf("Reload error = %v, want a validate FieldError", err)
		}
		if live.Get() != before {
			t.Fatal("a rejected configuration replaced the current one")
		}
		rewrite(t, path, `{"workers": `)
		if err := live.Reload(); err == nil {
			t.Fatal("Reload accepted an invalid document")
		}
		if c, e := rec.counts(); c != 1 || e != 2 {
			t.Fatalf("changes, errors = %d, %d; want 1, 2", c, e)
		}
	})
}

func TestWatchRestart(t *testing.T) {
	path := writeFile(t, "app.json", `{"server": {"addr": ":1", "timeout": "1s"}, "debug": false, "tls": {"cert": "a"}}`)
	live, err := Watch[liveConfig](Reload{Sources: []Source{File(path, decodeJSON)}})
	if err != nil {
		t.Fatal(err)
	}
	var rec recorder
	rec.attach(live)
	rewrite(t, path, `{"server": {"addr": ":2", "timeout": "2s"}, "debug": true, "tls": {"cert": "b"}, "workers": 3}`)
	if err := live.Reload(); err != nil {
		t.Fatal(err)
	}
	got := live.Get()
	if got.Server.Addr != ":1" || got.Debug || got.TLS.Cert != "a" {
		t.Fatalf("restart fields changed: %+v", *got)
	}
	if got.Server.Timeout != 2*time.Second || got.Workers != 3 {
		t.Fatalf("other fields not applied: %+v", *got)
	}
	var paths []string
	for _, err := range rec.errs {
		fe, ok := errors.AsType[*FieldError](err)
		if !ok || fe.Source != "reload" || !errors.Is(err, ErrRestart) {
			t.Fatalf("notice = %v", err)
		}
		paths = append(paths, fe.Path)
	}
	if want := []string{"Server.Addr", "Debug", "TLS.Cert"}; !slices.Equal(paths, want) {
		t.Fatalf("notices name %q, want %q", paths, want)
	}
	if want := "conf: Server.Addr (reload): changed, but the change takes effect only after a restart"; rec.errs[0].Error() != want {
		t.Fatalf("message = %q", rec.errs[0])
	}
}

func TestWatchFirstLoadFails(t *testing.T) {
	live, err := Watch[liveConfig](Reload{Sources: []Source{File("missing.json", decodeJSON)}})
	if live != nil || err == nil {
		t.Fatalf("Watch = %v, %v; want nil and an error", live, err)
	}
	if _, err := Watch[int](Reload{}); err == nil {
		t.Fatal("Watch accepted a non-struct type")
	}
}

func TestWatchDefaultLog(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	path := writeFile(t, "app.json", `{}`)
	live, err := Watch[liveConfig](Reload{Sources: []Source{File(path, decodeJSON)}})
	if err != nil {
		t.Fatal(err)
	}
	rewrite(t, path, `{"workers": -1}`)
	_ = live.Reload()
	if out := buf.String(); !strings.Contains(out, "level=WARN") || !strings.Contains(out, "workers must not be negative") {
		t.Fatalf("log = %q", out)
	}
}

// countingSource counts its runs.
func countingSource(n *atomic.Int32) Source {
	return func(any) error {
		n.Add(1)
		return nil
	}
}

func TestLiveRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := writeFile(t, "app.json", `{"workers": 2}`)
		var loads atomic.Int32
		live, err := Watch[liveConfig](Reload{
			Sources:  []Source{countingSource(&loads), File(path, decodeJSON)},
			Triggers: []Trigger{Poll(path, time.Second)},
		})
		if err != nil {
			t.Fatal(err)
		}
		var rec recorder
		rec.attach(live)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- live.Run(ctx) }()

		// Poll notifies once when it starts: one reload, no change.
		time.Sleep(200 * time.Millisecond)
		if n := loads.Load(); n != 2 {
			t.Fatalf("loads after start = %d, want 2", n)
		}
		if err := live.Run(ctx); !errors.Is(err, errRunning) {
			t.Fatalf("second Run = %v", err)
		}

		rewrite(t, path, `{"workers": 5}`)
		time.Sleep(1200 * time.Millisecond)
		if got := live.Get().Workers; got != 5 {
			t.Fatalf("workers after change = %d, want 5", got)
		}
		if c, e := rec.counts(); c != 1 || e != 0 {
			t.Fatalf("changes, errors = %d, %d; want 1, 0", c, e)
		}

		os.Remove(path)
		time.Sleep(1200 * time.Millisecond)
		if _, e := rec.counts(); e != 1 {
			t.Fatalf("a removed file reported %d errors, want 1", e)
		}
		if got := live.Get().Workers; got != 5 {
			t.Fatalf("workers after a failed reload = %d, want 5", got)
		}

		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v", err)
		}
	})
}

func TestLiveDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var loads atomic.Int32
		fire := make(chan struct{})
		burst := func(ctx context.Context, notify func()) error {
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-fire:
					for range 5 {
						notify()
						time.Sleep(10 * time.Millisecond)
					}
				}
			}
		}
		for _, tc := range []struct {
			debounce time.Duration
			want     int32
		}{
			{0, 1},  // 100ms: the burst of 50ms is one reload
			{-1, 2}, // no debounce: a reload runs while the burst goes on
		} {
			loads.Store(0)
			live, err := Watch[liveConfig](Reload{
				Sources:  []Source{countingSource(&loads)},
				Triggers: []Trigger{burst},
				Debounce: tc.debounce,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			go live.Run(ctx)
			synctest.Wait()
			loads.Store(0)
			fire <- struct{}{}
			time.Sleep(time.Second)
			if n := loads.Load(); n < tc.want || (tc.debounce == 0 && n != tc.want) {
				t.Fatalf("debounce %v: %d reloads, want %d", tc.debounce, n, tc.want)
			}
			cancel()
			synctest.Wait()
		}
	})
}

func TestLiveRunStopsDuringDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		live, err := Watch[liveConfig](Reload{
			Triggers: []Trigger{func(ctx context.Context, notify func()) error { notify(); return nil }},
			Debounce: time.Hour,
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- live.Run(ctx) }()
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestLiveTriggerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		live, err := Watch[liveConfig](Reload{
			Triggers: []Trigger{func(context.Context, func()) error { return errors.New("watch failed") }},
		})
		if err != nil {
			t.Fatal(err)
		}
		var rec recorder
		rec.attach(live)
		ctx, cancel := context.WithCancel(t.Context())
		go live.Run(ctx)
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(rec.errs) != 1 || rec.errs[0].Error() != "conf: trigger: watch failed" {
			t.Fatalf("errors = %v", rec.errs)
		}
	})
}

func TestEvery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var n atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- Every(time.Second)(ctx, func() { n.Add(1) }) }()
		time.Sleep(3500 * time.Millisecond)
		cancel()
		if err := <-done; err != nil || n.Load() != 3 {
			t.Fatalf("Every = %v after %d notifications, want 3", err, n.Load())
		}
	})
	for name, fn := range map[string]func(){
		"Every":  func() { Every(0) },
		"Signal": func() { Signal() },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s did not panic", name)
				}
			}()
			fn()
		}()
	}
}

func TestPollDefaultInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := writeFile(t, "app.json", `{}`)
		var n atomic.Int32
		ctx, cancel := context.WithCancel(t.Context())
		go Poll(path, 0)(ctx, func() { n.Add(1) })
		synctest.Wait()
		rewrite(t, path, `{"workers": 1}`)
		time.Sleep(999 * time.Millisecond)
		synctest.Wait()
		if n.Load() != 1 {
			t.Fatalf("notified %d times before one second", n.Load())
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if n.Load() != 2 {
			t.Fatalf("notified %d times after one second, want 2", n.Load())
		}
		cancel()
	})
}

func TestProgramWatch(t *testing.T) {
	type Config struct {
		Addr    string `toml:"addr" flag:"addr" default:":8080" reload:"restart"`
		Workers int    `toml:"workers" env:"WORKERS" flag:"workers" default:"1"`
		Level   string `toml:"level" default:"info"`
	}
	path := writeFile(t, "app.json", `{"Workers": 2, "Level": "debug"}`)
	program := Program{
		Name: "app", Decode: decodeJSONLoose, Keys: "toml", Env: true,
		Lookup: mapLookup(map[string]string{"APP_CONFIG": path}),
		Output: new(bytes.Buffer),
	}
	live, err := program.Watch[Config]([]string{"-addr", ":9090"})
	if err != nil {
		t.Fatal(err)
	}
	if got := *live.Get(); got != (Config{":9090", 2, "debug"}) {
		t.Fatalf("first load = %+v", got)
	}
	if len(live.triggers) != 1 {
		t.Fatalf("Program.Watch has %d triggers, want the file's Poll", len(live.triggers))
	}

	rewrite(t, path, `{"Workers": 3, "Level": "warn", "Addr": ":7070"}`)
	if err := live.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := *live.Get(); got != (Config{":9090", 3, "warn"}) {
		t.Fatalf("after reload = %+v; the flag must keep overriding the file", got)
	}

	rewrite(t, path, `{"Workers": "x"}`)
	if err := live.Reload(); err == nil {
		t.Fatal("Reload accepted an invalid file")
	}

	type Required struct {
		URL string `toml:"url" env:"URL" required:"true"`
	}
	program.Lookup = mapLookup(nil)
	_, err = program.Watch[Required](nil)
	fe, ok := errors.AsType[*FieldError](err)
	if !ok || fe.Key != "url" || !strings.Contains(err.Error(), "set APP_URL") {
		t.Fatalf("Program.Watch error = %v, want a keyed error with a hint", err)
	}
	if _, err := program.Watch[Config]([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h = %v, want flag.ErrHelp", err)
	}
}

// decodeJSONLoose decodes JSON into the struct's Go field names.
func decodeJSONLoose(data []byte, v any) error { return decodeJSON(data, v) }

func TestFlagsReplay(t *testing.T) {
	type Config struct {
		Workers int    `flag:"workers" default:"1"`
		Name    string `env:"NAME" flag:"name"`
	}
	fs := newFlagSet()
	flags := Flags(fs, []string{"-workers", "4"})
	env := map[string]string{"NAME": "a"}
	for i, want := range []Config{{4, "a"}, {4, "b"}} {
		env["NAME"] = want.Name
		got, err := Load[Config](Lookup("", mapLookup(env)), flags)
		if err != nil || got != want {
			t.Fatalf("load %d = %+v, %v; want %+v", i, got, err, want)
		}
	}
	if _, err := Load[struct{ N int }](flags); err == nil || !strings.Contains(err.Error(), "run again for") {
		t.Fatalf("a replayed Flags source on another struct = %v, want an error", err)
	}
}

func TestFieldsRestart(t *testing.T) {
	var restart []string
	for f := range Fields[liveConfig]() {
		if f.Restart {
			restart = append(restart, f.Path)
		}
	}
	if want := []string{"Server.Addr", "Debug", "TLS.Cert", "TLS.Key"}; !slices.Equal(restart, want) {
		t.Fatalf("restart fields = %q, want %q", restart, want)
	}
}

func TestRestartNoticeTransitions(t *testing.T) {
	path := writeFile(t, "app.json", `{"server":{"addr":"a"}}`)
	live, err := Watch[liveConfig](Reload{Sources: []Source{File(path, decodeJSON)}})
	if err != nil {
		t.Fatal(err)
	}
	var rec recorder
	rec.attach(live)
	for i, addr := range []string{"b", "b", "c", "a", "c"} {
		rewrite(t, path, `{"server":{"addr":"`+addr+`"}}`)
		if err := live.Reload(); err != nil {
			t.Fatal(err)
		}
		if len(rec.errs) != []int{1, 1, 2, 2, 3}[i] {
			t.Fatalf("step %d: %v", i, rec.errs)
		}
	}
}

// Without a debounce, a notification still pending when ctx ends does not
// reload either.
func TestLiveRunStopsAfterCancel(t *testing.T) {
	for range 50 {
		ctx, cancel := context.WithCancel(t.Context())
		var notify func()
		loads := 0
		live, err := Watch[struct{ Name string }](Reload{
			Sources: []Source{func(any) error {
				if loads++; loads == 2 {
					notify()
					cancel()
				}
				return nil
			}},
			Triggers: []Trigger{func(ctx context.Context, n func()) error {
				notify = n
				n()
				<-ctx.Done()
				return nil
			}},
			Debounce: -1,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := live.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if loads != 2 {
			t.Fatalf("%d reloads, want 1", loads-1)
		}
	}
}
