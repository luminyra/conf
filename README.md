<img align="right" src="https://images.luminyra.dev/luminyra/github/conf/logo-v5.webp" alt="Layered configuration cards in a wooden tray." width="96" height="96">

# conf

[![Go Reference](https://pkg.go.dev/badge/github.com/luminyra/conf.svg)](https://pkg.go.dev/github.com/luminyra/conf)
[![CI](https://github.com/luminyra/conf/actions/workflows/ci.yml/badge.svg)](https://github.com/luminyra/conf/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/luminyra/conf)](https://goreportcard.com/report/github.com/luminyra/conf)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/doc/devel/release)

conf loads your program's configuration into a plain Go struct, from defaults, a file, environment variables and command-line flags, in that order. It reports every problem at once, and logs the result with the secrets hidden.

- **One struct, typed.** Tags on the fields say where each value comes from. After `Load`, configuration is ordinary field access: no `Get("key")`, no global state.
- **Layers you choose.** `File`, `Env` and `Flags` are sources applied in the order you pass them, each overriding the last. A source is just a `func(cfg any) error`.
- **Bring your own decoder.** Your application supplies the decoder. The Luminyra `codec` packages provide strict TOML, JSON and YAML decoding. The core uses the standard library and Luminyra foundation libraries.
- **Secrets done right.** `NAME_FILE` reads a secret mounted as a file, `secret:"true"` hides a field in logs and in the flag help, and `${NAME}` references in files expand only when you ask with `Expand`.
- **Reload without restarting.** `Watch` returns a `Live` configuration that reads every layer again when a file, a signal or a Consul key changes. `Get` returns the current struct without locking; a new one replaces it only when it loads and validates cleanly, and fields tagged `reload:"restart"` keep their value until the next start.
- **Every problem in one run.** A typo in an environment variable, a missing required value and a failed `Validate` all come back together, each as a `*FieldError` that names the field and its source.
- **Testable.** `Lookup` and `Expand` take a lookup function, so tests never touch the process environment.
- **Introspection.** `Fields` lists the configuration, to generate a `.env.example`, help text or documentation from the code.

<p align="center">
  <img src="https://images.luminyra.dev/luminyra/github/conf/cover.webp" alt="A colored-pencil drawing of teal and walnut adjustment dials with brass tabs and a pointer on cream paper." width="640">
</p>

## Contents

- [When to use it](#when-to-use-it) · [Install](#install) · [Getting started](#getting-started)
- [Common tasks](#common-tasks) · [How it works](#how-it-works) · [Performance](#performance) · [API at a glance](#api-at-a-glance)
- [Works with](#works-with) · [Versioning](#versioning) · [Contributing](#contributing)

## When to use it

conf is for services, command-line tools, batch jobs and tests. Most read their configuration once, at startup, and restart to change it: the twelve-factor and container way of running programs. Long-running services that must change routes, limits or feature switches without dropping connections, such as a gateway, watch it instead and reload while they run.

How it compares to the libraries you may know:

| Library | Choose it when | conf instead |
| --- | --- | --- |
| [viper](https://github.com/spf13/viper) | you need key-based access or many remote stores (etcd, Firestore) | uses typed fields and swaps a whole validated struct on reload, instead of changing keys in place |
| [koanf](https://github.com/knadh/koanf) | you need many providers and parsers in a modular tree of keys | fills your struct directly from tags, without a key tree |
| [ardanlabs/conf](https://github.com/ardanlabs/conf) | you like one combined `conf` tag and its generated help | uses separate `env`, `flag` and `default` tags, reads files, and reports all errors at once |
| [kelseyhightower/envconfig](https://github.com/kelseyhightower/envconfig) | you only need environment variables | adds files, flags, `_FILE` secrets and redacted logging |
| [caarlos0/env](https://github.com/caarlos0/env) | you only need environment variables, with many options | adds files and flags, and uses generics for `Load[T]` |

The optional `conf/consul` module reads a document from Consul KV, and watches it for changes. Place its source before the local file so operators can override remote settings; with `Program`, put it in `Program.Sources`.

## Install

```sh
go get github.com/luminyra/conf
```

conf requires Go 1.27 or later and depends only on the standard library and the Luminyra foundation libraries `coll`, `conc`, `fp` and `veto`.

## Getting started

The order service below reads an optional JSON file, the environment under the `APP` prefix and the command line. Copy it into `main.go` and run it with `APP_DATABASE_URL=postgres://db/orders go run . -workers 8`:

```go
package main

import (
	"encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"time"

	"github.com/luminyra/conf"
)

type Config struct {
	Addr        string        `json:"addr" env:"ADDR" flag:"addr" default:":8080" usage:"listen address"`
	DatabaseURL string        `json:"database_url" env:"DATABASE_URL" required:"true" secret:"true" usage:"Postgres URL"`
	Workers     int           `json:"workers" env:"WORKERS" flag:"workers" default:"4" usage:"number of workers"`
	Timeout     time.Duration `json:"timeout" env:"TIMEOUT" default:"30s"`
	Regions     []string      `json:"regions" env:"REGIONS"`
}

func main() {
	log.SetFlags(0) // Keep the example log independent of the current time.
	cfg, err := conf.Load[Config](
		conf.OptionalFile("app.json", conf.Expand(decodeJSON, os.LookupEnv)),
		conf.Env("APP"), // APP_ADDR, APP_DATABASE_URL, APP_DATABASE_URL_FILE...
		conf.Flags(flag.CommandLine, os.Args[1:]),
	)
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err) // every problem, one per line
		os.Exit(2)
	}
	slog.Info("config loaded", "config", conf.Redact(cfg))
}

// decodeJSON decodes with encoding/json/v2, rejects unknown members, so a
// misspelled key fails at startup, and reads durations such as "30s".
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
```

It writes this record to standard error.

```text
INFO config loaded config.Addr=:8080 config.DatabaseURL=*** config.Workers=8 config.Timeout=30s config.Regions=[]
```

Three things to notice:

1. **The struct is the configuration.** `cfg.Workers` is an `int`; there is nothing to look up at run time and nothing to get wrong after startup.
2. **Later sources win.** The default says 4 workers, the flag says 8, and the flag came last.
3. **Secrets stay secret.** `Redact` shows `***` for the database URL, and `-h` would not print its value either.

## Common tasks

### Load a service's configuration in one call

```go
cfg, err := conf.Program{Name: "orders", Decode: toml.Unmarshal, Keys: "toml"}.Load[Config](os.Args[1:])
if errors.Is(err, flag.ErrHelp) {
	os.Exit(0)
}
```

`Program` wires the usual layers for a long-running service: the defaults, then the TOML file that `-config` names, then the flags tagged in `Config`. `orders -h` lists the flags and every setting of the file with its usage, default, and whether it is required or secret. With `Keys: "toml"`, the help and the errors name settings by their keys, such as `database.url`, rather than their Go paths, and `program.Redact(cfg)` logs the configuration under those keys, with the secrets hidden. `program.SecretNames[Config]()` gives the names of the secret fields, such as `signing_keys`, so a log handler can mask them wherever else they appear.

The flags are the whole command line. An argument that is not a flag, such as a mistyped subcommand, is an error, because Go's `flag` package stops reading there and would skip a `-config` after it. Give a bool flag its value with an equals sign: `-verbose=false`, not `-verbose false`. A command with subcommands takes the subcommand off the arguments before it calls `Load`.

Set `Env: true` to read the environment as well: `ORDERS_CONFIG` then names the file when `-config` does not, `${NAME}` in the file is expanded from the environment, and the `ORDERS_` variables override the file. The help then lists the variables instead of the keys.

To read a remote document as well, such as a Consul KV entry, add its source to `Sources`. Sources run after the defaults and before the file, so the file, the environment and the flags override them; `-h` does not run them:

```go
program := conf.Program{
	Name: "orders", Decode: toml.Unmarshal, Keys: "toml", Env: true,
	Sources: []conf.Source{consul.KV(consul.KVConfig{Key: "orders/config.toml"}, toml.Unmarshal)},
}
cfg, err := program.Load[Config](os.Args[1:])
```

A missing required setting is reported with what would set it, such as `conf: database.url (required): missing value; set ORDERS_DATABASE_URL or -database-url`.

### Reload the configuration while the program runs

`Watch` loads the configuration like `Load` and returns a `*conf.Live[T]`. `Run` runs the triggers and reloads each time one fires, until its context ends; its signature fits `srv.Worker`:

```go
live, err := conf.Watch[Config](conf.Reload{
	Sources: []conf.Source{
		conf.File("app.toml", toml.Unmarshal),
		conf.Env("APP"),
	},
	Triggers: []conf.Trigger{
		conf.Poll("app.toml", time.Second), // the file's contents changed
		conf.Signal(syscall.SIGHUP),        // an operator asked for a reload
	},
})
if err != nil {
	return err // the first load failed: do not start
}
live.OnChange(func(old, new *Config) {
	logger.Info("config reloaded", "config", conf.Redact(new))
})
live.OnError(func(err error) {
	logger.Warn("config not reloaded", "error", err) // the previous configuration stays in place
})
app.Add(srv.Worker("conf", live.Run))

// in a request handler: read the configuration once per request
cfg := live.Get()
```

A reload applies the defaults and every source again, in the same order, then checks the `required` fields and the `Validate` methods, exactly as `Load` does. If anything fails, the program keeps the last good configuration and the `OnError` functions receive every problem at once. If the result equals the current configuration, nothing happens; func fields count as equal when they point to the same function. Otherwise `Get` returns the new struct from then on, and the `OnChange` functions run with the old and the new one. The struct `Get` returns never changes, so a request that reads it once sees one consistent configuration from start to end.

Use SIGHUP for reloads and SIGUSR2 for srv binary upgrades. For Consul changes, leave the HTTP client timeout unset or allow five minutes plus 1/16 jitter and the configured request timeout.

Some settings cannot change in a running process, such as a listen address. Tag them `reload:"restart"`, on a field or on a whole section:

```go
type Config struct {
	Addr   string        `toml:"addr" default:":8080" reload:"restart"`
	TLS    TLSConfig     `toml:"tls" reload:"restart"`
	Routes []RouteConfig `toml:"routes"`
}
```

A pending value produces one notice until it changes or reverts. A reload that changes such a field keeps its old value, applies the rest, and reports a `*FieldError` that wraps `conf.ErrRestart`, so a route change is never held back by an address that also changed.

With `Program`, `Watch` takes the command-line arguments and watches the file that `-config` names. Add a trigger for each source in `Sources`, such as `consul.Changes`, which holds a blocking query on the Consul key and fires as soon as it changes. Its queries start at least a second apart, since Consul can answer one early with the same index, and `consul.KV` refuses a value larger than 1 MiB:

```go
kv := consul.KVConfig{Key: "orders/config.toml"}
program := conf.Program{
	Name: "orders", Decode: toml.Unmarshal, Keys: "toml", Env: true,
	Sources: []conf.Source{consul.KV(kv, toml.Unmarshal)},
}
live, err := program.Watch[Config](os.Args[1:], consul.Changes(kv))
```

To make Consul optional, let the program name select the environment variables.
In this example a nonempty `ORDERS_CONSUL_KEY` enables both the source and its
trigger. The helper reads the key, `ORDERS_CONSUL_ADDR` and `ORDERS_CONSUL_TOKEN`
once through the program's lookup function, without `_FILE` expansion.

```go
program, triggers := consul.WithKVFromEnv(conf.Program{
	Name: "orders", Decode: toml.Unmarshal, Keys: "toml", Env: true,
})
live, err := program.Watch[Config](os.Args[1:], triggers...)
```

The environment and the command line do not change while the program runs, so they keep overriding the file and the remote document after every reload. `live.Reload()` reloads at once, for an admin endpoint or a test, and returns the error that rejected the new configuration.

### Let operators change settings while the service runs

`Watch` is for configuration that is deployed. Settings that people change in a service's console, such as a mail server or a payment account, belong in its database. The `conf/stored` package is the part of that which is the same in every service. It does no SQL: the service keeps its own tables.

- A group of settings is a struct with `toml` tags and `secret:"true"`. `ShapeOf`, `Fill` and `Flatten` turn it into names and values, such as `aliyun.sign_name`, and back.
- `Seal` makes a version of it to store: the plain values, the secrets as one sealed text that opens nowhere else, not even beside other settings, and a hint of each secret, such as `••••tery`, which is all that is shown again.
- `Change.Apply` works out a save. Secrets that stay are named instead of sent again, and none stays when the server that it goes to changes.
- `Follower` keeps the settings in use in memory. Every write counts up a revision, each replica looks at it once a second, and a database that cannot be read leaves the settings from before in use. `Load` keeps a single bad row apart, so that the others go on.

```go
follower := &stored.Follower[Settings]{Revision: store.Revision, Load: store.Load}
if err := follower.Refresh(ctx); err != nil { // at the start
	return err
}
go follower.Run(ctx) // or srv.Worker("settings", follower.Run)
mail := follower.Get().Mail
```

The secrets are sealed with a `*safe.Keyring` of [seal](https://github.com/luminyra/seal), whose key is all that remains in the configuration. To replace the key, store what `Values.Reseal` returns for each version.

### Reuse a configuration section

Give a nested struct an `env` tag, and it prefixes the `env` tags inside it. A library can then ship its section, and a service can use it as often as it needs:

```go
type PoolConfig struct {
	URL      string `toml:"url" env:"URL" required:"true" secret:"true"`
	MaxConns int    `toml:"max_conns" env:"MAX_CONNS" default:"10"`
}

type Config struct {
	Primary PoolConfig `toml:"primary" env:"PRIMARY"` // APP_PRIMARY_URL, APP_PRIMARY_MAX_CONNS
	Replica PoolConfig `toml:"replica" env:"REPLICA"` // APP_REPLICA_URL, APP_REPLICA_MAX_CONNS
}
```

### Read secrets mounted as files

Docker and Kubernetes mount secrets as files. For every env key, conf also looks for `KEY_FILE`:

```sh
APP_DATABASE_URL_FILE=/run/secrets/db_url ./app
```

conf reads the file and drops one trailing newline. Setting both `APP_DATABASE_URL` and `APP_DATABASE_URL_FILE` is an error, because it is not clear which one you meant.

### Decode TOML, JSON or YAML with codec

Pass the `Unmarshal` function from the package for your file format. The Luminyra services read TOML; JSON and YAML work the same way. Each decoder rejects unknown struct fields and accepts duration strings such as `"30s"`.

```go
conf.File("app.toml", toml.Unmarshal) // import "github.com/luminyra/codec/toml"
conf.File("app.json", json.Unmarshal) // import "github.com/luminyra/codec/json"
conf.File("app.yaml", yaml.Unmarshal) // import "github.com/luminyra/codec/yaml"
```

Each decoder uses its format's struct tags (`json`, `toml` or `yaml`). Fields absent from the file keep their defaults or values from earlier sources. The YAML decoder supports a configuration subset that excludes anchors, aliases, tags, merge keys and multiple documents.

`File` accepts any decoder with the signature `func([]byte, any) error`, including the standard library's `encoding/json.Unmarshal`. For `encoding/json/v2`, use a closure like `decodeJSON` above to supply options.

### Expand variables in a file

```go
conf.File("app.toml", conf.Expand(toml.Unmarshal, os.LookupEnv))
```

`Expand` replaces `${NAME}` before decoding; `$NAME` without braces is left alone, so a `$` in a password survives, and `$${` writes a literal `${`. An undefined name is an error that lists every undefined name. Values are inserted as they are, without escaping, so a value containing a quote would break a JSON string: keep such values in the environment or in `_FILE` secrets. Expansion is opt-in: a file read without `Expand` is decoded exactly as written.

### Check rules that tags cannot express

Give any struct in the configuration a `Validate() error` method:

```go
func (c DBConfig) Validate() error {
	if c.MinConns > c.MaxConns {
		return errors.New("min_conns exceeds max_conns")
	}
	return nil
}
```

`Load` calls it after all sources, nested structs first and the top level last, and reports its error as a `*FieldError` with `Source: "validate"`. Each error it joins with `errors.Join` is reported on its own.

Write the checks with [veto](https://github.com/luminyra/veto) and each field is reported on its own line, named by its place in the configuration: `FieldError.Field` holds the name veto gave it, after the struct's own path or key.

```go
func (c DBConfig) Validate() error {
	return veto.All(
		veto.Field("max_conns", c.MaxConns, veto.Min(1)),
		veto.Field("min_conns", c.MinConns, veto.Max(c.MaxConns)),
	)
}
```

```text
conf: database.min_conns (validate): must be at most 10
```

### Test without touching the environment

```go
cfg, err := conf.Load[Config](conf.Lookup("APP", func(key string) (string, bool) {
	v, ok := map[string]string{"APP_DATABASE_URL": "postgres://test"}[key]
	return v, ok
}))
```

### Generate a .env.example or documentation

```go
for f := range conf.Fields[Config]() {
	fmt.Printf("# %s\nAPP_%s=%s\n", f.Usage, f.Env, f.Default)
}
```

The [order service CLI](examples/cli/main.go) reads environment variables and flags. Run `ORDERS_WORKERS=8 go run ./examples/cli -addr :9090` from the checkout.

[`examples/envexample`](examples/envexample/main.go) writes both a `.env.example` and a Markdown table.

### Read one error

```go
if fe, ok := errors.AsType[*conf.FieldError](err); ok {
	fmt.Println(fe.Path, fe.Source) // Workers env
}
```

## How it works

**Load** creates a zero `T`, sets every `default` tag, then calls each source with a pointer to it. A failing source does not stop the others, so one run reports every problem. Then `Load` checks the `required` fields (an empty slice or map counts as missing) and calls the `Validate` methods. The errors come back as one `errors.Join`; the partly filled `T` comes back too, for diagnostics. A `-h` on the command line is the one exception: `Load` stops and returns an error that wraps `flag.ErrHelp`.

<p align="center">
  <a href="https://images.luminyra.dev/luminyra/github/conf/demo.webp"><img src="https://images.luminyra.dev/luminyra/github/conf/demo.webp" alt="The worker count starts at 4. The file sets it to 6, the environment to 8, and the command line to 12. The listen address stays :8080 and the timeout stays 30s." width="760"></a>
</p>

**Tags** are read from exported fields; nested and embedded structs are walked. A nested struct adds to the environment variable names only the prefix its own `env` tag gives: `Server.Addr` tagged `env:"HTTP_ADDR"` is read from `APP_HTTP_ADDR`, and from `APP_SERVER_HTTP_ADDR` when `Server` is tagged `env:"SERVER"`.

| Tag | Meaning |
| --- | --- |
| `env:"NAME"` | environment variable, without the prefix; on a nested struct, a prefix for the fields inside |
| `flag:"name"` | command-line flag |
| `default:"value"` | value set before the sources |
| `required:"true"` | must not be zero after the sources |
| `secret:"true"` | hidden by `Redact` and in the flag help; on a nested struct, every field inside is secret |
| `usage:"text"` | description for the flag help and `Fields` |
| `reload:"restart"` | a `Live` configuration keeps the value until the program restarts; on a nested struct, every field inside |

`env:"-"` and `flag:"-"` say explicitly that a field is not read. `required` and `usage` belong on fields with a value: on a nested struct whose fields are read, `Load` reports them as an error with `Source: "tag"`.

**Values** are parsed in this order: a type whose pointer implements `encoding.TextUnmarshaler` (`netip.Addr`, `slog.Level`, your own types); `time.Duration`; strings, bools, decimal integers of every size, checked for overflow, and floats; slices of those, written `a,b,c`; `map[string]V`, written `k1=v1,k2=v2`; and pointers to those, allocated when set. A `[]byte` holds the raw text. A tag on a field of another type is an error, not a panic, and the error for a secret field never shows its value.

A struct behind a pointer (`TLS *TLSConfig`) is not walked: conf would have to allocate it, and `nil` could no longer mean "not configured". Use a nested struct with an `Enabled` field instead.

**Flags** defines one flag per `flag` tag on the `FlagSet` you pass, with the field's current value in the help. After parsing, only the flags that appear on the command line are applied, so a flag you leave out never resets a value from the environment.

**Live** holds the current configuration in an `atomic.Pointer`, so `Get` is one atomic load. A reload builds a new struct from scratch, off to the side, and swaps it in only when it is valid and different; the old one is left to the requests still reading it. Reloads run one at a time. Triggers only say when to reload: `Poll` compares the file's SHA-256 every interval, so it follows Kubernetes ConfigMap swaps and ignores a write that changes nothing; `Signal` waits for a signal; `Every` fires on a timer, for a source that cannot report changes; `consul.Changes` waits on Consul's modify index. Each trigger also fires once when it starts, so a change made between the first load and `Run` is not missed, and notifications within the debounce interval (100ms by default) cause one reload. `Flags` parses the command line once and sets the same values on every reload.

**Redact** copies the struct and returns a `slog.Value` that builds the group only when a handler writes the record. A record that the level filters out costs no reflection. It also hides the user and password in an address that is not tagged secret: `nats://user:password@host` logs as `nats://***@host`. The query of an address, which may hold a token, is hidden too: `https://host/hook?token=t` logs as `https://host/hook?***`. Tag every setting that can hold a secret all the same, as `Redact` does not find one in other forms: a token in the path of an address, `user:password@host` without a scheme, `password=` in a list of `key=value` pairs, a password with a space in it, or an address inside a list of lists, a map of lists, an `[]any` or the group that a `LogValue` method returns.

**Tests.** `conftest.HidesSecrets` checks a whole program: that no setting named like a secret lacks its tag, and that neither the log, nor an error of a malformed configuration, nor a failed start shows a secret. See the package's documentation for an example.

## Performance

conf runs once, at startup, so its cost is measured in microseconds and does not recur. After `Load`, reading the configuration is plain field access. Measured with the benchmarks in this repository (`make bench`; Go 1.27.4, linux/arm64, 4 CPUs), for a configuration of 21 fields in three structs:

| Operation | Time | Allocations |
| --- | --- | --- |
| `Load`, defaults only | 24 µs | 71 |
| `Load`, defaults and `Lookup` | 42 µs | 155 |
| `Load`, defaults, a JSON file and `Lookup` | 45 µs | 176 |
| `Redact`, record written | 11 µs | 88 |
| `Redact`, record filtered out by level | 0.3 µs | 3 |
| `Live.Get` | < 1 ns | 0 |
| `Live.Reload`, defaults, a JSON file and `Lookup`, unchanged | 44 µs | 179 |

The `Live` rows were measured on darwin/arm64 with 10 CPUs. A reload costs about what a `Load` does, and runs only when a trigger fires.

## API at a glance

| Function | Purpose |
| --- | --- |
| `Load[T](sources...)` | fill a `T` from defaults and sources, validate it |
| `Program{Name, Decode, Keys, Env, Sources}.Load[T](args)` | a service's file and flags, and with `Env` its environment, with `-config` and `-h`; `Sources` adds remote sources under them |
| `File(path, decode)` | read a file with your decoder |
| `OptionalFile(path, decode)` | like `File`, but a missing file is fine |
| `Expand(decode, lookup)` | wrap a decoder to expand `${NAME}` first |
| `Env(prefix)` | read environment variables |
| `Lookup(prefix, lookup)` | like `Env`, from a function, for tests |
| `Flags(fs, args)` | define and parse command-line flags |
| `Watch[T](Reload{Sources, Triggers, Debounce})` | load a `*Live[T]` that reloads while `Run` runs |
| `Program.Watch[T](args, triggers...)` | `Program.Load`, live; watches the `-config` file |
| `Live.Get()` / `Live.Run(ctx)` / `Live.Reload()` | current configuration / reload on triggers / reload now |
| `Live.OnChange(fn)` / `Live.OnError(fn)` | run after a change / receive rejected reloads and restart notices |
| `Poll(path, interval)` / `Signal(sigs...)` / `Every(interval)` | triggers: file contents, signals, a timer |
| `consul.Changes(cfg)` | trigger: a Consul KV entry changed |
| `ErrRestart` | wrapped by the notice for a changed `reload:"restart"` field |
| `Fields[T]()` | list the configuration fields and their tags |
| `Redact(cfg)` | a `slog.Value` with the secrets hidden |
| `Program.Redact(cfg)` | like `Redact`, keyed as in the configuration file |
| `Program.SecretNames[T]()` | the names of the secret fields, for a log handler that masks them |
| `stored.Follower[T]`, `stored.Change`, `stored.Values` | settings that operators change, kept in the service's database |
| `conftest.HidesSecrets(t, Secrets[T]{…})` | test that logs, errors and a start show no secret |
| `FieldError` | one problem: field path, key, source, cause |

## Works with

conf imports no other Luminyra library; it works with them through standard interfaces.

- **[sl](https://github.com/luminyra/sl):** `conf.Redact(cfg)` is a `slog.Value`, so it goes through any handler `sl` builds. `sl.Redact(keys...)` can hide sensitive keys a second time, by name.
- **[errs](https://github.com/luminyra/errs):** `Load` returns a standard error. Add context with `errs.Wrap(err, "load config")`, and read a field with `errors.AsType[*conf.FieldError]`.
- **[coll](https://github.com/luminyra/coll):** `conf.Fields[T]()` is an `iter.Seq[conf.Field]`; filter or group it with `coll`, for example to list every required or secret field.
- **[srv](https://github.com/luminyra/srv):** `Live.Run` has the signature of `srv.Worker`, so `app.Add(srv.Worker("conf", live.Run))` reloads for as long as the program runs and stops with it.

```go
cfg, err := conf.Load[Config](conf.Env("APP"))
if err != nil {
	return errs.Wrap(err, "load config")
}
logger.Info("config loaded", "config", conf.Redact(cfg)) // logger built with sl
```

## Versioning

conf follows [semantic versioning](https://semver.org). Until v1.0.0, a minor release may change the API; every change is listed in the [changelog](CHANGELOG.md). It supports the two most recent Go releases, starting with Go 1.27.

## Contributing

Questions, bug reports and pull requests are welcome. See the [contributing guide](https://github.com/luminyra/.github/blob/main/CONTRIBUTING.md), and report security issues as described in the [security policy](https://github.com/luminyra/.github/blob/main/SECURITY.md).

conf was inspired by [ardanlabs/conf](https://github.com/ardanlabs/conf), [caarlos0/env](https://github.com/caarlos0/env) and [kelseyhightower/envconfig](https://github.com/kelseyhightower/envconfig). It is released under the [MIT License](LICENSE).
