// Command cli prints the effective configuration of the order service.
// Flags override environment variables, which override the struct defaults.
//
//	ORDERS_WORKERS=8 go run ./examples/cli -addr :9090
//	ORDERS_PAYMENT_TIMEOUT=2s go run ./examples/cli -h
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/luminyra/conf"
)

// Config holds the order service settings exposed on the command line.
type Config struct {
	Addr           string        `env:"ADDR" flag:"addr" default:":8080" usage:"listen address"`
	Workers        int           `env:"WORKERS" flag:"workers" default:"4" usage:"number of order workers"`
	PaymentTimeout time.Duration `env:"PAYMENT_TIMEOUT" flag:"payment-timeout" default:"3s" usage:"payment gateway timeout"`
}

func main() {
	fs := flag.NewFlagSet("orders", flag.ContinueOnError)
	cfg, err := conf.Load[Config](conf.Env("ORDERS"), conf.Flags(fs, os.Args[1:]))
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Printf("listen=%s workers=%d payment-timeout=%s\n", cfg.Addr, cfg.Workers, cfg.PaymentTimeout)
}
