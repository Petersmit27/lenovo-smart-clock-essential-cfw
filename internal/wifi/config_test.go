package wifi

import (
	"strings"
	"testing"
)

func TestConfig(t *testing.T) {
	got, err := Config("Home net", "secret password", "NL")
	if err != nil {
		t.Fatal(err)
	}
	want := "ctrl_interface=/data/wifi\nupdate_config=1\ncountry=NL\n\nnetwork={\n\tssid=\"Home net\"\n\tscan_ssid=1\n\tpsk=\"secret password\"\n\tkey_mgmt=WPA-PSK\n}\n"
	if string(got) != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	hex := strings.Repeat("0123456789abcdef", 4)
	got, _ = Config("x", hex, "DE")
	if !strings.Contains(string(got), "\tpsk="+hex+"\n") || !strings.Contains(string(got), "country=DE\n") {
		t.Errorf("hex key: got\n%s", got)
	}

	for _, bad := range [][3]string{
		{"", "password", "NL"},
		{strings.Repeat("x", 33), "password", "NL"},
		{"x", "short", "NL"},
		{"x", strings.Repeat("p", 64), "NL"},
		{`a"b`, "password", "NL"},
		{"x", "pass\"word", "NL"},
		{"x\n}\nnetwork={", "password", "NL"},
		{"x", "password\nx", "NL"},
		{"x", "password", "nl"},
		{"x", "password", "NLD"},
	} {
		if _, err := Config(bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("Config(%q, %q, %q) accepted", bad[0], bad[1], bad[2])
		}
	}
}
