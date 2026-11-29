// Package timesync sets the system clock from a time server.
package timesync

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"syscall"
	"time"
)

const (
	defaultServer = "pool.ntp.org"
	interval      = time.Hour
	firstRetry    = 10 * time.Second
	maxRetry      = 5 * time.Minute
	// dhcpcd 6.8.2 on the clock keeps the last DHCP reply for wlan0 here.
	leasePath = "/tmp/dhcp/dhcpcd-wlan0.lease"
)

// Run syncs at start, then every hour, and retries sooner after a failure.
// A server name on resync syncs at once with that server (the time_server
// setting). A result before buildDate counts as a failure. Each successful
// sync sends on synced.
func Run(server string, buildDate time.Time, resync <-chan string, synced chan<- struct{}) {
	retry := firstRetry
	for {
		wait := interval
		if err := syncOnce(server, buildDate); err != nil {
			log.Printf("time sync failed, retry in %s", retry)
			wait, retry = retry, min(retry*2, maxRetry)
		} else {
			retry = firstRetry
			synced <- struct{}{}
		}
		select {
		case server = <-resync:
		case <-time.After(wait):
		}
	}
}

func syncOnce(setting string, buildDate time.Time) error {
	err := errors.New("no time server")
	for _, server := range servers(setting) {
		var offset, roundTrip time.Duration
		offset, roundTrip, err = query(server)
		if err == nil && time.Now().Add(offset).Before(buildDate) {
			err = fmt.Errorf("server time %s is before the build date", time.Now().Add(offset).UTC().Format(time.RFC3339))
		}
		if err != nil {
			log.Printf("time server %s: %v", server, err)
			continue
		}
		action := "clock kept"
		if offset.Abs() > 50*time.Millisecond {
			tv := syscall.NsecToTimeval(time.Now().Add(offset).UnixNano())
			if err := syscall.Settimeofday(&tv); err != nil {
				return err
			}
			action = "clock stepped"
		}
		log.Printf("time synced with %s: offset %s, round trip %s, %s", server, offset.Round(time.Microsecond), roundTrip.Round(time.Microsecond), action)
		return nil
	}
	return err
}

// servers uses the setting, or when it is empty the NTP servers from the DHCP
// lease followed by pool.ntp.org.
func servers(setting string) []string {
	if setting != "" {
		return []string{setting}
	}
	lease, _ := os.ReadFile(leasePath)
	return append(ntpServersFromLease(lease), defaultServer)
}

// ntpServersFromLease reads option 42 from a DHCP message.
func ntpServersFromLease(b []byte) []string {
	const header = 236
	if len(b) < header+4 || binary.BigEndian.Uint32(b[header:]) != 0x63825363 {
		return nil
	}
	var servers []string
	opts := b[header+4:]
	for i := 0; i+1 < len(opts) && opts[i] != 255; {
		if opts[i] == 0 {
			i++
			continue
		}
		code, length := opts[i], int(opts[i+1])
		if i+2+length > len(opts) {
			break
		}
		for j := i + 2; code == 42 && j+4 <= i+2+length; j += 4 {
			servers = append(servers, net.IP(opts[j:j+4]).String())
		}
		i += 2 + length
	}
	return servers
}
