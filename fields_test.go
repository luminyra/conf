package conf

import (
	"bytes"
	"context"
	"log/slog"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

type serverConfig struct {
	Addr    string        `env:"ADDR" flag:"addr" default:":8080" usage:"listen address"`
	Timeout time.Duration `env:"TIMEOUT" default:"5s"`
}

type common struct {
	Debug bool `env:"DEBUG"`
}

// tag is an unexported non-struct type, embedded to check it is skipped.
type tag string

type fieldsConfig struct {
	common
	tag
	Server   serverConfig
	Password string `env:"PASSWORD" required:"true" secret:"true"`
	Note     string `usage:"free text"`
	Plain    string
	Skip     string `env:"-"`
	hidden   string `env:"HIDDEN"`
}

func TestFields(t *testing.T) {
	got := slices.Collect(Fields[fieldsConfig]())
	want := []Field{
		{Path: "Debug", Type: "bool", Env: "DEBUG"},
		{Path: "Server.Addr", Type: "string", Env: "ADDR", Flag: "addr", Default: ":8080", Usage: "listen address"},
		{Path: "Server.Timeout", Type: "time.Duration", Env: "TIMEOUT", Default: "5s"},
		{Path: "Password", Type: "string", Env: "PASSWORD", Required: true, Secret: true},
		{Path: "Note", Type: "string", Usage: "free text"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestFieldsStopsAndNonStruct(t *testing.T) {
	n := 0
	for range Fields[fieldsConfig]() {
		n++
		break
	}
	if n != 1 {
		t.Errorf("iterated %d times after break", n)
	}
	if got := slices.Collect(Fields[string]()); len(got) != 0 {
		t.Errorf("Fields[string]() = %v", got)
	}
}

// counted counts the calls of its String method.
type counted struct{ n *int }

func (c counted) String() string { *c.n++; return "counted" }

type logged struct{}

func (logged) LogValue() slog.Value { return slog.StringValue("logged") }

type ptrStringer struct{ v string }

func (p *ptrStringer) String() string { return "ptr:" + p.v }

type redactConfig struct {
	common
	tag
	Server   serverConfig
	Password string            `secret:"true"`
	Empty    string            `secret:"true"`
	Keys     map[string]string `secret:"true"`
	Level    slog.Level
	Log      logged
	Ptr      ptrStringer
	Port     *int
	NoPort   *int
	PLevel   *slog.Level
	Nested   *serverConfig
	Tags     []string
	Hidden   common `secret:"true"`
	private  string
}

func logText(t *testing.T, args ...any) string {
	t.Helper()
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
				return slog.Attr{}
			}
			return a
		},
	})).Info("cfg", args...)
	return strings.TrimSpace(buf.String())
}

func TestRedact(t *testing.T) {
	port, level := 8, slog.LevelError
	cfg := redactConfig{
		tag:      "hidden",
		PLevel:   &level,
		Debug:    true,
		Server:   serverConfig{Addr: ":1", Timeout: time.Second},
		Password: "hunter2",
		Keys:     map[string]string{"a": "b"},
		Level:    slog.LevelWarn,
		Ptr:      ptrStringer{"p"},
		Port:     &port,
		Nested:   &serverConfig{Addr: ":2"},
		Tags:     []string{"a", "b"},
		Hidden:   common{Debug: true},
		private:  "x",
	}
	got := logText(t, "c", Redact(&cfg))
	want := `msg=cfg c.Debug=true c.Server.Addr=:1 c.Server.Timeout=1s c.Password=*** c.Empty="" c.Keys=*** ` +
		`c.Level=WARN c.Log=logged c.Ptr=ptr:p c.Port=8 c.NoPort=<nil> c.PLevel=ERROR c.Nested.Addr=:2 c.Nested.Timeout=0s ` +
		`c.Tags="[a b]" c.Hidden=***`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if strings.Contains(got, "hunter2") || strings.Contains(got, "private") {
		t.Error("secret or unexported field leaked")
	}
}

func TestRedactSnapshotAndNil(t *testing.T) {
	cfg := &serverConfig{Addr: ":1"}
	v := Redact(cfg)
	cfg.Addr = ":2"
	if got := logText(t, "c", v); got != "msg=cfg c.Addr=:1 c.Timeout=0s" {
		t.Errorf("got %s", got)
	}
	if got := logText(t, "c", Redact((*serverConfig)(nil))); got != "msg=cfg" {
		t.Errorf("nil pointer: got %s", got)
	}
	if got := logText(t, "c", Redact(serverConfig{Addr: ":3"})); got != "msg=cfg c.Addr=:3 c.Timeout=0s" {
		t.Errorf("value: got %s", got)
	}
	if got := logText(t, "c", Redact(42)); got != "msg=cfg c=42" {
		t.Errorf("non-struct: got %s", got)
	}
}

func TestRedactLazy(t *testing.T) {
	n := 0
	type config struct{ C counted }
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger.Debug("cfg", "c", Redact(config{counted{&n}}))
	if n != 0 {
		t.Errorf("filtered record formatted the config %d times", n)
	}
	logger.Info("cfg", "c", Redact(config{counted{&n}}))
	if n != 1 {
		t.Errorf("written record formatted the config %d times, want 1", n)
	}
	if !logger.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("unexpected level")
	}
}

type client struct {
	ID     string
	Secret string `json:"client_secret" secret:"true"`
}

// list is a recursive type, to check that the walks over types end.
type list []list

func TestRedactCollections(t *testing.T) {
	cfg := struct {
		Clients  []client
		Ptrs     []*client
		Fixed    [1]client
		ByName   map[string]client
		Nested   map[string][]client
		Any      any
		Anys     []any
		Lists    list
		Scalars  []any
		Grid     [][]int
		Times    []time.Duration
		None     []client
		Counters map[int]int
	}{
		Clients:  []client{{"a", "TOPSECRET1"}, {"b", ""}},
		Ptrs:     []*client{{"c", "TOPSECRET2"}, nil},
		Fixed:    [1]client{{"d", "TOPSECRET3"}},
		ByName:   map[string]client{"y": {"y", "TOPSECRET4"}, "x": {"x", "TOPSECRET5"}},
		Nested:   map[string][]client{"n": {{"n", "TOPSECRET6"}}},
		Any:      &client{"e", "TOPSECRET7"},
		Anys:     []any{1, client{"f", "TOPSECRET8"}, nil},
		Lists:    list{{}},
		Scalars:  []any{"a", []int{1}, nil},
		Grid:     [][]int{{1, 2}},
		Times:    []time.Duration{time.Second},
		None:     []client{},
		Counters: map[int]int{1: 2},
	}
	got := logText(t, "c", Redact(cfg))
	want := `msg=cfg c.Clients.0.ID=a c.Clients.0.Secret=*** c.Clients.1.ID=b c.Clients.1.Secret="" ` +
		`c.Ptrs.0.ID=c c.Ptrs.0.Secret=*** c.Ptrs.1=<nil> c.Fixed.0.ID=d c.Fixed.0.Secret=*** ` +
		`c.ByName.x.ID=x c.ByName.x.Secret=*** c.ByName.y.ID=y c.ByName.y.Secret=*** ` +
		`c.Nested.n.0.ID=n c.Nested.n.0.Secret=*** c.Any.ID=e c.Any.Secret=*** ` +
		`c.Anys.0=1 c.Anys.1.ID=f c.Anys.1.Secret=*** c.Anys.2=<nil> c.Lists=[[]] c.Scalars="[a [1] <nil>]" ` +
		`c.Grid="[[1 2]]" c.Times=[1s] c.None=[] c.Counters=map[1:2]`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if strings.Contains(got, "TOPSECRET") {
		t.Error("secret leaked from a collection")
	}
	got = logText(t, "c", Program{Keys: "json"}.Redact(struct{ Clients []client }{[]client{{"a", "s"}}}))
	if want := "msg=cfg c.Clients.0.ID=a c.Clients.0.client_secret=***"; got != want {
		t.Errorf("Program.Redact: got %s, want %s", got, want)
	}
}

// An address that is not tagged secret still hides its user and password.
func TestRedactAddresses(t *testing.T) {
	u, err := url.Parse("https://me:SECRET@a.example/x")
	if err != nil {
		t.Fatal(err)
	}
	type address string
	cfg := struct {
		URL, Several, Broken, Mail, Path string
		Named                            address
		Parsed                           *url.URL
		List                             []string
		Array                            [2]address
		Map                              map[string]string
		Plain                            []string
	}{
		URL: "nats://me:SECRET@nats:4222", Several: "nats://me:SECRET@a:1,nats://token-SECRET@b:2",
		Broken: "postgres://me:pa/SECRET@db:x/app", Mail: "ada@example.com", Path: "https://a.example/a?token=SECRET&b=SECRET",
		Named: "redis://:SECRET@redis", Parsed: u,
		List: []string{"https://a.example", "https://b.example?k=SECRET"}, Array: [2]address{"https://SECRET@b.example"},
		Map: map[string]string{"a": "https://me:SECRET@c.example"}, Plain: []string{"https://a.example"},
	}
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Info("", slog.Any("c", Redact(cfg)))
	if strings.Contains(log.String(), "SECRET") {
		t.Error(log.String())
	}
	for _, want := range []string{"c.URL=nats://***@nats:4222", "c.Several=nats://***@b:2", "c.Mail=ada@example.com", "c.Path=https://a.example/a?***", "c.Named=redis://***@redis", "https://***@a.example/x", `c.Plain=[https://a.example]`} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("no %s in %s", want, log.String())
		}
	}
}
