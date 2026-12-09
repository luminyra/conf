# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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
