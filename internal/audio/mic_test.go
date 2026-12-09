package audio

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func TestWriteWAV(t *testing.T) {
	var b bytes.Buffer
	if err := WriteWAV(&b, []int16{1, -2, 32767}, MicRate); err != nil {
		t.Fatal(err)
	}
	w := b.Bytes()
	le := binary.LittleEndian
	if len(w) != 50 || string(w[0:4]) != "RIFF" || le.Uint32(w[4:]) != 42 || string(w[8:16]) != "WAVEfmt " ||
		le.Uint16(w[22:]) != 1 || le.Uint32(w[24:]) != 16000 || le.Uint32(w[28:]) != 32000 || le.Uint16(w[34:]) != 16 ||
		string(w[36:40]) != "data" || le.Uint32(w[40:]) != 6 {
		t.Fatalf("header % x", w[:44])
	}
	if s := []int16{int16(le.Uint16(w[44:])), int16(le.Uint16(w[46:])), int16(le.Uint16(w[48:]))}; s[0] != 1 || s[1] != -2 || s[2] != 32767 {
		t.Errorf("samples %v", s)
	}
}

func TestDecodeS16(t *testing.T) {
	samples := make([]int16, 4)
	if n := decodeS16(samples, []byte{0x01, 0x00, 0xfe, 0xff, 0x00, 0x80, 0x7f}); n != 3 || samples[0] != 1 || samples[1] != -2 || samples[2] != -32768 {
		t.Errorf("%d samples %v", n, samples)
	}
}

func TestLevel(t *testing.T) {
	sine := make([]int16, MicRate)
	for i := range sine {
		sine[i] = int16(1000 + 3277*math.Sin(2*math.Pi*1000*float64(i)/MicRate))
	}
	if l := Level(sine); math.Abs(l-(-23)) > 0.1 {
		t.Errorf("-20 dBFS sine with an offset: %.2f dBFS, want -23", l)
	}
	if l := Level(make([]int16, 100)); l != -120 {
		t.Errorf("silence: %v", l)
	}
	if l := Level(nil); l != -120 {
		t.Errorf("no samples: %v", l)
	}
}
