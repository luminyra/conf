package conf

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
)

// Program loads the configuration of a command from its configuration
// file and its flags:
//
//	cfg, err := conf.Program{Name: "ward", Decode: toml.Unmarshal, Keys: "toml"}.Load[Config](os.Args[1:])
//
// [Program.Load] reads, in order of increasing precedence:
//
//  1. the default tags;
//  2. Sources, in order, such as a remote document from the consul
//     submodule;
//  3. the file that -config names, decoded with Decode; without -config,
//     no file is read;
//  4. with Env set, the environment variables NAME_..., as [Env] reads
//     them;
//  5. the flags tagged in the configuration, as [Flags] defines them.
//
// NAME is Name in upper case, with dashes turned into underscores. -h
// prints the flags and every setting, with its usage, default and whether
// it is required or secret, and makes Load return an error that wraps
// [flag.ErrHelp].
//
// The flags are the whole command line: an argument that is not a flag, such
// as a mistyped subcommand, is an error. The flag package stops reading at
// it, so -config after it would name no file. A command with subcommands
// takes its name off args before it calls Load or Watch.
type Program struct {
	// Name names the command in the help and, in upper case, prefixes its
	// environment variables. It is required.
	Name string
	// Decode decodes the configuration file, such as toml.Unmarshal from
	// github.com/luminyra/codec/toml. Nil means the command reads no file
	// and has no -config flag.
	Decode func(data []byte, v any) error
	// Keys is the struct tag that names the file's keys, such as "toml".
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
	// Sources are applied after the default tags and before the file, so
	// the file, the environment and the flags override them. Put a remote
	// document here, such as consul.KV from github.com/luminyra/conf/consul:
	//
	//	program := conf.Program{
	//		Name: "orders", Decode: toml.Unmarshal, Keys: "toml", Env: true,
	//		Sources: []conf.Source{consul.KV(consul.KVConfig{Key: "orders/config.toml"}, toml.Unmarshal)},
	//	}
	//
	// Load does not run them when the command line asks for -h.
	Sources []Source
}

// Load returns the configuration T of the command run with args, the
// command-line arguments without the program name. Like [Load], it reports
// every problem at once, except that it reads nothing more when args holds an
// argument that is not a flag.
func (p Program) Load[T any](args []string) (T, error) {
	sources, _, finish, err := p.plan[T](args)
	if err != nil {
		return *new(T), err
	}
	cfg, err := Load[T](sources...)
	return cfg, finish(err)
}

// Watch is like [Program.Load], but returns a [Live] configuration that
// reloads while [Live.Run] runs. It reloads when the file that -config or
// NAME_CONFIG names changes, as [Poll] sees it, and when one of triggers
// fires, such as consul.Changes for a document in Sources:
//
//	live, err := program.Watch[Config](os.Args[1:], consul.Changes(kv))
//
// A reload reads every layer again, in the same order. The environment and
// the command line do not change while the program runs, so they keep
// overriding the file and Sources. Errors are reported like those of Load,
// named by their keys when Keys is set.
func (p Program) Watch[T any](args []string, triggers ...Trigger) (*Live[T], error) {
	sources, path, finish, err := p.plan[T](args)
	if err != nil {
		return nil, err
	}
	if path != "" {
		triggers = append([]Trigger{Poll(path, 0)}, triggers...)
	}
	return watch[T](sources, triggers, 0, finish)
}

// plan returns the sources that [Program.Load] applies for args, the path
// of the configuration file, if any, and finish, which names the fields of
// an error from those sources by their keys and adds hints to the missing
// ones. It fails for args with an argument that is not a flag.
func (p Program) plan[T any](args []string) (sources []Source, path string, finish func(error) error, err error) {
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

	path, given, help, err := scanArgs(reflect.TypeFor[T](), args, p.Decode != nil)
	if err != nil {
		return nil, "", nil, err
	}
	if !help {
		sources = slices.Clip(p.Sources)
	}
	if p.Decode != nil {
		usage := "configuration `file`"
		if p.Env {
			usage += "; " + prefix + "_CONFIG names one too, and environment variables override it"
		}
		fs.String("config", "", usage)
		decode := p.Decode
		if p.Env {
			if !given {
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
	finish = func(err error) error {
		if err != nil {
			if keys != nil {
				setKeys(err, keys)
			}
			p.hintMissing(err, reflect.TypeFor[T](), prefix)
		}
		return err
	}
	return sources, path, finish, nil
}

// hintMissing adds to each missing required field in err the environment
// variable and the flag that would set it, such as
// "missing value; set APP_DATABASE_URL or -database-url".
func (p Program) hintMissing(err error, t reflect.Type, prefix string) {
	var byPath map[string]field
	for _, e := range flatten(err) {
		fe, ok := e.(*FieldError)
		if !ok || fe.Source != "required" {
			continue
		}
		if byPath == nil {
			byPath = make(map[string]field)
			for _, f := range fieldsOf(t) {
				byPath[f.path] = f
			}
		}
		f := byPath[fe.Path]
		var names []string
		if p.Env && f.env != "" {
			names = append(names, prefix+"_"+f.env)
		}
		if f.flag != "" {
			names = append(names, "-"+f.flag)
		}
		if len(names) > 0 {
			fe.Err = fmt.Errorf("%w; set %s", fe.Err, strings.Join(names, " or "))
		}
	}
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
// outside the configuration too. The names include the secret fields of
// structs held in pointers, slices, arrays and maps, and every field inside
// a struct field tagged secret:
//
//	sl.Redact(program.SecretNames[Config]()...)
func (p Program) SecretNames[T any]() []string {
	t := reflect.TypeFor[T]()
	if t.Kind() != reflect.Struct {
		return nil
	}
	return secretNames(t, p.Keys, false, map[seenType]bool{}, nil)
}

func (p Program) envPrefix() string {
	return strings.ToUpper(strings.ReplaceAll(p.Name, "-", "_"))
}

// scanArgs parses args first, silently, with the flags of t and, when config
// is set, -config, so that it knows which flags take a value. The file must
// be read before the environment, and so before [Flags] parses args. It
// returns the value of -config, whether args gives one, and whether args
// asks for the help, so that Load does not query remote sources for -h. It
// fails for an argument that is not a flag, where the flag package stops.
func scanArgs(t reflect.Type, args []string, config bool) (path string, given, help bool, err error) {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	ignore := func(string) error { return nil }
	for _, f := range fieldsOf(t) {
		switch {
		// A field's -config clashes with the file's; Flags reports it.
		case f.flag == "" || fs.Lookup(f.flag) != nil || (config && f.flag == "config"):
		case isBool(f.typ):
			fs.BoolFunc(f.flag, "", ignore)
		default:
			fs.Func(f.flag, "", ignore)
		}
	}
	var p *string
	if config {
		p = fs.String("config", "", "")
	}
	// Flags reports bad arguments; -config may come before them.
	switch parseErr := fs.Parse(args); {
	case parseErr != nil:
		help = errors.Is(parseErr, flag.ErrHelp)
	case fs.NArg() > 0:
		return "", false, false, &FieldError{Source: "flag", Err: extraArgument(fs, args)}
	}
	if p == nil {
		return "", false, help, nil
	}
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == "config" })
	return *p, given, help, nil
}

// extraArgument returns the error for the first argument that fs left
// unread. A bool flag takes its value only after an equals sign, so
// "-verbose false" leaves false.
func extraArgument(fs *flag.FlagSet, args []string) error {
	extra := fs.Arg(0)
	if i := len(args) - fs.NArg() - 1; i >= 0 && strings.HasPrefix(args[i], "-") {
		name := strings.TrimLeft(args[i], "-")
		if f := fs.Lookup(name); f != nil {
			b, ok := f.Value.(interface{ IsBoolFlag() bool })
			if _, err := strconv.ParseBool(extra); err == nil && ok && b.IsBoolFlag() {
				return fmt.Errorf("unexpected argument %q; write -%s=%s", extra, name, extra)
			}
		}
	}
	return fmt.Errorf("unexpected argument %q", extra)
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
