// Package wifi writes the wpa_supplicant configuration, scans through
// wpa_cli and runs the setup hotspot through net_mgr.
package wifi

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	ConfPath     = "/data/wifi/wpa_supplicant.conf"
	templatePath = "/etc/wpa_supplicant.conf.in"
	HotspotName  = "clock-setup"
)

// HotspotAddr is the clock's address on the setup hotspot, uap0 192.168.255.249/29,
// and HotspotNet the network its clients get addresses from.
var (
	HotspotAddr = net.IPv4(192, 168, 255, 249)
	HotspotNet  = net.IPNet{IP: net.IPv4(192, 168, 255, 248), Mask: net.CIDRMask(29, 32)}
)

var hexPSK = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// Config is the configuration that scripts/setup_wifi.sh writes, byte for byte.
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

// Save writes the network to path, keeping the previous file as path.bak.
// Only for ConfPath is wpa_supplicant told to reload it, so tests can point
// path at a scratch file.
func Save(path, ssid, password, country string) error {
	data, err := Config(ssid, password, country)
	if err != nil {
		return err
	}
	return replace(path, data)
}

// Clear writes the empty template, without a network, and removes the
// backup, so that no password is left behind.
func Clear(path string) error {
	data, err := os.ReadFile(templatePath)
	if err != nil {
		return err
	}
	if err := replace(path, data); err != nil {
		return err
	}
	if err := os.Remove(path + ".bak"); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func replace(path string, data []byte) error {
	if old, err := os.ReadFile(path); err == nil {
		if err := os.WriteFile(path+".bak", old, 0o600); err != nil {
			return err
		}
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return err
	}
	owner := dir.Sys().(*syscall.Stat_t)
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chown(tmp, int(owner.Uid), int(owner.Gid)); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if path != ConfPath {
		return nil
	}
	_, err = wpaCLI("reconfigure")
	return err
}

// Configured reports whether the file at path has a network.
func Configured(path string) bool {
	data, _ := os.ReadFile(path)
	return bytes.Contains(data, []byte("network={"))
}

// Country is the country code in the file at path, or empty.
func Country(path string) string {
	data, _ := os.ReadFile(path)
	for line := range strings.Lines(string(data)) {
		if c, ok := strings.CutPrefix(strings.TrimSpace(line), "country="); ok && len(c) == 2 {
			return c
		}
	}
	return ""
}

// Status is wpa_cli status as keys and values: wpa_state, ssid, ip_address.
func Status() map[string]string {
	out, _ := wpaCLI("status")
	status := map[string]string{}
	for line := range strings.Lines(out) {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			status[k] = v
		}
	}
	return status
}

func Connected() bool { return Status()["wpa_state"] == "COMPLETED" }

// Signal is wlan0's signal level in dBm from /proc/net/wireless; ok is false
// when there is none.
func Signal() (dbm int, ok bool) {
	data, err := os.ReadFile("/proc/net/wireless")
	if err != nil {
		return 0, false
	}
	return signal(string(data))
}

func signal(wireless string) (int, bool) {
	for line := range strings.Lines(wireless) {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "wlan0:" {
			dbm, err := strconv.Atoi(strings.TrimSuffix(f[3], "."))
			return dbm, err == nil && dbm < 0
		}
	}
	return 0, false
}

type Network struct {
	SSID   string
	Signal int
}

// Scan asks wpa_supplicant to scan, waits for it and returns the networks
// with a name, the strongest first.
func Scan() []Network {
	wpaCLI("scan")
	time.Sleep(4 * time.Second)
	out, _ := wpaCLI("scan_results")
	var networks []Network
	for line := range strings.Lines(out) {
		f := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
		if len(f) != 5 {
			continue
		}
		signal, err := strconv.Atoi(f[2])
		ssid, unquoteErr := unescape(f[4])
		if err != nil || unquoteErr != nil || ssid == "" || ssid == HotspotName {
			continue
		}
		if i := slices.IndexFunc(networks, func(n Network) bool { return n.SSID == ssid }); i >= 0 {
			networks[i].Signal = max(networks[i].Signal, signal)
		} else {
			networks = append(networks, Network{ssid, signal})
		}
	}
	slices.SortFunc(networks, func(a, b Network) int { return cmp.Compare(b.Signal, a.Signal) })
	return networks
}

// unescape decodes wpa_cli's printf_encode, which writes bytes outside
// printable ASCII as \xNN and " and \ with a backslash.
func unescape(ssid string) (string, error) {
	return strconv.Unquote(`"` + ssid + `"`)
}

func wpaCLI(command string) (string, error) {
	out, err := exec.Command("/bin/wpa_cli", "-p", "/data/wifi", "-i", "wlan0", command).Output()
	if err != nil {
		return "", fmt.Errorf("wpa_cli %s: %v", command, err)
	}
	return string(out), nil
}

// Hotspot starts or stops the open setup hotspot on uap0. net_mgr runs
// hostapd and dnsmasq for it, as it does for Cast's setup.
func Hotspot(on bool) error {
	if !on {
		return netMgr("hotspot stop")
	}
	if err := netMgr("hotspot ssid " + HotspotName); err != nil {
		return err
	}
	return netMgr("hotspot start")
}

// netMgr sends a command to net_mgr's socket, which answers with a code, 0
// for success, and a message.
func netMgr(command string) error {
	c, err := net.DialTimeout("unixpacket", "/dev/socket/net_mgr", 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := c.Write([]byte(command + "\x00")); err != nil {
		return err
	}
	reply := make([]byte, 256)
	n, err := c.Read(reply)
	if err != nil {
		return fmt.Errorf("net_mgr %s: %v", command, err)
	}
	if answer := strings.TrimRight(string(reply[:n]), "\x00"); !strings.HasPrefix(answer, "0 ") {
		return fmt.Errorf("net_mgr %s: %s", command, answer)
	}
	return nil
}
