// Command cli reads its configuration from environment variables and
// command-line flags, with the flags taking precedence, and prints a help
// text that shows each flag's effective default.
//
//	go run ./examples/cli -count 3 -greeting hi world
//	GREET_COUNT=5 go run ./examples/cli -h
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/luminyra/conf"
)

// region: config
// Config is the command's configuration. The env tags are read under the
// GREET prefix; the flag tags define the flags.
type Config struct {
	Greeting string        `env:"GREETING" flag:"greeting" default:"hello" usage:"word to greet with"`
	Count    int           `env:"COUNT" flag:"count" default:"1" usage:"how many times to greet"`
	Shout    bool          `env:"SHOUT" flag:"shout" usage:"greet in capitals"`
	Pause    time.Duration `env:"PAUSE" flag:"pause" default:"0s" usage:"pause between greetings"`
}

// endregion

func main() {
	// region: load
	fs := flag.NewFlagSet("greet", flag.ContinueOnError)
	cfg, err := conf.Load[Config](
		conf.Env("GREET"),
		conf.Flags(fs, os.Args[1:]), // last, so the command line wins
	)
	if errors.Is(err, flag.ErrHelp) {
		return // fs already printed the help
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	// endregion

	names := fs.Args() // positional arguments stay with the FlagSet
	if len(names) == 0 {
		names = []string{"gopher"}
	}
	for i := range cfg.Count {
		if i > 0 {
			time.Sleep(cfg.Pause)
		}
		line := fmt.Sprintf("%s, %s!", cfg.Greeting, strings.Join(names, " and "))
		if cfg.Shout {
			line = strings.ToUpper(line)
		}
		fmt.Println(line)
	}

	// region: help
	// The same FlagSet prints the help, with the defaults conf filled in.
	fmt.Println()
	fs.SetOutput(os.Stdout)
	fs.Usage()
	// endregion
}
