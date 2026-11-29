package tap

import (
	"bufio"
	"fmt"
	"os"
	"testing"
)

// testdata/phases.txt is a recording from the clock: milliseconds and the
// three axes per report. From 0 s, 8 s per phase: at rest, held tilted back
// in a hand, laid on its left side, laid on its right side, stood upright and
// tapped on top 3 times, knocked on the table next to it 3 times.
func TestRecording(t *testing.T) {
	f, err := os.Open("testdata/phases.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var d Detector
	var taps []int
	for s := bufio.NewScanner(f); s.Scan(); {
		var ms, x, y, z int
		if _, err := fmt.Sscan(s.Text(), &ms, &x, &y, &z); err != nil {
			t.Fatal(err)
		}
		if d.Update(x, y, z) {
			taps = append(taps, ms)
		}
	}
	t.Logf("taps at %v ms", taps)
	var tapsOnTop, knocks int
	for _, ms := range taps {
		switch {
		case ms >= 32000 && ms < 40000:
			tapsOnTop++
		case ms >= 40000 && ms < 48000:
			knocks++
		default:
			t.Errorf("tap at %d ms, while the clock was at rest or moved", ms)
		}
	}
	if tapsOnTop != 3 || knocks != 3 {
		t.Errorf("%d taps on top and %d knocks on the table, want 3 and 3", tapsOnTop, knocks)
	}
}
