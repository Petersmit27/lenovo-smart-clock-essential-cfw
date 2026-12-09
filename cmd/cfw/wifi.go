package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	hexPSK   = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	inetAddr = regexp.MustCompile(`inet addr:([0-9.]+)`)
)

type argError string

func (e argError) Error() string { return string(e) }

func wpaConfig(ssid, password, country string) ([]byte, error) {
	psk := `"` + password + `"`
	switch {
	case ssid == "" || len(ssid) > 32:
		return nil, argError("the network name must be 1 to 32 bytes")
	case strings.ContainsFunc(ssid+password, func(r rune) bool { return r < ' ' || r == '"' || r == 0x7f }):
		return nil, argError("double quotes and control characters in the network name or password are not supported")
	case hexPSK.MatchString(password):
		psk = password
	case len(password) < 8 || len(password) > 63:
		return nil, argError("the password must be 8 to 63 bytes, or a 64-digit hex key")
	}
	if len(country) != 2 || strings.Trim(country, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return nil, argError("the country must be a two-letter code in capitals, such as NL")
	}
	return fmt.Appendf(nil, "ctrl_interface=/data/wifi\nupdate_config=1\ncountry=%s\n\nnetwork={\n\tssid=\"%s\"\n\tscan_ssid=1\n\tpsk=%s\n\tkey_mgmt=WPA-PSK\n}\n",
		country, ssid, psk), nil
}

func wifi(ssid, password, country string) error {
	conf, err := wpaConfig(ssid, password, country)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp("", "wpa_supplicant-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(conf)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := adb("push", f.Name(), "/data/wifi/wpa_supplicant.conf.new"); err != nil {
		return err
	}
	if err := clockPrint(`cd /data/wifi &&
    if test -f wpa_supplicant.conf; then cp wpa_supplicant.conf wpa_supplicant.conf.bak; fi &&
    chown wifi:wifi wpa_supplicant.conf.new && chmod 600 wpa_supplicant.conf.new &&
    mv wpa_supplicant.conf.new wpa_supplicant.conf &&
    wpa_cli -p /data/wifi -i wlan0 reconfigure`); err != nil {
		return err
	}

	state := ""
	for range 30 {
		out, err := clock("wpa_cli -p /data/wifi -i wlan0 status")
		if err != nil {
			return err
		}
		state = wpaState(out)
		if state == "wpa_state=COMPLETED" {
			ifconfig, err := clock("ifconfig wlan0")
			if err != nil {
				return err
			}
			if m := inetAddr.FindStringSubmatch(ifconfig); m != nil {
				fmt.Printf("connected, address %s\n", m[1])
			} else {
				fmt.Println("connected")
			}
			return nil
		}
		time.Sleep(time.Second)
	}
	if state == "" {
		state = "no state"
	}
	return fmt.Errorf("not connected after 30 s (%s); the previous config is in /data/wifi/wpa_supplicant.conf.bak", state)
}

func wpaState(status string) string {
	for line := range strings.Lines(status) {
		if strings.HasPrefix(line, "wpa_state=") {
			return strings.TrimSuffix(line, "\n")
		}
	}
	return ""
}
