package main

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// adbd never binds 0.0.0.0:5555 while something listens on 127.0.0.1:5555,
// and binds it within seconds once that is released; its properties only
// move the port, and the clock has no iptables.
var adbAddr = "127.0.0.1:5555"

var holdWait = 5 * time.Second

// init binds the USB gadget once at boot, a second after starting adbd;
// adbd's exit unbinds it, so a restarted adbd needs the binding again.
var bindUSBGadget = func() error {
	return os.WriteFile("/sys/kernel/config/usb_gadget/amlogic/UDC", []byte("ff400000.dwc2_a"), 0)
}

const accessRetry = time.Minute

// setService starts or stops an init service, unless it is in that state.
var setService = func(name string, running bool) error {
	want, action := "running", "start"
	if !running {
		want, action = "stopped", "stop"
	}
	if serviceState(name) == want {
		return nil
	}
	if out, err := exec.Command("/bin/"+action, name).CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %v %s", action, name, err, out)
	}
	return nil
}

// developerAccess closes adb over the network and SSH while the setting is
// off, by holding adbd's port and stopping sshd, and opens them while it is on.
type developerAccess struct {
	applied, on bool
	retryAt     time.Time
	hold        net.Listener
}

func (a *developerAccess) apply(on bool) {
	if a.on == on && (a.applied || time.Now().Before(a.retryAt)) {
		return
	}
	a.applied, a.on = false, on
	var err error
	if on {
		if a.hold != nil {
			a.hold.Close()
			a.hold = nil
		}
		err = setService("sshd", true)
	} else if err = a.holdPort(); err == nil {
		err = setService("sshd", false)
	}
	if err != nil {
		a.retryAt = time.Now().Add(accessRetry)
		log.Printf("developer access: %v; adb over the network or SSH may be open, next try in %s", err, accessRetry)
		return
	}
	a.applied = true
	if on {
		log.Printf("developer access on: adb on port 5555 and SSH open to the network")
	} else {
		log.Printf("developer access off: adb over USB only, SSH stopped")
	}
}

// holdPort listens on adbd's port. When adbd holds it (at boot it starts
// before clockd, and it takes the port back whenever clockd is not running),
// adbd is stopped, the port taken, and adbd started again.
func (a *developerAccess) holdPort() error {
	if a.hold != nil {
		return nil
	}
	l, err := net.Listen("tcp", adbAddr)
	if errors.Is(err, syscall.EADDRINUSE) {
		if err = setService("adbd", false); err != nil {
			return err
		}
		for deadline := time.Now().Add(holdWait); ; {
			time.Sleep(100 * time.Millisecond)
			if l, err = net.Listen("tcp", adbAddr); err == nil || time.Now().After(deadline) {
				break
			}
		}
		if startErr := setService("adbd", true); startErr != nil {
			log.Printf("developer access: %v", startErr)
		}
		bindErr := errors.New("not tried")
		for try := 0; try < 10 && bindErr != nil; try++ {
			time.Sleep(500 * time.Millisecond)
			bindErr = bindUSBGadget()
		}
		if bindErr != nil {
			log.Printf("developer access: adbd restarted to take port 5555 from it, but the USB gadget could not be bound again: %v", bindErr)
		} else {
			log.Printf("developer access: adbd restarted to take port 5555 from it, USB gadget bound again")
		}
	}
	if err != nil {
		return err
	}
	a.hold = l
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return nil
}
