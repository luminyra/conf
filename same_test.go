package conf

import (
	"math"
	"reflect"
	"testing"
)

type funcConfig struct {
	Name   string
	Lookup func(string) string
	Hooks  map[string]func()
	inner  *funcConfig
	Any    any
}

func shout(s string) string { return s + "!" }
func echo(s string) string  { return s }
func noop()                 {}

// A reload that sets the same func field again is not a change.
func TestReloadWithFuncFieldIsNotAChange(t *testing.T) {
	name := "a"
	live, err := Watch[funcConfig](Reload{Sources: []Source{func(cfg any) error {
		c := cfg.(*funcConfig)
		c.Name, c.Lookup, c.Hooks = name, shout, map[string]func(){"x": noop}
		return nil
	}}})
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	live.OnChange(func(_, _ *funcConfig) { changes++ })
	for range 3 {
		if err := live.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	if changes != 0 {
		t.Fatalf("%d changes without a change", changes)
	}
	name = "b"
	if err := live.Reload(); err != nil || changes != 1 {
		t.Fatal(changes, err)
	}
}

func TestSame(t *testing.T) {
	v := reflect.ValueOf
	for i, tc := range []struct {
		a, b any
		want bool
	}{
		{funcConfig{Lookup: shout}, funcConfig{Lookup: shout}, true},
		{funcConfig{Lookup: shout}, funcConfig{Lookup: echo}, false},
		{funcConfig{Lookup: shout}, funcConfig{}, false},
		{funcConfig{inner: &funcConfig{Name: "x"}}, funcConfig{inner: &funcConfig{Name: "x"}}, true},
		{funcConfig{inner: &funcConfig{Name: "x"}}, funcConfig{inner: &funcConfig{Name: "y"}}, false},
		{funcConfig{Any: 1}, funcConfig{Any: int64(1)}, false},
		{funcConfig{Any: []int{1}}, funcConfig{Any: []int{1}}, true},
		{funcConfig{Hooks: map[string]func(){"a": noop}}, funcConfig{Hooks: map[string]func(){"b": noop}}, false},
		{[]int{}, []int(nil), false},
		{[2]float64{1, math.NaN()}, [2]float64{1, math.NaN()}, false},
		{nil, nil, true},
		{nil, 1, false},
	} {
		if got := same(v(tc.a), v(tc.b)); got != tc.want {
			t.Errorf("case %d: same = %v, want %v", i, got, tc.want)
		}
	}
}
