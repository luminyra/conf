package conf

import (
	"errors"
	"log/slog"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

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
