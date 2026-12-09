package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"time"
)

const (
	burnVendor  = 0x1b8e
	burnProduct = 0xc003

	reqReadMem  = 0x02
	reqIdentify = 0x20
	reqBulkCmd  = 0x34

	vendorOut = 0x40
	vendorIn  = 0xc0
	bulkIn    = 0x81
)

var (
	errNoDevice = errors.New("no burn-mode device")
	errNoUSB    = errors.New("cannot use USB")
)

type burnMode struct {
	dev *usbDevice
}

func waitForBurnMode(timeout time.Duration) (*burnMode, error) {
	deadline := time.Now().Add(timeout)
	var deniedSince time.Time
	for time.Now().Before(deadline) {
		dev, err := openBurnDevice(burnVendor, burnProduct)
		if errors.Is(err, errNoUSB) {
			return nil, err
		}
		// udev applies the rule's permissions a moment after the device appears,
		// and Windows may still be installing the driver.
		if errors.Is(err, os.ErrPermission) {
			if deniedSince.IsZero() {
				deniedSince = time.Now()
			} else if time.Since(deniedSince) > 1500*time.Millisecond {
				return nil, err
			}
		}
		if err == nil {
			b := &burnMode{dev: dev}
			if _, err := b.identify(); err == nil {
				return b, nil
			}
			dev.Close()
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, fmt.Errorf("no burn-mode device within %s", timeout)
}

func (b *burnMode) Close() error {
	return b.dev.Close()
}

func (b *burnMode) identify() ([]byte, error) {
	buf := make([]byte, 8)
	n, err := b.dev.control(vendorIn, reqIdentify, 0, 0, buf, 1000)
	return buf[:n], err
}

func (b *burnMode) readMem(addr uint32, length int) ([]byte, error) {
	buf := make([]byte, length)
	n, err := b.dev.control(vendorIn, reqReadMem, uint16(addr>>16), uint16(addr), buf, 1000)
	return buf[:n], err
}

func (b *burnMode) send(cmd string) error {
	if len(cmd) >= 127 {
		return fmt.Errorf("command longer than 126 characters")
	}
	_, err := b.dev.control(vendorOut, reqBulkCmd, 0, 2, append([]byte(cmd), 0), 1000)
	return err
}

func (b *burnMode) command(cmd string, settle time.Duration) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := b.send(cmd); err != nil {
			lastErr = err
			time.Sleep(400 * time.Millisecond)
			continue
		}
		time.Sleep(settle)
		reply := make([]byte, 512)
		n, err := b.dev.bulk(bulkIn, reply, 1000)
		if err != nil {
			lastErr = err
			continue
		}
		status := string(bytes.TrimRight(bytes.SplitN(reply[:n], []byte{0}, 2)[0], " \r\n"))
		if bytes.Contains(reply[:n], []byte("success")) || attempt == 2 {
			return status, nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	return "", lastErr
}

// findInMemory looks for needle in U-Boot's copy of its environment in RAM.
// It reads densely around the address where the copy was found on the
// research clock, then samples a wider range for environment-like text.
func (b *burnMode) findInMemory(needle []byte) (uint32, bool) {
	if addr, ok := b.scanDense(0x1ec9c000, 0x1eca2000, needle); ok {
		return addr, true
	}
	for _, r := range [][2]uint32{{0x1ec00000, 0x1ed00000}, {0x1e800000, 0x1f000000}} {
		for a := r[0]; a < r[1]; a += 0x1000 {
			chunk, err := b.readMem(a, 64)
			if err != nil || !looksLikeEnv(chunk) {
				continue
			}
			start := a - 0x8000
			if start < r[0] {
				start = r[0]
			}
			if addr, ok := b.scanDense(start, start+0x10000, needle); ok {
				return addr, true
			}
		}
	}
	return 0, false
}

func (b *burnMode) scanDense(from, to uint32, needle []byte) (uint32, bool) {
	var buf []byte
	for a := from; a < to; a += 64 {
		chunk, err := b.readMem(a, 64)
		if err != nil {
			return 0, false
		}
		buf = append(buf, chunk...)
	}
	if i := bytes.Index(buf, needle); i >= 0 {
		return from + uint32(i), true
	}
	return 0, false
}

func looksLikeEnv(chunk []byte) bool {
	printable := 0
	for _, c := range chunk {
		if c >= 32 && c < 127 {
			printable++
		}
	}
	return printable > 40 && bytes.IndexByte(chunk, '=') >= 0
}
