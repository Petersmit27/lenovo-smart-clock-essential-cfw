//go:build linux && !libusb

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

type ctrlTransfer struct {
	RequestType uint8
	Request     uint8
	Value       uint16
	Index       uint16
	Length      uint16
	Timeout     uint32
	Data        unsafe.Pointer
}

type bulkTransfer struct {
	Endpoint uint32
	Length   uint32
	Timeout  uint32
	Data     unsafe.Pointer
}

func ioc(dir, nr, size uintptr) uintptr {
	return dir<<30 | size<<16 | 'U'<<8 | nr
}

var (
	usbdevfsControl        = ioc(3, 0, unsafe.Sizeof(ctrlTransfer{}))
	usbdevfsBulk           = ioc(3, 2, unsafe.Sizeof(bulkTransfer{}))
	usbdevfsClaimInterface = ioc(2, 15, 4)
)

type usbDevice struct {
	f *os.File
}

func findDevice(vendor, product uint16) (string, bool) {
	dirs, _ := filepath.Glob("/sys/bus/usb/devices/*")
	for _, d := range dirs {
		if readHex(d+"/idVendor") != vendor || readHex(d+"/idProduct") != product {
			continue
		}
		bus, err1 := strconv.Atoi(readString(d + "/busnum"))
		dev, err2 := strconv.Atoi(readString(d + "/devnum"))
		if err1 == nil && err2 == nil {
			return fmt.Sprintf("/dev/bus/usb/%03d/%03d", bus, dev), true
		}
	}
	return "", false
}

func readString(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

func readHex(path string) uint16 {
	v, _ := strconv.ParseUint(readString(path), 16, 16)
	return uint16(v)
}

func openBurnDevice(vendor, product uint16) (*usbDevice, error) {
	path, ok := findDevice(vendor, product)
	if !ok {
		return nil, errNoDevice
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if errors.Is(err, os.ErrPermission) {
		return nil, fmt.Errorf("no permission to open %s (%w); add the udev rule from the README", path, os.ErrPermission)
	}
	if err != nil {
		return nil, err
	}
	iface := uint32(0)
	if err := ioctl(f, usbdevfsClaimInterface, unsafe.Pointer(&iface)); err != nil {
		f.Close()
		return nil, fmt.Errorf("claim interface: %w", err)
	}
	return &usbDevice{f: f}, nil
}

func (d *usbDevice) Close() error {
	return d.f.Close()
}

func (d *usbDevice) control(requestType, request uint8, value, index uint16, data []byte, timeoutMs uint32) (int, error) {
	t := ctrlTransfer{
		RequestType: requestType,
		Request:     request,
		Value:       value,
		Index:       index,
		Length:      uint16(len(data)),
		Timeout:     timeoutMs,
	}
	if len(data) > 0 {
		t.Data = unsafe.Pointer(&data[0])
	}
	return ioctlN(d.f, usbdevfsControl, unsafe.Pointer(&t))
}

func (d *usbDevice) bulk(endpoint uint8, data []byte, timeoutMs uint32) (int, error) {
	t := bulkTransfer{
		Endpoint: uint32(endpoint),
		Length:   uint32(len(data)),
		Timeout:  timeoutMs,
		Data:     unsafe.Pointer(&data[0]),
	}
	return ioctlN(d.f, usbdevfsBulk, unsafe.Pointer(&t))
}

func ioctl(f *os.File, req uintptr, arg unsafe.Pointer) error {
	_, err := ioctlN(f, req, arg)
	return err
}

func ioctlN(f *os.File, req uintptr, arg unsafe.Pointer) (int, error) {
	n, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(arg))
	if errno != 0 {
		return 0, errno
	}
	return int(n), nil
}
