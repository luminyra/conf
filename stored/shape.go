package stored

import (
	"encoding"
	"errors"
	"fmt"
	"iter"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Setting is one of a [Shape].
type Setting struct {
	// Name is the setting's, such as aliyun.sign_name. The entry of a map is a
	// star in it, as in groups.*.url.
	Name string
	// Entry is the name of the entry that [Shape.Find] was asked for, such as
	// ops for groups.ops.url. It is empty for a setting that is in no map.
	Entry string
	// Secret says that the value is sealed and never shown.
	Secret bool

	index []int
}

// Shape is the settings that a struct has. The zero Shape has none.
type Shape struct {
	settings map[string]Setting
}

// ShapeOf returns the settings of T, a struct. It panics on another type, on a
// field with a type that no value can be read into, and on a map within
// another one: these are mistakes in the program.
func ShapeOf[T any]() Shape { return shapeOf(reflect.TypeFor[T]()) }

// ShapeFor is [ShapeOf] for the type of v, a struct or a pointer to one.
func ShapeFor(v any) Shape {
	t := reflect.TypeOf(v)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return shapeOf(t)
}

func shapeOf(t reflect.Type) Shape {
	if t == nil || t.Kind() != reflect.Struct {
		panic(fmt.Sprintf("stored: %v is not a struct", t))
	}
	s := Shape{settings: map[string]Setting{}}
	add := func(x Setting) {
		if _, twice := s.settings[x.Name]; twice {
			panic(fmt.Sprintf("stored: %v has two settings %s", t, x.Name))
		}
		s.settings[x.Name] = x
	}
	var walk func(t reflect.Type, prefix string, index []int)
	walk = func(t reflect.Type, prefix string, index []int) {
		for i := range t.NumField() {
			f := t.Field(i)
			path := append(slices.Clone(index), i)
			if f.Anonymous && f.Type.Kind() == reflect.Struct {
				walk(f.Type, prefix, path)
				continue
			}
			name := settingName(f)
			if name == "" {
				continue
			}
			switch kind := f.Type.Kind(); {
			case kind == reflect.Pointer && f.Type.Elem().Kind() == reflect.Struct:
				walk(f.Type.Elem(), prefix+name+".", path)
			case kind == reflect.Struct && !reflect.PointerTo(f.Type).Implements(textType):
				walk(f.Type, prefix+name+".", path)
			case kind == reflect.Map && f.Type.Key().Kind() == reflect.String && f.Type.Elem().Kind() == reflect.Struct && prefix == "":
				for _, x := range shapeOf(f.Type.Elem()).settings {
					if strings.Contains(x.Name, "*") {
						panic(fmt.Sprintf("stored: %v.%s: a map within a map has no names for its settings", t, f.Name))
					}
					add(Setting{Name: name + ".*." + x.Name, Secret: x.Secret, index: append(slices.Clone(path), x.index...)})
				}
			case readable(f.Type):
				add(Setting{Name: prefix + name, Secret: f.Tag.Get("secret") == "true", index: path})
			default:
				panic(fmt.Sprintf("stored: %v.%s: no value can be read into a %v", t, f.Name, f.Type))
			}
		}
	}
	walk(t, "", nil)
	return s
}

// settingName returns the name of a field, or "" for one that is no setting.
func settingName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
	if name == "-" || !f.IsExported() {
		return ""
	}
	return name
}

var (
	textType     = reflect.TypeFor[encoding.TextUnmarshaler]()
	marshalType  = reflect.TypeFor[encoding.TextMarshaler]()
	durationType = reflect.TypeFor[time.Duration]()
)

func readable(t reflect.Type) bool {
	if reflect.PointerTo(t).Implements(textType) {
		return true
	}
	switch t.Kind() {
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int64:
		return true
	case reflect.Slice:
		return t.Elem().Kind() == reflect.String
	}
	return false
}

// All returns the settings by name.
func (s Shape) All() iter.Seq[Setting] {
	return func(yield func(Setting) bool) {
		for _, name := range slices.Sorted(maps.Keys(s.settings)) {
			if !yield(s.settings[name]) {
				return
			}
		}
	}
}

var entryName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// Find returns the setting that name is of, and false when there is none. The
// entries of a map may have names of up to 64 lower-case letters, digits,
// dots, hyphens and underscores.
func (s Shape) Find(name string) (Setting, bool) {
	if strings.Contains(name, "*") {
		return Setting{}, false
	}
	if x, ok := s.settings[name]; ok {
		return x, true
	}
	first, rest, _ := strings.Cut(name, ".")
	// The entry's name may have dots, and the setting's in it too.
	for i := len(rest); ; {
		if i = strings.LastIndexByte(rest[:i], '.'); i < 0 {
			return Setting{}, false
		}
		if x, ok := s.settings[first+".*"+rest[i:]]; ok && entryName.MatchString(rest[:i]) {
			x.Entry = rest[:i]
			return x, true
		}
	}
}

// Error is what is wrong with a setting. It never holds a value.
type Error struct {
	// Setting is its name, such as aliyun.sign_name.
	Setting string
	// Message is a sentence in English for who gave the value.
	Message string
	// Err is [ErrSealed] when that is why, and nil otherwise.
	Err error
}

func (e *Error) Error() string { return e.Setting + ": " + e.Message }

// Unwrap returns Err.
func (e *Error) Unwrap() error { return e.Err }

func wrong(name, message string) *Error { return &Error{Setting: name, Message: message} }

// Fill reads values into the struct that to points to, whose other fields stay
// as they are. An [*Error] names the first setting, by name, that there is not
// or whose value cannot be read.
func Fill(to any, values map[string]string) error {
	v := reflect.ValueOf(to)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return errors.New("stored: Fill needs a pointer to a struct")
	}
	shape := ShapeFor(to)
	for _, name := range slices.Sorted(maps.Keys(values)) {
		x, ok := shape.Find(name)
		if !ok {
			return wrong(name, "There is no setting of that name.")
		}
		if message := set(v.Elem(), x.index, x.Entry, values[name]); message != "" {
			return wrong(name, message)
		}
	}
	return nil
}

func set(v reflect.Value, index []int, entry, value string) string {
	for i, x := range index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		if v = v.Field(x); v.Kind() != reflect.Map {
			continue
		}
		if v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}
		key, item := reflect.ValueOf(entry).Convert(v.Type().Key()), reflect.New(v.Type().Elem()).Elem()
		if old := v.MapIndex(key); old.IsValid() {
			item.Set(old)
		}
		message := set(item, index[i+1:], "", value)
		if message == "" {
			v.SetMapIndex(key, item)
		}
		return message
	}
	return read(v, value)
}

func read(v reflect.Value, value string) (problem string) {
	if u, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok {
		if u.UnmarshalText([]byte(value)) != nil {
			return "The value is not one of those allowed."
		}
		return ""
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(value)
	case reflect.Bool:
		b, err := strconv.ParseBool(value)
		if err != nil {
			return "Give true or false."
		}
		v.SetBool(b)
	case reflect.Slice:
		texts, ok := splitList(value)
		if !ok {
			return "Give the values with commas between them, and one that has a comma itself in double quotes."
		}
		list := reflect.MakeSlice(v.Type(), 0, len(texts))
		for _, x := range texts {
			list = reflect.Append(list, reflect.ValueOf(x).Convert(v.Type().Elem()))
		}
		v.Set(list)
	default:
		if v.Type() == durationType {
			d, err := time.ParseDuration(value)
			if err != nil || d < 0 {
				return "Give a duration such as 30s or 24h."
			}
			v.SetInt(int64(d))
			return ""
		}
		n, err := strconv.ParseInt(value, 10, v.Type().Bits())
		if err != nil {
			return "Give a whole number."
		}
		v.SetInt(n)
	}
	return ""
}

// Flatten returns the values of from, a struct or a pointer to one, by name,
// with its secrets apart. It is the reverse of [Fill], and leaves out what is
// empty.
func Flatten(from any) (plain, secrets map[string]string) {
	plain, secrets = map[string]string{}, map[string]string{}
	var walk func(v reflect.Value, prefix string)
	walk = func(v reflect.Value, prefix string) {
		for i := range v.NumField() {
			f, x := v.Type().Field(i), v.Field(i)
			if f.Anonymous && x.Kind() == reflect.Struct {
				walk(x, prefix)
				continue
			}
			name := settingName(f)
			if name == "" || x.IsZero() {
				continue
			}
			name = prefix + name
			switch {
			case x.Kind() == reflect.Pointer:
				walk(x.Elem(), name+".")
			case x.Kind() == reflect.Struct && !reflect.PointerTo(x.Type()).Implements(textType):
				walk(x, name+".")
			case x.Kind() == reflect.Map:
				for key, item := range x.Seq2() {
					walk(item, name+"."+key.String()+".")
				}
			case f.Tag.Get("secret") == "true":
				secrets[name] = write(x)
			default:
				plain[name] = write(x)
			}
		}
	}
	v := reflect.ValueOf(from)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	walk(v, "")
	return plain, secrets
}

// splitList reads a list: values with commas between them, without the spaces
// around them, and without those that are empty. One in double quotes, as
// strconv.Quote writes it, is taken as it is.
func splitList(text string) ([]string, bool) {
	var list []string
	for {
		text = strings.TrimSpace(text)
		if strings.HasPrefix(text, `"`) {
			quoted, err := strconv.QuotedPrefix(text)
			if err != nil {
				return nil, false
			}
			x, _ := strconv.Unquote(quoted) // which QuotedPrefix has checked.
			list = append(list, x)
			before, after, more := strings.Cut(text[len(quoted):], ",")
			if strings.TrimSpace(before) != "" {
				return nil, false
			}
			if !more {
				return list, true
			}
			text = after
			continue
		}
		x, after, more := strings.Cut(text, ",")
		if x = strings.TrimSpace(x); x != "" {
			list = append(list, x)
		}
		if !more {
			return list, true
		}
		text = after
	}
}

// joinList is the reverse of splitList.
func joinList(list []string) string {
	out := make([]string, len(list))
	for i, x := range list {
		if out[i] = x; x == "" || x[0] == '"' || strings.Contains(x, ",") || strings.TrimSpace(x) != x {
			out[i] = strconv.Quote(x)
		}
	}
	return strings.Join(out, ", ")
}

func write(v reflect.Value) string {
	if v.Type().Implements(marshalType) {
		if b, err := v.Interface().(encoding.TextMarshaler).MarshalText(); err == nil {
			return string(b)
		}
	}
	if v.Kind() == reflect.Slice {
		list := make([]string, v.Len())
		for i := range list {
			list[i] = v.Index(i).String()
		}
		return joinList(list)
	}
	return fmt.Sprint(v.Interface())
}
