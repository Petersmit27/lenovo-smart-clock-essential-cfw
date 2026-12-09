package audio

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

const (
	MicRate    = 16000
	micPeriod  = 256
	micPeriods = 8
	// micGain at index 1, "shift with -0x4", adds 24 dB; index 0, "keep
	// with coeff", is the stock setting.
	micGain = "PDM HCIC shift gain from coeff"
)

// Mic reads the microphones as 16-bit mono samples at MicRate, the format of
// Home Assistant's voice pipeline. Only one process can open them. After
// opening, the level needs about 2.5 s to settle, so keep a Mic open while
// it is in use rather than opening it for each sentence.
type Mic struct {
	dev *pcm
	buf []byte
}

// OpenMic opens the microphones and sets their gain to +24 dB.
func OpenMic() (*Mic, error) {
	dev, err := openPCM(pcmConfig{path: micPath, capture: true, format: formatS16LE, channels: 1, rate: MicRate, periodFrames: micPeriod, periods: micPeriods})
	if err != nil {
		return nil, err
	}
	if err := setControl(micGain, 1); err != nil {
		dev.close()
		return nil, err
	}
	// The driver applies the gain when the stream is prepared. Setting it
	// before the open instead would also change it for another program that
	// holds the microphones when this open fails.
	if err := ioctl(dev.fd, ioctlPrepare, nil); err != nil {
		dev.close()
		setControl(micGain, 0)
		return nil, fmt.Errorf("prepare: %w", err)
	}
	return &Mic{dev: dev}, nil
}

// Read blocks until samples are available and fills up to len(samples) of
// them. After an overrun it goes on with fresh samples.
func (m *Mic) Read(samples []int16) (int, error) {
	if cap(m.buf) < 2*len(samples) {
		m.buf = make([]byte, 2*len(samples))
	}
	n, err := m.dev.read(m.buf[:2*len(samples)])
	if err != nil {
		return 0, err
	}
	return decodeS16(samples, m.buf[:n]), nil
}

// Close closes the microphones and sets the gain back to the stock setting.
func (m *Mic) Close() error {
	m.dev.close()
	return setControl(micGain, 0)
}

func decodeS16(samples []int16, b []byte) int {
	n := len(b) / 2
	for i := range n {
		samples[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
	}
	return n
}

// Level is the RMS level of samples in dBFS, without their DC offset; -120
// for silence.
func Level(samples []int16) float64 {
	if len(samples) == 0 {
		return -120
	}
	var mean float64
	for _, s := range samples {
		mean += float64(s)
	}
	mean /= float64(len(samples))
	var sum float64
	for _, s := range samples {
		d := (float64(s) - mean) / 32768
		sum += d * d
	}
	return max(-120, 10*math.Log10(sum/float64(len(samples))))
}

// WriteWAV writes 16-bit mono samples as a WAV file.
func WriteWAV(w io.Writer, samples []int16, rate int) error {
	size := 2 * len(samples)
	h := make([]byte, 44, 44+size)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+size))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1)
	binary.LittleEndian.PutUint16(h[22:], 1)
	binary.LittleEndian.PutUint32(h[24:], uint32(rate))
	binary.LittleEndian.PutUint32(h[28:], uint32(2*rate))
	binary.LittleEndian.PutUint16(h[32:], 2)
	binary.LittleEndian.PutUint16(h[34:], 16)
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(size))
	for _, s := range samples {
		h = binary.LittleEndian.AppendUint16(h, uint16(s))
	}
	_, err := w.Write(h)
	return err
}
