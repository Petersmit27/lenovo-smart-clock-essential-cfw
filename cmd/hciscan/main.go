// Command hciscan runs a Bluetooth LE scan through the kernel's HCI user channel
// and prints every advertising report as hex.
//
// The user channel gives exclusive access to the controller, so the device must
// be down (hciconfig hci0 down) and no other Bluetooth stack may use it.
package main

import (
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

const (
	afBluetooth    = 31
	btprotoHCI     = 1
	hciChannelUser = 1

	pktCommand = 0x01
	pktEvent   = 0x04

	evtCommandComplete = 0x0e
	evtCommandStatus   = 0x0f
	evtLEMeta          = 0x3e
	subevtAdvReport    = 0x02
)

type sockaddrHCI struct {
	family  uint16
	dev     uint16
	channel uint16
}

func main() {
	dev := flag.Int("dev", 0, "HCI device index")
	seconds := flag.Int("t", 10, "scan duration in seconds")
	active := flag.Bool("active", false, "request scan responses")
	flag.Parse()

	fd, err := syscall.Socket(afBluetooth, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, btprotoHCI)
	if err != nil {
		fail("socket", err)
	}
	defer syscall.Close(fd)

	sa := sockaddrHCI{family: afBluetooth, dev: uint16(*dev), channel: hciChannelUser}
	if _, _, errno := syscall.Syscall(syscall.SYS_BIND, uintptr(fd), uintptr(unsafe.Pointer(&sa)), unsafe.Sizeof(sa)); errno != 0 {
		fail("bind user channel", errno)
	}

	tv := syscall.Timeval{Sec: 1}
	if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv); err != nil {
		fail("setsockopt", err)
	}

	scanType := byte(0)
	if *active {
		scanType = 1
	}

	command(fd, 0x0c03, nil)
	command(fd, 0x0c01, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0x1f, 0x00, 0x20})
	command(fd, 0x2001, []byte{0x1f, 0, 0, 0, 0, 0, 0, 0})
	command(fd, 0x200b, []byte{scanType, 0x10, 0x00, 0x10, 0x00, 0x00, 0x00})
	command(fd, 0x200c, []byte{0x01, 0x00})

	reports := 0
	addresses := map[string]bool{}
	deadline := time.Now().Add(time.Duration(*seconds) * time.Second)
	buf := make([]byte, 1024)
	for time.Now().Before(deadline) {
		n, err := syscall.Read(fd, buf)
		if err == syscall.EAGAIN || err == syscall.EINTR {
			continue
		}
		if err != nil {
			fail("read", err)
		}
		p := buf[:n]
		if len(p) < 4 || p[0] != pktEvent || p[1] != evtLEMeta || p[3] != subevtAdvReport {
			continue
		}
		reports++
		if len(p) >= 12 {
			addresses[hex.EncodeToString(p[6:12])] = true
		}
		fmt.Printf("%s % x\n", time.Now().Format("15:04:05.000"), p[1:])
	}

	command(fd, 0x200c, []byte{0x00, 0x00})
	fmt.Fprintf(os.Stderr, "%d reports from %d addresses in %d s\n", reports, len(addresses), *seconds)
}

func command(fd int, opcode uint16, params []byte) {
	pkt := []byte{pktCommand, 0, 0, byte(len(params))}
	binary.LittleEndian.PutUint16(pkt[1:3], opcode)
	pkt = append(pkt, params...)
	if _, err := syscall.Write(fd, pkt); err != nil {
		fail(fmt.Sprintf("write command %04x", opcode), err)
	}

	buf := make([]byte, 1024)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		n, err := syscall.Read(fd, buf)
		if err == syscall.EAGAIN || err == syscall.EINTR {
			continue
		}
		if err != nil {
			fail("read", err)
		}
		p := buf[:n]
		switch {
		case len(p) >= 7 && p[0] == pktEvent && p[1] == evtCommandComplete && binary.LittleEndian.Uint16(p[4:6]) == opcode:
			if p[6] != 0 {
				fail(fmt.Sprintf("command %04x", opcode), fmt.Errorf("status %#02x", p[6]))
			}
			return
		case len(p) >= 7 && p[0] == pktEvent && p[1] == evtCommandStatus && binary.LittleEndian.Uint16(p[5:7]) == opcode:
			if p[3] != 0 {
				fail(fmt.Sprintf("command %04x", opcode), fmt.Errorf("status %#02x", p[3]))
			}
			return
		}
	}
	fail(fmt.Sprintf("command %04x", opcode), fmt.Errorf("no response"))
}

func fail(what string, err error) {
	fmt.Fprintf(os.Stderr, "%s: %v\n", what, err)
	os.Exit(1)
}
