package audio

import "testing"

// The expected numbers are SNDRV_PCM_IOCTL_* and SNDRV_CTL_IOCTL_* compiled
// for 32-bit ARM from the kernel headers in Lenovo's GPL archive.
func TestIoctlNumbers(t *testing.T) {
	for _, tc := range []struct {
		name      string
		got, want uintptr
	}{
		{"HW_PARAMS", ioctlHwParams, 0xc25c4111},
		{"SW_PARAMS", ioctlSwParams, 0xc0684113},
		{"PREPARE", ioctlPrepare, 0x4140},
		{"DROP", ioctlDrop, 0x4143},
		{"DRAIN", ioctlDrain, 0x4144},
		{"ELEM_WRITE", ioctlElemWrite, 0xc2c85513},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %#x, want %#x", tc.name, tc.got, tc.want)
		}
	}
}
