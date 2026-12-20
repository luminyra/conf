package consul

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/conf"
	"github.com/luminyra/resil"
)

// Timing of [Changes], variables so that tests can shorten them.
var (
	changesWait       = 5 * time.Minute  // how long Consul holds a blocking query
	changesMinBackoff = time.Second      // first wait after a failed request
	changesMaxBackoff = 30 * time.Second // longest wait between failed requests
	changesMinGap     = time.Second      // shortest time between two successful queries
)

// Changes returns a trigger that notifies a conf.Live configuration when
// the Consul KV entry that cfg selects changes, so that a [KV] source for
// the same entry reads it again:
//
//	kv := consul.KVConfig{Key: "orders/config.toml"}
//	program := conf.Program{
//		Name: "orders", Decode: toml.Unmarshal, Keys: "toml",
//		Sources: []conf.Source{consul.KV(kv, toml.Unmarshal)},
//	}
//	live, err := program.Watch[Config](os.Args[1:], consul.Changes(kv))
//
// It holds a blocking query on the entry, which Consul answers as soon as
// the entry's modify index moves, and at the latest after five minutes, so
// a change shows within the reload debounce and an idle entry costs one
// request every few minutes. It notifies once when it starts, when the
// index moves, including when the entry is created or deleted, and when the
// agent fails, so that the KV source reports the failure through the
// Live's OnError functions; it then retries with a backoff of one second
// doubling to thirty. Queries start at least a second apart, because Consul
// can answer a blocking query early with an unchanged index. Cfg.Timeout bounds each request beyond the time
// Consul holds it. As with KV, the token travels in a header and redirects
// are not followed.
//
// Changes returns an error, which the Live reports, only when cfg names no
// key, has an invalid address or a timeout incompatible with blocking queries; otherwise it runs
// until its context is done.
func Changes(cfg KVConfig) conf.Trigger {
	return func(ctx context.Context, notify func()) error {
		if cfg.Key == "" {
			return errors.New("consul: Changes needs a key")
		}
		base, err := agentURL(cfg.Addr)
		if err != nil {
			return fmt.Errorf("consul: Changes: %w", err)
		}
		if cfg.Timeout < 0 {
			return errors.New("consul: Changes: negative timeout")
		}
		base.Path = strings.TrimSuffix(base.Path, "/") + "/v1/kv/" + cfg.Key
		base.RawPath = ""
		endpoint := base.String()
		client := *cmp.Or(cfg.Client, http.DefaultClient)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		limit := changesWait + changesWait/16 + cmp.Or(cfg.Timeout, 5*time.Second) // Consul adds up to wait/16 of jitter

		if limit <= 0 || client.Timeout > 0 && client.Timeout < limit {
			return errors.New("consul: Changes: client timeout must cover the blocking wait, jitter and request timeout")
		}
		var (
			index   uint64 // last index seen; 0 before the first answer
			started bool
			failing bool
			retry   = resil.Retry{Delay: changesMinBackoff, MaxDelay: changesMaxBackoff, Multiplier: 2}
			failed  int // failed requests in a row
		)
		for {
			sent := time.Now()
			next, err := modifyIndex(ctx, &client, endpoint, cfg.Token, index, limit)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				if !failing {
					failing = true
					notify() // the KV source reports what failed
				}
				failed++
				if !retry.Wait(ctx, failed) {
					return nil
				}
				continue
			}
			if !started || failing || next != index {
				notify()
			}
			started, failing, failed = true, false, 0
			// Consul's guidance: an index that goes backwards, such as after
			// a snapshot restore, starts over, and an index is never zero.
			index = max(next, 1)
			// Consul may answer a blocking query early, even with the same
			// index, so space the queries out instead of spinning.
			if wait := changesMinGap - time.Since(sent); wait > 0 {
				if !sleep(ctx, wait) {
					return nil
				}
			}
		}
	}
}

// sleep waits for d and reports false if ctx ends first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// modifyIndex makes one blocking query on endpoint for an index after
// index, or a plain query when index is zero, and returns the index Consul
// reports in X-Consul-Index.
func modifyIndex(ctx context.Context, client *http.Client, endpoint, token string, index uint64, limit time.Duration) (uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	url := endpoint
	if index > 0 {
		url += "?index=" + strconv.FormatUint(index, 10) + "&wait=" + changesWait.String()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	if token != "" {
		req.Header.Set("X-Consul-Token", token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20)) // reuse the connection
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return 0, fmt.Errorf("agent returned HTTP %d", resp.StatusCode)
	}
	next, err := strconv.ParseUint(resp.Header.Get("X-Consul-Index"), 10, 64)
	if err != nil {
		return 0, errors.New("agent sent no X-Consul-Index")
	}
	return next, nil
}
