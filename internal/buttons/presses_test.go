package buttons

import (
	"reflect"
	"testing"
	"time"
)

func TestPresses(t *testing.T) {
	start := time.Now()
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	down := func(k Key, ms int) Event { return Event{k, true, at(ms)} }
	up := func(k Key, ms int) Event { return Event{k, false, at(ms)} }

	type step struct {
		ev   *Event
		tick int
		want []Press
	}
	ev := func(e Event, want ...Press) step { return step{ev: &e, want: want} }
	tick := func(ms int, want ...Press) step { return step{tick: ms, want: want} }

	for name, steps := range map[string][]step{
		"short": {ev(down(Plus, 0)), tick(500), ev(up(Plus, 600), Press{Plus, Short})},
		"long": {
			ev(down(Alarm, 0)), tick(1900), tick(2000, Press{Alarm, Long}), tick(2500),
			ev(up(Alarm, 3000)),
		},
		"long by release time only": {ev(down(Play, 0)), tick(1900), ev(up(Play, 2100), Press{Play, Long})},
		"mute switch":               {ev(down(Mute, 0)), tick(5000), ev(up(Mute, 6000))},
		"two keys": {
			ev(down(Plus, 0)), ev(down(Minus, 100)), tick(3000),
			ev(up(Plus, 3100)), ev(up(Minus, 3200)),
			ev(down(Minus, 4000)), ev(up(Minus, 4100), Press{Minus, Short}),
		},
		"reset chord": {
			ev(down(Alarm, 0)), ev(down(Minus, 300)), tick(2500), tick(12200),
			tick(12300, Press{Alarm, Reset}), tick(20000),
			ev(up(Alarm, 21000)), ev(up(Minus, 21000)),
		},
		"reset chord, minus first": {
			ev(down(Minus, 0)), tick(1500), ev(down(Alarm, 1900)), tick(2500), tick(13800),
			tick(13900, Press{Alarm, Reset}), ev(up(Minus, 14000)), ev(up(Alarm, 14000)),
		},
		"chord released early": {
			ev(down(Alarm, 0)), ev(down(Minus, 300)), ev(up(Minus, 5000)), tick(13000),
			ev(up(Alarm, 13100)),
		},
	} {
		var p Presses
		for i, s := range steps {
			var got []Press
			if s.ev != nil {
				got = p.Event(*s.ev)
			} else {
				got = p.Held(at(s.tick))
			}
			if !reflect.DeepEqual(got, s.want) {
				t.Errorf("%s, step %d: %v, want %v", name, i, got, s.want)
			}
		}
	}
}

func TestResetLeft(t *testing.T) {
	start := time.Now()
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	var p Presses
	p.Event(Event{Alarm, true, at(0)})
	if _, held := p.ResetLeft(at(100)); held {
		t.Error("alarm alone counts as the chord")
	}
	p.Event(Event{Minus, true, at(300)})
	if left, held := p.ResetLeft(at(2300)); !held || left != 10*time.Second {
		t.Errorf("2 s after the chord: %s, %t", left, held)
	}
	p.Held(at(12300))
	if _, held := p.ResetLeft(at(12400)); held {
		t.Error("still counting after the reset")
	}
}
