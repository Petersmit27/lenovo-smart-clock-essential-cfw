//go:build linux

package wifi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
