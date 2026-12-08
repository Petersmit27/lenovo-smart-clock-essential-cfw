package esphome

import (
	"maps"
	"slices"
	"strings"
	"unicode"
)

const (
	typeSubscribeHomeAssistantStates = 38
	typeSubscribeHomeAssistantState  = 39
	typeHomeAssistantState           = 40
	maxStateLen                      = 255 // Home Assistant's limit for a state
)

// Subscription asks Home Assistant for an entity's state, or for one of its
// attributes when Attribute is set.
type Subscription struct {
	EntityID  string
	Attribute string
}

func subscriptionMessage(s Subscription) []byte {
	var e encoder
	e.string(1, s.EntityID)
	e.string(2, s.Attribute)
	return e
}

// SetSubscriptions replaces the entities asked for. Home Assistant asks for
// the list only when it connects, so a changed list ends the sessions and it
// connects again.
func (s *Server) SetSubscriptions(subs ...Subscription) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Equal(subs, s.subs) {
		return
	}
	s.subs = subs
	clear(s.received)
	for c := range s.conns {
		c.asked = false
	}
	s.disconnectAll()
}

// HomeAssistantStates gives what Home Assistant sent for the subscriptions
// in the sessions that are open, and whether a session that got the
// subscriptions is open.
func (s *Server) HomeAssistantStates() (map[Subscription]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live := false
	for c := range s.conns {
		live = live || c.asked
	}
	return maps.Clone(s.received), live
}

// subscribe answers Home Assistant's request with the subscriptions, only
// in a session encrypted with the key, so that nobody else can feed the
// clock states.
func (c *conn) subscribe() bool {
	if c.key == nil {
		c.s.debugf("esphome: subscription request from %s ignored: only answered with the key", c.name)
		return true
	}
	c.s.mu.Lock()
	c.asked = true
	subs := c.s.subs
	c.s.mu.Unlock()
	for _, sub := range subs {
		if !c.write(typeSubscribeHomeAssistantState, subscriptionMessage(sub)) {
			return false
		}
	}
	return true
}

// homeAssistantState keeps a state only from a session that got the
// subscriptions, and only for one of them.
func (c *conn) homeAssistantState(body []byte) bool {
	fields, err := decode(body)
	if err != nil {
		return false
	}
	f := fieldMap(fields)
	sub := Subscription{string(f[1].bytes), string(f[3].bytes)}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	if !c.asked || !slices.Contains(c.s.subs, sub) {
		c.s.debugf("esphome: state of %s %s from %s ignored", printable(f[1].bytes), printable(f[3].bytes), c.name)
		return true
	}
	c.s.received[sub] = clean(f[2].bytes, maxStateLen)
	return true
}

// forget drops the states when the last session that got the
// subscriptions ends: Home Assistant sends them all again when it connects.
func (s *Server) forget(ended *conn) {
	if !ended.asked {
		return
	}
	for c := range s.conns {
		if c.asked {
			return
		}
	}
	clear(s.received)
}

// clean keeps the first n printable characters.
func clean(b []byte, n int) string {
	text := strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return -1
	}, string(b))
	if r := []rune(text); len(r) > n {
		text = string(r[:n])
	}
	return text
}
