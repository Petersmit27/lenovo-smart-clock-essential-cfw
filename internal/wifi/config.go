package wifi

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var hexPSK = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// Config is the configuration that `cfw wifi` writes, byte for byte.
func Config(ssid, password, country string) ([]byte, error) {
	psk := `"` + password + `"`
	switch {
	case ssid == "" || len(ssid) > 32:
		return nil, errors.New("the network name must be 1 to 32 bytes")
	case strings.ContainsFunc(ssid+password, func(r rune) bool { return r < ' ' || r == '"' || r == 0x7f }):
		return nil, errors.New("double quotes and control characters in the network name or password are not supported")
	case hexPSK.MatchString(password):
		psk = password
	case len(password) < 8 || len(password) > 63:
		return nil, errors.New("the password must be 8 to 63 characters, or a 64-digit hex key")
	}
	if len(country) != 2 || strings.Trim(country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return nil, errors.New("the country must be a two-letter code in capitals, such as NL")
	}
	return fmt.Appendf(nil, "ctrl_interface=/data/wifi\nupdate_config=1\ncountry=%s\n\nnetwork={\n\tssid=\"%s\"\n\tscan_ssid=1\n\tpsk=%s\n\tkey_mgmt=WPA-PSK\n}\n",
		country, ssid, psk), nil
}
