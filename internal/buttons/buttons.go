// Package buttons reports key down and key up of the four buttons and the mute switch (gpio_keypad).
package buttons

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type Key int

const (
	Minus Key = 114
	Plus  Key = 115
	Mute  Key = 116
	Play  Key = 139
	Alarm Key = 141
)

func (k Key) String() string {
	switch k {
	case Minus:
		return "minus"
	case Plus:
		return "plus"
	case Mute:
		return "mute"
	case Play:
		return "play"
	case Alarm:
		return "alarm"
	}
	return fmt.Sprintf("key%d", int(k))
}

type Event struct {
	Key  Key
	Down bool
	Time time.Time
}

// Open finds the gpio_keypad event device.
func Open() (*os.File, error) {
	names, _ := filepath.Glob("/sys/class/input/event*/device/name")
	for _, p := range names {
		if name, _ := os.ReadFile(p); strings.TrimSpace(string(name)) == "gpio_keypad" {
			return os.Open("/dev/input/" + filepath.Base(filepath.Dir(filepath.Dir(p))))
		}
	}
	return nil, fmt.Errorf("no input device named gpio_keypad")
}

// IsDown reads the current key state with EVIOCGKEY. The mute switch is a key
// that stays down while muted, so it sends no event until it is flipped.
func IsDown(f *os.File, k Key) (bool, error) {
	var bits [96]byte // KEY_MAX 0x2ff
	request := uintptr(2)<<30 | uintptr(len(bits))<<16 | 'E'<<8 | 0x18
	conn, err := f.SyscallConn()
	if err != nil {
		return false, err
	}
	var errno syscall.Errno
	if err := conn.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(unsafe.Pointer(&bits[0])))
	}); err != nil {
		return false, err
	}
	if errno != 0 {
		return false, fmt.Errorf("EVIOCGKEY: %w", errno)
	}
	return bits[k/8]&(1<<(k%8)) != 0, nil
}

// eventSize is struct input_event on 32-bit ARM: seconds, microseconds,
// type, code, value.
const eventSize = 16

// Read sends key events until the file is closed.
func Read(f *os.File, events chan<- Event) error {
	buf := make([]byte, eventSize*16)
	for {
		n, err := f.Read(buf)
		if err != nil {
			return err
		}
		for off := 0; off+eventSize <= n; off += eventSize {
			if ev, ok := parse(buf[off : off+eventSize]); ok {
				events <- ev
			}
		}
	}
}

// parse skips everything but key down and up, including auto-repeat.
func parse(b []byte) (Event, bool) {
	sec := int32(binary.LittleEndian.Uint32(b[0:]))
	usec := int32(binary.LittleEndian.Uint32(b[4:]))
	typ := binary.LittleEndian.Uint16(b[8:])
	code := binary.LittleEndian.Uint16(b[10:])
	value := int32(binary.LittleEndian.Uint32(b[12:]))
	if typ != 1 || value > 1 {
		return Event{}, false
	}
	return Event{Key: Key(code), Down: value == 1, Time: time.Unix(int64(sec), int64(usec)*1000)}, true
}
