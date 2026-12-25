// Package stored is for settings that operators change while a service runs,
// such as in its web console, and that the service keeps in its database:
// which values a group of settings may have, how its secrets are sealed, and
// how every replica follows the changes. Configuration that a service needs to
// start is for package conf.
//
// The package does no SQL and knows no database. The service has its own
// tables, and this is the part that is the same in all of them.
//
// # Settings
//
// A group of settings, such as those of a mail server, is a struct whose
// fields have toml tags. In the database, the API and the console it is names
// and values, both text:
//
//	type Mail struct {
//		Addr     string `toml:"addr"`
//		Password string `toml:"password" secret:"true"`
//	}
//
// A field of a nested struct has a dotted name, such as aliyun.sign_name. The
// provider's struct behind a pointer is there when one of its values is, which
// is how one of several is chosen. The entries of a map of structs are named
// between, such as groups.ops.url. Values of a list have commas between them,
// and one that has a comma itself is in double quotes. [ShapeOf] tells which
// names a struct has, [Fill] reads values into it, and [Flatten] is the
// reverse.
//
// This is for flat groups with a few secrets: a mail server, a payment provider,
// a webhook. Fields are text, switches, whole numbers, durations, lists of text
// and types that read themselves from text. Settings with more structure, such
// as lists of structs, maps of numbers or a switch that may be unset, are not
// for it: store those as JSON in a column of the service's own.
//
// # Versions and secrets
//
// Each save of a group is a version, [Values], that can be made live again.
// Its secrets are sealed as one text, bound to where they belong with
// [Binding] and to the other settings of the version, so that they open nowhere
// else: not in another row, and not beside the address of another server, which
// somebody who can write to the database could put there. Each leaves a [Hint]
// that may be shown. They can be used and replaced but not read back: a save,
// [Change], gives the secrets that are new and names those that stay. After a
// rotation of the key, [Values.Reseal] seals them with the new one.
//
// # Following
//
// Every write counts up one revision in the transaction that makes it. A
// [Follower] looks at that number once a second and, when it has changed,
// loads all settings anew. It goes on with those that it has when it cannot
// read others. A single row that cannot be used is for Load to keep apart, so
// that neither the database nor a mistake in it stops what works.
package stored
