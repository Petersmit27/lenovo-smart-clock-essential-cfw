package buttons

import "time"

const (
	longPress = 2 * time.Second
	ResetHold = 12 * time.Second
)

type Kind int

const (
	Short Kind = iota
	Long
	// Reset is alarm and minus held together for ResetHold, reported as Alarm.
	Reset
)

type Press struct {
	Key  Key
	Kind Kind
}

// Presses turns key down and up events into short presses, long presses and
// the reset chord. A key that was down together with another key gives no
// short or long press. The mute switch is not a button and is ignored.
type Presses struct {
	down      map[Key]time.Time
	used      map[Key]bool
	resetSent bool
}

// Event returns a short press when a key comes up before longPress, and a
// long press when it comes up later and Held has not reported it yet.
func (p *Presses) Event(ev Event) []Press {
	if ev.Key == Mute {
		return nil
	}
	if p.down == nil {
		p.down, p.used = map[Key]time.Time{}, map[Key]bool{}
	}
	if ev.Down {
		p.down[ev.Key] = ev.Received
		if len(p.down) > 1 {
			for k := range p.down {
				p.used[k] = true
			}
		}
		return nil
	}
	since, wasDown := p.down[ev.Key]
	used := p.used[ev.Key]
	delete(p.down, ev.Key)
	delete(p.used, ev.Key)
	if len(p.down) == 0 {
		p.resetSent = false
	}
	switch {
	case !wasDown || used:
		return nil
	case ev.Received.Sub(since) >= longPress:
		return []Press{{ev.Key, Long}}
	}
	return []Press{{ev.Key, Short}}
}

// Held returns the long presses and the reset chord that are due at now,
// each once per press.
func (p *Presses) Held(now time.Time) []Press {
	var presses []Press
	for k, since := range p.down {
		if !p.used[k] && now.Sub(since) >= longPress {
			p.used[k] = true
			presses = append(presses, Press{k, Long})
		}
	}
	if left, held := p.ResetLeft(now); held && left <= 0 {
		p.resetSent = true
		presses = append(presses, Press{Alarm, Reset})
	}
	return presses
}

// ResetLeft is how much longer alarm and minus must be held for the reset
// chord; held is false when they are not both down or the chord was reported.
func (p *Presses) ResetLeft(now time.Time) (left time.Duration, held bool) {
	alarmSince, alarm := p.down[Alarm]
	minusSince, minus := p.down[Minus]
	if !alarm || !minus || p.resetSent {
		return 0, false
	}
	return ResetHold - now.Sub(later(alarmSince, minusSince)), true
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func (k Kind) String() string {
	return [...]string{"short", "long", "reset"}[k]
}
