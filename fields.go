package conf

import (
	"cmp"
	"fmt"
	"iter"
	"log/slog"
	"reflect"
	"strings"
)

// Field describes one configuration field, as [Fields] reports it.
type Field struct {
	Path     string // Go field path, such as "Server.Addr"; embedded structs are left out
	Type     string // Go type, such as "time.Duration"
	Env      string // value of the env tag, without a prefix; empty if none
	Flag     string // value of the flag tag; empty if none
	Default  string // value of the default tag
	Usage    string // value of the usage tag
	Required bool   // tagged required:"true"
	Secret   bool   // tagged secret:"true"
}

// Fields returns the configuration fields of T, the fields that carry a conf
// tag, depth first in declaration order. Use it to print help, write a
// .env.example file or document the configuration. Fields yields nothing if
// T is not a struct type.
func Fields[T any]() iter.Seq[Field] {
	return func(yield func(Field) bool) {
		t := reflect.TypeFor[T]()
		if t.Kind() != reflect.Struct {
			return
		}
		for _, f := range fieldsOf(t) {
			ok := yield(Field{
				Path:     f.path,
				Type:     f.typ.String(),
				Env:      f.env,
				Flag:     f.flag,
				Default:  f.def.OrZero(),
				Usage:    f.usage,
				Required: f.required,
				Secret:   f.secret,
			})
			if !ok {
				return
			}
		}
	}
}

// Redact returns cfg, a struct or a pointer to one, as a [slog.Value] for
// logging, with the fields tagged secret hidden:
//
//	logger.Info("config loaded", "config", conf.Redact(cfg))
//
// The value is a group keyed by Go field name. A nested struct is a nested
// group, and an embedded struct's fields are flattened into the outer group.
// A secret field shows as "***" when it is set and as "" when it is zero, so
// the log still shows whether it was set. Other fields log as their
// [slog.LogValuer] or [fmt.Stringer] form, or as themselves.
//
// Redact makes a shallow copy of cfg, so later assignments to its fields do
// not show, but builds the group only when a handler writes the record: a
// record that the level filters out costs no reflection. A nil pointer gives
// an empty group.
func Redact(cfg any) slog.Value { return redact(cfg, "") }

// redact implements [Redact] and [Program.Redact]: keys names the struct
// tag that gives the attribute keys, or is empty for Go field names.
func redact(cfg any, keys string) slog.Value {
	v := reflect.ValueOf(cfg)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return slog.GroupValue()
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return slog.AnyValue(cfg)
	}
	snapshot := reflect.New(v.Type()).Elem()
	snapshot.Set(v)
	return slog.AnyValue(redacted{snapshot, keys})
}

// redacted builds the group for [Redact] when the record is written.
type redacted struct {
	v    reflect.Value
	keys string
}

func (r redacted) LogValue() slog.Value {
	return slog.GroupValue(redactAttrs(r.v, r.keys, nil)...)
}

func redactAttrs(v reflect.Value, keys string, attrs []slog.Attr) []slog.Attr {
	for sf, fv := range v.Fields() {
		if !sf.IsExported() && !sf.Anonymous {
			continue
		}
		secret := sf.Tag.Get("secret") == "true"
		name := ""
		if keys != "" {
			name, _, _ = strings.Cut(sf.Tag.Get(keys), ",")
			if name == "-" {
				name = ""
			}
		}
		if sf.Anonymous && name == "" && sf.Type.Kind() == reflect.Struct && !leaf(sf.Type) && !secret {
			attrs = redactAttrs(fv, keys, attrs)
			continue
		}
		if !sf.IsExported() {
			continue
		}
		attrs = append(attrs, slog.Attr{Key: cmp.Or(name, sf.Name), Value: redactValue(fv, keys, secret)})
	}
	return attrs
}

func redactValue(v reflect.Value, keys string, secret bool) slog.Value {
	switch {
	case secret && isZero(v):
		return slog.StringValue("")
	case secret:
		return slog.StringValue("***")
	}
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return slog.AnyValue(nil)
		}
		if lv, ok := logForm(v); ok {
			return lv
		}
		v = v.Elem()
	}
	if lv, ok := logForm(v); ok {
		return lv
	}
	if v.Kind() == reflect.Struct && !leaf(v.Type()) {
		return slog.GroupValue(redactAttrs(v, keys, nil)...)
	}
	return slog.AnyValue(v.Interface())
}

// logForm returns v in the form its own LogValue or String method gives, if
// v or, when addressable, its pointer has one.
func logForm(v reflect.Value) (slog.Value, bool) {
	candidates := []any{v.Interface()}
	if v.CanAddr() {
		candidates = append(candidates, v.Addr().Interface())
	}
	for _, x := range candidates {
		switch x := x.(type) {
		case slog.LogValuer:
			return slog.AnyValue(x), true
		case fmt.Stringer:
			return slog.StringValue(x.String()), true
		}
	}
	return slog.Value{}, false
}
