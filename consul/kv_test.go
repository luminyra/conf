package consul

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luminyra/conf"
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

func (badReader) Read([]byte) (int, error) { return 0, errors.New("secret") }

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
	if _, err := conf.Load[settings](KV(KVConfig{Key: "orders", Client: client}, json.Unmarshal)); err == nil || strings.Contains(err.Error(), "secret") {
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
		if err == nil || time.Since(start) != 5*time.Second {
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
