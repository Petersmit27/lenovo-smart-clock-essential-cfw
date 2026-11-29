package display

import (
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

const (
	ioctlTCSBRK = 0x5409
	cbaud       = 0x100f
	// The TM1652 takes a frame after more than 3 ms of silence on the line.
	frameGap = 5 * time.Millisecond
)

type Display struct {
	ports [2]*os.File
}

// Open configures /dev/ttyS2 and /dev/ttyS3 for 19200 baud 8O1 itself, so it
// does not depend on lenovo_alarm having done it.
func Open() (*Display, error) {
	d := &Display{}
	for i, path := range []string{"/dev/ttyS2", "/dev/ttyS3"} {
		f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NOCTTY, 0)
		if err != nil {
			d.Close()
			return nil, err
		}
		d.ports[i] = f
		if err := configure(f); err != nil {
			d.Close()
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return d, nil
}

func (d *Display) Close() {
	for _, f := range d.ports {
		if f != nil {
			f.Close()
		}
	}
}

func (d *Display) Show(frame Frame, b Brightness) error {
	for chip, f := range d.ports {
		if _, err := f.Write(append([]byte{0x08}, frame[chip][:]...)); err != nil {
			return err
		}
	}
	if err := d.drain(); err != nil {
		return err
	}
	for _, f := range d.ports {
		if _, err := f.Write([]byte{0x18, b.ControlByte()}); err != nil {
			return err
		}
	}
	return d.drain()
}

func (d *Display) drain() error {
	for _, f := range d.ports {
		if err := ioctl(f, ioctlTCSBRK, 1); err != nil {
			return fmt.Errorf("drain %s: %w", f.Name(), err)
		}
	}
	time.Sleep(frameGap)
	return nil
}

func configure(f *os.File) error {
	const cflag = syscall.B19200 | syscall.CS8 | syscall.PARENB | syscall.PARODD
	t := syscall.Termios{Cflag: cflag | syscall.CREAD | syscall.CLOCAL}
	if err := ioctl(f, syscall.TCSETS, uintptr(unsafe.Pointer(&t))); err != nil {
		return fmt.Errorf("set termios: %w", err)
	}
	if err := ioctl(f, syscall.TCGETS, uintptr(unsafe.Pointer(&t))); err != nil {
		return fmt.Errorf("get termios: %w", err)
	}
	if t.Cflag&(cbaud|syscall.CSIZE|syscall.PARENB|syscall.PARODD|syscall.CSTOPB) != cflag {
		return fmt.Errorf("port did not take 19200 8O1, cflag %#x", t.Cflag)
	}
	return nil
}

func ioctl(f *os.File, request, arg uintptr) error {
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	if err := conn.Control(func(fd uintptr) {
		for errno = syscall.EINTR; errno == syscall.EINTR; {
			_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, request, arg)
		}
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}
