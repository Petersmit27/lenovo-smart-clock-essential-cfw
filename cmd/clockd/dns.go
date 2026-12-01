package main

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	resolvPath  = "/etc/resolv.conf"
	fallbackDNS = "nameserver 9.9.9.9"
	dynamicEnd  = "# Dynamic DNS End"
)

var (
	resolvLock    = "/tmp/resolv.conf.lock"
	googleServers = []string{"nameserver 8.8.8.8", "nameserver 8.8.4.4", "nameserver 2001:4860:4860::8888", "nameserver 2001:4860:4860::8844"}
	setProperty   = func(name, value string) error {
		if out, err := exec.Command("/bin/setprop", name, value).CombinedOutput(); err != nil {
			return fmt.Errorf("setprop %s %s: %v %s", name, value, err, out)
		}
		return nil
	}
)

// keepFallbackDNS keeps Google's servers out of /etc/resolv.conf and Quad9
// in it after the DHCP servers. The dhcpcd hook that writes the file leaves
// Google out while the property disable_google_dns is true; the property
// does not survive a reboot, so it is set whenever Google's servers appear.
func keepFallbackDNS() {
	failing := false
	for ; ; time.Sleep(time.Second) {
		logFailure(&failing, "dns", cleanResolvConf(resolvPath))
	}
}

// cleanResolvConf rewrites the file in place under the hook's lock, so that
// it keeps its owner, dhcp, which the hook runs as.
func cleanResolvConf(path string) error {
	if lock, err := os.Open(resolvLock); err == nil {
		defer lock.Close()
		syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	conf, google := withoutGoogleDNS(string(data))
	conf, added := withFallbackDNS(conf)
	if !google && !added {
		return nil
	}
	if google {
		if err := setProperty("disable_google_dns", "true"); err != nil {
			return err
		}
	}
	if err := os.WriteFile(path, []byte(conf), 0o644); err != nil {
		return err
	}
	if google {
		log.Printf("dns: Google's servers taken out of %s and disable_google_dns set; the DHCP servers, then 9.9.9.9", path)
	} else {
		log.Printf("dns: 9.9.9.9 added to %s after the DHCP servers", path)
	}
	return nil
}

// withoutGoogleDNS drops the lines the hook writes for Google's servers,
// and reports whether there were any.
func withoutGoogleDNS(conf string) (string, bool) {
	var b strings.Builder
	google := false
	for line := range strings.Lines(conf) {
		trimmed := strings.TrimSpace(line)
		if slices.Contains(googleServers, trimmed) {
			google = true
			continue
		}
		if trimmed == "# use Google DNS as primary" {
			continue
		}
		b.WriteString(line)
	}
	return b.String(), google
}

// withFallbackDNS adds the Quad9 line after the hook's end marker, or at
// the end without one, unless the file has it already.
func withFallbackDNS(conf string) (string, bool) {
	var b strings.Builder
	added := false
	for line := range strings.Lines(conf) {
		if strings.TrimSpace(line) == fallbackDNS {
			return conf, false
		}
		b.WriteString(strings.TrimSuffix(line, "\n") + "\n")
		if strings.HasPrefix(line, dynamicEnd) {
			b.WriteString(fallbackDNS + "\n")
			added = true
		}
	}
	if !added {
		b.WriteString(fallbackDNS + "\n")
	}
	return b.String(), true
}
