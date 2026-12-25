package stored

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Sealer seals secrets, as *safe.Keyring of github.com/luminyra/seal/safe
// does. What is sealed with ad opens only with the same ad.
type Sealer interface {
	SealString(plain, ad string) string
	OpenString(sealed, ad string) (string, error)
}

// Resealer opens a sealed text and, when it was not sealed with the current
// key, returns it sealed with that one and true, as *safe.Keyring does.
type Resealer interface {
	ResealStringStrict(sealed, ad string) (string, bool, error)
}

// ErrSealed marks secrets that cannot be opened: the key that sealed them is
// gone, they were changed or moved in the database, or the settings beside them
// were. It does not say more, and holds nothing of them.
var ErrSealed = errors.New("the stored secrets cannot be opened with the keys at hand")

// Binding returns what the secrets of one place are sealed with: what it is,
// and all that tells it from others, such as
// Binding("channel", app, name, strconv.Itoa(version)). It panics on a part
// with a NUL, with which two places could have the same.
func Binding(parts ...string) string {
	for _, p := range parts {
		if strings.ContainsRune(p, 0) {
			panic("stored: a part of a binding has a NUL")
		}
	}
	return strings.Join(parts, "\x00")
}

// bound adds the settings that are no secret to a binding, so that nobody who
// can only write to the database has the secrets sent to a server of theirs by
// changing its address.
//
// What counts is what is stored: each name with its value, in the order of the
// names, the value without the spaces around it, and none that is empty. What a
// program takes for a setting that is not stored does not count, so that the
// secrets still open when a later version has more settings or other defaults.
// This must stay as it is: with another rule, what is stored no longer opens.
func bound(binding string, plain map[string]string) string {
	h := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(plain)) {
		value := strings.TrimSpace(plain[name])
		if value == "" {
			continue
		}
		for _, text := range []string{name, value} {
			// With its length, or two sets could read the same.
			h.Write([]byte(strconv.Itoa(len(text)) + ":" + text))
		}
	}
	return binding + "\x00settings\x00" + hex.EncodeToString(h.Sum(nil))
}

// Values are the values of a group of settings as one version of it is stored.
type Values struct {
	// Plain are those that are no secret, by name.
	Plain map[string]string
	// Sealed holds the others as one text, empty without any.
	Sealed string
	// Hints say of each secret, by name, what may be shown of it.
	Hints map[string]string
}

// Seal returns the values as they are stored, with the secrets bound to
// binding and to plain: they open only beside the same settings, whose order,
// outer spaces and empty values do not matter. Store Plain as it is returned.
func Seal(s Sealer, binding string, plain, secrets map[string]string) (Values, error) {
	v := Values{Plain: maps.Clone(plain), Hints: map[string]string{}}
	if v.Plain == nil {
		v.Plain = map[string]string{}
	}
	if len(secrets) == 0 {
		return v, nil
	}
	text, err := json.Marshal(secrets)
	if err != nil {
		return Values{}, errors.New("stored: the secrets are not text") // err could quote one.
	}
	v.Sealed = s.SealString(string(text), bound(binding, plain))
	for name, secret := range secrets {
		v.Hints[name] = Hint(secret)
	}
	return v, nil
}

// Secrets returns the secrets by name, or [ErrSealed].
func (v Values) Secrets(s Sealer, binding string) (map[string]string, error) {
	out := map[string]string{}
	if v.Sealed == "" {
		return out, nil
	}
	text, err := s.OpenString(v.Sealed, bound(binding, v.Plain))
	if err != nil || json.Unmarshal([]byte(text), &out) != nil {
		return nil, ErrSealed
	}
	return out, nil
}

// Reseal returns what Sealed is to be so that the keys before the current one
// can go, and whether that is another text than now, or [ErrSealed]. Store it
// only over the same Sealed, as somebody may have saved meanwhile.
func (v Values) Reseal(s Resealer, binding string) (sealed string, changed bool, err error) {
	if v.Sealed == "" {
		return "", false, nil
	}
	sealed, changed, err = s.ResealStringStrict(v.Sealed, bound(binding, v.Plain))
	if err != nil {
		return "", false, ErrSealed
	}
	return sealed, changed, nil
}

// Open returns all values by name, the secrets among them, or [ErrSealed].
func (v Values) Open(s Sealer, binding string) (map[string]string, error) {
	out, err := v.Secrets(s, binding)
	if err != nil {
		return nil, err
	}
	maps.Copy(out, v.Plain)
	return out, nil
}

// Change is what a save gives: all values that are no secret, the secrets that
// are new, and the names of those that stay. A value is taken without the
// spaces around it, and one that is empty as not given.
type Change struct {
	Plain   map[string]string
	Secrets map[string]string
	Keep    []string
}

// Applied is what a [Change] comes to.
type Applied struct {
	// Plain and Secrets are all values from now on.
	Plain, Secrets map[string]string
	// Changed are the names of the settings that are not as they were, sorted.
	// A secret that was given counts, whatever it was. Without any there is no
	// new version to store.
	Changed []string
}

// Apply returns what c makes of old, whose secrets open with binding. shape
// tells the secrets from the others, so that none is stored in the open.
//
// sentTo, unless nil, returns the settings that say to which server a secret
// goes. While one of them changes, the secret cannot stay: who changes the
// settings could have it sent to a server of theirs and read it there.
//
// What is wrong is an [*Error].
func (c Change) Apply(old Values, s Sealer, binding string, shape Shape, sentTo func(secret string) []string) (Applied, error) {
	a := Applied{Plain: map[string]string{}, Secrets: map[string]string{}}
	changed := map[string]bool{}
	for _, given := range []struct {
		from, to map[string]string
		secret   bool
	}{{c.Plain, a.Plain, false}, {c.Secrets, a.Secrets, true}} {
		for _, name := range slices.Sorted(maps.Keys(given.from)) {
			value := strings.TrimSpace(given.from[name])
			if value == "" {
				continue
			}
			switch x, ok := shape.Find(name); {
			case !ok:
				return Applied{}, wrong(name, "There is no setting of that name.")
			case x.Secret && !given.secret:
				return Applied{}, wrong(name, "This is a secret. Give it as one, so that it is stored sealed.")
			case !x.Secret && given.secret:
				return Applied{}, wrong(name, "This is no secret. Give it with the settings.")
			case strings.ContainsRune(value, 0) || strings.ToValidUTF8(value, "") != value:
				return Applied{}, wrong(name, "The value must be text without NUL characters.")
			}
			given.to[name] = value
			changed[name] = given.secret || old.Plain[name] != value
		}
	}
	for name := range old.Plain {
		if _, ok := a.Plain[name]; !ok {
			changed[name] = true
		}
	}
	if err := c.keep(&a, old, s, binding, sentTo); err != nil {
		return Applied{}, err
	}
	for name := range old.Hints {
		if _, ok := a.Secrets[name]; !ok {
			changed[name] = true
		}
	}
	maps.DeleteFunc(changed, func(_ string, is bool) bool { return !is })
	a.Changed = slices.Sorted(maps.Keys(changed))
	return a, nil
}

func (c Change) keep(a *Applied, old Values, s Sealer, binding string, sentTo func(string) []string) error {
	if len(c.Keep) == 0 {
		return nil
	}
	have, err := old.Secrets(s, binding)
	if err != nil {
		return &Error{Setting: c.Keep[0], Message: "The stored secrets cannot be opened any more. Enter them again.", Err: err}
	}
	for _, name := range c.Keep {
		if _, replaced := a.Secrets[name]; replaced {
			continue
		}
		value, ok := have[name]
		if !ok {
			return wrong(name, "There is no stored secret of that name. Enter it.")
		}
		if sentTo != nil {
			for _, server := range sentTo(name) {
				if old.Plain[server] != a.Plain[server] {
					return wrong(name, "Enter this secret again: "+server+" has changed, and the stored one is not sent to another server.")
				}
			}
		}
		a.Secrets[name] = value
	}
	return nil
}

// Hint returns what may be shown of a secret: that there is one, the last four
// characters of one of 16 or more, and of a URL its host too. In a URL only
// what follows its last separator counts, as in https://host/hook?token=k3y9,
// which is long and whose secret is not. Of one that has several lines or is
// JSON, such as a private key, it shows no character.
func Hint(secret string) string {
	last, host := secret, ""
	if strings.Contains(secret, "://") {
		last = ""
		if u, err := url.Parse(secret); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
			host = u.Scheme + "://" + u.Host + "/"
			_, rest, _ := strings.Cut(secret, "://")
			if i := strings.LastIndexAny(rest, "/?&=#"); i >= 0 {
				last = rest[i+1:]
			}
		}
	}
	end := "••••"
	if len(last) >= 16 && !strings.ContainsAny(secret, "\r\n{") {
		tail := last[len(last)-4:]
		if !strings.ContainsFunc(tail, func(r rune) bool { return r <= ' ' || r > '~' }) {
			end += tail
		}
	}
	return host + end
}
