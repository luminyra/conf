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
// without a name adds no level, as with encoding/json.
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
			p, k := join(path, sf.Name), key
			if sf.Anonymous && name == "" {
				p = path
			} else {
				k = join(key, cmp.Or(name, sf.Name))
				keys[p] = k
			}
			if sf.Type.Kind() == reflect.Struct && !leaf(sf.Type) {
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
	errs := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	}
	for _, e := range errs {
		var fe *FieldError
		if errors.As(e, &fe) && fe.Path != "" {
			fe.Key = keys[fe.Path]
		}
	}
}
