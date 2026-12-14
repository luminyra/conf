package conf

import (
	"cmp"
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
	return load[T](sources, nil)
}

// load implements [Load]. fix, when not nil, runs after the sources and
// before the required check and validation, and returns problems to report;
// [Live] uses it to keep the fields tagged reload:"restart".
func load[T any](sources []Source, fix func(rv reflect.Value) []error) (T, error) {
	var cfg T
	rv := reflect.ValueOf(&cfg).Elem()
	if rv.Kind() != reflect.Struct {
		return cfg, fmt.Errorf("conf: Load needs a struct type, got %s", rv.Type())
	}
	fields, errs := fieldsAndTagErrors(rv.Type())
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
	if fix != nil {
		errs = append(errs, fix(rv)...)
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
	Key    string // the field's key in the configuration file, such as "server.timeout", when [Program] knows it
	Field  string // the field inside Path that a Validate method named with veto, such as "addr"
	Source string // "default", "env", "flag", "file", "required", "validate", "tag" for a misplaced tag, or "reload" and "trigger" for a [Live] configuration
	Err    error

	key string // the environment variable or flag name, for the message
}

// Error returns a message such as
// conf: Server.Timeout (env SERVER_TIMEOUT): invalid duration "5x". The
// field is named by Key when it is set, and by Path otherwise, followed by
// Field.
func (e *FieldError) Error() string {
	var b strings.Builder
	b.WriteString("conf: ")
	name := cmp.Or(e.Key, e.Path)
	if e.Field != "" {
		name = join(name, e.Field)
	}
	switch {
	case name == "":
		b.WriteString(e.Source)
	case e.key == "":
		fmt.Fprintf(&b, "%s (%s)", name, e.Source)
	default:
		fmt.Fprintf(&b, "%s (%s %s)", name, e.Source, e.key)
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
	restart  bool // tagged reload:"restart", or inside a struct that is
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
	fields, _ := fieldsAndTagErrors(t)
	return fields
}

// fieldsAndTagErrors is fieldsOf that also returns an error for each walked
// struct tagged required or usage, which only fields with a value can be.
func fieldsAndTagErrors(t reflect.Type) ([]field, []error) {
	var (
		fields []field
		errs   []error
	)
	collect(t, "", "", nil, false, false, &fields, &errs)
	return fields, errs
}

var errLeafTag = errors.New("only a field with a value can be tagged required or usage, not a struct whose fields are read")

// walked reports whether collect walks the fields of sf, a struct with
// fields of its own and no flag or default tag, instead of reading a value
// into it.
func walked(sf reflect.StructField) bool {
	_, hasDefault := sf.Tag.Lookup("default")
	return sf.Type.Kind() == reflect.Struct && !leaf(sf.Type) && tagName(sf.Tag, "flag") == "" && !hasDefault
}

// collect appends the configuration fields of t, and to errs the misplaced
// tags. prefix is the Go path of t, envPrefix the env tags of the structs
// that hold it, joined with underscores, secret whether one of them is
// tagged secret, which makes every field inside secret, and restart whether
// one of them is tagged reload:"restart", which does the same for restart.
func collect(t reflect.Type, prefix, envPrefix string, index []int, secret, restart bool, fields *[]field, errs *[]error) {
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
			restart:  sf.Tag.Get("reload") == "restart",
		}
		f.def = fp.OptionOf(sf.Tag.Lookup("default"))

		// A struct with fields of its own is walked. Its env tag, if any,
		// prefixes the env tags of the fields inside, and its secret and
		// reload tags apply to them.
		if walked(sf) {
			path := f.path
			if sf.Anonymous {
				path = prefix
			}
			if f.required || f.usage != "" {
				*errs = append(*errs, &FieldError{Path: f.path, Source: "tag", Err: errLeafTag})
			}
			collect(sf.Type, path, joinEnv(envPrefix, f.env), idx, secret || f.secret, restart || f.restart, fields, errs)
			continue
		}
		if f.env != "" {
			f.env = joinEnv(envPrefix, f.env)
		}
		valueTagged := f.env != "" || f.flag != "" || f.def.IsSome()
		if !sf.IsExported() {
			continue
		}
		if valueTagged || f.usage != "" || f.required || f.secret || f.restart || restart {
			f.secret = f.secret || secret
			f.restart = f.restart || restart
			*fields = append(*fields, f)
		}
	}
}

func joinEnv(prefix, name string) string {
	switch {
	case prefix == "":
		return name
	case name == "":
		return prefix
	}
	return prefix + "_" + name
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

// callValidate calls v's Validate method, if it has one, and reports each
// error it joins as a FieldError of its own. An unexported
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
	// Each error that Validate joins is a problem of its own, and so is each
	// violation of a github.com/luminyra/veto error, which unwraps to one
	// error per field with a Field method that names it.
	for _, err := range appendFlat(nil, val.Validate()) {
		fe := &FieldError{Path: path, Source: "validate", Err: err}
		if named, ok := err.(interface{ Field() string }); ok {
			fe.Field = named.Field()
		}
		errs = append(errs, fe)
	}
	return errs
}
