package conf

import (
	"errors"
	"flag"
	"strings"
	"testing"
	"time"
)

type flagConfig struct {
	Addr    string        `flag:"addr" default:":8080" usage:"listen address"`
	Verbose bool          `flag:"verbose" usage:"log more"`
	Debug   *bool         `flag:"debug"`
	Timeout time.Duration `flag:"timeout" env:"TIMEOUT" default:"5s"`
	Token   string        `flag:"token" default:"t0ken" secret:"true" usage:"API token"`
	Tags    []string      `flag:"tag"`
	Hidden  string        `flag:"-" default:"x"`
}

func TestFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want func(c flagConfig) bool
	}{
		{"none given keeps earlier", nil, map[string]string{"TIMEOUT": "9s"}, func(c flagConfig) bool {
			return c.Addr == ":8080" && !c.Verbose && c.Debug == nil && c.Timeout == 9*time.Second
		}},
		{"bool without value", []string{"-verbose", "-debug"}, nil, func(c flagConfig) bool {
			return c.Verbose && c.Debug != nil && *c.Debug
		}},
		{"bool false", []string{"-verbose=false"}, nil, func(c flagConfig) bool { return !c.Verbose }},
		{"values", []string{"-addr", ":1", "--timeout=1s", "-tag", "a,b"}, map[string]string{"TIMEOUT": "9s"},
			func(c flagConfig) bool {
				return c.Addr == ":1" && c.Timeout == time.Second && len(c.Tags) == 2
			}},
		{"last wins", []string{"-addr", ":1", "-addr", ":2"}, nil, func(c flagConfig) bool { return c.Addr == ":2" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFlagSet()
			cfg, err := Load[flagConfig](Lookup("", mapLookup(tt.env)), Flags(fs, tt.args))
			if err != nil {
				t.Fatal(err)
			}
			if !tt.want(cfg) {
				t.Errorf("got %+v", cfg)
			}
		})
	}
}

func TestFlagsHelp(t *testing.T) {
	fs := newFlagSet()
	var out strings.Builder
	fs.SetOutput(&out)
	_, err := Load[flagConfig](Lookup("", mapLookup(map[string]string{"TIMEOUT": "9s"})), Flags(fs, []string{"-h"}))
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("error = %v", err)
	}
	help := out.String()
	for _, want := range []string{"listen address (default :8080)", "(default 9s)", "API token"} {
		if !strings.Contains(help, want) {
			t.Errorf("help lacks %q:\n%s", want, help)
		}
	}
	if strings.Contains(help, "t0ken") || strings.Contains(help, "default false") {
		t.Errorf("help shows a secret default:\n%s", help)
	}
	if fs.Lookup("hidden") != nil || fs.Lookup("-") != nil {
		t.Error(`flag:"-" defined a flag`)
	}
}

func TestFlagsArgs(t *testing.T) {
	fs := newFlagSet()
	if _, err := Load[flagConfig](Flags(fs, []string{"-verbose", "serve", "-addr", "x"})); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fs.Args(), " "); got != "serve -addr x" {
		t.Errorf("Args() = %q", got)
	}
}

func TestFlagsErrors(t *testing.T) {
	tests := []struct {
		name  string
		setup func(fs *flag.FlagSet)
		args  []string
		want  string
	}{
		{"bad value", nil, []string{"-timeout", "soon"}, `conf: Timeout (flag -timeout): invalid duration "soon"`},
		{"bad value then unknown flag", nil, []string{"-timeout", "soon", "-nope"},
			"conf: Timeout (flag -timeout): invalid duration \"soon\"\nconf: flag: flag provided but not defined: -nope"},
		{"unknown flag", nil, []string{"-nope"}, "conf: flag: flag provided but not defined: -nope"},
		{"already defined", func(fs *flag.FlagSet) { fs.String("addr", "", "") }, nil, "conf: Addr (flag -addr): flag already defined"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := newFlagSet()
			if tt.setup != nil {
				tt.setup(fs)
			}
			_, err := Load[flagConfig](Flags(fs, tt.args))
			fieldErrors(t, err)
			if err.Error() != tt.want {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestFlagsIgnoresForeignFlags(t *testing.T) {
	fs := newFlagSet()
	other := fs.String("other", "", "")
	cfg, err := Load[flagConfig](Flags(fs, []string{"-other", "o", "-addr", ":3"}))
	if err != nil || cfg.Addr != ":3" || *other != "o" {
		t.Errorf("got %+v, %q, %v", cfg, *other, err)
	}
}
