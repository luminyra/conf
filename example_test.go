package conf_test

import (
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
	Tags        []string      `json:"tags" env:"TAGS"`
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
			"APP_DATABASE_URL": "postgres://db/app",
			"APP_TAGS":         "blue, green",
		})),
		conf.Flags(fs, []string{"-addr", ":9090"}),
	)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("%s %d %s %q\n", cfg.Addr, cfg.Workers, cfg.Timeout, cfg.Tags)
	// Output:
	// :9090 8 5s ["blue" "green"]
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
	os.WriteFile(secret, []byte("postgres://db/app\n"), 0o600)

	cfg, _ := conf.Load[Config](conf.Lookup("APP", lookup(map[string]string{
		"APP_DATABASE_URL_FILE": secret,
	})))
	fmt.Println(cfg.DatabaseURL)
	// Output:
	// postgres://db/app
}

func ExampleExpand() {
	decode := conf.Expand(decodeJSON, lookup(map[string]string{"DB_HOST": "db.internal"}))

	var cfg Config
	err := decode([]byte(`{"database_url": "postgres://${DB_HOST}/app?password=p$$${x"}`), &cfg)
	fmt.Println(cfg.DatabaseURL, err)

	err = decode([]byte(`{"addr": "${HOST}:${PORT}"}`), &cfg)
	fmt.Println(err)
	// Output:
	// postgres://db.internal/app?password=p$${x <nil>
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
	// APP_TAGS=
}

func ExampleRedact() {
	cfg := Config{Addr: ":8080", DatabaseURL: "postgres://user:pw@db/app", Workers: 4, Timeout: time.Minute}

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
	// level=INFO msg="config loaded" config.Addr=:8080 config.DatabaseURL=*** config.Workers=4 config.Timeout=1m0s config.Tags=[]
}
