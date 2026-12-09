//go:build windows && (amd64 || arm64)

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	pipeTransferTimeout = 0x03

	zadigHint = "bind WinUSB to the clock with Zadig as docs/access.md (USB backends) describes; right after Zadig, Windows may still be installing the driver, so unplug and replug the power once more"
)

var (
	winusb                    = windows.NewLazySystemDLL("winusb.dll")
	procWinUsbInitialize      = winusb.NewProc("WinUsb_Initialize")
	procWinUsbFree            = winusb.NewProc("WinUsb_Free")
	procWinUsbControlTransfer = winusb.NewProc("WinUsb_ControlTransfer")
	procWinUsbReadPipe        = winusb.NewProc("WinUsb_ReadPipe")
	procWinUsbSetPipePolicy   = winusb.NewProc("WinUsb_SetPipePolicy")
)

type usbDevice struct {
	file  windows.Handle
	iface uintptr
}

func openBurnDevice(vendor, product uint16) (*usbDevice, error) {
	if err := winusb.Load(); err != nil {
		return nil, fmt.Errorf("%w: %v", errNoUSB, err)
	}
	path, err := findInterfacePath(vendor, product)
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	file, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OVERLAPPED, 0)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, fmt.Errorf("%w opening %s; Windows may still be installing the WinUSB driver, or another program holds the clock; unplug and replug the power once more", os.ErrPermission, path)
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	var iface uintptr
	if r, _, err := procWinUsbInitialize.Call(uintptr(file), uintptr(unsafe.Pointer(&iface))); r == 0 {
		windows.CloseHandle(file)
		return nil, fmt.Errorf("WinUsb_Initialize: %w", err)
	}
	return &usbDevice{file: file, iface: iface}, nil
}

func findInterfacePath(vendor, product uint16) (string, error) {
	set, err := windows.SetupDiGetClassDevsEx(nil, "USB", 0, windows.DIGCF_PRESENT|windows.DIGCF_ALLCLASSES, 0, "")
	if err != nil {
		return "", fmt.Errorf("SetupDiGetClassDevsEx: %w", err)
	}
	defer set.Close()
	prefix := fmt.Sprintf(`USB\VID_%04X&PID_%04X`, vendor, product)
	for i := 0; ; i++ {
		data, err := set.EnumDeviceInfo(i)
		if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
			return "", errNoDevice
		}
		if err != nil {
			return "", fmt.Errorf("SetupDiEnumDeviceInfo: %w", err)
		}
		id, err := set.DeviceInstanceID(data)
		if err != nil || !strings.HasPrefix(strings.ToUpper(id), prefix) {
			continue
		}
		return interfacePath(set, data, id)
	}
}

func interfacePath(set windows.DevInfo, data *windows.DevInfoData, id string) (string, error) {
	guid, err := interfaceGUID(set, data)
	if err != nil {
		return "", err
	}
	paths, err := windows.CM_Get_Device_Interface_List(id, &guid, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if errors.Is(err, windows.ERROR_NO_SUCH_DEVICE_INTERFACE) || errors.Is(err, windows.CR_NO_SUCH_DEVICE_INTERFACE) {
		return "", fmt.Errorf("the clock has no WinUSB interface yet (%w); %s", os.ErrPermission, zadigHint)
	}
	if err != nil {
		return "", fmt.Errorf("CM_Get_Device_Interface_List: %w", err)
	}
	return paths[0], nil
}

func interfaceGUID(set windows.DevInfo, data *windows.DevInfoData) (windows.GUID, error) {
	h, err := set.OpenDevRegKey(data, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DEV, registry.READ)
	if err != nil {
		return windows.GUID{}, fmt.Errorf("the clock has no WinUSB driver (%w; device key: %v); %s", os.ErrPermission, err, zadigHint)
	}
	key := registry.Key(h)
	defer key.Close()
	name := interfaceGUIDName(key)
	if name == "" {
		return windows.GUID{}, fmt.Errorf("the clock has no WinUSB driver (%w); %s", os.ErrPermission, zadigHint)
	}
	return windows.GUIDFromString(name)
}

func interfaceGUIDName(key registry.Key) string {
	if names, _, err := key.GetStringsValue("DeviceInterfaceGUIDs"); err == nil && len(names) > 0 {
		return names[0]
	}
	name, _, _ := key.GetStringValue("DeviceInterfaceGUID")
	return name
}

func (d *usbDevice) Close() error {
	procWinUsbFree.Call(d.iface)
	return windows.CloseHandle(d.file)
}

func (d *usbDevice) control(requestType, request uint8, value, index uint16, data []byte, timeoutMs uint32) (int, error) {
	// WINUSB_SETUP_PACKET goes by value; on amd64 and arm64 its 8 bytes travel in one integer register.
	setup := uintptr(uint64(requestType) | uint64(request)<<8 | uint64(value)<<16 | uint64(index)<<32 | uint64(uint16(len(data)))<<48)
	var buf *byte
	if len(data) > 0 {
		buf = &data[0]
	}
	var n uint32
	// Microsoft documents PIPE_TRANSFER_TIMEOUT for bulk and interrupt pipes only; libusb sets it on pipe 0 as well and ignores a refusal.
	procWinUsbSetPipePolicy.Call(d.iface, 0, pipeTransferTimeout, unsafe.Sizeof(timeoutMs), uintptr(unsafe.Pointer(&timeoutMs)))
	r, _, err := procWinUsbControlTransfer.Call(d.iface, setup, uintptr(unsafe.Pointer(buf)), uintptr(len(data)), uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return 0, fmt.Errorf("WinUsb_ControlTransfer: %w", err)
	}
	return int(n), nil
}

func (d *usbDevice) bulk(endpoint uint8, data []byte, timeoutMs uint32) (int, error) {
	r, _, err := procWinUsbSetPipePolicy.Call(d.iface, uintptr(endpoint), pipeTransferTimeout, unsafe.Sizeof(timeoutMs), uintptr(unsafe.Pointer(&timeoutMs)))
	if r == 0 {
		return 0, fmt.Errorf("WinUsb_SetPipePolicy: %w", err)
	}
	var n uint32
	r, _, err = procWinUsbReadPipe.Call(d.iface, uintptr(endpoint), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&n)), 0)
	if r == 0 {
		return int(n), fmt.Errorf("WinUsb_ReadPipe: %w", err)
	}
	return int(n), nil
}
