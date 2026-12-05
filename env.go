package conf

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
)

// target returns the struct cfg points to.
func target(cfg any, source string) (reflect.Value, error) {
	v := reflect.ValueOf(cfg)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return reflect.Value{}, &FieldError{Source: source, Err: fmt.Errorf("need a non-nil pointer to a struct, got %T", cfg)}
	}
	return v.Elem(), nil
}

// Env returns a [Source] that reads the environment variables named by the
// env tags. It is [Lookup] with [os.LookupEnv].
func Env(prefix string) Source {
	return Lookup(prefix, os.LookupEnv)
}

// Lookup returns a [Source] that reads the fields tagged env from lookup,
// which reports a key's value and whether the key is set. Tests pass a map
// lookup instead of changing the process environment.
//
// The key of a field tagged env:"NAME" is NAME, or prefix_NAME when prefix is
// not empty. Nested structs are not prefixed: the tag alone names the key.
// A key that is set to the empty string overrides the field; a key that is
// not set leaves it alone.
//
// When NAME is not set but NAME_FILE is, the field is read from the file
// NAME_FILE names, without one trailing newline: the convention for secrets
// mounted as files. Setting both is an error.
//
// Lookup panics if lookup is nil.
func Lookup(prefix string, lookup func(key string) (string, bool)) Source {
	if lookup == nil {
		panic("conf: Lookup with nil lookup function")
	}
	return func(cfg any) error {
		rv, err := target(cfg, "env")
		if err != nil {
			return err
		}
		var errs []error
		for _, f := range fieldsOf(rv.Type()) {
			if f.env == "" {
				continue
			}
			key := f.env
			if prefix != "" {
				key = prefix + "_" + f.env
			}
			fail := func(err error) {
				errs = append(errs, &FieldError{Path: f.path, Source: "env", Err: err, key: key})
			}
			if !supported(f.typ) {
				fail(fmt.Errorf("unsupported type %s", f.typ))
				continue
			}
			value, ok, err := lookupValue(lookup, key)
			if err != nil {
				fail(err)
				continue
			}
			if !ok {
				continue
			}
			if err := f.parse(rv, value, "env", key); err != nil {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
}

// lookupValue returns the value of key, or the contents of the file key_FILE
// names.
func lookupValue(lookup func(string) (string, bool), key string) (string, bool, error) {
	value, ok := lookup(key)
	path, fromFile := lookup(key + "_FILE")
	switch {
	case ok && fromFile:
		return "", false, fmt.Errorf("both %s and %s_FILE are set", key, key)
	case ok:
		return value, true, nil
	case !fromFile:
		return "", false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	s := string(data)
	if t, ok := strings.CutSuffix(s, "\n"); ok {
		s = strings.TrimSuffix(t, "\r")
	}
	return s, true, nil
}
