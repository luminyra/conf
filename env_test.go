package conf

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

type dbConfig struct {
	Host string `env:"DB_HOST"`
}

type envConfig struct {
	dbConfig
	Name    string   `env:"NAME" default:"keep"`
	Skipped string   `env:"-" default:"skip"`
	Untaged string   `default:"untagged"`
	Cache   dbConfig // nested: not prefixed
	Token   string   `env:"TOKEN"`
}

func TestLookup(t *testing.T) {
	tests := []struct {
		name   string
		prefix string
		env    map[string]string
		want   envConfig
	}{
		{"prefix", "APP", map[string]string{"APP_NAME": "x", "NAME": "no", "APP_DB_HOST": "h"},
			envConfig{dbConfig: dbConfig{"h"}, Name: "x", Skipped: "skip", Untaged: "untagged", Cache: dbConfig{"h"}}},
		{"no prefix", "", map[string]string{"NAME": "y"},
			envConfig{Name: "y", Skipped: "skip", Untaged: "untagged"}},
		{"empty overrides", "", map[string]string{"NAME": ""},
			envConfig{Skipped: "skip", Untaged: "untagged"}},
		{"unset keeps default", "", map[string]string{"-": "x", "Skipped": "x"},
			envConfig{Name: "keep", Skipped: "skip", Untaged: "untagged"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Load[envConfig](Lookup(tt.prefix, mapLookup(tt.env)))
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestLookupFile(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"newline", "s3cret\n", "s3cret"},
		{"crlf", "s3cret\r\n", "s3cret"},
		{"one newline only", "s3cret\n\n", "s3cret\n"},
		{"no newline", "s3cret", "s3cret"},
		{"lone cr kept", "s3cret\r", "s3cret\r"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFile(t, "token", tt.content)
			cfg, err := Load[envConfig](Lookup("APP", mapLookup(map[string]string{"APP_TOKEN_FILE": path})))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Token != tt.want {
				t.Errorf("Token = %q, want %q", cfg.Token, tt.want)
			}
		})
	}
}

func TestLookupFileErrors(t *testing.T) {
	path := writeFile(t, "token", "x")
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"both set", map[string]string{"TOKEN": "a", "TOKEN_FILE": path}, "both TOKEN and TOKEN_FILE are set"},
		{"missing file", map[string]string{"TOKEN_FILE": path + ".missing"}, "no such file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load[envConfig](Lookup("", mapLookup(tt.env)))
			fes := fieldErrors(t, err)
			if len(fes) != 1 || fes[0].Source != "env" || !strings.Contains(fes[0].Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
	_, err := Load[envConfig](Lookup("", mapLookup(map[string]string{"TOKEN_FILE": path + ".missing"})))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error %v does not wrap fs.ErrNotExist", err)
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("CONFTEST_NAME", "from-env")
	cfg, err := Load[envConfig](Env("CONFTEST"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Name != "from-env" {
		t.Errorf("Name = %q", cfg.Name)
	}
}

func TestLookupNil(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Lookup(nil) did not panic")
		}
	}()
	Lookup("", nil)
}
