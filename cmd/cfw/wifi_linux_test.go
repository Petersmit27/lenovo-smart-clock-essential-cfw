package main

import (
	"bytes"
	"strings"
	"testing"

	clockwifi "smart-clock-cfw/internal/wifi"
)

func TestWpaConfigMatchesClockd(t *testing.T) {
	for _, c := range [][3]string{
		{"Home net", "secret password", "NL"},
		{"n", strings.Repeat("0123456789abcdef", 4), "DE"},
	} {
		host, err := wpaConfig(c[0], c[1], c[2])
		clock, err2 := clockwifi.Config(c[0], c[1], c[2])
		if err != nil || err2 != nil || !bytes.Equal(host, clock) {
			t.Errorf("%q: cfw %q (%v), clockd %q (%v)", c, host, err, clock, err2)
		}
	}
}
