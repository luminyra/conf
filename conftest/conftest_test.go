package conftest_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/luminyra/conf"
	"github.com/luminyra/conf/conftest"
)

// recorder keeps what a test would fail with.
type recorder struct {
	testing.TB
	failures []string
}

func (r *recorder) Helper()           {}
func (r *recorder) Error(args ...any) { r.failures = append(r.failures, fmt.Sprint(args...)) }

type service struct {
	Name    string    `json:"name"`
	Keys    []string  `json:"keys" secret:"true"`
	Webhook *endpoint `json:"webhook"`
}

type endpoint struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	Secret  []byte `json:"secret" secret:"true"`
}

type inner struct {
	Token string `json:"token" secret:"true"`
}

type config struct {
	inner
	Store struct {
		URL string `json:"url"`
	} `json:"store" secret:"true"`
	Services   []service           `json:"services"`
	ByRegion   map[string]endpoint `json:"by_region"`
	AppSecrets map[string][]string `json:"app_secrets" secret:"true"`
	PublicKey  string              `json:"public_key"`
	ConsulKey  string              `json:"consul_key"`
	TokenTTL   string              `json:"token_ttl"`
	Next       *config             `json:"next"`
}

const valid = `{"token": "token-of-mine", "store": {"url": "nats://me:pass-word@127.0.0.1:1"},
	"services": [{"name": "a", "keys": ["key-one", "key-two"], "webhook": {"url": "https://me:hook-word@a.example"}}],
	"by_region": {"eu": {"url": "https://eu.example", "secret": "c2VjcmV0LW9uZQ=="}}}`

func secrets(run func(ctx context.Context, cfg config, log *slog.Logger) error) conftest.Secrets[config] {
	program := conf.Program{Name: "app", Keys: "json", Decode: func(data []byte, v any) error {
		if json.Unmarshal(data, v) != nil {
			return errors.New("malformed")
		}
		return nil
	}}
	s := conftest.Secrets[config]{Program: program, Encode: json.Marshal, Public: []string{"consul_key"}}
	if run != nil {
		s.Config = valid
		s.Run = func(ctx context.Context, args []string, out io.Writer) error {
			cfg, err := program.Load[config](args)
			if err != nil {
				return err
			}
			return run(ctx, cfg, slog.New(slog.NewTextHandler(out, nil)))
		}
	}
	return s
}

func check[T any](t *testing.T, s conftest.Secrets[T]) []string {
	t.Helper()
	r := &recorder{TB: t}
	conftest.HidesSecrets(r, s)
	return r.failures
}

func TestHidesSecrets(t *testing.T) {
	conftest.HidesSecrets(t, secrets(nil))

	runs, canceled := 0, false
	s := secrets(func(ctx context.Context, cfg config, log *slog.Logger) error {
		runs++
		log.Info("starting", slog.Any("config", conf.Redact(cfg)))
		if runs == 1 {
			<-ctx.Done()
			canceled = true
		}
		return errors.New("no server")
	})
	s.Timeout = 1
	conftest.HidesSecrets(t, s)
	// Config as it is, then 5 values for each of 4 secrets, 6 for the []byte,
	// for which the number loads too, and 3 for each of the 2 addresses that
	// are not secret.
	if !canceled || runs != 1+4*5+6+2*3 {
		t.Errorf("%d runs, canceled: %v", runs, canceled)
	}
}

func TestReportsWhatAStartShows(t *testing.T) {
	for name, tc := range map[string]struct {
		run  func(context.Context, config, *slog.Logger) error
		want string
	}{
		"in the log":   {func(_ context.Context, cfg config, log *slog.Logger) error { log.Info(cfg.Token); return nil }, "a start shows a secret"},
		"in the error": {func(_ context.Context, cfg config, _ *slog.Logger) error { return errors.New(cfg.Services[0].Keys[1]) }, "a start shows a secret"},
		"the password of a public address": {func(_ context.Context, cfg config, _ *slog.Logger) error {
			return errors.New(cfg.Services[0].Webhook.URL)
		}, "a start shows a secret"},
		"malformed": {func(_ context.Context, cfg config, _ *slog.Logger) error {
			_, err := url.Parse(cfg.Store.URL)
			return err
		}, "a start with a malformed store.url shows it"},
		"a word in place of a secret address": {func(_ context.Context, cfg config, _ *slog.Logger) error {
			if !strings.Contains(cfg.Store.URL, ":") {
				return errors.New("lookup " + cfg.Store.URL)
			}
			return nil
		}, "a start with a malformed store.url shows it"},
	} {
		if got := strings.Join(check(t, secrets(tc.run)), "\n"); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
	s := secrets(func(context.Context, config, *slog.Logger) error { return nil })
	s.Config = "nope"
	if got := check(t, s); len(got) != 1 || !strings.Contains(got[0], "Config does not load") {
		t.Errorf("%q", got)
	}
}

func TestReportsTags(t *testing.T) {
	type open struct {
		APIKey    string
		Passwords []string
		KeyFile   string
		KeyID     string
		Other     string
	}
	s := conftest.Secrets[open]{
		Program: conf.Program{Name: "app", Decode: json.Unmarshal},
		Encode:  json.Marshal,
		Public:  []string{"Other"},
	}
	got := strings.Join(check(t, s), "\n")
	for _, want := range []string{"APIKey is not tagged", "Passwords is not tagged", "Other is listed as Public", "the log shows a secret"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	for _, not := range []string{"KeyFile", "KeyID"} {
		if strings.Contains(got, not+" is") {
			t.Errorf("%s in %q", not, got)
		}
	}
}

type quoting struct {
	Password string `json:"password" secret:"true"`
}

func (q quoting) Validate() error { return fmt.Errorf("bad password %q", q.Password) }

func TestReportsErrors(t *testing.T) {
	s := conftest.Secrets[quoting]{Program: conf.Program{Name: "app", Keys: "json", Decode: json.Unmarshal}, Encode: json.Marshal}
	if got := check(t, s); len(got) == 0 || !strings.Contains(got[0], "does not load shows a secret") {
		t.Errorf("%q", got)
	}
	s.Encode = func(any) ([]byte, error) { return nil, errors.New("no") }
	if got := check(t, s); len(got) != 1 || !strings.Contains(got[0], "cannot write") {
		t.Errorf("%q", got)
	}
}
