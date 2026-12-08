package wifi

import (
	"os"
	"path/filepath"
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

func TestSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wpa_supplicant.conf")
	os.WriteFile(path, []byte("ctrl_interface=/data/wifi\nupdate_config=1\ncountry=US\n"), 0o600)
	if Configured(path) || Country(path) != "US" {
		t.Errorf("template: Configured %t, Country %s", Configured(path), Country(path))
	}
	if c := Country(filepath.Join(t.TempDir(), "missing")); c != "" {
		t.Errorf("missing file: Country %q", c)
	}
	if err := Save(path, "Home net", "secret password", "NL"); err != nil {
		t.Fatal(err)
	}
	if !Configured(path) || Country(path) != "NL" {
		t.Errorf("saved: Configured %t, Country %s", Configured(path), Country(path))
	}
	if bak, _ := os.ReadFile(path + ".bak"); !strings.Contains(string(bak), "country=US") {
		t.Errorf("backup: %q", bak)
	}
}

func TestUnescape(t *testing.T) {
	for in, want := range map[string]string{
		`Home net`:                  "Home net",
		`Peter\xe2\x80\x99s iPhone`: "Peter’s iPhone",
		`a \"quoted\" \\ name`:      `a "quoted" \ name`,
	} {
		if got, err := unescape(in); err != nil || got != want {
			t.Errorf("unescape(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestSignal(t *testing.T) {
	wireless := `Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE
 face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22
 wlan0: 0000    5.  -56.  -94.       0      0      0      0      0        0
  uap0: 0000    5.   -2.  -94.       0      0      0      0      0        0
`
	if dbm, ok := signal(wireless); dbm != -56 || !ok {
		t.Errorf("%d %t", dbm, ok)
	}
	if _, ok := signal(strings.Replace(wireless, "-56.", "0.", 1)); ok {
		t.Error("a level of 0 taken as a signal")
	}
	if _, ok := signal(wireless[:strings.Index(wireless, " wlan0")]); ok {
		t.Error("a signal without wlan0")
	}
}
