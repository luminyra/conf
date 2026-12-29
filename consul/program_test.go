package consul

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/luminyra/conf"
)

func TestWithKVFromEnvDisabled(t *testing.T) {
	for _, present := range []bool{false, true} {
		p, triggers := WithKVFromEnv(conf.Program{
			Name: "order-api",
			Lookup: func(key string) (string, bool) {
				if key != "ORDER_API_CONSUL_KEY" {
					t.Fatalf("unexpected bootstrap lookup %q", key)
				}
				return "", present
			},
		})
		if p.Sources != nil || triggers != nil {
			t.Fatalf("empty key (present=%t) enabled Consul", present)
		}
	}
}

func TestWithKVFromEnv(t *testing.T) {
	kv := newFakeKV(`{"workers":3}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/kv/orders/config" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		kv.ServeHTTP(w, r)
	}))
	defer srv.Close()
	t.Setenv("ORDER_API_CONSUL_KEY", "orders/config")
	t.Setenv("ORDER_API_CONSUL_ADDR", srv.URL)
	t.Setenv("ORDER_API_CONSUL_TOKEN", "test-token")
	sources := make([]conf.Source, 2)
	sources[0] = func(v any) error {
		v.(*settings).Workers = 1
		return nil
	}
	p, triggers := WithKVFromEnv(conf.Program{
		Name: "order-api", Decode: json.Unmarshal, Output: io.Discard, Sources: sources[:1],
	})
	if len(p.Sources) != 2 || len(triggers) != 1 || sources[1] != nil {
		t.Fatalf("got %d sources, %d triggers, reused backing array: %t", len(p.Sources), len(triggers), sources[1] != nil)
	}
	t.Setenv("ORDER_API_CONSUL_TOKEN", "changed-after-bootstrap")
	if _, err := p.Load[settings]([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("help: %v", err)
	}
	if got, err := p.Load[settings](nil); err != nil || got.Workers != 3 {
		t.Fatalf("load: %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := triggers[0](ctx, cancel); err != nil {
		t.Fatal(err)
	}
	kv.mu.Lock()
	defer kv.mu.Unlock()
	if !slices.Equal(kv.queries, []string{"raw", ""}) || !slices.Equal(kv.tokens, []string{"test-token", "test-token"}) {
		t.Fatalf("startup and change query did not share the entry and token: %q", kv.queries)
	}
}

func TestWithKVFromEnvFileOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "value")
	if err := os.WriteFile(path, []byte("mounted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"SHOP_CONSUL_KEY_FILE": path, "SHOP_VALUE_FILE": path}
	p, triggers := WithKVFromEnv(conf.Program{
		Name: "shop", Env: true, Decode: json.Unmarshal,
		Lookup: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
	})
	if len(p.Sources) != 0 || len(triggers) != 0 {
		t.Fatal("CONSUL_KEY_FILE enabled Consul")
	}
	type config struct {
		Value string `env:"VALUE"`
	}
	if got, err := p.Load[config](nil); err != nil || got.Value != "mounted" {
		t.Fatalf("load: %+v, %v", got, err)
	}
}
