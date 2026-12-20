package conf

import (
	"cmp"
	"errors"
	"reflect"
	"strings"
)

// keyPaths maps the Go path of every field and nested struct of t to its
// key in a configuration file, as the struct tag named tag gives it: the
// tag's name before any comma, else the Go field name. An embedded struct
// without a name adds no level, as with encoding/json; with one, it adds a
// level to the keys but not to the Go paths.
func keyPaths(t reflect.Type, tag string) map[string]string {
	keys := make(map[string]string)
	var walk func(t reflect.Type, path, key string)
	walk = func(t reflect.Type, path, key string) {
		for sf := range t.Fields() {
			if !sf.IsExported() && !sf.Anonymous {
				continue
			}
			name, omitted := fileKey(sf, tag)
			if omitted {
				continue
			}
			p, k := join(path, sf.Name), join(key, cmp.Or(name, sf.Name))
			walked := walked(sf)
			if sf.Anonymous && walked {
				// The fields of an embedded struct have the Go paths of
				// the struct that embeds it, as collect gives them; a
				// name in the tag still adds a level to their keys.
				p = path
				if name == "" {
					k = key
				}
			} else {
				keys[p] = k
			}
			if walked {
				walk(sf.Type, p, k)
			}
		}
	}
	walk(t, "", "")
	return keys
}

// fileKey returns the key that the struct tag named tag gives sf, the
// tag's name before any comma, and whether the tag is "-". An empty name
// means the Go field name, or, for an embedded struct, no level of its own.
func fileKey(sf reflect.StructField, tag string) (name string, omitted bool) {
	name, _, _ = strings.Cut(sf.Tag.Get(tag), ",")
	if name == "-" {
		return "", true
	}
	return name, false
}

// setKeys sets the Key of each [*FieldError] that err joins.
func setKeys(err error, keys map[string]string) {
	for _, e := range flatten(err) {
		if fe, ok := errors.AsType[*FieldError](e); ok && fe.Path != "" {
			fe.Key = keys[fe.Path]
		}
	}
}

// flatten returns the errors that err joins, or err alone.
func flatten(err error) []error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		return joined.Unwrap()
	}
	return []error{err}
}
