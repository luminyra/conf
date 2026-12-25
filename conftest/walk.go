package conftest

import (
	"bytes"
	"cmp"
	"encoding"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// setting is a place in a configuration that holds one value.
type setting struct {
	key    string // its name in the file, such as apps.webhook.secrets
	place  string // key with indexes and map keys, such as apps[0].webhook.secrets[1]
	secret bool   // tagged secret:"true", or inside what is
}

// name returns the last part of the key.
func (f setting) name() string { return f.key[strings.LastIndexByte(f.key, '.')+1:] }

var (
	secretName  = regexp.MustCompile(`(^|_)(secret|token|password|passwd|passphrase|credential|dsn|key|hash)s?$`)
	publicName  = regexp.MustCompile(`(^|_)public_keys?$`)
	addressName = regexp.MustCompile(`(^|_)(urls?|uris?|endpoints?|origin|dsn)$`)
	camel       = regexp.MustCompile(`([a-z0-9])([A-Z])|([A-Z])([A-Z][a-z])`)
)

// snake returns name as a file would have it, such as api_key for APIKey.
func (f setting) snake() string {
	return strings.ToLower(camel.ReplaceAllString(f.name(), "${1}${3}_${2}${4}"))
}

func (f setting) namedSecret() bool {
	return secretName.MatchString(f.snake()) && !publicName.MatchString(f.snake())
}

// marked reports whether the setting gets shape: any if it is secret, and an
// address if it is one.
func (f setting) marked(public []string, shape string) bool {
	if f.secret || f.namedSecret() && !slices.Contains(public, f.key) {
		return true
	}
	return f.address() && strings.Contains(shape, "://")
}

func (f setting) address() bool { return addressName.MatchString(f.snake()) }

// isAddress reports whether shape is an address, or the keywords of a
// database's.
func isAddress(shape string) bool {
	return strings.Contains(shape, "://") || strings.Contains(shape, "password=")
}

// walker calls text for every string and []byte in a configuration, and flag
// for every bool. With fill, it first puts one element into each empty list,
// map and pointer that could hold a secret.
type walker struct {
	tag  string
	fill bool
	text func(setting, reflect.Value)
	flag func(setting, reflect.Value)
	open []reflect.Type // the structs around the current value
}

var (
	bytesType       = reflect.TypeFor[[]byte]()
	textUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// walk visits what the pointer cfg points to.
func (w *walker) walk(cfg any) { w.value(reflect.ValueOf(cfg).Elem(), setting{}) }

func (w *walker) value(v reflect.Value, f setting) {
	t := v.Type()
	if t == bytesType || t.Kind() == reflect.String {
		if w.text != nil {
			w.text(f, v)
		}
		return
	}
	if reflect.PointerTo(t).Implements(textUnmarshaler) {
		return
	}
	switch t.Kind() {
	case reflect.Bool:
		if w.flag != nil {
			w.flag(f, v)
		}
	case reflect.Struct:
		w.structure(v, f)
	case reflect.Pointer:
		if v.IsNil() && w.fills(t.Elem(), f) {
			v.Set(reflect.New(t.Elem()))
		}
		if !v.IsNil() {
			w.value(v.Elem(), f)
		}
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && v.Len() == 0 && w.fills(t.Elem(), f) {
			v.Set(reflect.MakeSlice(t, 1, 1))
		}
		for i := range v.Len() {
			e := f
			e.place += "[" + strconv.Itoa(i) + "]"
			w.value(v.Index(i), e)
		}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return
		}
		if v.Len() == 0 && w.fills(t.Elem(), f) {
			v.Set(reflect.MakeMap(t))
			v.SetMapIndex(reflect.ValueOf("name").Convert(t.Key()), reflect.Zero(t.Elem()))
		}
		for _, k := range v.MapKeys() {
			// The elements of a map cannot be set in place.
			e := reflect.New(t.Elem()).Elem()
			e.Set(v.MapIndex(k))
			g := f
			g.place += "." + k.String()
			w.value(e, g)
			v.SetMapIndex(k, e)
		}
	}
}

func (w *walker) structure(v reflect.Value, f setting) {
	w.open = append(w.open, v.Type())
	defer func() { w.open = w.open[:len(w.open)-1] }()
	for sf, fv := range v.Fields() {
		if !sf.IsExported() && !(sf.Anonymous && sf.Type.Kind() == reflect.Struct) {
			continue
		}
		name, _, _ := strings.Cut(sf.Tag.Get(w.tag), ",")
		if name == "-" {
			continue
		}
		g := setting{key: f.key, place: f.place, secret: f.secret || sf.Tag.Get("secret") == "true"}
		if name != "" || !sf.Anonymous {
			name = cmp.Or(name, sf.Name)
			g.key, g.place = join(f.key, name), join(f.place, name)
		}
		w.value(fv, g)
	}
}

func join(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

// fills reports whether an empty container of t at f gets an element: it is
// filled for the settings inside it, or because it holds secrets itself. A
// type that holds itself is filled once.
func (w *walker) fills(t reflect.Type, f setting) bool {
	if !w.fill {
		return false
	}
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice && t != bytesType || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() == reflect.Struct {
		return !slices.Contains(w.open, t)
	}
	return f.secret || f.namedSecret() || f.address()
}

func setText(v reflect.Value, s string) {
	if v.Kind() == reflect.String {
		v.SetString(s)
		return
	}
	v.SetBytes([]byte(s))
}

func textOf(v reflect.Value) string {
	if v.Kind() == reflect.String {
		return v.String()
	}
	return string(v.Bytes())
}

// buffer is a bytes.Buffer that the goroutines of a program may share.
type buffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
