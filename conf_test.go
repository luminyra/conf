package conf

import (
	"errors"
	"strings"
	"testing"
	"time"
)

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
	tests := []struct {
		name    string
		sources []Source
		want    layered
	}{
		{"defaults", nil, layered{":8080", 4, 30 * time.Second, "app"}},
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
