package main

import (
	"fmt"
	"io"
	"net"
	"reflect"
	"testing"
	"time"
)

func TestDeveloperAccess(t *testing.T) {
	adbd, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer adbd.Close()
	savedAddr, savedSet, savedBind := adbAddr, setService, bindUSBGadget
	defer func() { adbAddr, setService, bindUSBGadget = savedAddr, savedSet, savedBind }()
	adbAddr = adbd.Addr().String()
	var calls []string
	setService = func(name string, running bool) error {
		calls = append(calls, fmt.Sprintf("%s %t", name, running))
		if name == "adbd" && !running {
			adbd.Close()
		}
		return nil
	}
	bindUSBGadget = func() error {
		calls = append(calls, "usb bound")
		return nil
	}
	held := func() bool {
		c, err := net.Dial("tcp", adbAddr)
		if err != nil {
			return false
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(time.Second))
		_, err = c.Read(make([]byte, 1))
		return err == io.EOF
	}

	var a developerAccess
	a.apply(false)
	a.apply(false)
	if want := []string{"adbd false", "adbd true", "usb bound", "sshd false"}; !reflect.DeepEqual(calls, want) || !held() {
		t.Errorf("off with adbd on the port: %v, held %t", calls, a.hold != nil)
	}

	calls = nil
	a.apply(true)
	a.apply(true)
	if _, err := net.Dial("tcp", adbAddr); !reflect.DeepEqual(calls, []string{"sshd true"}) || err == nil || a.hold != nil {
		t.Errorf("on: %v, dial error %v", calls, err)
	}

	calls = nil
	a.apply(false)
	if !reflect.DeepEqual(calls, []string{"sshd false"}) || !held() {
		t.Errorf("off with the port free: %v", calls)
	}
	a.apply(true)
}

func TestDeveloperAccessPortNotReleased(t *testing.T) {
	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	savedAddr, savedSet, savedWait, savedBind := adbAddr, setService, holdWait, bindUSBGadget
	defer func() { adbAddr, setService, holdWait, bindUSBGadget = savedAddr, savedSet, savedWait, savedBind }()
	adbAddr, holdWait = other.Addr().String(), 300*time.Millisecond
	var calls []string
	setService = func(name string, running bool) error {
		calls = append(calls, fmt.Sprintf("%s %t", name, running))
		return nil
	}
	bindUSBGadget = func() error {
		calls = append(calls, "usb bound")
		return nil
	}

	var a developerAccess
	a.apply(false)
	if want := []string{"adbd false", "adbd true", "usb bound"}; !reflect.DeepEqual(calls, want) || a.applied || a.hold != nil || a.retryAt.IsZero() {
		t.Errorf("port never released: %v, applied %t, hold %v, retry at %v", calls, a.applied, a.hold, a.retryAt)
	}
	calls = nil
	a.apply(false)
	if calls != nil {
		t.Errorf("retried at once: %v", calls)
	}
	a.apply(true)
	if !reflect.DeepEqual(calls, []string{"sshd true"}) || !a.applied {
		t.Errorf("on after a failed off: %v, applied %t", calls, a.applied)
	}
}
