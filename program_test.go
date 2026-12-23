package conf

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/veto"
)

type programConfig struct {
	Addr     string        `json:"addr" env:"ADDR" flag:"addr" default:":8080" usage:"listen address"`
	Timeout  time.Duration `json:"timeout" env:"TIMEOUT" default:"5s"`
	Password string        `json:"password" env:"PASSWORD" required:"true" secret:"true" usage:"database password"`
	Pool     struct {
		Size int `json:"size" env:"SIZE"`
	} `json:"pool" env:"POOL"`
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProgramLayers(t *testing.T) {
	path := writeConfig(t, `{"addr": ":9000", "timeout": 7000000000, "password": "${PW}", "pool": {"size": 4}}`)
	env := map[string]string{"PW": "from-file", "MY_APP_POOL_SIZE": "8"}
	p := Program{Name: "my-app", Decode: json.Unmarshal, Env: true, Lookup: mapLookup(env)}

	cfg, err := p.Load[programConfig]([]string{"-config", path, "-addr", ":9100"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":9100" || cfg.Timeout != 7*time.Second || cfg.Password != "from-file" || cfg.Pool.Size != 8 {
		t.Fatalf("cfg = %+v", cfg)
	}

	// The file can also be named in the environment, and -config= works.
	env["MY_APP_CONFIG"] = path
	if cfg, err := p.Load[programConfig](nil); err != nil || cfg.Addr != ":9000" {
		t.Fatalf("from MY_APP_CONFIG: %+v, %v", cfg, err)
	}
	if _, err := p.Load[programConfig]([]string{"-config=/nonexistent"}); err == nil {
		t.Fatal("a missing -config file was ignored")
	}
}

func TestProgramSources(t *testing.T) {
	path := writeConfig(t, `{"timeout": 7000000000}`)
	var calls int
	remote := func(cfg any) error {
		calls++
		c := cfg.(*programConfig)
		if c.Addr != ":8080" {
			t.Errorf("source ran before the defaults: %+v", c)
		}
		c.Addr, c.Timeout, c.Password, c.Pool.Size = ":7000", time.Second, "remote", 1
		return nil
	}
	p := Program{
		Name: "app", Decode: json.Unmarshal, Env: true, Output: io.Discard,
		Lookup:  mapLookup(map[string]string{"APP_POOL_SIZE": "8"}),
		Sources: []Source{remote},
	}
	cfg, err := p.Load[programConfig]([]string{"-config", path, "-addr", ":9100"})
	if err != nil || calls != 1 {
		t.Fatalf("Load = %+v, %v, calls %d", cfg, err, calls)
	}
	// The file, the environment and the flags override the source.
	if cfg.Password != "remote" || cfg.Timeout != 7*time.Second || cfg.Pool.Size != 8 || cfg.Addr != ":9100" {
		t.Fatalf("cfg = %+v", cfg)
	}

	// The help does not run the sources.
	if _, err := p.Load[programConfig]([]string{"-h"}); !errors.Is(err, flag.ErrHelp) || calls != 1 {
		t.Fatalf("help: %v, calls %d", err, calls)
	}
	p.Decode = nil
	if _, err := p.Load[programConfig]([]string{"-help"}); !errors.Is(err, flag.ErrHelp) || calls != 1 {
		t.Fatalf("help without a file: %v, calls %d", err, calls)
	}

	// A failing source is reported with the other problems, by key.
	p = Program{Name: "app", Keys: "json", Output: io.Discard, Sources: []Source{
		func(any) error { return &FieldError{Source: "remote", Err: errors.New("unreachable")} },
	}}
	_, err = p.Load[programConfig]([]string{"-addr"})
	fes := fieldErrors(t, err)
	if len(fes) != 3 || fes[0].Source != "remote" {
		t.Fatalf("errors = %v", err)
	}
}

func TestProgramNamesWhatSetsAMissingField(t *testing.T) {
	type config struct {
		DatabaseURL string `json:"database_url" env:"DATABASE_URL" flag:"database-url" required:"true"`
		Token       string `json:"token" flag:"token" required:"true"`
		Name        string `json:"name" required:"true"`
	}
	p := Program{Name: "app", Keys: "json", Env: true, Lookup: mapLookup(nil), Output: io.Discard}
	_, err := p.Load[config](nil)
	var got []string
	for _, fe := range fieldErrors(t, err) {
		if !errors.Is(fe, errMissing) {
			t.Errorf("%v does not wrap errMissing", fe)
		}
		got = append(got, fe.Error())
	}
	want := []string{
		"conf: database_url (required): missing value; set APP_DATABASE_URL or -database-url",
		"conf: token (required): missing value; set -token",
		"conf: name (required): missing value",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("errors = %q", got)
	}
	// Without Env, the environment variable is not named.
	p.Env = false
	if _, err := p.Load[config](nil); !strings.Contains(err.Error(), "database_url (required): missing value; set -database-url\n") {
		t.Fatalf("errors = %v", err)
	}
}

func TestProgramConfigFlagClash(t *testing.T) {
	type clash struct {
		Config string `flag:"config"`
	}
	p := Program{Name: "app", Decode: json.Unmarshal, Output: io.Discard}
	_, err := p.Load[clash](nil)
	fes := fieldErrors(t, err)
	if len(fes) != 1 || fes[0].Path != "Config" || !strings.Contains(fes[0].Error(), "flag already defined") {
		t.Fatalf("errors = %v", err)
	}
	// Without a file, -config is the field's own.
	p.Decode = nil
	if cfg, err := p.Load[clash]([]string{"-config", "x"}); err != nil || cfg.Config != "x" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
}

func TestProgramWithoutFile(t *testing.T) {
	p := Program{Name: "app", Env: true, Lookup: mapLookup(map[string]string{"APP_PASSWORD": "pw", "APP_CONFIG": "/nonexistent"}), Output: io.Discard}
	cfg, err := p.Load[programConfig](nil)
	if err != nil || cfg.Addr != ":8080" || cfg.Password != "pw" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	if _, err := p.Load[programConfig]([]string{"-config", "x"}); err == nil {
		t.Fatal("-config was accepted without a decoder")
	}
}

func TestProgramReportsEveryProblem(t *testing.T) {
	p := Program{Name: "app", Decode: json.Unmarshal, Env: true, Lookup: mapLookup(map[string]string{"APP_TIMEOUT": "soon"}), Output: io.Discard}
	_, err := p.Load[programConfig]([]string{"-addr"})
	if fes := fieldErrors(t, err); len(fes) != 3 {
		t.Fatalf("errors = %v", err)
	}
}

func TestProgramHelp(t *testing.T) {
	var out bytes.Buffer
	p := Program{Name: "app", Decode: json.Unmarshal, Env: true, Lookup: mapLookup(nil), Output: &out}
	_, err := p.Load[programConfig]([]string{"-h"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		"Usage: app [flags]", "-config file", "APP_CONFIG names one too", "-addr value",
		"APP_ADDR      listen address (default :8080)",
		"APP_TIMEOUT   (default 5s)",
		"APP_PASSWORD  database password (required, secret)",
		"APP_POOL_SIZE\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q:\n%s", want, out.String())
		}
	}
}

// Without Env, only the file and the flags count: the environment does
// not name the file, fill ${VAR} or override a setting.
func TestProgramFileOnly(t *testing.T) {
	path := writeConfig(t, `{"password": "${PW}", "pool": {"size": 4}}`)
	env := map[string]string{"PW": "secret", "APP_CONFIG": path, "APP_PASSWORD": "env", "APP_POOL_SIZE": "8"}
	p := Program{Name: "app", Decode: json.Unmarshal, Keys: "json", Lookup: mapLookup(env), Output: io.Discard}
	cfg, err := p.Load[programConfig]([]string{"-config", path})
	if err != nil || cfg.Password != "${PW}" || cfg.Pool.Size != 4 || cfg.Addr != ":8080" {
		t.Fatalf("cfg = %+v, %v", cfg, err)
	}
	// Without -config there is no file, whatever APP_CONFIG says.
	_, err = p.Load[programConfig](nil)
	fes := fieldErrors(t, err)
	if len(fes) != 1 || fes[0].Key != "password" || fes[0].Path != "Password" ||
		fes[0].Error() != "conf: password (required): missing value" {
		t.Fatalf("errors = %v", err)
	}
}

func TestProgramFileHelp(t *testing.T) {
	var out bytes.Buffer
	p := Program{Name: "app", Decode: json.Unmarshal, Keys: "json", Output: &out}
	if _, err := p.Load[programConfig]([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		"-config file\n", "Settings of the configuration file:",
		"addr      listen address (default :8080)",
		"timeout   (default 5s)",
		"password  database password (required, secret)",
		"pool.size\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "APP_") {
		t.Errorf("help names environment variables:\n%s", out.String())
	}
	// Without Keys, settings go by their Go paths; without a file, the
	// help has no settings.
	out.Reset()
	p.Keys = ""
	p.Load[programConfig]([]string{"-h"})
	if !strings.Contains(out.String(), "Pool.Size") {
		t.Errorf("help lacks Pool.Size:\n%s", out.String())
	}
	out.Reset()
	p.Decode = nil
	p.Load[programConfig]([]string{"-h"})
	if strings.Contains(out.String(), "Settings") {
		t.Errorf("help without a file lists settings:\n%s", out.String())
	}
}

func TestKeyPaths(t *testing.T) {
	type Inner struct {
		Port int `toml:"port,omitempty"`
	}
	type Embedded struct {
		Debug bool `toml:"debug"`
	}
	keys := keyPaths(reflect.TypeFor[struct {
		Embedded
		Server  Inner `toml:"server"`
		Name    string
		Skipped string `toml:"-"`
		hidden  string
	}](), "toml")
	want := map[string]string{"Debug": "debug", "Server": "server", "Server.Port": "server.port", "Name": "Name"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v", keys)
	}
	// An embedded struct with a key adds a level to the keys only, since
	// its fields keep the Go paths of the struct that embeds it.
	keys = keyPaths(reflect.TypeFor[struct {
		Inner `toml:"server"`
	}](), "toml")
	if want := map[string]string{"Port": "server.port"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v", keys)
	}
	// A struct with a default or flag tag is read as a value, as Load
	// reads it, so its fields have no keys.
	keys = keyPaths(reflect.TypeFor[struct {
		Limit Inner `toml:"limit" default:"x"`
		Inner `toml:"inner" flag:"inner"`
	}](), "toml")
	if want := map[string]string{"Limit": "limit", "Inner": "inner"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys = %v", keys)
	}
}

func TestProgramKeysOfNamedEmbeddedStruct(t *testing.T) {
	type Server struct {
		Port int `json:"port" env:"PORT"`
	}
	type config struct {
		Server `json:"server"`
	}
	p := Program{Name: "app", Keys: "json", Env: true, Lookup: mapLookup(map[string]string{"APP_PORT": "x"}), Output: io.Discard}
	_, err := p.Load[config](nil)
	fes := fieldErrors(t, err)
	if len(fes) != 1 || fes[0].Key != "server.port" || !strings.HasPrefix(fes[0].Error(), "conf: server.port (env APP_PORT)") {
		t.Fatalf("errors = %v", err)
	}
}

func TestConfigArg(t *testing.T) {
	typ := reflect.TypeFor[struct {
		Addr    string `flag:"addr"`
		Verbose bool   `flag:"v"`
	}]()
	for _, tc := range []struct {
		args []string
		want string
		ok   bool
	}{
		{[]string{"-config", "a"}, "a", true},
		{[]string{"--config=b"}, "b", true},
		{[]string{"-addr", ":1", "-config", "c"}, "c", true},
		{[]string{"-v", "-config", "d"}, "d", true},
		{[]string{"-config", "e", "-unknown"}, "e", true},
		{[]string{"-config"}, "", false},
		{nil, "", false},
	} {
		if got, ok, _, err := scanArgs(typ, tc.args, true); got != tc.want || ok != tc.ok || err != nil {
			t.Errorf("%v: got %q, %v, %v", tc.args, got, ok, err)
		}
	}
}

func TestProgramNeedsAName(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	Program{}.Load[programConfig](nil)
}

func TestProgramRedact(t *testing.T) {
	type embedded struct {
		Debug bool `json:"debug"`
	}
	cfg := struct {
		embedded
		Addr     string `json:"addr"`
		Password string `json:"password" secret:"true"`
		Pool     struct {
			Size int `json:"size,omitempty"`
		} `json:"pool"`
		Internal string `json:"-"`
	}{Addr: ":80", Password: "hunter2", Internal: "x"}
	cfg.Pool.Size = 4
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}}))
	logger.Info("x", "config", Program{Name: "app", Keys: "json"}.Redact(cfg))
	want := "level=INFO msg=x config.debug=false config.addr=:80 config.password=*** config.pool.size=4 config.Internal=x\n"
	if out.String() != want {
		t.Fatalf("got  %s want %s", out.String(), want)
	}
}

func TestProgramSecretNames(t *testing.T) {
	type config struct {
		Token string `json:"admin_token" secret:"true"`
		DB    struct {
			Password string `json:"password" secret:"true"`
			Host     string `json:"host"`
		} `json:"database"`
		Cache struct {
			Password string `json:"password" secret:"true"`
		} `json:"cache"`
		Key string `secret:"true"`
	}
	got := Program{Name: "app", Keys: "json"}.SecretNames[config]()
	if want := []string{"admin_token", "password", "Key"}; !slices.Equal(got, want) {
		t.Fatalf("SecretNames = %q, want %q", got, want)
	}
	got = Program{Name: "app"}.SecretNames[config]()
	if want := []string{"Token", "Password", "Key"}; !slices.Equal(got, want) {
		t.Fatalf("SecretNames without Keys = %q, want %q", got, want)
	}
	if got := (Program{Name: "app"}).SecretNames[string](); got != nil {
		t.Fatalf("SecretNames[string] = %q", got)
	}
}

func TestProgramSecretNamesInCollections(t *testing.T) {
	type embedded struct {
		Salt string `json:"salt" secret:"true"`
	}
	type other struct {
		Code string `json:"code" secret:"true"`
	}
	type config struct {
		embedded
		Clients []client           `json:"clients"`
		ByName  map[string]*client `json:"by_name"`
		Fixed   [1]struct {
			PIN int `json:"pin" secret:"true"`
		}
		Lists  list
		Level  slog.Level
		Hidden struct {
			Inner string `json:"inner" secret:"true"`
		} `json:"hidden" secret:"true"`
		private struct {
			Key string `json:"key" secret:"true"`
		}
		other `json:"other"`
	}
	got := Program{Name: "app", Keys: "json"}.SecretNames[config]()
	if want := []string{"salt", "client_secret", "pin", "hidden", "inner"}; !slices.Equal(got, want) {
		t.Fatalf("SecretNames = %q, want %q", got, want)
	}
	got = Program{Name: "app"}.SecretNames[config]()
	if want := []string{"Salt", "Secret", "PIN", "Hidden", "Inner", "Code"}; !slices.Equal(got, want) {
		t.Fatalf("SecretNames without Keys = %q, want %q", got, want)
	}
}

type vetoPool struct {
	Size    int `json:"size" default:"4"`
	MaxIdle int `json:"max_idle" default:"8"`
}

func (p vetoPool) Validate() error {
	return veto.All(
		veto.Field("size", p.Size, veto.Min(1)),
		veto.Field("max_idle", p.MaxIdle, veto.Max(p.Size)),
	)
}

type vetoConfig struct {
	Name string   `json:"name" default:"x"`
	Pool vetoPool `json:"pool"`
}

func (c vetoConfig) Validate() error {
	return veto.Field("name", c.Name, veto.MinRunes(3))
}

// Each field that a veto Validate names is a problem of its own, under its
// key in the file.
func TestProgramReportsVetoFields(t *testing.T) {
	p := Program{Name: "app", Decode: json.Unmarshal, Keys: "json", Output: io.Discard}
	_, err := p.Load[vetoConfig]([]string{"-config", writeConfig(t, `{"pool": {"size": 0}}`)})
	fes := fieldErrors(t, err)
	var got []string
	for _, fe := range fes {
		got = append(got, fe.Error())
	}
	want := []string{
		"conf: pool.size (validate): must be at least 1",
		"conf: pool.max_idle (validate): must be at most 0",
		"conf: name (validate): must be at least 3 characters",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if fes[0].Path != "Pool" || fes[0].Field != "size" || fes[0].Key != "pool" {
		t.Fatalf("first error %+v", fes[0])
	}
	if got := errors.Unwrap(fes[0]).Error(); got != "must be at least 1" {
		t.Fatalf("the violation is lost: %q", got)
	}
	// Without file keys, the field follows the Go path.
	_, err = Load[struct{ Pool vetoPool }]()
	if fes := fieldErrors(t, err); len(fes) != 1 || fes[0].Error() != "conf: Pool.max_idle (validate): must be at most 4" {
		t.Fatalf("errors = %v", err)
	}
}

type manyProblems struct{}

func (manyProblems) Validate() error {
	errs := make([]error, 101)
	for i := range errs {
		errs[i] = veto.Field("item", i, veto.Max(-1))
	}
	return veto.All(errs...)
}

func TestValidateReportsOmittedVetoProblems(t *testing.T) {
	_, err := Load[struct{ Many manyProblems }]()
	fes := fieldErrors(t, err)
	if len(fes) != 101 || fes[100].Error() != "conf: Many (validate): and 1 more" {
		t.Fatalf("%d errors, last %v", len(fes), fes[len(fes)-1])
	}
}

// The flag package stops at the first argument that is not a flag, so the
// flags after it, -config included, used to be dropped without an error.
func TestProgramRefusesExtraArguments(t *testing.T) {
	type config struct {
		Addr    string `json:"addr" flag:"addr" default:":8080"`
		Token   string `json:"token" required:"true"`
		Verbose bool   `json:"verbose" flag:"verbose"`
	}
	path := writeConfig(t, `{"addr": ":9999", "token": "t"}`)
	touched := false
	p := Program{Name: "app", Decode: json.Unmarshal, Keys: "json", Sources: []Source{func(any) error {
		touched = true
		return nil
	}}}
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"chekc", "-config", path}, `conf: flag: unexpected argument "chekc"`},
		{[]string{"-config", path, "extra"}, `conf: flag: unexpected argument "extra"`},
		{[]string{"-config", path, "-verbose", "false"}, `conf: flag: unexpected argument "false"; write -verbose=false`},
		{[]string{"--verbose", "0", "-config", path}, `conf: flag: unexpected argument "0"; write -verbose=0`},
		{[]string{"-config", path, "true"}, `conf: flag: unexpected argument "true"`},
		{[]string{"-config", path, "--", "-addr", ":1"}, `conf: flag: unexpected argument "-addr"`},
	} {
		_, err := p.Load[config](tt.args)
		if err == nil || err.Error() != tt.want {
			t.Errorf("Load(%q) = %v, want %s", tt.args, err, tt.want)
		}
		fe, ok := errors.AsType[*FieldError](err)
		if !ok || fe.Source != "flag" {
			t.Errorf("Load(%q): not a flag FieldError: %v", tt.args, err)
		}
		if _, err := p.Watch[config](tt.args); err == nil || err.Error() != tt.want {
			t.Errorf("Watch(%q) = %v, want %s", tt.args, err, tt.want)
		}
	}
	if touched {
		t.Error("a refused command line ran the Sources")
	}
	for _, args := range [][]string{{"-config", path}, {"-config", path, "-verbose=false"}, {"-verbose", "-config", path, "--"}} {
		if cfg, err := p.Load[config](args); err != nil || cfg.Addr != ":9999" {
			t.Errorf("Load(%q) = %+v, %v", args, cfg, err)
		}
	}
	p.Output = io.Discard
	// A command line that does not parse reports that, not what follows.
	if _, err := p.Load[config]([]string{"-nope", "extra"}); err == nil || strings.Contains(err.Error(), "unexpected argument") {
		t.Errorf("unknown flag: %v", err)
	}
}
