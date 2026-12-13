// Package consul loads configuration from a Consul KV entry at startup.
package consul

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/luminyra/conf"
)

// KVConfig selects a Consul KV entry and controls its startup read.
type KVConfig struct {
	// Addr is the agent URL. It defaults to http://127.0.0.1:8500.
	Addr string
	// Key is the required KV path, including any directory prefix.
	Key string
	// Token is an optional ACL token.
	Token string
	// Timeout bounds the request, including the response body. The default is five seconds.
	Timeout time.Duration
	// Optional leaves the current configuration in place when the key is missing.
	Optional bool
	// Client optionally supplies an HTTP client.
	Client *http.Client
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
		base, err := url.Parse(cmp.Or(cfg.Addr, "http://127.0.0.1:8500"))
		if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" || base.User != nil {
			return fail("invalid agent address")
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
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return wrap("could not read response", err)
		}
		if err := decode(data, v); err != nil {
			return wrap("could not decode value", err)
		}
		return nil
	}
}
