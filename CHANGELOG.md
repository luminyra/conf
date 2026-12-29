# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [consul 0.7.0] - 2026-12-30

Released as `consul/v0.7.0`.

### Added

- `consul.WithKVFromEnv` enables a KV source and its reload trigger together when the program has a nonempty Consul key.

## [0.7.1, consul 0.6.1] - 2026-12-29

Released as `v0.7.1`, `consul/v0.6.1`.

### Dependencies

- [`conf`](https://github.com/luminyra/conf/compare/v0.7.0...v0.7.1) updates its Go module dependencies, including `veto v0.4.1`.
- [`consul`](https://github.com/luminyra/conf/compare/consul/v0.6.0...consul/v0.6.1) updates its Go module dependencies, including `conf v0.7.0`, `resil v0.8.1`, `veto v0.4.1`.

## [0.7.0] - 2026-12-27

Released as `v0.7.0`.

### Added

- `conf/stored`, for the settings that operators change in a service's console and that the service keeps in its database. A group of settings is a struct with toml tags; `ShapeOf`, `Fill` and `Flatten` turn it into names and values and back. `Values` and `Seal` hold one version of it with its secrets sealed, which open only in their place and beside the same settings, so that who can write to the database cannot have them sent to another server; `Values.Reseal` moves them to a new key. `Change.Apply` works out a save, in which secrets stay by name but never move to another server, and `Follower` keeps the settings in use on every replica, with those from before when others cannot be read. The package does no SQL and takes the keyring of `seal/safe` as an interface.
- `conftest`, a package for tests: `conftest.HidesSecrets` fails a test for each setting that is named like a secret and not tagged as one, and for each secret or password in an address that the log of the configuration, the errors of loading it, or a start of the program shows.

### Changed

- `Redact` hides the user and password in an address, such as `nats://user:password@host`, which logs as `nats://***@host`, and the query of an address, as in `https://host/hook?***`, also when the field is not tagged secret.

## [consul 0.6.0] - 2026-12-23

Released as `consul/v0.6.0`.

### Changed

- consul: `KVConfig.Validate` returns a veto error, as other libraries do. conf reports the same fields, `addr` and `timeout`; a negative timeout now reads "must be at least 0s".
- consul requires conf v0.6.0.

### Fixed

- consul: an agent address with a query or a fragment, such as `http://agent:8500/?dc=eu`, is refused. `KV` ignored the query, and `Changes` built a request the agent could not understand.

## [0.6.0] - 2026-12-23

Released as `v0.6.0`.

### Changed

- `Program.Load` and `Program.Watch` refuse an argument that is not a flag, such as `conf: flag: unexpected argument "chekc"`, before they read anything. It used to be dropped together with every flag after it, so `app chekc -config prod.toml` started on the defaults without reading the file, and `-verbose false` meant `-verbose`. A command line that relied on this now fails: remove the extra argument, and write `-verbose=false`. `Flags` still leaves such arguments in `fs.Args`.
- `Live.Run` runs on `conc.Coalesce`. The debounce and the reports are the same. Requires conc v0.6.0.

### Fixed

- `Live.Run` no longer reloads once more after its context has ended. When a notification was pending as the context ended, it picked at random whether to stop or, with a negative `Debounce`, to reload first, which could report a needless error during shutdown.

## [0.5.1, consul 0.5.2] - 2026-12-20

Released as `v0.5.1` and `consul/v0.5.2`.

### Fixed

- `Live` no longer reports a change, and runs `OnChange`, on every reload of a configuration that has a func field: two funcs are equal when they point to the same function. The same comparison decides whether a `reload:"restart"` field changed.
- consul: `Changes` starts its queries at least a second apart. Consul can answer a blocking query early with an unchanged index, which made it query in a tight loop.
- consul: `KV` refuses a response larger than 1 MiB instead of reading it whole into memory.

### Changed

- consul: the `Changes` tests run on `testing/synctest` with in-memory `httptest.NewTestServer` servers instead of shortened timings and real sleeps.

## [consul 0.5.1] - 2026-12-18

Released as `consul/v0.5.1`.

### Changed

- consul: `Changes` backs off with a `resil.Retry` policy and requires resil v0.7.0; the waits are unchanged, from one second doubling to thirty.

## [consul 0.5.0] - 2026-12-16

Released as `consul/v0.5.0`.

### Changed

- consul: `KVConfig` carries `toml` tags instead of `yaml` tags, the examples use the key `config.toml`, and it requires conf v0.5.0.

## [0.5.0] - 2026-12-16

Released as `v0.5.0`.

### Changed

- The documentation and examples load TOML configuration: `Program{Decode: toml.Unmarshal, Keys: "toml"}`, `-config app.toml` and the Consul key `config.toml`. conf itself stays format-agnostic.

## [consul 0.4.0] - 2026-12-15

Released as `consul/v0.4.0`.

- Reject HTTP timeouts too short for Consul blocking queries.

## [0.4.0] - 2026-12-15

Released as `v0.4.0`.

- Suppress repeated restart notices for unchanged proposals and reject HTTP timeouts too short for Consul blocking queries.

- Guard the Unix signal test against SIGHUP during trigger registration.


## [0.3.0] - 2026-12-14

Released as `v0.3.0` and `consul/v0.3.0`.

### Added

- `Watch[T](Reload{Sources, Triggers, Debounce})` and `Program.Watch[T](args, triggers...)` return a `*Live[T]`: a configuration that reloads while the program runs. `Live.Get` returns the current struct with one atomic load and no allocation. A reload applies the defaults and every source again and validates the result like `Load`; the new struct replaces the current one only when it is valid and different, then the `Live.OnChange` functions run. A rejected reload keeps the last good configuration and goes to the `Live.OnError` functions, or to `slog.Default` without them. `Live.Run(ctx)` runs the triggers and fits `srv.Worker`; `Live.Reload()` reloads at once. `Program.Watch` watches the file that `-config` or `NAME_CONFIG` names.
- Triggers say when to reload: `Poll(path, interval)` compares a file's contents and follows symbolic links, such as Kubernetes ConfigMap volumes; `Signal(sigs...)` fires on signals such as SIGHUP; `Every(interval)` fires on a timer. Notifications within `Reload.Debounce` (100ms by default) cause one reload.
- The `reload:"restart"` tag marks a field, or every field of a section, that a running program cannot change, such as a listen address. A reload keeps its old value, applies the rest, and reports a `*FieldError` with the source `"reload"` that wraps the new `ErrRestart`. `Field.Restart` reports the tag.
- consul: `Changes(cfg)` returns a trigger that holds a blocking query on the KV entry and fires as soon as its modify index moves, including when it is created or deleted, and once when the agent fails, so that the `KV` source reports the failure. It retries with a backoff from one second to thirty.

### Changed

- **Behavior change:** a `Flags` source parses the command line once. When it runs again, as on every reload, it sets the same flags to the same values instead of reporting that each flag is already defined.
- The README and the package documentation no longer say that conf has no hot reload.

## [0.2.0] - 2026-12-14

Released as `v0.2.0` and `consul/v0.2.0`.

### Added

- A `Validate` method that returns a veto error has each field it names reported as a `FieldError` of its own, with the name in the new `FieldError.Field`, after the struct's path or key, such as `database.min_conns`. Any joined error with a `Field() string` method is reported the same way; conf does not import veto.
- `Program` loads a service's configuration in one call: the file that `-config` names, then flags, and a `-h` that lists every setting with its usage, default, and whether it is required or secret. `Keys` names settings by their keys in the file, such as `database.url`, in the help and in errors. `Env` also reads the environment: `NAME_CONFIG`, `${VAR}` in the file, and `NAME_` variables.
- Each error a `Validate` method joins is reported as a `FieldError` of its own.
- `Program.Redact` logs a configuration like `Redact`, under the keys of the configuration file.
- `Program.SecretNames[T]` returns the names of the secret fields as `Program.Redact` logs them, such as `signing_keys`, for a log handler that masks attributes by name.
- `FieldError.Key` holds the field's key in the configuration file when `Program` knows it, and the message names the field by it.
- `Program.Sources` adds sources, such as `consul.KV`, after the defaults and before the file, so a remote document combines with `-config`, the environment, the flags and `-h`. `-h` does not run them.
- `Program` names the environment variable and the flag that would set a missing required field, such as `missing value; set APP_DATABASE_URL or -database-url`.
- `consul.KV` errors wrap their cause, such as the decoder's error, a `*net.OpError` or `context.DeadlineExceeded`, instead of replacing it with a fixed reason. Like `File`, a decode error shows what the decoder reports.

### Changed

- **Behavior change:** a `secret:"true"` tag on a nested struct makes every field inside it secret: `Fields` reports them as secret, their parse errors hide the value, the help marks them, and `Program.SecretNames` names them all. `Redact` already logged such a struct as `***`.
- **Behavior change:** a `required` or `usage` tag on a nested or embedded struct whose fields are read, which used to be ignored, is reported by `Load` and `Program.Load` as a `FieldError` with `Source: "tag"`, naming the struct's path.
- `consul.KVConfig` has `yaml`, `json`, `env`, `default`, `required`, `secret` and `usage` tags, so conf can fill it, nested under `env:"CONSUL"` to read `CONSUL_ADDR`, `CONSUL_KEY`, `CONSUL_TOKEN`, `CONSUL_TIMEOUT` and `CONSUL_OPTIONAL` after the program's prefix. HashiCorp's `CONSUL_HTTP_ADDR` and `CONSUL_HTTP_TOKEN` are not read. `KVConfig.Validate` reports an invalid `addr` and a negative `timeout`, and `KV` refuses a negative timeout.
- An `env` tag on a nested struct prefixes the env tags of the fields inside it, so a library can ship a configuration section that a service embeds under its own name. Such a tag used to be reported as an unsupported type.

### Fixed

- `Redact` and `Program.Redact` hide the secret fields of structs held in slices, arrays, maps and interfaces, which they used to log in the clear. Such a collection logs as a group of its elements, keyed by index or by map key in sorted order; a collection of other values logs as before.
- `Program.SecretNames` includes the secret fields of structs held in pointers, slices, arrays and maps, and names each field as `Program.Redact` logs it.
- `Program.Load` reports a configuration field tagged `flag:"config"` as "flag already defined", like other flag clashes, instead of panicking, when `Decode` is set.
- `Program` matches a field's key with its Go path by the same rule `Load` uses to decide which structs it walks, so a struct field with a `default` or `flag` tag is named by its own key.
- `Program` names the fields of an embedded struct with a key of its own, such as ``Server `json:"server"` ``, by their keys, such as `server.port`, in errors and the help.

## [0.1.1] - 2026-12-09

Released as `v0.1.1` and `consul/v0.1.0`.

### Changed

- Use `coll` and `fp` internally. The public API and behavior are unchanged.

### Added

- The independent `conf/consul` module loads one remote configuration document at startup.

## [0.1.0] - 2026-12-05

### Added

- `Load[T]` fills a struct from `default` tags and sources applied in order, checks `required` fields and `Validate` methods, and reports every problem at once as `*FieldError` values joined with `errors.Join`.
- `File` and `OptionalFile` decode a file with a caller-supplied decoder, such as `json.Unmarshal` or a TOML or YAML library's `Unmarshal`.
- `Expand` wraps a decoder to replace `${NAME}` references from a lookup function, with `$${` as an escape.
- `Env` and `Lookup` read the keys named by `env` tags under an optional prefix, including secrets mounted as files through `NAME_FILE`.
- `Flags` defines a flag for every `flag` tag, shows the effective defaults in the help, and applies only the flags given on the command line.
- Parsing for `encoding.TextUnmarshaler` types, `time.Duration`, strings, bools, integers with overflow checks, floats, slices, `map[string]V`, pointers and raw `[]byte`; errors for `secret` fields never show the value.
- `Fields[T]` lists the configuration fields and their tags, to generate help, `.env.example` files or documentation.
- `Redact` returns a lazily built `slog.Value` of a configuration with the `secret` fields hidden.
- Benchmarks (`make bench`) and runnable programs under `examples/`.
- A Makefile with the development tasks (`make help`).
- Requires Go 1.27 or later.
