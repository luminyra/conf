// Package conftest tests that a program keeps the secrets in its
// configuration out of its log and its errors:
//
//	func TestHidesSecrets(t *testing.T) {
//		conftest.HidesSecrets(t, conftest.Secrets[Config]{
//			Program: program,
//			Encode:  toml.Marshal,
//			Public:  []string{"consul.key"},
//			Config:  validConfig,
//			Run: func(ctx context.Context, args []string, out io.Writer) error {
//				return app.Run(ctx, args, app.Options{Log: out, Lookup: noEnv})
//			},
//		})
//	}
package conftest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/luminyra/conf"
)

// Secrets describes a program that reads the configuration T.
type Secrets[T any] struct {
	// Program is how the program loads T. A nil Lookup reads an empty
	// environment, not the process's.
	Program conf.Program
	// Encode writes a T as a configuration file that Program reads, such as
	// toml.Marshal from github.com/luminyra/codec/toml.
	Encode func(v any) ([]byte, error)
	// Public lists the settings that are named like a secret and are none,
	// such as the "consul.key" of a document: the names in the file, joined with dots,
	// without the indexes of lists and the keys of maps.
	Public []string

	// Config is a configuration file that the program accepts, with every
	// secret it can use set, and with servers that do not answer, such as
	// 127.0.0.1:1, so that a start fails soon. Without Run it is not used.
	Config string
	// Run starts the program with args, as its main function does, writes
	// its log to out, and returns when ctx ends or the start fails. It is
	// called once for each secret and way to get it wrong. Nil starts
	// nothing: only loading and logging the configuration are tested.
	Run func(ctx context.Context, args []string, out io.Writer) error
	// Timeout bounds each call of Run. Zero means 3 seconds.
	Timeout time.Duration
}

// HidesSecrets fails t for each setting of T that could show a secret:
//
//   - one whose name says that it holds a secret, such as password, token,
//     api_key or a list named secrets, but not public_key, and that is not tagged secret:"true"
//     nor listed as Public;
//   - one whose value [conf.Program.Redact] shows, so the log would;
//   - one whose value an error of Load quotes, when the value is malformed or
//     a number that lacks its quotation marks;
//   - with Run, one whose value the program logs or returns in an error as it
//     starts, with Config as it is and with that one value malformed.
//
// The passwords in addresses, the settings named url, endpoint, origin or dsn,
// are looked for in the same way, whether they are tagged or not. A token in the
// query of one must not show in the log of the configuration. A word in the
// place of an address, which may be the name of a server, must not show when the
// setting is tagged secret.
func HidesSecrets[T any](t testing.TB, s Secrets[T]) {
	t.Helper()
	for _, p := range s.problems(t.Context(), t.TempDir()) {
		t.Error(p)
	}
}

const (
	mark   = "S3cretM4rk"
	number = "918273645546"

	// query is an address that works, so it is looked for in the log only:
	// the error of a request quotes the address.
	query = "https://host.invalid:1/hook?token=" + mark
)

// shapes are the wrong values given to the settings. All hold mark, or are
// number. The first is no address, so addresses that are not secret do not
// get it.
var shapes = []string{
	mark,
	"https://user:" + mark + "@host.invalid:1",
	"nats://user:" + mark + "%zz@host.invalid:1",
	"postgres://user:pa/" + mark + "@host.invalid:x/db",
	"host=host.invalid port=x user=user password=" + mark,
	number,
}

func (s Secrets[T]) problems(ctx context.Context, dir string) []string {
	if s.Program.Lookup == nil {
		s.Program.Lookup = func(string) (string, bool) { return "", false }
	}
	var out []string
	report := func(format string, args ...any) {
		if p := fmt.Sprintf(format, args...); !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	s.checkTags(report)
	path := filepath.Join(dir, "config")
	for _, shape := range append(slices.Clone(shapes), query) {
		for _, enabled := range []bool{false, true} {
			cfg := new(T)
			w := walker{tag: s.Program.Keys, fill: true}
			w.text = func(f setting, v reflect.Value) {
				if f.marked(s.Public, shape) {
					setText(v, shape)
				}
			}
			w.flag = func(f setting, v reflect.Value) {
				if f.name() == "enabled" {
					v.SetBool(enabled)
				}
			}
			w.walk(cfg)
			for _, line := range s.logged(*cfg) {
				if leaks(line) {
					report("the log shows a secret: %s", around(line))
				}
			}
			if shape == query {
				continue
			}
			if err := s.write(path, *cfg); err != nil {
				report("cannot write the configuration as a file: %v", err)
				continue
			}
			var help bytes.Buffer
			s.Program.Output = &help
			_, err := s.Program.Load[T]([]string{"-config", path})
			if text := fmt.Sprint(err, help.String()); leaks(text) {
				report("the error of a configuration that does not load shows a secret: %s", around(text))
			}
		}
	}
	if s.Run != nil {
		s.checkRun(ctx, path, report)
	}
	return out
}

// checkTags reports the settings that are secret by name only, and the names
// in Public that are of no such setting.
func (s Secrets[T]) checkTags(report func(string, ...any)) {
	used := map[string]bool{}
	w := walker{tag: s.Program.Keys, fill: true}
	w.text = func(f setting, _ reflect.Value) {
		if f.secret || !f.namedSecret() {
			return
		}
		if slices.Contains(s.Public, f.key) {
			used[f.key] = true
			return
		}
		report("%s is not tagged secret:\"true\"; tag it, or list it as Public", f.key)
	}
	w.walk(new(T))
	for _, key := range s.Public {
		if !used[key] {
			report("%s is listed as Public, but no setting named like a secret and not tagged as one has that key", key)
		}
	}
}

// logged returns the log lines of cfg, as text and as JSON.
func (s Secrets[T]) logged(cfg T) []string {
	var text, json bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("", slog.Any("config", s.Program.Redact(cfg)))
	slog.New(slog.NewJSONHandler(&json, nil)).Info("", slog.Any("config", s.Program.Redact(cfg)))
	return []string{text.String(), json.String()}
}

// write writes cfg as a file, with number as a number.
func (s Secrets[T]) write(path string, cfg T) error {
	data, err := s.Encode(cfg)
	if err != nil {
		return err
	}
	data = bytes.ReplaceAll(data, []byte(`"`+number+`"`), []byte(number))
	return os.WriteFile(path, data, 0o600)
}

// checkRun runs the program with Config, and once more for each secret or
// address in it and each shape.
func (s Secrets[T]) checkRun(ctx context.Context, path string, report func(string, ...any)) {
	if err := os.WriteFile(path, []byte(s.Config), 0o600); err != nil {
		report("%v", err)
		return
	}
	load := func() (T, error) { return s.Program.Load[T]([]string{"-config", path}) }
	cfg, err := load()
	if err != nil {
		report("Config does not load: %v", err)
		return
	}
	var values, keys []string
	names := map[string]bool{} // the settings that may name a server
	w := walker{tag: s.Program.Keys}
	w.text = func(f setting, v reflect.Value) {
		text := textOf(v)
		if text == "" || !f.marked(s.Public, shapes[1]) {
			return
		}
		keys = append(keys, f.place)
		names[f.place] = f.address() && !f.secret
		if f.secret {
			values = append(values, text)
		}
		if u, err := url.Parse(text); err == nil && u.User != nil {
			if password, _ := u.User.Password(); password != "" {
				values = append(values, password)
			}
		}
	}
	w.walk(&cfg)
	said := s.run(ctx, path)
	for _, value := range values {
		// What is as short as a word may be one.
		if len(value) >= 6 && strings.Contains(said, value) {
			report("a start shows a secret: %s", strings.ReplaceAll(said, value, "<secret>"))
		}
	}
	for _, key := range keys {
		for _, shape := range shapes {
			// An address of one word is the name of a server, which an
			// error may tell, unless the setting is secret.
			if names[key] && !isAddress(shape) {
				continue
			}
			wrong := cfg // its lists are shared, so each value is put back
			var old string
			change := func(to func(old string) string) {
				w := walker{tag: s.Program.Keys}
				w.text = func(f setting, v reflect.Value) {
					if f.place == key && f.marked(s.Public, shape) {
						old = textOf(v)
						setText(v, to(old))
					}
				}
				w.walk(&wrong)
			}
			change(func(string) string { return shape })
			if old == "" {
				continue
			}
			err := s.write(path, wrong)
			before := old
			change(func(string) string { return before })
			if err != nil {
				report("cannot write the configuration as a file: %v", err)
				continue
			}
			if said := s.run(ctx, path); leaks(said) {
				report("a start with a malformed %s shows it: %s", key, around(said))
			}
		}
	}
}

// run starts the program and returns its log and its error.
func (s Secrets[T]) run(ctx context.Context, path string) string {
	timeout := s.Timeout
	if timeout == 0 {
		timeout = 3 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var log buffer
	err := s.Run(ctx, []string{"-config", path}, &log)
	return log.String() + fmt.Sprint(err)
}

func leaks(text string) bool {
	return strings.Contains(text, mark) || strings.Contains(text, number)
}

// around returns the part of text next to the value that it shows.
func around(text string) string {
	i := strings.Index(text, mark)
	if i < 0 {
		i = strings.Index(text, number)
	}
	return strings.TrimSpace(text[max(0, i-160):min(len(text), i+80)])
}
