// Package display drives the clock display: two TM1652 chips on serial ports.
package display

import "fmt"

// Frame holds the six data bytes of each chip: the time digits on the first,
// the temperature digits and the icons on the second.
type Frame [2][6]byte

// glyphs are 7-segment codes, bit 0 = segment a to bit 6 = segment g.
var glyphs = map[rune]byte{
	'0': 0x3f, '1': 0x06, '2': 0x5b, '3': 0x4f, '4': 0x66,
	'5': 0x6d, '6': 0x7d, '7': 0x07, '8': 0x7f, '9': 0x6f,
	' ': 0x00, '-': 0x40,
	'A': 0x77, 'I': 0x30, 'P': 0x73, 'r': 0x50,
}

func digit(d int) byte {
	return glyphs[rune('0'+d%10)]
}

// icons maps names to byte and bit on the second chip.
var icons = map[string][2]int{
	"alarm": {2, 0}, "mic_muted": {2, 1}, "colon_top": {2, 2}, "colon_bottom": {2, 3}, "am": {2, 4}, "pm": {2, 5},
	"minus": {3, 0}, "hundreds_top": {3, 1}, "hundreds_bottom": {3, 2}, "fahrenheit": {3, 3}, "celsius": {3, 4}, "fog": {3, 5}, "warning": {3, 6},
	"sun": {4, 0}, "cloudy": {4, 1}, "wind": {4, 2}, "snow": {4, 3}, "rain": {4, 4}, "thunderstorm": {4, 5},
	"sunday": {5, 0}, "monday": {5, 1}, "tuesday": {5, 2}, "wednesday": {5, 3}, "thursday": {5, 4}, "friday": {5, 5}, "saturday": {5, 6},
}

func (f *Frame) SetIcon(name string, on bool) error {
	i, ok := icons[name]
	if !ok {
		return fmt.Errorf("unknown icon %q", name)
	}
	if on {
		f[1][i[0]] |= 1 << i[1]
	} else {
		f[1][i[0]] &^= 1 << i[1]
	}
	return nil
}

func (f *Frame) SetColon(on bool) {
	f.SetIcon("colon_top", on)
	f.SetIcon("colon_bottom", on)
}

// SetTime shows four digits, spaces, dashes or the letters of PAIr on the
// time digits.
func (f *Frame) SetTime(text string) error {
	runes := []rune(text)
	if len(runes) != 4 {
		return fmt.Errorf("%q is not 4 characters", text)
	}
	for i, r := range runes {
		s, ok := glyphs[r]
		if !ok {
			return fmt.Errorf("%q cannot be shown", r)
		}
		f[0][i] = s
	}
	return nil
}

// SetTemperature shows -199 to 199 on the temperature digits, without unit.
func (f *Frame) SetTemperature(value int) error {
	if value < -199 || value > 199 {
		return fmt.Errorf("temperature %d outside -199 to 199", value)
	}
	f.ClearTemperature()
	n := max(value, -value)
	f.SetIcon("minus", value < 0)
	f.SetIcon("hundreds_top", n >= 100)
	f.SetIcon("hundreds_bottom", n >= 100)
	if n >= 10 {
		f[1][0] = digit(n / 10)
	}
	f[1][1] = digit(n)
	return nil
}

func (f *Frame) ClearTemperature() {
	f[1][0], f[1][1] = 0, 0
	f.SetIcon("minus", false)
	f.SetIcon("hundreds_top", false)
	f.SetIcon("hundreds_bottom", false)
}

// Brightness is a duty cycle in sixteenths (0 turns the display off) and a
// segment current in eighths (1 to 8).
type Brightness struct {
	Duty    int
	Current int
}

var Off = Brightness{Duty: 0, Current: 1}

func (b Brightness) String() string {
	return fmt.Sprintf("duty %d/16 current %d/8", b.Duty, b.Current)
}

// ControlByte selects 7 segments x 6 positions. The chip expects the bits of
// each field in reverse order.
func (b Brightness) ControlByte() byte {
	duty := reverseBits(byte(min(max(b.Duty, 0), 15)), 4)
	current := reverseBits(byte(min(max(b.Current, 1), 8)-1), 3)
	return duty<<4 | current<<1 | 1
}

func reverseBits(v byte, width int) byte {
	var r byte
	for i := 0; i < width; i++ {
		r = r<<1 | v>>i&1
	}
	return r
}
