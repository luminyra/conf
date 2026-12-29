package consul

import (
	"os"
	"slices"
	"strings"

	"github.com/luminyra/conf"
)

// WithKVFromEnv appends a [KV] source to p and returns the matching
// [Changes] trigger for [conf.Program.Watch]. If NAME_CONSUL_KEY is
// unset or empty, it adds no source and returns no triggers.
//
// NAME follows [conf.Program]: p.Name in upper case with dashes turned
// into underscores. The key, NAME_CONSUL_ADDR and NAME_CONSUL_TOKEN are
// read once directly from p.Lookup (by default [os.LookupEnv]), without
// _FILE expansion. The source uses p.Decode and runs before the file,
// environment and flags. Consul is not contacted until load or watch.
func WithKVFromEnv(p conf.Program) (conf.Program, []conf.Trigger) {
	if p.Lookup == nil {
		p.Lookup = os.LookupEnv
	}
	prefix := strings.ToUpper(strings.ReplaceAll(p.Name, "-", "_")) + "_CONSUL_"
	key, ok := p.Lookup(prefix + "KEY")
	if !ok || key == "" {
		return p, nil
	}
	kv := KVConfig{Key: key}
	kv.Addr, _ = p.Lookup(prefix + "ADDR")
	kv.Token, _ = p.Lookup(prefix + "TOKEN")
	p.Sources = append(slices.Clip(p.Sources), KV(kv, p.Decode))
	return p, []conf.Trigger{Changes(kv)}
}
