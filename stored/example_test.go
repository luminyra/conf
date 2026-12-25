package stored_test

import (
	"fmt"

	"github.com/luminyra/conf/stored"
)

// Mail is what an operator sets up in the console.
type Mail struct {
	Addr     string `toml:"addr"`
	From     string `toml:"from"`
	Password string `toml:"password" secret:"true"`
}

// A save replaces version 1 with version 2 and leaves the password as it is.
func Example() {
	shape := stored.ShapeOf[Mail]()
	keys := sealer{"1"} // in a service, a *safe.Keyring of seal/safe.

	first, err := stored.Seal(keys, stored.Binding("mail", "shop", "1"),
		map[string]string{"addr": "smtp.example.com:587", "from": "shop@example.com"},
		map[string]string{"password": "correct-horse-battery"})
	if err != nil {
		panic(err)
	}
	fmt.Println(first.Plain["from"], first.Hints["password"])

	next, err := stored.Change{
		Plain: map[string]string{"addr": "smtp.example.com:587", "from": "orders@example.com"},
		Keep:  []string{"password"},
	}.Apply(first, keys, stored.Binding("mail", "shop", "1"), shape, func(string) []string { return []string{"addr"} })
	if err != nil {
		panic(err)
	}
	fmt.Println("changed:", next.Changed)

	second, err := stored.Seal(keys, stored.Binding("mail", "shop", "2"), next.Plain, next.Secrets)
	if err != nil {
		panic(err)
	}
	values, err := second.Open(keys, stored.Binding("mail", "shop", "2"))
	if err != nil {
		panic(err)
	}
	var mail Mail
	if err := stored.Fill(&mail, values); err != nil {
		panic(err)
	}
	fmt.Println(mail.From, mail.Password)
	// Output:
	// shop@example.com ••••tery
	// changed: [from]
	// orders@example.com correct-horse-battery
}
