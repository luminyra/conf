package stored_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luminyra/conf/stored"
)

// sealer stands in for a keyring: it binds the text to ad and hides it.
type sealer struct{ key string }

func (s sealer) SealString(plain, ad string) string {
	return s.key + ":" + base64.StdEncoding.EncodeToString([]byte(ad+"\n"+plain))
}

func (s sealer) OpenString(sealed, ad string) (string, error) {
	text, _ := strings.CutPrefix(sealed, s.key+":")
	raw, err := base64.StdEncoding.DecodeString(text)
	plain, ok := strings.CutPrefix(string(raw), ad+"\n")
	if err != nil || !ok {
		return "", errors.New("no")
	}
	return plain, nil
}

type level int

func (l *level) UnmarshalText(b []byte) error {
	if string(b) != "high" {
		return errors.New("bad " + string(b))
	}
	*l = 1
	return nil
}

func (l level) MarshalText() ([]byte, error) { return []byte("high"), nil }

type provider struct {
	KeyID string `toml:"key_id"`
	Key   string `toml:"key" secret:"true"`
}

type Common struct {
	Endpoint string `toml:"endpoint"`
}

type robot struct {
	URL    string `toml:"url" secret:"true"`
	Secret string `toml:"secret" secret:"true"`
}

type group struct {
	Common
	Level   level            `toml:"level"`
	Timeout time.Duration    `toml:"timeout,omitempty"`
	Count   int              `toml:"count"`
	ID      int64            `toml:"id"`
	On      bool             `toml:"on"`
	Tags    []string         `toml:"tags"`
	One     *provider        `toml:"one"`
	Two     *provider        `toml:"two"`
	Within  provider         `toml:"within"`
	Groups  map[string]robot `toml:"groups"`
	Skipped chan int         `toml:"-"`
	Untold  chan int
}

var full = map[string]string{
	"endpoint": "https://x", "level": "high", "timeout": "1m0s", "count": "3", "id": "9000000000", "on": "true", "tags": "a, b", "one.key_id": "1", "one.key": "k1",
	"within.key": "k2", "groups.on.call.url": "u", "groups.ops.url": "v", "groups.ops.secret": "s",
}

func TestShape(t *testing.T) {
	var g group
	if err := stored.Fill(&g, full); err != nil {
		t.Fatal(err)
	}
	want := group{
		Common: Common{"https://x"}, Level: 1, Timeout: time.Minute, Count: 3, ID: 9000000000, On: true, Tags: []string{"a", "b"},
		One: &provider{KeyID: "1", Key: "k1"}, Within: provider{Key: "k2"}, Groups: map[string]robot{"on.call": {URL: "u"}, "ops": {"v", "s"}},
	}
	if !reflect.DeepEqual(g, want) {
		t.Errorf("filled: %+v", g)
	}
	plain, secrets := stored.Flatten(&g)
	if len(secrets) != 5 || secrets["one.key"] != "k1" || plain["one.key"] != "" {
		t.Errorf("secrets: %v", secrets)
	}
	maps.Copy(plain, secrets)
	if !maps.Equal(plain, full) {
		t.Errorf("flat: %v", plain)
	}

	shape := stored.ShapeOf[group]()
	var names []string
	for x := range shape.All() {
		names = append(names, x.Name)
	}
	if got := strings.Join(names, " "); got != "count endpoint groups.*.secret groups.*.url id level on one.key one.key_id tags timeout two.key two.key_id within.key within.key_id" {
		t.Errorf("names: %s", got)
	}
	for name, want := range map[string]stored.Setting{
		"one.key":            {Name: "one.key", Secret: true},
		"count":              {Name: "count"},
		"groups.on.call.url": {Name: "groups.*.url", Entry: "on.call", Secret: true},
	} {
		x, ok := shape.Find(name)
		if !ok || x.Name != want.Name || x.Entry != want.Entry || x.Secret != want.Secret {
			t.Errorf("%s: %+v %v", name, x, ok)
		}
	}
	for _, name := range []string{"", "one", "one.x", "groups", "groups.url", "groups..url", "groups.*.url", "groups.O P.url", "groups.ops", "groups.ops.x", "Untold", "-"} {
		if x, ok := shape.Find(name); ok {
			t.Errorf("%q: %+v", name, x)
		}
	}
}

func TestFillErrors(t *testing.T) {
	for name, value := range map[string]string{
		"x": "topsecret", "level": "topsecret", "timeout": "topsecret", "count": "topsecret", "id": "1e99", "on": "topsecret", "groups.ops.x": "topsecret",
	} {
		var g group
		err := stored.Fill(&g, map[string]string{name: value})
		e, ok := errors.AsType[*stored.Error](err)
		if !ok || e.Setting != name || !strings.HasSuffix(e.Message, ".") || strings.Contains(err.Error(), "topsecret") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := stored.Fill(&group{}, map[string]string{"timeout": "-1s"}); err == nil {
		t.Error("a negative duration")
	}
	for _, to := range []any{group{}, (*group)(nil), new(int)} {
		if err := stored.Fill(to, nil); err == nil {
			t.Errorf("filled a %T", to)
		}
	}
	for name, f := range map[string]func(){
		"no struct": func() { stored.ShapeOf[int]() },
		"nil":       func() { stored.ShapeFor(nil) },
		"a field": func() {
			stored.ShapeOf[struct {
				F func() `toml:"f"`
			}]()
		},
		"twice": func() {
			stored.ShapeOf[struct {
				A string `toml:"a"`
				B string `toml:"a"`
			}]()
		},
		"a map in a map": func() {
			stored.ShapeOf[struct {
				M map[string]struct {
					N map[string]provider `toml:"n"`
				} `toml:"m"`
			}]()
		},
		"binding": func() { stored.Binding("a\x00b") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}

func TestValues(t *testing.T) {
	s, binding := sealer{"1"}, stored.Binding("mail", "shop", "1")
	v, err := stored.Seal(s, binding, map[string]string{"endpoint": "https://x"}, map[string]string{"one.key": "0123456789abcdefg"})
	if err != nil || strings.Contains(v.Sealed, "0123456789") || v.Hints["one.key"] != "••••defg" {
		t.Fatalf("%+v %v", v, err)
	}
	if all, err := v.Open(s, binding); err != nil || len(all) != 2 || all["one.key"] != "0123456789abcdefg" {
		t.Errorf("%v %v", all, err)
	}
	for _, x := range []struct {
		s       sealer
		binding string
	}{{sealer{"2"}, binding}, {s, stored.Binding("mail", "shop", "2")}} {
		if _, err := v.Open(x.s, x.binding); err != stored.ErrSealed { //nolint:errorlint // it wraps nothing.
			t.Error(err)
		}
	}
	bad := stored.Values{Sealed: s.SealString("topsecret", binding)}
	if _, err := bad.Secrets(s, binding); err == nil || strings.Contains(err.Error(), "topsecret") {
		t.Error(err)
	}
	if v, err := stored.Seal(s, binding, nil, nil); err != nil || v.Sealed != "" || v.Plain == nil {
		t.Errorf("%+v %v", v, err)
	} else if all, err := v.Open(s, binding); err != nil || len(all) != 0 {
		t.Error(all, err)
	}
}

func TestChange(t *testing.T) {
	s, binding, shape := sealer{"1"}, stored.Binding("x"), stored.ShapeOf[group]()
	sentTo := func(secret string) []string {
		if secret == "one.key" {
			return []string{"endpoint"}
		}
		return nil
	}
	old, err := stored.Seal(s, binding, map[string]string{"endpoint": "https://x", "count": "1"}, map[string]string{"one.key": "k", "groups.ops.url": "u"})
	if err != nil {
		t.Fatal(err)
	}
	plain := func(change ...string) map[string]string {
		out := maps.Clone(old.Plain)
		for i := 0; i < len(change); i += 2 {
			out[change[i]] = change[i+1]
		}
		return out
	}
	all := []string{"one.key", "groups.ops.url"}
	for name, x := range map[string]struct {
		c    stored.Change
		want string
	}{
		"nothing":     {stored.Change{Plain: plain("count", " 1 ", "tags", " "), Keep: all}, ""},
		"a value":     {stored.Change{Plain: plain("count", "2", "tags", "a"), Keep: all}, "count tags"},
		"one less":    {stored.Change{Plain: plain("count", ""), Keep: all[:1]}, "count groups.ops.url"},
		"a secret":    {stored.Change{Plain: plain(), Secrets: map[string]string{"one.key": "k"}, Keep: all}, "one.key"},
		"another way": {stored.Change{Plain: plain("endpoint", "https://y"), Secrets: map[string]string{"one.key": "k2"}, Keep: all}, "endpoint one.key"},
	} {
		a, err := x.c.Apply(old, s, binding, shape, sentTo)
		if err != nil || strings.Join(a.Changed, " ") != x.want {
			t.Errorf("%s: %+v %v", name, a, err)
		}
		if a.Secrets["one.key"] == "" || slices.Contains(slices.Collect(maps.Values(a.Plain)), "") {
			t.Errorf("%s: %+v", name, a)
		}
	}
	for name, x := range map[string]struct {
		c     stored.Change
		field string
	}{
		"unknown":        {stored.Change{Plain: map[string]string{"x": "topsecret"}}, "x"},
		"in the open":    {stored.Change{Plain: map[string]string{"one.key": "topsecret"}}, "one.key"},
		"no secret":      {stored.Change{Secrets: map[string]string{"count": "topsecret"}}, "count"},
		"NUL":            {stored.Change{Plain: map[string]string{"endpoint": "topsecret\x00x"}}, "endpoint"},
		"no text":        {stored.Change{Plain: map[string]string{"endpoint": "topsecret\xff"}}, "endpoint"},
		"not there":      {stored.Change{Keep: []string{"two.key"}}, "two.key"},
		"another server": {stored.Change{Plain: map[string]string{"endpoint": "https://topsecret"}, Keep: all}, "one.key"},
	} {
		_, err := x.c.Apply(old, s, binding, shape, sentTo)
		e, ok := errors.AsType[*stored.Error](err)
		if !ok || e.Setting != x.field || strings.Contains(err.Error(), "topsecret") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := (stored.Change{Keep: all}).Apply(old, sealer{"2"}, binding, shape, nil); !errors.Is(err, stored.ErrSealed) {
		t.Error(err)
	}
	if a, err := (stored.Change{Secrets: map[string]string{"one.key": "n"}}).Apply(old, sealer{"2"}, binding, shape, nil); err != nil || strings.Join(a.Changed, " ") != "count endpoint groups.ops.url one.key" {
		t.Errorf("with a lost key: %+v %v", a, err)
	}
}

// The secrets open only beside the settings that they were sealed with: who can
// only write to the database cannot have them sent elsewhere.
func TestBoundToSettings(t *testing.T) {
	s, binding := sealer{"1"}, stored.Binding("mail", "shop", "1")
	plain := map[string]string{"addr": "smtp.example.com:587", "from": "a@example.com"}
	v, err := stored.Seal(s, binding, plain, map[string]string{"password": "topsecret"})
	if err != nil {
		t.Fatal(err)
	}
	open := func(plain map[string]string) error {
		_, err := stored.Values{Plain: plain, Sealed: v.Sealed}.Open(s, binding)
		return err
	}
	for name, plain := range map[string]map[string]string{
		"another server": {"addr": "smtp.evil.example:587", "from": "a@example.com"},
		"one less":       {"addr": "smtp.example.com:587"},
		"one more":       {"addr": "smtp.example.com:587", "from": "a@example.com", "security": "none"},
		"values swapped": {"from": "smtp.example.com:587", "addr": "a@example.com"},
		"run together":   {"addr": "smtp.example.com:5874:from13:a@example.com"},
		"none":           nil,
	} {
		if err := open(plain); !errors.Is(err, stored.ErrSealed) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// What is no change of a setting does not count, and nor does what a
	// program knows and the row does not have: a later version may have more
	// settings, and other defaults.
	if err := open(map[string]string{"from": " a@example.com ", "addr": "smtp.example.com:587", "local_name": "", "timeout": " "}); err != nil {
		t.Error(err)
	}

	// With another rule, what services have stored would not open any more.
	const want = "mail\x00shop\x001\x00settings\x002262935597b7b8878c39bc7e61076ec75f9eed2427ccbd03773f0daee40b9362"
	if _, err := s.OpenString(v.Sealed, want); err != nil {
		raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(v.Sealed, "1:"))
		t.Errorf("bound to %q", raw)
	}
}

type resealer struct {
	sealer
	old sealer
}

func (r resealer) ResealStringStrict(sealed, ad string) (string, bool, error) {
	if _, err := r.OpenString(sealed, ad); err == nil {
		return sealed, false, nil
	}
	plain, err := r.old.OpenString(sealed, ad)
	if err != nil {
		return "", false, err
	}
	return r.SealString(plain, ad), true, nil
}

func TestReseal(t *testing.T) {
	keys, binding := resealer{sealer{"2"}, sealer{"1"}}, stored.Binding("mail", "shop", "1")
	v, err := stored.Seal(keys.old, binding, map[string]string{"addr": "a"}, map[string]string{"password": "topsecret"})
	if err != nil {
		t.Fatal(err)
	}
	next, changed, err := v.Reseal(keys, binding)
	if err != nil || !changed {
		t.Fatal(changed, err)
	}
	v.Sealed = next
	if all, err := v.Open(keys.sealer, binding); err != nil || all["password"] != "topsecret" {
		t.Error(all, err)
	}
	if again, changed, err := v.Reseal(keys, binding); err != nil || changed || again != next {
		t.Error("sealed twice", changed, err)
	}
	v.Plain["addr"] = "b"
	if text, _, err := v.Reseal(keys, binding); !errors.Is(err, stored.ErrSealed) || text != "" {
		t.Error("sealed beside other settings", err)
	}
	if text, changed, err := (stored.Values{}).Reseal(keys, binding); text != "" || changed || err != nil {
		t.Error("nothing to seal", text, changed, err)
	}
}

func TestLists(t *testing.T) {
	type words struct {
		Words []string `toml:"words"`
	}
	for _, list := range [][]string{{"a, b", "c"}, {`"quoted"`, `in "the" middle`}, {" spaces ", ""}, {"a,b"}, {",", `\`, `",`}, {"密, 码"}} {
		plain, _ := stored.Flatten(words{list})
		var got words
		if err := stored.Fill(&got, plain); err != nil || !slices.Equal(got.Words, list) {
			t.Errorf("%q as %q: %q, %v", list, plain["words"], got.Words, err)
		}
	}
	for text, want := range map[string][]string{"a,b , ,c,": {"a", "b", "c"}, "": {}, ` "x, y" ,z`: {"x, y", "z"}, `"x",`: {"x"}} {
		var got words
		if err := stored.Fill(&got, map[string]string{"words": text}); err != nil || !slices.Equal(got.Words, want) {
			t.Errorf("%q: %q, %v", text, got.Words, err)
		}
	}
	for _, text := range []string{`"topsecret`, `"topsecret" x, y`} {
		if err := stored.Fill(&words{}, map[string]string{"words": text}); err == nil || strings.Contains(err.Error(), "topsecret") {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestHint(t *testing.T) {
	for secret, want := range map[string]string{
		"short": "••••", "0123456789abcdef": "••••cdef", "0123456789abc密": "••••", "-----BEGIN KEY-----\nabc\n": "••••", `{"private_key":"0123"}`: "••••",
		"https://example.com/robot?key=0123456789abcdef": "https://example.com/••••cdef", "http://a.b/x": "http://a.b/••••", "https://u:p@example.com/0123456789abcdef": "https://example.com/••••cdef",
		"https://hooks.example.com/k3y9": "https://hooks.example.com/••••", "https://example.com/?t=4821": "https://example.com/••••", "https://example.com/hook/of/ops?token=k3y9": "https://example.com/••••",
		"https://example.com/a-long-enough-one/#4821": "https://example.com/••••", "https://long-name.of.a.host.example.com": "https://long-name.of.a.host.example.com/••••", "https://exa mple.com/0123456789abcdef": "••••", "other://host/0123456789abcdef": "••••",
	} {
		if got := stored.Hint(secret); got != want {
			t.Errorf("%q: %q, want %q", secret, got, want)
		}
	}
}

func TestFollower(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			revision atomic.Int64
			broken   atomic.Bool
			loads    atomic.Int64
			log      lockedBuffer
		)
		down := errors.New("down")
		f := &stored.Follower[int64]{
			Revision: func(ctx context.Context) (int64, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("no deadline")
				}
				return revision.Load(), nil
			},
			Load: func(_ context.Context, old *int64) (*int64, error) {
				if (old == nil) != (loads.Load() == 0) {
					t.Errorf("load %d is given %v", loads.Load(), old)
				}
				if broken.Load() {
					return nil, down
				}
				loads.Add(1)
				return new(revision.Load() * 10), nil
			},
			Logger: slog.New(slog.NewTextHandler(&log, nil)),
		}
		if _, ok := f.InUse(); ok || f.Get() != nil {
			t.Error("settings from nowhere")
		}
		broken.Store(true)
		if err := f.Refresh(t.Context()); !errors.Is(err, down) || f.Get() != nil {
			t.Error(err)
		}
		broken.Store(false)
		for range 2 {
			if err := f.Refresh(t.Context()); err != nil || *f.Get() != 0 || loads.Load() != 1 {
				t.Errorf("%v, loaded %d times", err, loads.Load())
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- f.Run(ctx) }()
		revision.Store(1)
		time.Sleep(1500 * time.Millisecond)
		if n, ok := f.InUse(); *f.Get() != 10 || n != 1 || !ok {
			t.Errorf("not followed: %d", *f.Get())
		}
		broken.Store(true)
		revision.Store(2)
		time.Sleep(5 * time.Second)
		if *f.Get() != 10 || strings.Count(log.String(), "cannot be read") != 1 {
			t.Errorf("%d in use: %s", *f.Get(), &log)
		}
		broken.Store(false)
		gone, leave := context.WithCancel(t.Context())
		leave()
		f.Changed(gone)
		if *f.Get() != 20 || !strings.Contains(log.String(), "can be read again") {
			t.Errorf("%d in use: %s", *f.Get(), &log)
		}
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func TestFollowerRevision(t *testing.T) {
	down := errors.New("down")
	f := &stored.Follower[int]{
		Revision: func(context.Context) (int64, error) { return 0, down }, Every: time.Hour, Timeout: time.Second,
		Load: func(context.Context, *int) (*int, error) { t.Error("loaded"); return nil, nil },
	}
	if err := f.Refresh(t.Context()); !errors.Is(err, down) {
		t.Error(err)
	}
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
