package conf

import (
	"errors"
	"flag"
	"fmt"
	"reflect"
	"strings"

	"github.com/luminyra/coll"
	"github.com/luminyra/fp"
)

// Source applies one layer of configuration to cfg, a non-nil pointer to the
// struct that [Load] fills. Sources are applied in order, so a later source
// overrides the fields an earlier one set. [File], [OptionalFile], [Env],
// [Lookup] and [Flags] are the sources this package provides; any function
// with this signature works as well.
type Source func(cfg any) error

// Load returns a T filled from the default tags and the sources, in order.
// T must be a struct type.
//
// Load first sets every field that has a default tag, then applies the
// sources, later ones overriding earlier ones, and then validates the result:
// a field tagged required:"true" must not be zero, and every struct in T,
// T itself last, whose value or pointer has a Validate() error method is
// checked with it.
//
// A failing source does not stop Load: it applies the remaining sources and
// reports every problem at once, as an [errors.Join] of [*FieldError] values.
// The exception is a help request on the command line: when [Flags] sees -h,
// Load stops and returns an error that wraps [flag.ErrHelp].
//
// On error, Load still returns the partly filled T, so the caller can print
// diagnostics.
func Load[T any](sources ...Source) (T, error) {
	var cfg T
	rv := reflect.ValueOf(&cfg).Elem()
	if rv.Kind() != reflect.Struct {
		return cfg, fmt.Errorf("conf: Load needs a struct type, got %s", rv.Type())
	}
	fields := fieldsOf(rv.Type())

	var errs []error
	for _, f := range fields {
		if def, ok := f.def.Get(); ok {
			if err := f.parse(rv, def, "default", ""); err != nil {
				errs = append(errs, err)
			}
		}
	}
	for _, source := range sources {
		err := source(&cfg)
		if errors.Is(err, flag.ErrHelp) {
			return cfg, err
		}
		errs = appendFlat(errs, err)
	}
	missing := coll.From(fields).Filter(func(f field) bool {
		return f.required && isZero(rv.FieldByIndex(f.index))
	})
	for f := range missing.Iter() {
		errs = append(errs, &FieldError{Path: f.path, Source: "required", Err: errMissing})
	}
	errs = validate(rv, "", true, errs)
	return cfg, errors.Join(errs...)
}

var errMissing = errors.New("missing value")

// appendFlat appends err to errs, replacing an error that joins several
// errors with the errors it joins, so that Load reports one flat list.
func appendFlat(errs []error, err error) []error {
	if err == nil {
		return errs
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, e := range joined.Unwrap() {
			errs = appendFlat(errs, e)
		}
		return errs
	}
	return append(errs, err)
}

// FieldError reports a problem with one configuration field, or with a whole
// source when Path is empty.
type FieldError struct {
	Path   string // Go field path, such as "Server.Timeout"; empty for a file or the top-level Validate
	Source string // "default", "env", "flag", "file", "required" or "validate"
	Err    error

	key string // the environment variable or flag name, for the message
}

// Error returns a message such as
// conf: Server.Timeout (env SERVER_TIMEOUT): invalid duration "5x".
func (e *FieldError) Error() string {
	var b strings.Builder
	b.WriteString("conf: ")
	switch {
	case e.Path == "":
		b.WriteString(e.Source)
	case e.key == "":
		fmt.Fprintf(&b, "%s (%s)", e.Path, e.Source)
	default:
		fmt.Fprintf(&b, "%s (%s %s)", e.Path, e.Source, e.key)
	}
	b.WriteString(": ")
	if e.Err != nil {
		b.WriteString(e.Err.Error())
	} else {
		b.WriteString("invalid")
	}
	return b.String()
}

// Unwrap returns the underlying error.
func (e *FieldError) Unwrap() error { return e.Err }

// field is a configuration field: a leaf of the struct tree that carries at
// least one conf tag.
type field struct {
	path     string
	index    []int
	typ      reflect.Type
	env      string
	flag     string
	def      fp.Option[string]
	usage    string
	required bool
	secret   bool
}

// parse parses s into the field of v and returns an error for source. The
// error of a secret field does not show the value.
func (f field) parse(v reflect.Value, s, source, key string) error {
	err := set(v.FieldByIndex(f.index), s)
	if err == nil {
		return nil
	}
	if f.secret && supported(f.typ) {
		err = fmt.Errorf("invalid %s (value hidden)", f.typ)
	}
	return &FieldError{Path: f.path, Source: source, Err: err, key: key}
}

// fieldsOf returns the configuration fields of the struct type t, depth
// first in declaration order.
func fieldsOf(t reflect.Type) []field {
	var fields []field
	collect(t, "", nil, &fields)
	return fields
}

func collect(t reflect.Type, prefix string, index []int, fields *[]field) {
	for sf := range t.Fields() {
		if !sf.IsExported() && !sf.Anonymous {
			continue
		}
		idx := append(index[:len(index):len(index)], sf.Index...)
		f := field{
			path:     join(prefix, sf.Name),
			index:    idx,
			typ:      sf.Type,
			env:      tagName(sf.Tag, "env"),
			flag:     tagName(sf.Tag, "flag"),
			usage:    sf.Tag.Get("usage"),
			required: sf.Tag.Get("required") == "true",
			secret:   sf.Tag.Get("secret") == "true",
		}
		f.def = fp.OptionOf(sf.Tag.Lookup("default"))
		valueTagged := f.env != "" || f.flag != "" || f.def.IsSome()

		if sf.Type.Kind() == reflect.Struct && !leaf(sf.Type) && !valueTagged {
			if sf.Anonymous {
				collect(sf.Type, prefix, idx, fields)
			} else {
				collect(sf.Type, f.path, idx, fields)
			}
			continue
		}
		if !sf.IsExported() {
			continue
		}
		if valueTagged || f.usage != "" || f.required || f.secret {
			*fields = append(*fields, f)
		}
	}
}

func join(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

// tagName returns the value of an env or flag tag, or "" when the tag is
// missing or "-".
func tagName(tag reflect.StructTag, key string) string {
	v := tag.Get(key)
	if v == "-" {
		return ""
	}
	return v
}

// validator is implemented by configuration structs that check themselves.
type validator interface{ Validate() error }

var validatorType = reflect.TypeFor[validator]()

// validate calls Validate on every struct in v, nested ones first, and on
// v itself last when self is true. It appends the errors. v must be
// addressable.
//
// An embedded struct's Validate method is promoted to the struct that embeds
// it, so it is called once, through the outer struct, just as Go would call
// it. When the outer struct declares its own Validate, that one shadows the
// embedded one and should call it itself.
func validate(v reflect.Value, path string, self bool, errs []error) []error {
	outer := reflect.PointerTo(v.Type()).Implements(validatorType)
	for sf, fv := range v.Fields() {
		if sf.Type.Kind() != reflect.Struct || (!sf.IsExported() && !sf.Anonymous) {
			continue
		}
		p := path
		if !sf.Anonymous {
			p = join(path, sf.Name)
		}
		switch {
		case !leaf(sf.Type):
			errs = validate(fv, p, !(sf.Anonymous && outer), errs)
		case sf.IsExported():
			errs = callValidate(fv, p, errs)
		}
	}
	if !self {
		return errs
	}
	return callValidate(v, path, errs)
}

// callValidate calls v's Validate method, if it has one. An unexported
// embedded struct cannot be called through reflection; the struct embedding
// it calls its promoted method instead.
func callValidate(v reflect.Value, path string, errs []error) []error {
	if !v.CanInterface() {
		return errs
	}
	val, ok := v.Addr().Interface().(validator)
	if !ok {
		return errs
	}
	if err := val.Validate(); err != nil {
		errs = append(errs, &FieldError{Path: path, Source: "validate", Err: err})
	}
	return errs
}
