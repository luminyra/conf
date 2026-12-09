package consul_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/luminyra/conf"
	"github.com/luminyra/conf/consul"
)

func ExampleKV() {
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"workers":4}`)
	}))
	defer agent.Close()

	type Settings struct {
		Workers int `json:"workers" default:"1"`
	}
	cfg, err := conf.Load[Settings](
		consul.KV(consul.KVConfig{Addr: agent.URL, Key: "shop/orders.json"}, json.Unmarshal),
	)
	if err != nil {
		panic(err)
	}
	fmt.Println(cfg.Workers)
	// Output: 4
}
