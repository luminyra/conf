// Package consul loads configuration from a Consul KV entry, at startup with
// [KV], and again whenever the entry changes with [Changes] and a
// conf.Live configuration.
package consul

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/luminyra/conf"
)

// KVConfig selects a Consul KV entry and controls its startup read. Its tags
// let github.com/luminyra/conf and TOML or JSON decoders fill it; nest it in
// a bootstrap configuration under env:"CONSUL" to read CONSUL_ADDR,
// CONSUL_KEY, CONSUL_TOKEN, CONSUL_TIMEOUT and CONSUL_OPTIONAL, with the
// program's prefix when it has one. The names follow conf's prefixes, not
// HashiCorp's CONSUL_HTTP_ADDR and CONSUL_HTTP_TOKEN, which are not read.
// The configuration that names the entry cannot come from the entry, so
// load it before the program's configuration, such as with conf.Load and
// conf.Env.
type KVConfig struct {
	// Addr is the agent URL. It defaults to http://127.0.0.1:8500.
	Addr string `toml:"addr" json:"addr" env:"ADDR" default:"http://127.0.0.1:8500" usage:"Consul agent URL"`
	// Key is the required KV path, including any directory prefix.
	Key string `toml:"key" json:"key" env:"KEY" required:"true" usage:"Consul KV path of the configuration document"`
	// Token is an optional ACL token.
	Token string `toml:"token" json:"token" env:"TOKEN" secret:"true" usage:"Consul ACL token"`
	// Timeout bounds the request, including the response body. The default is five seconds.
	Timeout time.Duration `toml:"timeout" json:"timeout" env:"TIMEOUT" default:"5s" usage:"time limit of the Consul request"`
	// Optional leaves the current configuration in place when the key is missing.
	Optional bool `toml:"optional" json:"optional" env:"OPTIONAL" usage:"carry on without the document when the key is missing"`
	// Client optionally supplies an HTTP client. It is not configurable.
	Client *http.Client `toml:"-" json:"-"`
}

// Validate reports an invalid agent address or a negative timeout, each
// named by its key, so that conf reports them as fields such as
// consul.addr. An empty Key is left to the required tag and to KV.
func (cfg KVConfig) Validate() error {
	var errs []error
	if _, err := agentURL(cfg.Addr); err != nil {
		errs = append(errs, fieldError{"addr", err})
	}
	if cfg.Timeout < 0 {
		errs = append(errs, fieldError{"timeout", errors.New("must not be negative")})
	}
	return errors.Join(errs...)
}

// fieldError is an error about one setting of KVConfig. conf reports each as
// a FieldError of its own, with Field set to the key.
type fieldError struct {
	field string
	err   error
}

func (e fieldError) Error() string { return e.field + ": " + e.err.Error() }
func (e fieldError) Field() string { return e.field }
func (e fieldError) Unwrap() error { return e.err }

var errInvalidAddr = errors.New("invalid agent address")

// maxValue bounds the KV response that KV reads. Consul itself limits a KV
// value to 512 KiB by default; the margin leaves room for raised limits.
const maxValue = 1 << 20

// agentURL parses addr, or the default address when it is empty, as an
// http or https URL without credentials.
func agentURL(addr string) (*url.URL, error) {
	base, err := url.Parse(cmp.Or(addr, "http://127.0.0.1:8500"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil {
		return nil, errInvalidAddr
	}
	return base, nil
}

// KV returns a source that decodes the raw value of one Consul key during
// conf.Load, or [conf.Program.Load] when it is one of the program's Sources.
// Its errors are [*conf.FieldError] values with the source "consul" that wrap
// the cause, such as the decoder's error or [context.DeadlineExceeded]. Like
// [conf.File], a decode error carries what the decoder reports, which for
// some decoders quotes part of the document.
func KV(cfg KVConfig, decode func(data []byte, v any) error) conf.Source {
	return func(v any) error {
		fail := func(reason string) error {
			return &conf.FieldError{Source: "consul", Err: fmt.Errorf("key %q: %s", cfg.Key, reason)}
		}
		// wrap keeps the cause, so that errors.Is can tell a timeout from a
		// refused connection. Neither the request nor its errors carry the
		// token, which travels in a header.
		wrap := func(reason string, err error) error {
			return &conf.FieldError{Source: "consul", Err: fmt.Errorf("key %q: %s: %w", cfg.Key, reason, err)}
		}
		if cfg.Key == "" || decode == nil {
			return fail("a key and decoder are required")
		}
		base, err := agentURL(cfg.Addr)
		if err != nil {
			return fail("invalid agent address")
		}
		if cfg.Timeout < 0 {
			return fail("negative timeout")
		}
		base.Path = strings.TrimSuffix(base.Path, "/") + "/v1/kv/" + cfg.Key
		base.RawPath, base.RawQuery = "", "raw"
		ctx, cancel := context.WithTimeout(context.Background(), cmp.Or(cfg.Timeout, 5*time.Second))
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
		if err != nil {
			return wrap("invalid request", err)
		}
		if cfg.Token != "" {
			req.Header.Set("X-Consul-Token", cfg.Token)
		}
		// Redirects can cross trust boundaries. Never forward an ACL token to another agent.
		client := *cmp.Or(cfg.Client, http.DefaultClient)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		resp, err := client.Do(req)
		if err != nil {
			return wrap("agent request failed", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound && cfg.Optional {
			return nil
		}
		if resp.StatusCode != http.StatusOK {
			return fail(fmt.Sprintf("agent returned HTTP %d", resp.StatusCode))
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxValue+1))
		if err != nil {
			return wrap("could not read response", err)
		}
		if len(data) > maxValue {
			return fail(fmt.Sprintf("value is larger than %d bytes", maxValue))
		}
		if err := decode(data, v); err != nil {
			return wrap("could not decode value", err)
		}
		return nil
	}
}
