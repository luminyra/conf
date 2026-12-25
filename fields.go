package conf

import (
	"cmp"
	"fmt"
	"iter"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strconv"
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
	Restart  bool   // tagged reload:"restart": a [Live] configuration keeps its value until the program restarts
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
				Restart:  f.restart,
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
// A slice, array or map that holds structs is a group of its elements, keyed
// by index or by map key in sorted order, so the secrets inside them stay
// hidden too; one of other values logs as itself. A secret field shows as
// "***" when it is set and as "" when it is zero, so the log still shows
// whether it was set. Other fields log as their [slog.LogValuer] or
// [fmt.Stringer] form, or as themselves, but for the credentials in an
// address: nats://user:password@host logs as nats://***@host, and
// https://host/hook?token=t as https://host/hook?***, in a string, a list or a
// map of strings. Credentials in any other form, such as a token in the path
// of an address or an address without a scheme, need the tag.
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
			name, _ = fileKey(sf, keys)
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
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return slog.AnyValue(nil)
		}
		if lv, ok := logForm(v); ok {
			return hideAddresses(lv)
		}
		v = v.Elem()
	}
	if lv, ok := logForm(v); ok {
		return hideAddresses(lv)
	}
	switch v.Kind() {
	case reflect.String:
		if s := v.String(); strings.Contains(s, "://") {
			return hideAddresses(slog.StringValue(s))
		}
	case reflect.Struct:
		if !leaf(v.Type()) {
			return slog.GroupValue(redactAttrs(v, keys, nil)...)
		}
	case reflect.Slice, reflect.Array:
		// A list that holds structs is a group keyed by index, so the
		// secret fields inside its elements stay hidden.
		if holdsGroups(v) {
			attrs := make([]slog.Attr, v.Len())
			for i := range v.Len() {
				attrs[i] = slog.Attr{Key: strconv.Itoa(i), Value: redactValue(v.Index(i), keys, false)}
			}
			return slog.GroupValue(attrs...)
		}
	case reflect.Map:
		// A map that holds structs is a group keyed by the map keys in
		// sorted order.
		if holdsGroups(v) {
			attrs := make([]slog.Attr, 0, v.Len())
			for k, e := range v.Seq2() {
				attrs = append(attrs, slog.Attr{Key: fmt.Sprint(k.Interface()), Value: redactValue(e, keys, false)})
			}
			slices.SortStableFunc(attrs, func(a, b slog.Attr) int { return cmp.Compare(a.Key, b.Key) })
			return slog.GroupValue(attrs...)
		}
	}
	return slog.AnyValue(hideAddressesIn(v))
}

// userinfo is the user and password of an address. A malformed one may hold
// a slash or an at sign in its password, so everything up to the last at
// sign counts.
var userinfo = regexp.MustCompile(`://\S*@`)

// query is an address up to the values of its query.
var query = regexp.MustCompile(`(://[^\s?]*\?)\S+`)

func hideInAddresses(s string) string {
	return query.ReplaceAllString(userinfo.ReplaceAllLiteralString(s, "://***@"), "${1}***")
}

func hideAddresses(v slog.Value) slog.Value {
	if v.Kind() != slog.KindString {
		return v
	}
	return slog.StringValue(hideInAddresses(v.String()))
}

// hideAddressesIn returns the value of v, a copy with the credentials hidden
// if v is a list or a map of strings with addresses.
func hideAddressesIn(v reflect.Value) any {
	t := v.Type()
	list := t.Kind() == reflect.Slice || t.Kind() == reflect.Array
	if !list && t.Kind() != reflect.Map || t.Elem().Kind() != reflect.String {
		return v.Interface()
	}
	found := false
	for _, e := range v.Seq2() {
		found = found || strings.Contains(e.String(), "://")
	}
	switch {
	case !found:
		return v.Interface()
	case list:
		out := make([]string, v.Len())
		for i := range out {
			out[i] = hideAddresses(slog.StringValue(v.Index(i).String())).String()
		}
		return out
	}
	out := make(map[string]string, v.Len())
	for k, e := range v.Seq2() {
		out[fmt.Sprint(k.Interface())] = hideAddresses(slog.StringValue(e.String())).String()
	}
	return out
}

// holdsGroups reports whether v holds a struct that [Redact] walks into,
// directly or through pointers, interfaces, slices, arrays and maps. Lists
// and maps of other values keep the form slog gives them.
func holdsGroups(v reflect.Value) bool {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		return !leaf(v.Type())
	case reflect.Slice, reflect.Array, reflect.Map:
		if !mayHoldGroups(v.Type().Elem(), map[reflect.Type]bool{}) {
			return false
		}
		for _, e := range v.Seq2() {
			if holdsGroups(e) {
				return true
			}
		}
	}
	return false
}

// mayHoldGroups reports whether a value of type t can hold a struct that
// [Redact] walks into. seen holds the types already checked, so a
// recursive type such as type list []list ends.
func mayHoldGroups(t reflect.Type, seen map[reflect.Type]bool) bool {
	if seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Struct:
		return !leaf(t)
	case reflect.Interface:
		return true
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return mayHoldGroups(t.Elem(), seen)
	}
	return false
}

// secretNames appends the attribute names that [redact] gives the secret
// fields of t and of the structs t holds, directly or through pointers,
// slices, arrays and maps, depth first in declaration order, each name once.
// With all set, t is held by a field tagged secret, and every field of t
// is secret. seen holds the types already walked, so a recursive type ends.
func secretNames(t reflect.Type, keys string, all bool, seen map[seenType]bool, names []string) []string {
	if seen[seenType{t, all}] {
		return names
	}
	seen[seenType{t, all}] = true
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		return secretNames(t.Elem(), keys, all, seen, names)
	case reflect.Struct:
		if leaf(t) {
			return names
		}
	default:
		return names
	}
	for sf := range t.Fields() {
		tagged := sf.Tag.Get("secret") == "true"
		secret := all || tagged
		name := ""
		if keys != "" {
			name, _ = fileKey(sf, keys)
		}
		switch {
		case sf.IsExported():
			if name := cmp.Or(name, sf.Name); secret && !slices.Contains(names, name) {
				names = append(names, name)
			}
		case !sf.Anonymous || name != "" || sf.Type.Kind() != reflect.Struct || tagged:
			continue // not logged
		}
		names = secretNames(sf.Type, keys, secret, seen, names)
	}
	return names
}

// seenType is a type that secretNames walked, and whether it was all secret.
type seenType struct {
	t   reflect.Type
	all bool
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
