package conf

import (
	"encoding"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
	textMarshalerType   = reflect.TypeFor[encoding.TextMarshaler]()
	durationType        = reflect.TypeFor[time.Duration]()
	bytesType           = reflect.TypeFor[[]byte]()
)

// textual reports whether a pointer to t implements encoding.TextUnmarshaler.
func textual(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(textUnmarshalerType)
}

// leaf reports whether a struct field of type t is parsed as one value
// rather than walked into: everything but a plain struct is a leaf.
func leaf(t reflect.Type) bool {
	return t.Kind() != reflect.Struct || textual(t)
}

// scalar reports whether t is parsed from a single token. A []byte holds
// the raw text.
func scalar(t reflect.Type) bool {
	if textual(t) || t == durationType || t == bytesType {
		return true
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

// supported reports whether set can parse a value of type t.
func supported(t reflect.Type) bool {
	if scalar(t) {
		return true
	}
	switch t.Kind() {
	case reflect.Pointer:
		return supported(t.Elem()) && t.Elem().Kind() != reflect.Pointer
	case reflect.Slice:
		return scalar(t.Elem())
	case reflect.Map:
		return t.Key().Kind() == reflect.String && scalar(t.Elem())
	}
	return false
}

// isBool reports whether t is a bool, or a pointer to one, that is set by a
// flag given without a value.
func isBool(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Kind() == reflect.Bool && !textual(t)
}

// set parses s into v, which must be settable.
func set(v reflect.Value, s string) error {
	t := v.Type()
	if !supported(t) {
		return fmt.Errorf("unsupported type %s", t)
	}
	switch {
	case scalar(t):
		return setScalar(v, s)
	case t.Kind() == reflect.Pointer:
		p := reflect.New(t.Elem())
		if err := set(p.Elem(), s); err != nil {
			return err
		}
		v.Set(p)
		return nil
	case t.Kind() == reflect.Slice:
		return setSlice(v, s)
	default:
		return setMap(v, s)
	}
}

func setSlice(v reflect.Value, s string) error {
	if strings.TrimSpace(s) == "" {
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		return nil
	}
	n := strings.Count(s, ",") + 1
	out := reflect.MakeSlice(v.Type(), n, n)
	i := 0
	for item := range strings.SplitSeq(s, ",") {
		if err := setScalar(out.Index(i), strings.TrimSpace(item)); err != nil {
			return fmt.Errorf("item %d: %w", i, err)
		}
		i++
	}
	v.Set(out)
	return nil
}

func setMap(v reflect.Value, s string) error {
	t := v.Type()
	out := reflect.MakeMap(t)
	if strings.TrimSpace(s) != "" {
		for item := range strings.SplitSeq(s, ",") {
			key, val, ok := strings.Cut(item, "=")
			if !ok {
				return fmt.Errorf("invalid map entry %q: missing \"=\"", strings.TrimSpace(item))
			}
			elem := reflect.New(t.Elem()).Elem()
			key = strings.TrimSpace(key)
			if err := setScalar(elem, strings.TrimSpace(val)); err != nil {
				return fmt.Errorf("key %q: %w", key, err)
			}
			out.SetMapIndex(reflect.ValueOf(key).Convert(t.Key()), elem)
		}
	}
	v.Set(out)
	return nil
}

func setScalar(v reflect.Value, s string) error {
	t := v.Type()
	if textual(t) {
		p := reflect.New(t)
		if err := p.Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(s)); err != nil {
			return fmt.Errorf("invalid %s %q: %w", t, s, err)
		}
		v.Set(p.Elem())
		return nil
	}
	if t == bytesType {
		v.SetBytes([]byte(s))
		return nil
	}
	if t == durationType {
		d, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf("invalid duration %q", s)
		}
		v.SetInt(int64(d))
		return nil
	}
	switch t.Kind() {
	case reflect.String:
		v.SetString(s)
	case reflect.Bool:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return fmt.Errorf("invalid bool %q", s)
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(s, 10, t.Bits())
		if err != nil {
			return numError(t, s, err)
		}
		v.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n, err := strconv.ParseUint(s, 10, t.Bits())
		if err != nil {
			return numError(t, s, err)
		}
		v.SetUint(n)
	default: // Float32, Float64: scalar admits no other kind
		f, err := strconv.ParseFloat(s, t.Bits())
		if err != nil {
			return numError(t, s, err)
		}
		v.SetFloat(f)
	}
	return nil
}

func numError(t reflect.Type, s string, err error) error {
	if errors.Is(err, strconv.ErrRange) {
		return fmt.Errorf("value %q out of range for %s", s, t)
	}
	return fmt.Errorf("invalid %s %q", t, s)
}

// isZero reports whether v holds no value; an empty slice or map counts as
// zero, so an empty environment variable does not satisfy required.
func isZero(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Slice, reflect.Map:
		return v.Len() == 0
	}
	return v.IsZero()
}

// format returns v as text in the syntax set parses, for help output.
func format(v reflect.Value) string {
	t := v.Type()
	if t.Implements(textMarshalerType) && (t.Kind() != reflect.Pointer || !v.IsNil()) {
		b, err := v.Interface().(encoding.TextMarshaler).MarshalText()
		if err != nil {
			return ""
		}
		return string(b)
	}
	switch {
	case t == durationType:
		return time.Duration(v.Int()).String()
	case t == bytesType:
		return string(v.Bytes())
	case t.Kind() == reflect.Pointer:
		if v.IsNil() {
			return ""
		}
		return format(v.Elem())
	case t.Kind() == reflect.Slice:
		items := make([]string, v.Len())
		for i := range items {
			items[i] = format(v.Index(i))
		}
		return strings.Join(items, ",")
	case t.Kind() == reflect.Map:
		items := make(map[string]string, v.Len())
		for it := v.MapRange(); it.Next(); {
			items[it.Key().String()] = format(it.Value())
		}
		var b strings.Builder
		for i, k := range slices.Sorted(maps.Keys(items)) {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(k + "=" + items[k])
		}
		return b.String()
	}
	return fmt.Sprint(v.Interface())
}
