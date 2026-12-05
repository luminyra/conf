// Command service loads a service's configuration from a JSON file, the
// environment and a secret mounted as a file, checks it, and logs it with the
// secrets hidden.
package main

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/luminyra/conf"
)

// region: config
// HTTPConfig configures the HTTP server.
type HTTPConfig struct {
	Addr         string        `json:"addr" env:"HTTP_ADDR" default:":8080" usage:"listen address"`
	ReadTimeout  time.Duration `json:"read_timeout" env:"HTTP_READ_TIMEOUT" default:"10s"`
	WriteTimeout time.Duration `json:"write_timeout" env:"HTTP_WRITE_TIMEOUT" default:"10s"`
}

// DBConfig configures the database pool.
type DBConfig struct {
	URL      string `json:"url" env:"DB_URL" required:"true" secret:"true" usage:"Postgres URL"`
	MaxConns int    `json:"max_conns" env:"DB_MAX_CONNS" default:"10"`
}

// Validate checks a rule that no single tag can express.
func (c DBConfig) Validate() error {
	if c.MaxConns < 1 {
		return errors.New("max_conns must be at least 1")
	}
	return nil
}

// Config is the service's configuration. Nested structs add no prefix: the
// env tags name the keys.
type Config struct {
	Name  string     `json:"name" env:"NAME" default:"orders"`
	Level slog.Level `json:"level" env:"LOG_LEVEL" default:"info"`
	HTTP  HTTPConfig `json:"http"`
	DB    DBConfig   `json:"db"`
}

// endregion

// region: decode
// decodeJSON decodes with encoding/json/v2. It rejects unknown members, so a
// misspelled key fails at startup, and reads durations such as "30s", for
// which json/v2 has no default representation.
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

// endregion

func main() {
	dir, err := os.MkdirTemp("", "service")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	deploy(dir)

	// region: load
	cfg, err := conf.Load[Config](
		conf.File(filepath.Join(dir, "service.json"), conf.Expand(decodeJSON, os.LookupEnv)),
		conf.Env("ORDERS"),
	)
	if err != nil {
		fmt.Fprintln(os.Stderr, err) // every problem, one per line
		os.Exit(1)
	}
	// endregion

	// region: log
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.Level}))
	logger.Info("config loaded", "config", conf.Redact(cfg))
	// endregion
}

// deploy stands in for a deployment: it writes the config file and the
// secret file, and sets the environment the service would find.
func deploy(dir string) {
	// region: deploy
	file := `{
	"name": "orders",
	"http": {"addr": "${HOST}:8443", "read_timeout": "5s"},
	"db": {"max_conns": 20}
}`
	secret := "postgres://orders:s3cret@db.internal/orders\n"
	os.WriteFile(filepath.Join(dir, "service.json"), []byte(file), 0o600)
	os.WriteFile(filepath.Join(dir, "db_url"), []byte(secret), 0o600)

	os.Setenv("HOST", "10.0.0.7")                                 // expanded in the file
	os.Setenv("ORDERS_DB_MAX_CONNS", "30")                        // overrides the file
	os.Setenv("ORDERS_DB_URL_FILE", filepath.Join(dir, "db_url")) // the secret, mounted as a file
	// endregion
}
