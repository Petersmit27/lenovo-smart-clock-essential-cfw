//go:build darwin || (linux && libusb)

package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

const libusbErrorAccess = -3

type libusbDeviceDescriptor struct {
	bLength            uint8
	bDescriptorType    uint8
	bcdUSB             uint16
	bDeviceClass       uint8
	bDeviceSubClass    uint8
	bDeviceProtocol    uint8
	bMaxPacketSize0    uint8
	idVendor           uint16
	idProduct          uint16
	bcdDevice          uint16
	iManufacturer      uint8
	iProduct           uint8
	iSerialNumber      uint8
	bNumConfigurations uint8
}

var (
	libusbInit                func(ctx unsafe.Pointer) int32
	libusbGetDeviceList       func(ctx unsafe.Pointer, list **unsafe.Pointer) int
	libusbFreeDeviceList      func(list *unsafe.Pointer, unrefDevices int32)
	libusbGetDeviceDescriptor func(dev unsafe.Pointer, desc *libusbDeviceDescriptor) int32
	libusbOpen                func(dev unsafe.Pointer, handle *unsafe.Pointer) int32
	libusbClose               func(handle unsafe.Pointer)
	libusbClaimInterface      func(handle unsafe.Pointer, interfaceNumber int32) int32
	libusbReleaseInterface    func(handle unsafe.Pointer, interfaceNumber int32) int32
	libusbControlTransfer     func(handle unsafe.Pointer, requestType, request uint8, value, index uint16, data *byte, length uint16, timeout uint32) int32
	libusbBulkTransfer        func(handle unsafe.Pointer, endpoint uint8, data *byte, length int32, transferred *int32, timeout uint32) int32
	libusbStrerror            func(code int32) string
)

var (
	libusbOnce sync.Once
	libusbErr  error
)

type usbDevice struct {
	handle unsafe.Pointer
}

func loadLibusb() error {
	libusbOnce.Do(func() { libusbErr = initLibusb() })
	return libusbErr
}

func initLibusb() error {
	names, install := []string{"libusb-1.0.so.0"}, "install the libusb-1.0 package"
	if runtime.GOOS == "darwin" {
		names = []string{"/opt/homebrew/lib/libusb-1.0.dylib", "/usr/local/lib/libusb-1.0.dylib", "libusb-1.0.dylib"}
		install = "run: brew install libusb"
	}
	lib, err := dlopenFirst(names)
	if err != nil {
		return fmt.Errorf("%w: libusb not found (tried %s); %s", errNoUSB, strings.Join(names, ", "), install)
	}
	purego.RegisterLibFunc(&libusbInit, lib, "libusb_init")
	purego.RegisterLibFunc(&libusbGetDeviceList, lib, "libusb_get_device_list")
	purego.RegisterLibFunc(&libusbFreeDeviceList, lib, "libusb_free_device_list")
	purego.RegisterLibFunc(&libusbGetDeviceDescriptor, lib, "libusb_get_device_descriptor")
	purego.RegisterLibFunc(&libusbOpen, lib, "libusb_open")
	purego.RegisterLibFunc(&libusbClose, lib, "libusb_close")
	purego.RegisterLibFunc(&libusbClaimInterface, lib, "libusb_claim_interface")
	purego.RegisterLibFunc(&libusbReleaseInterface, lib, "libusb_release_interface")
	purego.RegisterLibFunc(&libusbControlTransfer, lib, "libusb_control_transfer")
	purego.RegisterLibFunc(&libusbBulkTransfer, lib, "libusb_bulk_transfer")
	purego.RegisterLibFunc(&libusbStrerror, lib, "libusb_strerror")
	if code := libusbInit(nil); code != 0 {
		return fmt.Errorf("%w: libusb_init: %w", errNoUSB, libusbError(code))
	}
	return nil
}

func dlopenFirst(names []string) (uintptr, error) {
	var err error
	for _, name := range names {
		var lib uintptr
		if lib, err = purego.Dlopen(name, purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
			return lib, nil
		}
	}
	return 0, err
}

func libusbError(code int32) error {
	return fmt.Errorf("libusb error %d: %s", code, libusbStrerror(code))
}

func openBurnDevice(vendor, product uint16) (*usbDevice, error) {
	if err := loadLibusb(); err != nil {
		return nil, err
	}
	var list *unsafe.Pointer
	n := libusbGetDeviceList(nil, &list)
	if n < 0 {
		return nil, fmt.Errorf("libusb_get_device_list: %w", libusbError(int32(n)))
	}
	defer libusbFreeDeviceList(list, 1)
	for _, dev := range unsafe.Slice(list, n) {
		var desc libusbDeviceDescriptor
		if libusbGetDeviceDescriptor(dev, &desc) != 0 || desc.idVendor != vendor || desc.idProduct != product {
			continue
		}
		return openLibusbDevice(dev)
	}
	return nil, errNoDevice
}

func openLibusbDevice(dev unsafe.Pointer) (*usbDevice, error) {
	var handle unsafe.Pointer
	if code := libusbOpen(dev, &handle); code != 0 {
		return nil, libusbOpenError("libusb_open", code)
	}
	if code := libusbClaimInterface(handle, 0); code != 0 {
		libusbClose(handle)
		return nil, libusbOpenError("libusb_claim_interface", code)
	}
	return &usbDevice{handle: handle}, nil
}

func libusbOpenError(call string, code int32) error {
	if code == libusbErrorAccess {
		return fmt.Errorf("%s: %w; another program may be holding the clock", call, os.ErrPermission)
	}
	return fmt.Errorf("%s: %w", call, libusbError(code))
}

func (d *usbDevice) Close() error {
	libusbReleaseInterface(d.handle, 0)
	libusbClose(d.handle)
	return nil
}

func (d *usbDevice) control(requestType, request uint8, value, index uint16, data []byte, timeoutMs uint32) (int, error) {
	var buf *byte
	if len(data) > 0 {
		buf = &data[0]
	}
	n := libusbControlTransfer(d.handle, requestType, request, value, index, buf, uint16(len(data)), timeoutMs)
	if n < 0 {
		return 0, libusbError(n)
	}
	return int(n), nil
}

func (d *usbDevice) bulk(endpoint uint8, data []byte, timeoutMs uint32) (int, error) {
	var transferred int32
	if code := libusbBulkTransfer(d.handle, endpoint, &data[0], int32(len(data)), &transferred, timeoutMs); code != 0 {
		return int(transferred), libusbError(code)
	}
	return int(transferred), nil
}
