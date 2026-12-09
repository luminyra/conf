//go:build integration

package consul

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/luminyra/conf"
)

func TestConsulIntegration(t *testing.T) {
	addr := os.Getenv("CONSUL_HTTP_ADDR")
	if addr == "" {
		t.Fatal("set CONSUL_HTTP_ADDR or run make integration")
	}
	req, err := http.NewRequestWithContext(t.Context(), "PUT", addr+"/v1/kv/shop/orders", strings.NewReader(`{"workers":7}`))
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 200 {
		t.Fatal(r.Status)
	}
	value, err := conf.Load[settings](KV(KVConfig{Addr: addr, Key: "shop/orders"}, json.Unmarshal))
	if err != nil || value.Workers != 7 {
		t.Fatalf("Load = %+v, %v", value, err)
	}
}
