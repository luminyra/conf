package conf

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fileConfig struct {
	Name  string `json:"name" default:"default"`
	Port  int    `json:"port" default:"80"`
	Token string `json:"token"`
}

func TestFile(t *testing.T) {
	path := writeFile(t, "app.json", `{"port": 9000, "token": "${TOKEN}"}`)
	cfg, err := Load[fileConfig](File(path, decodeJSON))
	if err != nil {
		t.Fatal(err)
	}
	want := fileConfig{Name: "default", Port: 9000, Token: "${TOKEN}"}
	if cfg != want {
		t.Errorf("got %+v, want %+v (File must not expand)", cfg, want)
	}
}

func TestFileErrors(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.json")
	bad := writeFile(t, "bad.json", `{"port": "x"}`)
	unknown := writeFile(t, "unknown.json", `{"prot": 1}`)
	tests := []struct {
		name   string
		source Source
		want   string
	}{
		{"missing", File(missing, decodeJSON), "no such file"},
		{"directory", OptionalFile(dir, decodeJSON), "is a directory"},
		{"decode", File(bad, decodeJSON), "bad.json: json"},
		{"unknown member", File(unknown, decodeJSON), "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load[fileConfig](tt.source)
			fes := fieldErrors(t, err)
			if len(fes) != 1 || fes[0].Source != "file" || fes[0].Path != "" || !strings.Contains(fes[0].Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestOptionalFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	cfg, err := Load[fileConfig](OptionalFile(missing, decodeJSON))
	if err != nil || cfg.Port != 80 {
		t.Errorf("got %+v, %v", cfg, err)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads files regardless of permissions")
	}
	locked := writeFile(t, "locked.json", "{}")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	_, err = Load[fileConfig](OptionalFile(locked, decodeJSON))
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("error = %v, want a permission error", err)
	}
}

func TestExpand(t *testing.T) {
	lookup := mapLookup(map[string]string{"A": "1", "B": "two", "EMPTY": "", "D": "${A}"})
	tests := []struct {
		in, want string
	}{
		{"plain", "plain"},
		{"${A}", "1"},
		{"x${A}y${B}z", "x1ytwoz"},
		{"$A and $ alone", "$A and $ alone"},
		{"p@$$w0rd", "p@$$w0rd"},
		{"$${A}", "${A}"},
		{"$$${A}", "$${A}"},
		{"${EMPTY}!", "!"},
		{"${D}", "${A}"},
		{"{${A}}", "{1}"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			var got []byte
			decode := Expand(func(data []byte, _ any) error { got = data; return nil }, lookup)
			if err := decode([]byte(tt.in), nil); err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("expanded %q to %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestExpandErrors(t *testing.T) {
	lookup := mapLookup(map[string]string{"A": "1"})
	tests := []struct {
		in, want string
	}{
		{"${X} ${A} ${Y} ${X}", "undefined variables: X, Y"},
		{"${}", "undefined variables: "},
		{"${A", "unclosed ${"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			called := false
			decode := Expand(func([]byte, any) error { called = true; return nil }, lookup)
			err := decode([]byte(tt.in), nil)
			if err == nil || err.Error() != tt.want {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
			if called {
				t.Error("decode was called after an expansion error")
			}
		})
	}
}

func TestExpandWithFile(t *testing.T) {
	path := writeFile(t, "app.json", `{"name": "${NAME}", "token": "${TOKEN}"}`)
	lookup := mapLookup(map[string]string{"NAME": "svc"})
	_, err := Load[fileConfig](File(path, Expand(decodeJSON, lookup)))
	fes := fieldErrors(t, err)
	if len(fes) != 1 || fes[0].Error() != "conf: file: "+path+": undefined variables: TOKEN" {
		t.Errorf("error = %v", err)
	}
}

func TestNilFunctionsPanic(t *testing.T) {
	decode := func([]byte, any) error { return nil }
	lookup := mapLookup(nil)
	tests := map[string]func(){
		"File":           func() { File("x", nil) },
		"OptionalFile":   func() { OptionalFile("x", nil) },
		"Expand decode":  func() { Expand(nil, lookup) },
		"Expand lookup":  func() { Expand(decode, nil) },
		"Flags flag set": func() { Flags(nil, nil) },
	}
	for name, fn := range tests {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			fn()
		})
	}
}
