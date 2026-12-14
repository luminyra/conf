package conf_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/luminyra/conf"
)

type Config struct {
	Addr        string        `json:"addr" env:"ADDR" flag:"addr" default:":8080" usage:"listen address"`
	DatabaseURL string        `json:"database_url" env:"DATABASE_URL" required:"true" secret:"true" usage:"Postgres URL"`
	Workers     int           `json:"workers" env:"WORKERS" flag:"workers" default:"4" usage:"number of workers"`
	Timeout     time.Duration `json:"timeout" env:"TIMEOUT" default:"30s"`
	Regions     []string      `json:"regions" env:"REGIONS"`
}

// lookup stands in for os.LookupEnv, so the examples do not depend on the
// environment they run in.
func lookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

// decodeJSON decodes with encoding/json/v2, rejects unknown members, so a
// misspelled key fails at startup, and reads durations such as "30s".
func decodeJSON(data []byte, v any) error {
	return json.Unmarshal(data, v,
		json.RejectUnknownMembers(true),
		json.WithUnmarshalers(json.UnmarshalFunc(func(b []byte, d *time.Duration) error {
			var s string
			if err := json.Unmarshal(b, &s); err != nil {
				return err
			}
			var err error
			*d, err = time.ParseDuration(s)
			return err
		})))
}

func Example() {
	dir, _ := os.MkdirTemp("", "conf")
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "app.json")
	os.WriteFile(path, []byte(`{"workers": 8, "timeout": "5s"}`), 0o600)

	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	cfg, err := conf.Load[Config](
		conf.OptionalFile(path, decodeJSON),
		conf.Lookup("APP", lookup(map[string]string{
			"APP_DATABASE_URL": "postgres://db/orders",
			"APP_REGIONS":      "us, eu",
		})),
		conf.Flags(fs, []string{"-addr", ":9090"}),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("%s %d %s %q\n", cfg.Addr, cfg.Workers, cfg.Timeout, cfg.Regions)
	// Output:
	// :9090 8 5s ["us" "eu"]
}

func ExampleLoad_errors() {
	_, err := conf.Load[Config](conf.Lookup("APP", lookup(map[string]string{
		"APP_WORKERS": "many",
		"APP_TIMEOUT": "5x",
	})))
	fmt.Println(err)
	if fe, ok := errors.AsType[*conf.FieldError](err); ok {
		fmt.Println("first:", fe.Path, fe.Source)
	}
	// Output:
	// conf: Workers (env APP_WORKERS): invalid int "many"
	// conf: Timeout (env APP_TIMEOUT): invalid duration "5x"
	// conf: DatabaseURL (required): missing value
	// first: Workers env
}

func ExampleLookup_file() {
	dir, _ := os.MkdirTemp("", "conf")
	defer os.RemoveAll(dir)
	secret := filepath.Join(dir, "db_url")
	os.WriteFile(secret, []byte("postgres://db/orders\n"), 0o600)

	cfg, _ := conf.Load[Config](conf.Lookup("APP", lookup(map[string]string{
		"APP_DATABASE_URL_FILE": secret,
	})))
	fmt.Println(cfg.DatabaseURL)
	// Output:
	// postgres://db/orders
}

func ExampleExpand() {
	decode := conf.Expand(decodeJSON, lookup(map[string]string{"DB_HOST": "db.internal"}))

	var cfg Config
	err := decode([]byte(`{"database_url": "postgres://${DB_HOST}/orders?password=p$$${x"}`), &cfg)
	fmt.Println(cfg.DatabaseURL, err)

	err = decode([]byte(`{"addr": "${HOST}:${PORT}"}`), &cfg)
	fmt.Println(err)
	// Output:
	// postgres://db.internal/orders?password=p$${x <nil>
	// undefined variables: HOST, PORT
}

func ExampleFlags() {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	_, err := conf.Load[Config](
		conf.Lookup("APP", lookup(map[string]string{"APP_WORKERS": "16"})),
		conf.Flags(fs, []string{"-h"}),
	)
	fmt.Println(errors.Is(err, flag.ErrHelp))
	// Output:
	// Usage of app:
	//   -addr value
	//     	listen address (default :8080)
	//   -workers value
	//     	number of workers (default 16)
	// true
}

func ExampleFields() {
	// Write a .env.example file for the APP prefix.
	for f := range conf.Fields[Config]() {
		if f.Env == "" {
			continue
		}
		if f.Usage != "" {
			fmt.Println("#", f.Usage)
		}
		value := f.Default
		if f.Required {
			value = "# required"
		}
		fmt.Printf("APP_%s=%s\n", f.Env, value)
	}
	// Output:
	// # listen address
	// APP_ADDR=:8080
	// # Postgres URL
	// APP_DATABASE_URL=# required
	// # number of workers
	// APP_WORKERS=4
	// APP_TIMEOUT=30s
	// APP_REGIONS=
}

func ExampleRedact() {
	cfg := Config{Addr: ":8080", DatabaseURL: "postgres://orders:pw@db/orders", Workers: 4, Timeout: time.Minute}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	}))
	logger.Info("config loaded", "config", conf.Redact(cfg))
	// Output:
	// level=INFO msg="config loaded" config.Addr=:8080 config.DatabaseURL=*** config.Workers=4 config.Timeout=1m0s config.Regions=[]
}

func ExampleLoad_orderService() {
	dir, err := os.MkdirTemp("", "orders-config")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "orders.json")
	if err := os.WriteFile(file, []byte(`{"addr":"${HOST}:8443","workers":6}`), 0o600); err != nil {
		panic(err)
	}
	secret := filepath.Join(dir, "database_url")
	if err := os.WriteFile(secret, []byte("postgres://db/orders\n"), 0o600); err != nil {
		panic(err)
	}
	env := lookup(map[string]string{
		"HOST":                     "127.0.0.1",
		"ORDERS_WORKERS":           "8",
		"ORDERS_DATABASE_URL_FILE": secret,
	})
	cfg, err := conf.Load[Config](
		conf.File(file, conf.Expand(decodeJSON, env)),
		conf.Lookup("ORDERS", env),
	)
	if err != nil {
		panic(err)
	}
	fmt.Println(cfg.Addr, cfg.Workers, cfg.DatabaseURL != "")
	// Output: 127.0.0.1:8443 8 true
}

// Watch reloads the configuration while the program runs. A reload that
// fails keeps the last good configuration, and Run applies the next good
// one. The trigger here waits for a signal from the example, as conf.Poll
// would wait for a change to the file.
func ExampleWatch() {
	type settings struct {
		Workers int `json:"workers"`
	}
	dir, _ := os.MkdirTemp("", "conf")
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "app.json")
	os.WriteFile(path, []byte(`{"workers": 8}`), 0o600)

	edited := make(chan struct{})
	trigger := func(ctx context.Context, notify func()) error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-edited:
				notify()
			}
		}
	}
	live, err := conf.Watch[settings](conf.Reload{
		Sources:  []conf.Source{conf.File(path, decodeJSON)},
		Triggers: []conf.Trigger{trigger},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	failed := make(chan error, 1)
	changed := make(chan struct{}, 1)
	live.OnError(func(err error) { failed <- err })
	live.OnChange(func(_, _ *settings) { changed <- struct{}{} })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- live.Run(ctx) }()
	fmt.Println("workers:", live.Get().Workers)

	// A broken edit fails to load, and the program keeps the old settings.
	os.WriteFile(path, []byte(`{"workers": `), 0o600)
	edited <- struct{}{}
	<-failed
	fmt.Println("reload failed, workers:", live.Get().Workers)

	os.WriteFile(path, []byte(`{"workers": 16}`), 0o600)
	edited <- struct{}{}
	<-changed
	fmt.Println("workers:", live.Get().Workers)

	cancel()
	fmt.Println(<-done)
	// Output:
	// workers: 8
	// reload failed, workers: 8
	// workers: 16
	// <nil>
}
