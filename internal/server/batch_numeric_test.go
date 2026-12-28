package server

import (
	"database/sql/driver"
	"testing"
)

// scaledNumeric hands the driver decimal text, which it scales itself; values
// it would have to round or can't store go to the block path instead.
func TestScaledNumeric(t *testing.T) {
	ok := []struct {
		v     any
		scale int
		want  driver.Value
	}{
		{int64(7), 0, int64(7)},
		{float64(7), 0, int64(7)},
		{int64(12), -2, "12"},
		{9.99, -2, "9.99"},
		{7.5, -2, "7.5"},
		{-1.25, -2, "-1.25"},
		{"  +3.1 ", -2, "3.1"},
		{".5", -1, "0.5"},
		{"-0.05", -2, "-0.05"},
		{"92233720368547758.07", -2, "92233720368547758.07"},
	}
	for _, c := range ok {
		if got, good := scaledNumeric(c.v, c.scale); !good || got != c.want {
			t.Errorf("scaledNumeric(%#v, %d) = %#v, %v; want %#v", c.v, c.scale, got, good, c.want)
		}
	}
	for _, c := range []struct {
		v     any
		scale int
	}{
		{9.999, -2},                  // would be rounded
		{"1e3", -2},                  // exponent
		{1.5, 0},                     // fraction in an integer
		{"92233720368547758.08", -2}, // out of the BIGINT range once scaled
		{"abc", -2},
		{true, -2},
	} {
		if got, good := scaledNumeric(c.v, c.scale); good {
			t.Errorf("scaledNumeric(%#v, %d) = %#v; want refused", c.v, c.scale, got)
		}
	}
}
