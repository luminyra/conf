package conf

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strings"
	"text/tabwriter"
)

// Program loads the configuration of a command from its configuration
// file and its flags:
//
//	cfg, err := conf.Program{Name: "ward", Decode: yaml.Unmarshal, Keys: "yaml"}.Load[Config](os.Args[1:])
//
// [Program.Load] reads, in order of increasing precedence:
//
//  1. the default tags;
//  2. the file that -config names, decoded with Decode; without -config,
//     no file is read;
//  3. with Env set, the environment variables NAME_..., as [Env] reads
//     them;
//  4. the flags tagged in the configuration, as [Flags] defines them.
//
// NAME is Name in upper case, with dashes turned into underscores. -h
// prints the flags and every setting, with its usage, default and whether
// it is required or secret, and makes Load return an error that wraps
// [flag.ErrHelp].
type Program struct {
	// Name names the command in the help and, in upper case, prefixes its
	// environment variables. It is required.
	Name string
	// Decode decodes the configuration file, such as yaml.Unmarshal from
	// github.com/luminyra/codec/yaml. Nil means the command reads no file
	// and has no -config flag.
	Decode func(data []byte, v any) error
	// Keys is the struct tag that names the file's keys, such as "yaml".
	// The help and the errors then name each setting by its key, such as
	// server.timeout, instead of its Go path, Server.Timeout.
	Keys string
	// Env also reads the environment: NAME_CONFIG names the file when
	// -config does not, each ${VAR} in the file is replaced with the
	// variable VAR (see [Expand]), and the variables NAME_... override the
	// file. Without Env, the file and the flags alone configure the
	// command, and the env tags are ignored.
	Env bool
	// Lookup reads the environment when Env is set. Nil means
	// [os.LookupEnv]; tests pass a map lookup instead.
	Lookup func(key string) (string, bool)
	// Output receives the help. Nil means standard error.
	Output io.Writer
}

// Load returns the configuration T of the command run with args, the
// command-line arguments without the program name. Like [Load], it reports
// every problem at once.
func (p Program) Load[T any](args []string) (T, error) {
	if p.Name == "" {
		panic("conf: Program without a Name")
	}
	lookup := p.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	prefix := p.envPrefix()
	var keys map[string]string
	if p.Keys != "" {
		keys = keyPaths(reflect.TypeFor[T](), p.Keys)
	}
	fs := flag.NewFlagSet(p.Name, flag.ContinueOnError)
	fs.SetOutput(cmp.Or[io.Writer](p.Output, os.Stderr))
	fs.Usage = func() { p.usage(fs, Fields[T](), keys) }

	var sources []Source
	if p.Decode != nil {
		usage := "configuration `file`"
		if p.Env {
			usage += "; " + prefix + "_CONFIG names one too, and environment variables override it"
		}
		fs.String("config", "", usage)
		path, ok := configArg(reflect.TypeFor[T](), args)
		decode := p.Decode
		if p.Env {
			if !ok {
				path, _ = lookup(prefix + "_CONFIG")
			}
			decode = Expand(decode, lookup)
		}
		if path != "" {
			sources = append(sources, File(path, decode))
		}
	}
	if p.Env {
		sources = append(sources, Lookup(prefix, lookup))
	}
	sources = append(sources, Flags(fs, args))
	cfg, err := Load[T](sources...)
	if err != nil && keys != nil {
		setKeys(err, keys)
	}
	return cfg, err
}

// Redact is [Redact] with the attributes named by their keys in the
// configuration file, as Keys gives them, such as database.url, so the log
// reads like the file:
//
//	logger.Info("starting", "config", program.Redact(cfg))
func (p Program) Redact(cfg any) slog.Value { return redact(cfg, p.Keys) }

// SecretNames returns the names of the secret fields of T as
// [Program.Redact] logs them: the last part of each key, such as
// signing_keys for tokens.signing_keys. Give them to a log handler that
// masks attributes by name, so a secret stays hidden when it is logged
// outside the configuration too:
//
//	sl.Redact(program.SecretNames[Config]()...)
func (p Program) SecretNames[T any]() []string {
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct {
		return nil
	}
	var keys map[string]string
	if p.Keys != "" {
		keys = keyPaths(t, p.Keys)
	}
	var names []string
	for _, f := range fieldsOf(t) {
		key := cmp.Or(keys[f.path], f.path)
		if name := key[strings.LastIndex(key, ".")+1:]; f.secret && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

func (p Program) envPrefix() string {
	return strings.ToUpper(strings.ReplaceAll(p.Name, "-", "_"))
}

// configArg returns the value of -config in args, if args gives one. The
// file must be read before the environment, and so before [Flags] parses
// args; configArg parses them first, silently, with the flags of t, so that
// it knows which flags take a value.
func configArg(t reflect.Type, args []string) (string, bool) {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	ignore := func(string) error { return nil }
	for _, f := range fieldsOf(t) {
		switch {
		case f.flag == "" || fs.Lookup(f.flag) != nil:
		case isBool(f.typ):
			fs.BoolFunc(f.flag, "", ignore)
		default:
			fs.Func(f.flag, "", ignore)
		}
	}
	path := fs.String("config", "", "")
	_ = fs.Parse(args) // Flags reports bad arguments; -config may come before them
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == "config" })
	return *path, given
}

// usage prints the flags, then the settings: the environment variables
// with Env, the file's keys otherwise.
func (p Program) usage(fs *flag.FlagSet, fields func(func(Field) bool), keys map[string]string) {
	out := fs.Output()
	fmt.Fprintf(out, "Usage: %s [flags]\n\nFlags:\n", p.Name)
	fs.PrintDefaults()
	prefix := p.envPrefix()
	if p.Env {
		fmt.Fprintf(out, "\nEnvironment variables, each also read from the file that NAME_FILE names:\n")
	} else if p.Decode != nil {
		fmt.Fprintf(out, "\nSettings of the configuration file:\n")
	} else {
		return
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	for f := range fields {
		name := cmp.Or(keys[f.Path], f.Path)
		if p.Env {
			if f.Env == "" {
				continue
			}
			name = prefix + "_" + f.Env
		}
		var notes []string
		if f.Default != "" {
			notes = append(notes, "default "+f.Default)
		}
		if f.Required {
			notes = append(notes, "required")
		}
		if f.Secret {
			notes = append(notes, "secret")
		}
		usage := f.Usage
		if len(notes) > 0 {
			usage = strings.TrimSpace(usage + " (" + strings.Join(notes, ", ") + ")")
		}
		if usage == "" {
			fmt.Fprintf(w, "  %s\n", name)
		} else {
			fmt.Fprintf(w, "  %s\t%s\n", name, usage)
		}
	}
	w.Flush()
}
