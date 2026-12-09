package audio

import (
	"encoding/binary"
	"fmt"
	"syscall"
	"unsafe"
)

const (
	speakerPath = "/dev/snd/pcmC0D2p"
	micPath     = "/dev/snd/pcmC0D3c"
	controlPath = "/dev/snd/controlC0"
)

// Sizes of the 32-bit ARM structs in include/uapi/sound/asound.h of the
// clock's 4.9 kernel. The kernel is arm64 and converts them in its compat
// layer, so these are the sizes a 32-bit program must use.
const (
	hwParamsSize  = 604
	swParamsSize  = 104
	elemValueSize = 712
)

var (
	ioctlHwParams  = ioctlNumber(3, 'A', 0x11, hwParamsSize)
	ioctlSwParams  = ioctlNumber(3, 'A', 0x13, swParamsSize)
	ioctlPrepare   = ioctlNumber(0, 'A', 0x40, 0)
	ioctlDrop      = ioctlNumber(0, 'A', 0x43, 0)
	ioctlDrain     = ioctlNumber(0, 'A', 0x44, 0)
	ioctlElemWrite = ioctlNumber(3, 'U', 0x13, elemValueSize)
)

// ioctlNumber is _IOC: direction 1 write, 2 read, 3 both.
func ioctlNumber(dir, typ, nr, size uintptr) uintptr {
	return dir<<30 | size<<16 | typ<<8 | nr
}

const (
	accessRWInterleaved = 3
	formatS16LE         = 2
	formatS32LE         = 10
	paramChannels       = 10
	paramRate           = 11
	paramPeriodSize     = 13
	paramPeriods        = 15
	paramBufferSize     = 17
)

type pcm struct {
	fd           int
	periodFrames int
	bufferFrames int
}

type pcmConfig struct {
	path                   string
	capture                bool
	format, channels, rate int
	periodFrames, periods  int
}

func openPCM(c pcmConfig) (*pcm, error) {
	flags := syscall.O_WRONLY
	if c.capture {
		flags = syscall.O_RDONLY
	}
	fd, err := syscall.Open(c.path, flags|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", c.path, err)
	}
	p := &pcm{fd: fd}
	if err := p.setup(c); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	return p, nil
}

func (p *pcm) setup(c pcmConfig) error {
	var hw [hwParamsSize]byte
	le := binary.LittleEndian
	for i := 4; i < 4+3*32; i++ {
		hw[i] = 0xff
	}
	for param := 8; param <= 19; param++ {
		le.PutUint32(hw[intervalOffset(param)+4:], ^uint32(0))
	}
	setMask(&hw, 0, accessRWInterleaved)
	setMask(&hw, 1, c.format)
	setMask(&hw, 2, 0)
	setInterval(&hw, paramChannels, c.channels)
	setInterval(&hw, paramRate, c.rate)
	setInterval(&hw, paramPeriodSize, c.periodFrames)
	setInterval(&hw, paramPeriods, c.periods)
	le.PutUint32(hw[512:], ^uint32(0)) // rmask
	le.PutUint32(hw[520:], ^uint32(0)) // info
	if err := ioctl(p.fd, ioctlHwParams, unsafe.Pointer(&hw)); err != nil {
		return fmt.Errorf("hw_params: %w", err)
	}
	p.periodFrames = int(le.Uint32(hw[intervalOffset(paramPeriodSize):]))
	p.bufferFrames = int(le.Uint32(hw[intervalOffset(paramBufferSize):]))

	startThreshold := p.bufferFrames
	if c.capture {
		startThreshold = 1
	}
	var sw [swParamsSize]byte
	le.PutUint32(sw[4:], 1)                       // period_step
	le.PutUint32(sw[12:], uint32(p.periodFrames)) // avail_min
	le.PutUint32(sw[20:], uint32(startThreshold)) // start_threshold
	le.PutUint32(sw[24:], uint32(p.bufferFrames)) // stop_threshold
	if err := ioctl(p.fd, ioctlSwParams, unsafe.Pointer(&sw)); err != nil {
		return fmt.Errorf("sw_params: %w", err)
	}
	if err := ioctl(p.fd, ioctlPrepare, nil); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	return nil
}

func intervalOffset(param int) int {
	return 260 + 12*(param-8)
}

func setMask(hw *[hwParamsSize]byte, mask, bit int) {
	m := hw[4+32*mask : 4+32*mask+32]
	clear(m)
	m[bit/8] = 1 << (bit % 8)
}

func setInterval(hw *[hwParamsSize]byte, param, value int) {
	i := hw[intervalOffset(param):]
	binary.LittleEndian.PutUint32(i[0:], uint32(value))
	binary.LittleEndian.PutUint32(i[4:], uint32(value))
	binary.LittleEndian.PutUint32(i[8:], 1<<2) // integer
}

// write blocks until all frames are queued. After an underrun or a drain the
// stream needs a prepare before it takes data again.
func (p *pcm) write(frames []byte) error {
	for len(frames) > 0 {
		n, err := syscall.Write(p.fd, frames)
		switch err {
		case nil:
			frames = frames[n:]
		case syscall.EINTR:
		case syscall.EPIPE, syscall.EBADFD:
			if err := ioctl(p.fd, ioctlPrepare, nil); err != nil {
				return fmt.Errorf("prepare: %w", err)
			}
		default:
			return err
		}
	}
	return nil
}

// read blocks until it has whole frames. After an overrun it prepares the
// stream again; the frames that did not fit are lost.
func (p *pcm) read(buf []byte) (int, error) {
	for {
		n, err := syscall.Read(p.fd, buf)
		switch err {
		case nil:
			return n, nil
		case syscall.EINTR:
		case syscall.EPIPE, syscall.EBADFD:
			if err := ioctl(p.fd, ioctlPrepare, nil); err != nil {
				return 0, fmt.Errorf("prepare: %w", err)
			}
		default:
			return 0, err
		}
	}
}

func (p *pcm) drain() error { return ioctl(p.fd, ioctlDrain, nil) }

func (p *pcm) close() {
	ioctl(p.fd, ioctlDrop, nil)
	syscall.Close(p.fd)
}

// setControl writes a mixer control with one value, a switch or the index
// of an enumerated item. The control is found by name, so no element list
// is needed.
func setControl(name string, value uint32) error {
	fd, err := syscall.Open(controlPath, syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", controlPath, err)
	}
	defer syscall.Close(fd)
	var v [elemValueSize]byte
	binary.LittleEndian.PutUint32(v[4:], 2) // iface mixer
	copy(v[16:16+44], name)
	binary.LittleEndian.PutUint32(v[72:], value)
	if err := ioctl(fd, ioctlElemWrite, unsafe.Pointer(&v)); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func ioctl(fd int, request uintptr, arg unsafe.Pointer) error {
	for {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), request, uintptr(arg))
		if errno != syscall.EINTR {
			if errno != 0 {
				return errno
			}
			return nil
		}
	}
}
