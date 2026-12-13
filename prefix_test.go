package conf

import (
	"slices"
	"testing"
)

type poolConfig struct {
	URL      string `env:"URL" required:"true"`
	MaxConns int    `env:"MAX_CONNS" default:"10"`
}

type logConfig struct {
	Level string `env:"LEVEL" default:"info"`
}

type prefixed struct {
	Primary poolConfig `env:"PRIMARY"`
	Replica poolConfig `env:"REPLICA"`
	Log     struct {
		logConfig `env:"LOG"`
		Color     bool `env:"COLOR"`
	}
	Plain struct {
		Name string `env:"NAME"`
	}
}

// A struct's env tag prefixes the env tags inside it, so one type can be
// used for several sections.
func TestEnvPrefixOfNestedStructs(t *testing.T) {
	cfg, err := Load[prefixed](Lookup("APP", mapLookup(map[string]string{
		"APP_PRIMARY_URL":       "pg://primary",
		"APP_REPLICA_URL":       "pg://replica",
		"APP_REPLICA_MAX_CONNS": "3",
		"APP_LOG_LEVEL":         "debug",
		"APP_COLOR":             "true",
		"APP_NAME":              "plain",
	})))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Primary.URL != "pg://primary" || cfg.Primary.MaxConns != 10 || cfg.Replica.URL != "pg://replica" ||
		cfg.Replica.MaxConns != 3 || cfg.Log.Level != "debug" || !cfg.Log.Color || cfg.Plain.Name != "plain" {
		t.Fatalf("cfg = %+v", cfg)
	}
	var envs []string
	for f := range Fields[prefixed]() {
		envs = append(envs, f.Env)
	}
	want := []string{"PRIMARY_URL", "PRIMARY_MAX_CONNS", "REPLICA_URL", "REPLICA_MAX_CONNS", "LOG_LEVEL", "COLOR", "NAME"}
	if !slices.Equal(envs, want) {
		t.Fatalf("Fields env = %v, want %v", envs, want)
	}
}

// An env tag that names no variable of its own still walks the struct.
func TestEnvPrefixFieldErrorsNameTheVariable(t *testing.T) {
	_, err := Load[prefixed](Lookup("APP", mapLookup(map[string]string{"APP_PRIMARY_URL": "x", "APP_REPLICA_URL": "y", "APP_PRIMARY_MAX_CONNS": "many"})))
	fes := fieldErrors(t, err)
	if len(fes) != 1 || fes[0].Error() != `conf: Primary.MaxConns (env APP_PRIMARY_MAX_CONNS): invalid int "many"` {
		t.Fatalf("errors = %v", err)
	}
}
