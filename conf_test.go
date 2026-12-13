package conf

import (
	"encoding/json/v2"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// mapLookup returns a lookup function over m.
func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := m[key]
		return v, ok
	}
}

// decodeJSON is the decoder the documentation recommends: json/v2 that
// rejects unknown members and reads durations such as "30s".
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

// writeFile writes data to a file in a test directory and returns its path.
func writeFile(t testing.TB, name, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

// fieldErrors returns the *FieldError values in err, failing the test if
// err holds anything else.
func fieldErrors(t *testing.T, err error) []*FieldError {
	t.Helper()
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("error %v is not a join", err)
	}
	var out []*FieldError
	for _, e := range joined.Unwrap() {
		fe, ok := errors.AsType[*FieldError](e)
		if !ok {
			t.Fatalf("error %v is not a *FieldError", e)
		}
		out = append(out, fe)
	}
	return out
}

type layered struct {
	Addr    string        `json:"addr" env:"ADDR" flag:"addr" default:":8080"`
	Workers int           `json:"workers" env:"WORKERS" flag:"workers" default:"4"`
	Timeout time.Duration `json:"timeout" env:"TIMEOUT" default:"30s"`
	Name    string        `json:"name" default:"app"`
}

func TestLoadPrecedence(t *testing.T) {
	path := writeFile(t, "app.json", `{"addr": ":7000", "workers": 7, "timeout": "1s"}`)
	tests := []struct {
		name    string
		sources []Source
		want    layered
	}{
		{"defaults", nil, layered{":8080", 4, 30 * time.Second, "app"}},
		{"file", []Source{File(path, decodeJSON)}, layered{":7000", 7, time.Second, "app"}},
		{"env over file", []Source{
			File(path, decodeJSON),
			Lookup("APP", mapLookup(map[string]string{"APP_WORKERS": "9"})),
		}, layered{":7000", 9, time.Second, "app"}},
		{"flag over env", []Source{
			File(path, decodeJSON),
			Lookup("APP", mapLookup(map[string]string{"APP_WORKERS": "9", "APP_ADDR": ":6000"})),
			Flags(newFlagSet(), []string{"-workers", "11"}),
		}, layered{":6000", 11, time.Second, "app"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Load[layered](tt.sources...)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadNotStruct(t *testing.T) {
	if _, err := Load[int](); err == nil || !strings.Contains(err.Error(), "struct type") {
		t.Errorf("Load[int]() error = %v", err)
	}
}

func TestLoadCollectsErrors(t *testing.T) {
	type config struct {
		Port    int           `env:"PORT" default:"80"`
		Timeout time.Duration `env:"TIMEOUT" default:"bad"`
		Token   string        `env:"TOKEN" required:"true"`
	}
	cfg, err := Load[config](Lookup("", mapLookup(map[string]string{"PORT": "x"})))
	fes := fieldErrors(t, err)
	got := make([]string, len(fes))
	for i, fe := range fes {
		got[i] = fe.Source + ":" + fe.Path
	}
	want := "default:Timeout env:Port required:Token"
	if strings.Join(got, " ") != want {
		t.Errorf("errors = %v, want %s", got, want)
	}
	if cfg.Port != 80 {
		t.Errorf("partly filled Port = %d, want 80", cfg.Port)
	}
	if msg := fes[1].Error(); msg != `conf: Port (env PORT): invalid int "x"` {
		t.Errorf("message = %q", msg)
	}
}

func TestLoadStopsOnHelp(t *testing.T) {
	type config struct {
		Port int `flag:"port" default:"bad"`
	}
	called := false
	_, err := Load[config](
		Flags(newFlagSet(), []string{"-h"}),
		func(any) error { called = true; return nil },
	)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v, want flag.ErrHelp", err)
	}
	if called {
		t.Error("Load applied a source after the help request")
	}
}

func TestLoadCustomSource(t *testing.T) {
	type config struct{ Name string }
	cfg, err := Load[config](func(cfg any) error {
		cfg.(*config).Name = "custom"
		return nil
	})
	if err != nil || cfg.Name != "custom" {
		t.Errorf("got %+v, %v", cfg, err)
	}
}

func TestRequired(t *testing.T) {
	type config struct {
		Name  string            `env:"NAME" required:"true"`
		Tags  []string          `env:"TAGS" required:"true"`
		Attrs map[string]string `env:"ATTRS" required:"true"`
		Port  *int              `env:"PORT" required:"true"`
	}
	tests := []struct {
		name string
		env  map[string]string
		want int
	}{
		{"all missing", nil, 4},
		{"empty values", map[string]string{"NAME": "", "TAGS": "", "ATTRS": "", "PORT": "0"}, 3},
		{"all set", map[string]string{"NAME": "a", "TAGS": "b", "ATTRS": "c=d", "PORT": "0"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load[config](Lookup("", mapLookup(tt.env)))
			if tt.want == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			fes := fieldErrors(t, err)
			if len(fes) != tt.want {
				t.Fatalf("got %d errors, want %d: %v", len(fes), tt.want, err)
			}
			for _, fe := range fes {
				if fe.Source != "required" || !errors.Is(fe, errMissing) {
					t.Errorf("error %v", fe)
				}
			}
		})
	}
}

// Validation types record the order of their Validate calls in calls.
var calls []string

type inner struct{ N int }

func (i inner) Validate() error {
	calls = append(calls, "inner")
	if i.N < 0 {
		return errors.New("negative")
	}
	return nil
}

type base struct{ ID string }

func (b *base) Validate() error {
	calls = append(calls, "base")
	return nil
}

type withEmbedded struct {
	base
	Inner inner
}

func (w withEmbedded) Validate() error {
	calls = append(calls, "outer")
	return errors.New("outer failed")
}

type promoted struct {
	base
	Inner inner
}

type unexportedNested struct {
	inner inner
	Count int
}

func TestValidateOrder(t *testing.T) {
	tests := []struct {
		name  string
		load  func() error
		calls string
		paths string
	}{
		{"outer shadows embedded", func() error { _, err := Load[withEmbedded](); return err },
			"inner outer", "validate:"},
		{"promoted called once", func() error { _, err := Load[promoted](); return err },
			"inner base", ""},
		{"nested error has path", func() error {
			_, err := Load[promoted](func(cfg any) error { cfg.(*promoted).Inner.N = -1; return nil })
			return err
		}, "inner base", "validate:Inner"},
		{"unexported field skipped", func() error { _, err := Load[unexportedNested](); return err },
			"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls = nil
			err := tt.load()
			if got := strings.Join(calls, " "); got != tt.calls {
				t.Errorf("calls = %q, want %q", got, tt.calls)
			}
			var paths []string
			if err != nil {
				for _, fe := range fieldErrors(t, err) {
					paths = append(paths, fe.Source+":"+fe.Path)
				}
			}
			if got := strings.Join(paths, " "); got != tt.paths {
				t.Errorf("errors = %q, want %q", got, tt.paths)
			}
		})
	}
}

type leafValidated struct {
	When time.Time
	Addr ipAddr
}

type ipAddr struct{ s string }

func (a *ipAddr) UnmarshalText(b []byte) error { a.s = string(b); return nil }
func (a ipAddr) Validate() error {
	if a.s == "" {
		return errors.New("empty address")
	}
	return nil
}

func TestValidateLeafStruct(t *testing.T) {
	_, err := Load[leafValidated]()
	fes := fieldErrors(t, err)
	if len(fes) != 1 || fes[0].Path != "Addr" || fes[0].Source != "validate" {
		t.Errorf("errors = %v", err)
	}
}

func TestFieldErrorMessage(t *testing.T) {
	cause := errors.New("boom")
	tests := []struct {
		err  *FieldError
		want string
	}{
		{&FieldError{Source: "file", Err: cause}, "conf: file: boom"},
		{&FieldError{Path: "A.B", Source: "default", Err: cause}, "conf: A.B (default): boom"},
		{&FieldError{Path: "A", Source: "flag", Err: cause, key: "-a"}, "conf: A (flag -a): boom"},
		{&FieldError{Path: "A", Source: "validate"}, "conf: A (validate): invalid"},
	}
	for _, tt := range tests {
		if got := tt.err.Error(); got != tt.want {
			t.Errorf("Error() = %q, want %q", got, tt.want)
		}
	}
	if !errors.Is(&FieldError{Err: cause}, cause) {
		t.Error("Unwrap does not return the cause")
	}
}

func TestSourceTarget(t *testing.T) {
	var n int
	type config struct{ A string }
	sources := map[string]Source{
		"env":  Lookup("", mapLookup(nil)),
		"file": File(writeFile(t, "c.json", "{}"), decodeJSON),
		"flag": Flags(newFlagSet(), nil),
	}
	for name, source := range sources {
		for _, cfg := range []any{nil, &n, config{}, (*config)(nil)} {
			err := source(cfg)
			fe, ok := errors.AsType[*FieldError](err)
			if !ok || fe.Source != name {
				t.Errorf("%s source with %T: error = %v", name, cfg, err)
			}
		}
	}
}

type DeepBase struct{}

func (DeepBase) Validate() error {
	calls = append(calls, "deep")
	return nil
}

type middle struct{ DeepBase }

// deepPromoted embeds an unexported struct that embeds an exported struct with
// Validate: the method is promoted twice and must still run once.
type deepPromoted struct{ middle }

func TestValidateDeepPromotion(t *testing.T) {
	calls = nil
	if _, err := Load[deepPromoted](); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, " "); got != "deep" {
		t.Errorf("calls = %q, want one call", got)
	}
}

func TestSecretValueHidden(t *testing.T) {
	type config struct {
		Port  int      `env:"PORT" default:"s3cret-default" secret:"true"`
		Level upper    `env:"LEVEL" secret:"true"`
		Pin   int      `flag:"pin" secret:"true"`
		Ch    chan int `env:"CH" secret:"true"`
		Plain int      `env:"PLAIN"`
	}
	_, err := Load[config](
		Lookup("", mapLookup(map[string]string{"PORT": "s3cret-env", "LEVEL": "", "CH": "x", "PLAIN": "visible"})),
		Flags(newFlagSet(), []string{"-pin", "s3cret-flag"}),
	)
	msg := err.Error()
	if strings.Contains(msg, "s3cret") {
		t.Errorf("a secret value leaked:\n%s", msg)
	}
	for _, want := range []string{
		"Port (default): invalid int (value hidden)",
		"Port (env PORT): invalid int (value hidden)",
		"Level (env LEVEL): invalid conf.upper (value hidden)",
		"Pin (flag -pin): invalid int (value hidden)",
		"Ch (env CH): unsupported type chan int",
		`Plain (env PLAIN): invalid int "visible"`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
}

type joinedProblems struct {
	A int `env:"A"`
}

func (joinedProblems) Validate() error {
	return errors.Join(errors.New("first"), errors.New("second"))
}

// Each problem a Validate method joins gets a line, and a field path, of
// its own.
func TestValidateJoinedProblems(t *testing.T) {
	_, err := Load[struct {
		Section joinedProblems
	}]()
	fes := fieldErrors(t, err)
	if len(fes) != 2 || fes[0].Path != "Section" || fes[1].Error() != "conf: Section (validate): second" {
		t.Fatalf("errors = %v", err)
	}
}

func TestSecretStructMakesFieldsSecret(t *testing.T) {
	type credentials struct {
		User string `env:"USER"`
		Pin  int    `env:"PIN"`
		Note string
	}
	type config struct {
		Admin credentials `json:"admin" env:"ADMIN" secret:"true"`
		Guest credentials `json:"guest" env:"GUEST"`
	}
	var secrets []string
	for f := range Fields[config]() {
		if f.Secret {
			secrets = append(secrets, f.Path)
		}
	}
	if want := []string{"Admin.User", "Admin.Pin"}; !slices.Equal(secrets, want) {
		t.Fatalf("secret fields = %v", secrets)
	}
	_, err := Load[config](Lookup("", mapLookup(map[string]string{"ADMIN_PIN": "s3cret", "GUEST_PIN": "visible"})))
	msg := err.Error()
	if strings.Contains(msg, "s3cret") || !strings.Contains(msg, "Admin.Pin (env ADMIN_PIN): invalid int (value hidden)") || !strings.Contains(msg, `"visible"`) {
		t.Fatalf("errors = %s", msg)
	}
	names := Program{Name: "app", Keys: "json"}.SecretNames[config]()
	if want := []string{"admin", "User", "Pin", "Note"}; !slices.Equal(names, want) {
		t.Fatalf("SecretNames = %v", names)
	}
}

func TestLeafTagsOnWalkedStruct(t *testing.T) {
	type section struct {
		URL string `json:"url" env:"URL"`
	}
	type config struct {
		Database section `json:"database" env:"DB" required:"true"`
		Cache    section `json:"cache" usage:"cache settings"`
		section  `required:"true"`
		Plain    section `json:"plain"`
	}
	_, err := Load[config]()
	var got []string
	for _, fe := range fieldErrors(t, err) {
		if fe.Source != "tag" || !errors.Is(fe, errLeafTag) {
			t.Errorf("%v", fe)
		}
		got = append(got, fe.Path)
	}
	if want := []string{"Database", "Cache", "section"}; !slices.Equal(got, want) {
		t.Fatalf("paths = %v (%v)", got, err)
	}
	_, err = Program{Name: "app", Keys: "json"}.Load[config](nil)
	if !strings.Contains(err.Error(), "conf: database (tag): only a field with a value can be tagged required or usage") {
		t.Fatalf("errors = %v", err)
	}
}
