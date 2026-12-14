package conf

import (
	"errors"
	"flag"
	"fmt"
	"reflect"
)

// Flags returns a [Source] that defines a flag on fs for every field tagged
// flag, parses args, and sets the fields whose flags args gives. Flags that
// args leaves out keep the value of earlier sources, so Flags is usually the
// last source, giving the command line the final word.
//
// A flag's help text is the usage tag, followed by the field's value at the
// time Flags runs, the default or an earlier source's value, unless that
// value is zero or the field is tagged secret. A bool flag needs no value:
// -verbose sets it to true.
//
// A flag given more than once takes its last value. A flag that fs already
// defines is an error. -h and -help make [Load] stop
// and return an error that wraps [flag.ErrHelp], after fs printed the help.
// Arguments after the flags stay in fs.Args.
//
// The source parses args once. When it runs again, as it does each time a
// [Live] configuration reloads, it sets the same flags to the same values
// without touching fs.
func Flags(fs *flag.FlagSet, args []string) Source {
	if fs == nil {
		panic("conf: Flags with nil FlagSet")
	}
	// given records the flags of a successful parse, in order, for later runs.
	type flagValue struct {
		field field
		value string
	}
	var (
		parsed bool
		typ    reflect.Type // the struct type of the parse
		given  []flagValue
	)
	return func(cfg any) error {
		rv, err := target(cfg, "flag")
		if err != nil {
			return err
		}
		if parsed {
			if rv.Type() != typ {
				return &FieldError{Source: "flag", Err: fmt.Errorf("parsed for %s, run again for %s", typ, rv.Type())}
			}
			var errs []error
			for _, g := range given {
				if err := g.field.parse(rv, g.value, "flag", "-"+g.field.flag); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		}
		var (
			errs   []error
			record []flagValue
		)
		for _, f := range fieldsOf(rv.Type()) {
			if f.flag == "" {
				continue
			}
			fail := func(err error) {
				errs = append(errs, &FieldError{Path: f.path, Source: "flag", Err: err, key: "-" + f.flag})
			}
			switch {
			case !supported(f.typ):
				fail(fmt.Errorf("unsupported type %s", f.typ))
				continue
			case fs.Lookup(f.flag) != nil:
				fail(errors.New("flag already defined"))
				continue
			}
			usage := f.usage
			if v := rv.FieldByIndex(f.index); !f.secret && !isZero(v) {
				usage += fmt.Sprintf(" (default %s)", format(v))
			}
			// The flag package calls apply only for the flags args gives, so
			// a flag left out keeps the value of earlier sources. A bad value
			// is collected rather than returned, so Parse goes on and Load
			// reports it with the other problems.
			apply := func(s string) error {
				if err := f.parse(rv, s, "flag", "-"+f.flag); err != nil {
					errs = append(errs, err)
				}
				record = append(record, flagValue{f, s})
				return nil
			}
			if isBool(f.typ) {
				fs.BoolFunc(f.flag, usage, apply)
			} else {
				fs.Func(f.flag, usage, apply)
			}
		}
		if len(errs) > 0 {
			return errors.Join(errs...)
		}
		if err := fs.Parse(args); err != nil {
			errs = append(errs, &FieldError{Source: "flag", Err: err})
		}
		if len(errs) == 0 {
			parsed, typ, given = true, rv.Type(), record
		}
		return errors.Join(errs...)
	}
}
