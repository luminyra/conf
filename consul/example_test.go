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

// Program reads the Consul entry first, so the file, the environment and the
// flags override it.
func ExampleKV_program() {
	agent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"workers":4,"region":"eu"}`)
	}))
	defer agent.Close()

	type Settings struct {
		Workers int    `json:"workers" flag:"workers" default:"1"`
		Region  string `json:"region"`
	}
	program := conf.Program{
		Name:    "orders",
		Decode:  json.Unmarshal,
		Keys:    "json",
		Sources: []conf.Source{consul.KV(consul.KVConfig{Addr: agent.URL, Key: "orders/config.json"}, json.Unmarshal)},
	}
	cfg, err := program.Load[Settings]([]string{"-workers", "8"})
	if err != nil {
		panic(err)
	}
	fmt.Println(cfg.Workers, cfg.Region)
	// Output: 8 eu
}
