package consul

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luminyra/conf"
	"github.com/luminyra/veto"
)

type settings struct {
	Workers int `json:"workers" default:"2"`
}

func TestKV(t *testing.T) {
	for _, tc := range []struct {
		name              string
		status            int
		body              string
		optional, wantErr bool
		workers           int
	}{
		{"read", 200, `{"workers":3}`, false, false, 3},
		{"optional missing", 404, "", true, false, 2},
		{"required missing", 404, "", false, true, 2},
		{"forbidden", 403, "private-token", true, true, 2},
		{"invalid document", 200, "private-token", false, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/v1/kv/shop/orders" || !r.URL.Query().Has("raw") || r.Header.Get("X-Consul-Token") != "private-token" {
					t.Errorf("unexpected request %s", r.URL)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer s.Close()
			cfg := KVConfig{Addr: s.URL, Key: "shop/orders", Optional: tc.optional, Token: "private-token"}
			got, err := conf.Load[settings](KV(cfg, json.Unmarshal))
			if got.Workers != tc.workers || (err != nil) != tc.wantErr || calls != 1 {
				t.Fatalf("Load = %+v, %v, calls %d", got, err, calls)
			}
			if err != nil && (!strings.Contains(err.Error(), cfg.Key) || strings.Contains(err.Error(), cfg.Token)) {
				t.Fatal(err)
			}
		})
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type badReader struct{}

var errReset = errors.New("connection reset")

func (badReader) Read([]byte) (int, error) { return 0, errReset }

func TestKVOptionsAndFailures(t *testing.T) {
	for _, cfg := range []KVConfig{{}, {Key: "orders", Addr: "://bad"}, {Key: "orders", Addr: "http://user:secret@host"}} {
		if _, err := conf.Load[settings](KV(cfg, json.Unmarshal)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
	}
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "127.0.0.1:8500" {
			t.Fatal(r.URL.Host)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(badReader{})}, nil
	})}
	if _, err := conf.Load[settings](KV(KVConfig{Key: "orders", Client: client}, json.Unmarshal)); !errors.Is(err, errReset) {
		t.Fatal(err)
	}
}

func TestKVWrapsCause(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"workers":"many"}`)
	}))
	defer s.Close()
	_, err := conf.Load[settings](KV(KVConfig{Addr: s.URL, Key: "orders", Token: "private-token"}, json.Unmarshal))
	fe, ok := errors.AsType[*conf.FieldError](err)
	if _, isType := errors.AsType[*json.UnmarshalTypeError](err); !ok || fe.Source != "consul" || !isType ||
		!strings.Contains(err.Error(), `key "orders": could not decode value: json: cannot unmarshal`) || strings.Contains(err.Error(), "private-token") {
		t.Fatal(err)
	}

	// A refused connection is a *net.OpError, not just "request failed".
	s.Close()
	_, err = conf.Load[settings](KV(KVConfig{Addr: s.URL, Key: "orders", Token: "private-token"}, json.Unmarshal))
	if _, ok := errors.AsType[*net.OpError](err); !ok || strings.Contains(err.Error(), "private-token") {
		t.Fatal(err)
	}
}

func TestKVTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		_, err := conf.Load[settings](KV(KVConfig{Key: "orders", Client: client}, json.Unmarshal))
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 5*time.Second {
			t.Fatalf("read took %s: %v", time.Since(start), err)
		}
	})
}

func TestKVRefusesRedirect(t *testing.T) {
	dst := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("forwarded ACL token") }))
	defer dst.Close()
	src := httptest.NewServer(http.RedirectHandler(dst.URL, 302))
	defer src.Close()
	_, err := conf.Load[settings](KV(KVConfig{Addr: src.URL, Key: "orders", Token: "secret"}, json.Unmarshal))
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatal(err)
	}
}

func TestKVConfigTags(t *testing.T) {
	type bootstrap struct {
		Consul KVConfig `json:"consul" env:"CONSUL"`
	}
	env := map[string]string{
		"APP_CONSUL_ADDR": "https://consul:8501", "APP_CONSUL_KEY": "orders/config.json",
		"APP_CONSUL_TOKEN": "private-token", "APP_CONSUL_OPTIONAL": "true",
	}
	got, err := conf.Load[bootstrap](conf.Lookup("APP", func(k string) (string, bool) { v, ok := env[k]; return v, ok }))
	want := KVConfig{Addr: "https://consul:8501", Key: "orders/config.json", Token: "private-token", Timeout: 5 * time.Second, Optional: true}
	if err != nil || got.Consul != want {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	var names []string
	for f := range conf.Fields[bootstrap]() {
		names = append(names, f.Env)
		if f.Secret != (f.Env == "CONSUL_TOKEN") {
			t.Errorf("%s: secret = %v", f.Env, f.Secret)
		}
	}
	if want := "CONSUL_ADDR CONSUL_KEY CONSUL_TOKEN CONSUL_TIMEOUT CONSUL_OPTIONAL"; strings.Join(names, " ") != want {
		t.Fatalf("variables = %v", names)
	}
	if v := conf.Redact(got).String(); strings.Contains(v, "private-token") {
		t.Fatalf("token logged: %s", v)
	}
}

func TestKVConfigValidate(t *testing.T) {
	if err := (KVConfig{Key: "k"}).Validate(); err != nil {
		t.Fatal(err)
	}
	type bootstrap struct {
		Consul KVConfig `json:"consul"`
	}
	_, err := conf.Program{Name: "app", Keys: "json", Output: io.Discard}.Load[bootstrap](nil)
	var got []string
	for _, e := range err.(interface{ Unwrap() []error }).Unwrap() {
		got = append(got, e.Error())
	}
	if want := []string{"conf: consul.key (required): missing value"}; !slices.Equal(got, want) {
		t.Fatalf("errors = %q", got)
	}
	for _, cfg := range []KVConfig{{Key: "k", Addr: "ftp://host"}, {Key: "k", Addr: "http://u:p@host"}, {Key: "k", Addr: "http://host/?dc=a"}, {Key: "k", Addr: "http://host/#a"}, {Key: "k", Timeout: -time.Second}} {
		err := cfg.Validate()
		fe, ok := errors.AsType[*veto.Error](err)
		if !ok || len(fe.Violations) != 1 || (fe.Violations[0].Field == "timeout") != (cfg.Timeout < 0) || strings.Contains(fmt.Sprint(err), "u:p") {
			t.Errorf("%+v: %v", cfg, err)
		}
		if _, err := conf.Load[settings](KV(cfg, json.Unmarshal)); err == nil {
			t.Errorf("%+v: KV accepted it", cfg)
		}
	}
	t.Setenv("APP_CONSUL_ADDR", "://")
	t.Setenv("APP_CONSUL_TIMEOUT", "-1ns")
	_, err = conf.Load[struct {
		Consul KVConfig `env:"CONSUL"`
	}](conf.Env("APP"), func(v any) error { return nil })
	if got, want := err.Error(), "conf: Consul.Key (required): missing value\nconf: Consul.addr (validate): "+invalidAddr+"\nconf: Consul.timeout (validate): must be at least 0s"; got != want {
		t.Fatalf("Load = %q", got)
	}
}

func TestKVRejectsOversizedValue(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat(" ", maxValue+1)))
	}))
	defer s.Close()
	_, err := conf.Load[settings](KV(KVConfig{Addr: s.URL, Key: "orders"}, json.Unmarshal))
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatal(err)
	}
}
