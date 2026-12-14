// Package conf loads configuration into a typed struct from defaults, files,
// environment variables and command-line flags.
//
// A configuration is a plain struct. Its tags say where each field comes
// from, and [Load] fills it once, at startup:
//
//	type Config struct {
//		Addr        string        `json:"addr" env:"ADDR" flag:"addr" default:":8080" usage:"listen address"`
//		DatabaseURL string        `json:"database_url" env:"DATABASE_URL" required:"true" secret:"true"`
//		Timeout     time.Duration `json:"timeout" env:"TIMEOUT" default:"30s"`
//	}
//
//	cfg, err := conf.Load[Config](
//		conf.OptionalFile("app.json", conf.Expand(decodeJSON, os.LookupEnv)),
//		conf.Env("APP"),
//		conf.Flags(flag.CommandLine, os.Args[1:]),
//	)
//
// [Program] wires the usual layers for a service in one call: the file
// that -config names and the flags, and, when asked, the environment under
// the program's name, with a -h that lists every setting:
//
//	cfg, err := conf.Program{Name: "app", Decode: yaml.Unmarshal, Keys: "yaml"}.Load[Config](os.Args[1:])
//
// There is no global state and no Get("key"): the program reads its
// configuration as ordinary struct fields. conf depends only on the standard
// library and Luminyra foundation libraries.
//
// # Sources and precedence
//
// [Load] sets the default tags first and then applies each [Source] in
// order, a later one overriding an earlier one. The usual order is
// defaults, then a file, then the environment, then flags. An optional remote
// source lives in the consul submodule and precedes the local file; with
// [Program], put it in Program.Sources:
//
//   - [File] and [OptionalFile] take a decoder from the caller. The json,
//     toml and yaml packages in github.com/luminyra/codec each provide an
//     Unmarshal function that rejects unknown struct fields and reads duration
//     strings such as "30s". [Expand] replaces ${NAME} references before decoding.
//   - [Env] reads the variables the env tags name, under an optional prefix.
//     A secret can come from a file: when NAME is not set, NAME_FILE names
//     the file to read. [Lookup] reads from a function instead of the
//     environment, for tests.
//   - [Flags] defines a flag on a [flag.FlagSet] for every flag tag and
//     applies only the flags the command line gives.
//
// encoding/json/v2's Unmarshal takes options, so it needs a closure to serve
// as a decoder; the closure is also where unknown members are rejected:
//
//	func decodeJSON(data []byte, v any) error {
//		return json.Unmarshal(data, v, json.RejectUnknownMembers(true))
//	}
//
// # Tags
//
//	env:"NAME"       environment variable, without the prefix
//	flag:"name"      command-line flag
//	default:"value"  value set before the sources run
//	required:"true"  the field must not be zero after the sources
//	secret:"true"    hidden by Redact and in the flag help
//	usage:"text"     description for the flag help and Fields
//	reload:"restart" kept by a Live configuration until the program restarts
//
// env:"-" and flag:"-" say explicitly that a field is not read. Fields of
// nested and embedded structs are walked. An env tag on such a struct
// prefixes the env tags of the fields inside it, so a section type can be
// reused: Primary and Replica of one PoolConfig type, tagged env:"PRIMARY"
// and env:"REPLICA", read PRIMARY_URL and REPLICA_URL. Without the tag, a
// nested struct adds no prefix. A struct behind a pointer is not walked,
// because conf would have to allocate it and nil could no longer mean "not
// configured"; give such a section a nested struct and an Enabled field
// instead. A secret tag on a nested struct makes every field inside it
// secret. A required or usage tag on one is an error that Load reports:
// only fields with a value can carry them.
//
// # Types
//
// Values are parsed in this order: a type whose pointer implements
// [encoding.TextUnmarshaler]; [time.Duration]; string, bool, decimal integers
// of every size (checked for overflow) and floats; slices of those, written
// "a,b,c"; maps from string to those, written "k1=v1,k2=v2"; pointers to
// those, allocated when set. A []byte holds the raw text. A tag on a field
// of another type is an error. The error for a secret field does not show its
// value.
//
// # Validation
//
// After the sources, a field tagged required that is still zero is an error,
// and so is an empty slice or map. Then every struct whose value or pointer
// has a Validate() error method is checked, nested structs first and the
// configuration itself last. An embedded struct's Validate is promoted, so it
// is called once, through the struct that embeds it. Each error a Validate
// method joins, and each field a github.com/luminyra/veto error names, is
// reported on its own, the latter with the field in [FieldError.Field].
//
// Load reports every problem at once, as an [errors.Join] of [*FieldError]
// values; read one with errors.AsType[*conf.FieldError].
//
// # Reloading
//
// A long-running program that must change its configuration without
// restarting uses [Watch] or [Program.Watch] instead of Load. They return a
// [Live] configuration, whose [Live.Get] returns the current struct with one
// atomic load:
//
//	live, err := conf.Watch[Config](conf.Reload{
//		Sources:  []conf.Source{conf.File("app.yaml", yaml.Unmarshal), conf.Env("APP")},
//		Triggers: []conf.Trigger{conf.Poll("app.yaml", time.Second), conf.Signal(syscall.SIGHUP)},
//	})
//	go live.Run(ctx) // or srv.Worker("conf", live.Run)
//	cfg := live.Get()
//
// [Live.Run] runs the triggers, [Poll], [Signal], [Every] or one of the
// consul submodule, and reloads when one fires. A reload applies the
// defaults and every source again and validates the result like Load; the
// new struct replaces the current one only when it is valid and different,
// and [Live.OnChange] functions then run. Otherwise the program keeps the
// last good configuration and [Live.OnError] functions receive the
// problems. A field tagged reload:"restart", such as a listen address,
// keeps its value until the program restarts, and its change is reported
// as an error wrapping [ErrRestart].
//
// # Introspection and redaction
//
// [Fields] lists the configuration fields with their tags, to generate a
// .env.example file or documentation. [Redact] turns a configuration into a
// [log/slog.Value] with the secrets hidden, built only when the record is
// written.
package conf
