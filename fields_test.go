package conf

import (
	"bytes"
	"context"
	"log/slog"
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
