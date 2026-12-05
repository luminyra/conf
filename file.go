package conf

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// File returns a [Source] that reads the file at path and passes its
// contents to decode, together with the pointer to the struct being loaded.
// The struct already holds the defaults and the values of earlier sources,
// and the Unmarshal functions of encoding/json, TOML and YAML libraries only
// set the fields present in the document, so the file overrides just what it
// mentions. The decoder reads its own struct tags (json, toml, yaml), not the
// conf tags.
//
// decode must have exactly the signature func([]byte, any) error. A decoder
// that takes options, such as Unmarshal in encoding/json/v2, needs a closure:
//
//	func(data []byte, v any) error {
//		return json.Unmarshal(data, v, json.RejectUnknownMembers(true))
//	}
//
// File reports an error if the file does not exist; see [OptionalFile]. It
// does not expand variables in the file; wrap decode with [Expand] for that.
// File panics if decode is nil.
func File(path string, decode func(data []byte, v any) error) Source {
	return file(path, decode, false)
}

// OptionalFile is like [File], but does nothing when the file does not
// exist. Other errors, such as a permission error, are still reported.
func OptionalFile(path string, decode func(data []byte, v any) error) Source {
	return file(path, decode, true)
}

func file(path string, decode func([]byte, any) error, optional bool) Source {
	if decode == nil {
		panic("conf: File with nil decode function")
	}
	return func(cfg any) error {
		if _, err := target(cfg, "file"); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if optional && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return &FieldError{Source: "file", Err: err}
		}
		if err := decode(data, cfg); err != nil {
			return &FieldError{Source: "file", Err: fmt.Errorf("%s: %w", path, err)}
		}
		return nil
	}
}

// Expand returns a decode function for [File] that replaces each ${NAME} in
// the data with the value lookup reports for NAME, then calls decode:
//
//	conf.File("app.toml", conf.Expand(toml.Unmarshal, os.LookupEnv))
//
// Only the braced form is expanded, so a $ in a password stays as it is.
// Values are inserted as they are, without quoting or escaping for the file
// format: a value with a quote breaks a JSON string, so keep such values in
// the environment or in NAME_FILE secrets instead.
// $${ stands for a literal ${. A reference to a name lookup does not report,
// or a ${ without a closing brace, is an error that lists every undefined
// name. Tests pass a map lookup instead of changing the environment.
//
// Expand panics if decode or lookup is nil.
func Expand(decode func(data []byte, v any) error, lookup func(key string) (string, bool)) func(data []byte, v any) error {
	if decode == nil || lookup == nil {
		panic("conf: Expand with nil function")
	}
	return func(data []byte, v any) error {
		if bytes.Contains(data, []byte("${")) {
			var err error
			if data, err = expand(data, lookup); err != nil {
				return err
			}
		}
		return decode(data, v)
	}
}

func expand(data []byte, lookup func(string) (string, bool)) ([]byte, error) {
	out := make([]byte, 0, len(data))
	var undefined []string
	for {
		i := bytes.Index(data, []byte("${"))
		if i < 0 {
			out = append(out, data...)
			break
		}
		if i > 0 && data[i-1] == '$' {
			// $${ is an escaped ${: drop one $.
			out = append(out, data[:i]...)
			out = append(out, '{')
			data = data[i+2:]
			continue
		}
		end := bytes.IndexByte(data[i+2:], '}')
		if end < 0 {
			return nil, errors.New("unclosed ${")
		}
		name := string(data[i+2 : i+2+end])
		out = append(out, data[:i]...)
		data = data[i+3+end:]
		if value, ok := lookup(name); ok {
			out = append(out, value...)
		} else if !slices.Contains(undefined, name) {
			undefined = append(undefined, name)
		}
	}
	if len(undefined) > 0 {
		return nil, fmt.Errorf("undefined variables: %s", strings.Join(undefined, ", "))
	}
	return out, nil
}
