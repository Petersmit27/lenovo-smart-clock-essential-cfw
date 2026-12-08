package display

import "testing"

func TestStockFrames(t *testing.T) {
	var f Frame
	if err := f.SetTime("0749"); err != nil {
		t.Fatal(err)
	}
	f[1][1] = digit(2)
	f.SetColon(true)
	f.SetIcon("celsius", true)
	f.SetIcon("cloudy", true)
	f.SetIcon("sunday", true)
	want := Frame{{0x3f, 0x07, 0x66, 0x6f, 0, 0}, {0x00, 0x5b, 0x0c, 0x10, 0x02, 0x01}}
	if f != want {
		t.Errorf("% x, want % x", f, want)
	}
	if f.SetTime("PAIr"); f[0] != [6]byte{0x73, 0x77, 0x30, 0x50} {
		t.Errorf("PAIr: % x", f[0])
	}
	if f.SetTime("12a4") == nil || f.SetTime("123") == nil {
		t.Error("invalid time text accepted")
	}
}

func TestEveryIconHasItsOwnBit(t *testing.T) {
	var all Frame
	for name := range icons {
		var f Frame
		if err := f.SetIcon(name, true); err != nil {
			t.Fatal(err)
		}
		for i := range f[1] {
			if f[1][i]&all[1][i] != 0 {
				t.Errorf("%s shares a bit", name)
			}
			all[1][i] |= f[1][i]
		}
		f.SetIcon(name, false)
		if f != (Frame{}) {
			t.Errorf("%s not cleared", name)
		}
	}
	if want := [6]byte{0, 0, 0x3f, 0x7f, 0x3f, 0x7f}; all[1] != want {
		t.Errorf("all icons % x, want % x", all[1], want)
	}
	if (&Frame{}).SetIcon("moon", true) == nil {
		t.Error("unknown icon accepted")
	}
}

func TestTemperature(t *testing.T) {
	for _, tc := range []struct {
		value int
		want  [6]byte
	}{
		{0, [6]byte{0, 0x3f, 0, 0, 0, 0}},
		{-5, [6]byte{0, 0x6d, 0, 0x01, 0, 0}},
		{21, [6]byte{0x5b, 0x06, 0, 0, 0, 0}},
		{-199, [6]byte{0x6f, 0x6f, 0, 0x07, 0, 0}},
		{105, [6]byte{0x3f, 0x6d, 0, 0x06, 0, 0}},
	} {
		var f Frame
		if err := f.SetTemperature(tc.value); err != nil {
			t.Fatal(err)
		}
		if f[1] != tc.want {
			t.Errorf("SetTemperature(%d) gave % x, want % x", tc.value, f[1], tc.want)
		}
	}
	if (&Frame{}).SetTemperature(200) == nil {
		t.Error("200 accepted")
	}
}

func TestControlByte(t *testing.T) {
	for _, tc := range []struct {
		b    Brightness
		want byte
	}{
		{Brightness{10, 4}, 0x5d},
		{Brightness{15, 8}, 0xff},
		{Brightness{1, 2}, 0x89},
		{Brightness{12, 6}, 0x3b},
		{Off, 0x01},
	} {
		if got := tc.b.ControlByte(); got != tc.want {
			t.Errorf("%+v: %02x, want %02x", tc.b, got, tc.want)
		}
	}
}
