# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `Load[T]` fills a struct from `default` tags and sources applied in order, checks `required` fields and `Validate` methods, and reports every problem at once as `*FieldError` values joined with `errors.Join`.
- Parsing for `encoding.TextUnmarshaler` types, `time.Duration`, strings, bools, integers with overflow checks, floats, slices, `map[string]V`, pointers and raw `[]byte`; errors for `secret` fields never show the value.
- Requires Go 1.27 or later.
