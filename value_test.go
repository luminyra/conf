package conf

import (
	"errors"
	"log/slog"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"
)

type level int

type upper string

func (u *upper) UnmarshalText(b []byte) error {
	if len(b) == 0 {
		return errors.New("empty")
	}
	*u = upper(strings.ToUpper(string(b)))
	return nil
}

type allTypes struct {
	S     string            `env:"S"`
	B     bool              `env:"B"`
	I     int               `env:"I"`
	I8    int8              `env:"I8"`
	I64   int64             `env:"I64"`
	U     uint              `env:"U"`
	U8    uint8             `env:"U8"`
	F32   float32           `env:"F32"`
	F64   float64           `env:"F64"`
	D     time.Duration     `env:"D"`
	L     level             `env:"L"`
	Level slog.Level        `env:"LEVEL"`
	Addr  netip.Addr        `env:"ADDR"`
	Up    upper             `env:"UP"`
	Strs  []string          `env:"STRS"`
	Ints  []int             `env:"INTS"`
	Ups   []upper           `env:"UPS"`
	Durs  []time.Duration   `env:"DURS"`
	Map   map[string]int    `env:"MAP"`
	SMap  map[string]string `env:"SMAP"`
	PI    *int              `env:"PI"`
	PAddr *netip.Addr       `env:"PADDR"`
	Key   []byte            `env:"KEY"`
}

func TestSetTypes(t *testing.T) {
	env := map[string]string{
		"S": "text", "B": "true", "I": "-42", "I8": "127", "I64": "9000000000",
		"U": "7", "U8": "255", "F32": "1.5", "F64": "2.25", "D": "1m30s",
		"L": "3", "LEVEL": "warn", "ADDR": "10.0.0.1", "UP": "abc",
		"STRS": " a , b,c ", "INTS": "1,2,3", "UPS": "x,y", "DURS": "1s, 2ms",
		"MAP": "a=1, b = 2", "SMAP": "k=v=w", "PI": "5", "PADDR": "::1", "KEY": " a,b ",
	}
	cfg, err := Load[allTypes](Lookup("", mapLookup(env)))
	if err != nil {
		t.Fatal(err)
	}
	pi, paddr := 5, netip.MustParseAddr("::1")
	want := allTypes{
		S: "text", B: true, I: -42, I8: 127, I64: 9000000000, U: 7, U8: 255,
		F32: 1.5, F64: 2.25, D: 90 * time.Second, L: 3, Level: slog.LevelWarn,
		Addr: netip.MustParseAddr("10.0.0.1"), Up: "ABC",
		Strs: []string{"a", "b", "c"}, Ints: []int{1, 2, 3}, Ups: []upper{"X", "Y"},
		Durs: []time.Duration{time.Second, 2 * time.Millisecond},
		Map:  map[string]int{"a": 1, "b": 2}, SMap: map[string]string{"k": "v=w"},
		PI: &pi, PAddr: &paddr, Key: []byte(" a,b "),
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("got  %+v\nwant %+v", cfg, want)
	}
}

func TestSetEmptyCollections(t *testing.T) {
	type config struct {
		Strs []string       `env:"STRS" default:"a,b"`
		Map  map[string]int `env:"MAP" default:"a=1"`
	}
	cfg, err := Load[config](Lookup("", mapLookup(map[string]string{"STRS": "", "MAP": " "})))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Strs == nil || len(cfg.Strs) != 0 || cfg.Map == nil || len(cfg.Map) != 0 {
		t.Errorf("got %#v, want empty non-nil slice and map", cfg)
	}
}

func TestSetErrors(t *testing.T) {
	tests := []struct {
		key, value, want string
	}{
		{"B", "maybe", `invalid bool "maybe"`},
		{"I", "1.5", `invalid int "1.5"`},
		{"I", "0x10", `invalid int "0x10"`},
		{"I8", "128", `value "128" out of range for int8`},
		{"U", "-1", `invalid uint "-1"`},
		{"U8", "256", `value "256" out of range for uint8`},
		{"F32", "1e40", `value "1e40" out of range for float32`},
		{"F64", "x", `invalid float64 "x"`},
		{"D", "5x", `invalid duration "5x"`},
		{"L", "low", `invalid conf.level "low"`},
		{"ADDR", "nope", `invalid netip.Addr "nope"`},
		{"UP", "", `invalid conf.upper "": empty`},
		{"INTS", "1,x", `item 1: invalid int "x"`},
		{"MAP", "a", `invalid map entry "a": missing "="`},
		{"MAP", "a=x", `key "a": invalid int "x"`},
		{"PI", "x", `invalid int "x"`},
	}
	for _, tt := range tests {
		t.Run(tt.key+"="+tt.value, func(t *testing.T) {
			_, err := Load[allTypes](Lookup("", mapLookup(map[string]string{tt.key: tt.value})))
			fes := fieldErrors(t, err)
			if len(fes) != 1 || !strings.Contains(fes[0].Err.Error(), tt.want) {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestUnsupportedTypes(t *testing.T) {
	type nested struct{ A int }
	type config struct {
		Ch     chan int         `default:"x"`
		Nested nested           `env:"NESTED"`
		PP     **int            `flag:"pp"`
		Slices [][]string       `env:"SLICES"`
		Keys   map[int]string   `env:"KEYS"`
		Ptrs   []*int           `env:"PTRS"`
		Fn     func()           `env:"FN"`
		Any    any              `env:"ANY"`
		Vals   map[string][]int `env:"VALS"`
	}
	_, err := Load[config](Lookup("", mapLookup(nil)), Flags(newFlagSet(), nil))
	fes := fieldErrors(t, err)
	var got []string
	for _, fe := range fes {
		if !strings.Contains(fe.Err.Error(), "unsupported type") {
			t.Errorf("error %v", fe)
		}
		got = append(got, fe.Source+":"+fe.Path)
	}
	want := "default:Ch env:Nested env:Slices env:Keys env:Ptrs env:Fn env:Any env:Vals flag:PP"
	if strings.Join(got, " ") != want {
		t.Errorf("errors = %v\nwant %s", got, want)
	}
}

func TestFormat(t *testing.T) {
	pi := 3
	var nilAddr *netip.Addr
	tests := []struct {
		v    any
		want string
	}{
		{"s", "s"},
		{42, "42"},
		{true, "true"},
		{90 * time.Second, "1m30s"},
		{slog.LevelWarn, "WARN"},
		{netip.MustParseAddr("::1"), "::1"},
		{&pi, "3"},
		{(*int)(nil), ""},
		{nilAddr, ""},
		{[]string{"a", "b"}, "a,b"},
		{[]byte("raw,text"), "raw,text"},
		{map[string]int{"b": 2, "a": 1}, "a=1,b=2"},
		{badText{}, ""},
	}
	for _, tt := range tests {
		if got := format(reflect.ValueOf(tt.v)); got != tt.want {
			t.Errorf("format(%#v) = %q, want %q", tt.v, got, tt.want)
		}
	}
}

type badText struct{}

func (badText) MarshalText() ([]byte, error) { return nil, errors.New("no") }
