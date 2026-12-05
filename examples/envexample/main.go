// Command envexample prints a .env.example file and a Markdown table of the
// configuration, both generated from the Config struct with conf.Fields, so
// the documentation cannot drift from the code.
package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/luminyra/conf"
)

// Config is the configuration being documented.
type Config struct {
	Addr     string        `env:"ADDR" flag:"addr" default:":8080" usage:"listen address"`
	Database string        `env:"DATABASE_URL" required:"true" secret:"true" usage:"Postgres URL"`
	Workers  int           `env:"WORKERS" default:"4" usage:"number of workers"`
	Timeout  time.Duration `env:"TIMEOUT" default:"30s" usage:"request timeout"`
	Cache    struct {
		Size int           `env:"CACHE_SIZE" default:"1000" usage:"entries kept in memory"`
		TTL  time.Duration `env:"CACHE_TTL" default:"5m" usage:"time an entry stays fresh"`
	}
}

const prefix = "APP_"

func main() {
	// region: envfile
	fmt.Println("# .env.example")
	for f := range conf.Fields[Config]() {
		if f.Env == "" {
			continue
		}
		fmt.Printf("\n# %s (%s)", f.Usage, f.Type)
		if f.Required {
			fmt.Print(", required")
		}
		value := f.Default
		if f.Secret {
			value = ""
		}
		fmt.Printf("\n%s%s=%s\n", prefix, f.Env, value)
	}
	// endregion

	// region: markdown
	fmt.Println("\n| Variable | Flag | Default | Description |")
	fmt.Println("| --- | --- | --- | --- |")
	for f := range conf.Fields[Config]() {
		flag := ""
		if f.Flag != "" {
			flag = "`-" + f.Flag + "`"
		}
		desc := f.Usage
		if f.Required {
			desc = strings.TrimSpace(desc + " (required)")
		}
		def := ""
		if f.Default != "" {
			def = "`" + f.Default + "`"
		}
		fmt.Printf("| `%s%s` | %s | %s | %s |\n", prefix, f.Env, flag, def, desc)
	}
	// endregion
}
