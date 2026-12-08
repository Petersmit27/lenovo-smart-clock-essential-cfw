package esphome

import (
	"bytes"
	"encoding/hex"
	"maps"
	"strings"
	"testing"
	"time"
)

// The wanted bytes are SerializeToString of aioesphomeapi 46.30.0's api_pb2
// classes, which Home Assistant decodes with and builds its states with.
func TestSubscriptionMessagesMatchAioesphomeapi(t *testing.T) {
	for _, c := range []struct {
		name string
		got  []byte
		want string
	}{
		{"SubscribeHomeAssistantStateResponse", subscriptionMessage(Subscription{"weather.home", ""}), "0a0c776561746865722e686f6d65"},
		{"SubscribeHomeAssistantStateResponse with attribute", subscriptionMessage(Subscription{"weather.home", "temperature"}), "0a0c776561746865722e686f6d65120b74656d7065726174757265"},
	} {
		if got := hex.EncodeToString(c.got); got != c.want {
			t.Errorf("%s:\n%s\nwant %s", c.name, got, c.want)
		}
	}
}

var (
	rainy      = "0a0c776561746865722e686f6d6512057261696e79"
	minusThree = "0a0c776561746865722e686f6d6512042d332e351a0b74656d7065726174757265"
	fahrenheit = "0a0c776561746865722e686f6d651203c2b0461a1074656d70657261747572655f756e6974"
)

func (c *client) sendHex(kind uint16, h string) {
	b, _ := hex.DecodeString(h)
	c.send(kind, b)
}

func (c *client) sync() {
	c.t.Helper()
	c.send(typePingRequest, nil)
	c.expect(typePingResponse)
}

func TestHomeAssistantStates(t *testing.T) {
	subs := []Subscription{{"weather.home", ""}, {"weather.home", "temperature"}}
	s := New(testDevice, testLight)
	s.SetSubscriptions(subs...)
	if err := s.Listen("127.0.0.1:0", nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	addr := s.listener.Addr().String()

	plain := dial(t, addr)
	plain.hello()
	zero := dial(t, addr)
	if reason := zero.handshake(make([]byte, 32)); reason != "" {
		t.Fatal(reason)
	}
	zero.hello()
	for _, c := range []*client{plain, zero} {
		c.send(typeSubscribeHomeAssistantStates, nil)
		c.sendHex(typeHomeAssistantState, rainy)
		c.sync()
	}
	if states, live := s.HomeAssistantStates(); len(states) != 0 || live {
		t.Errorf("states %v, live %t taken while pairing", states, live)
	}

	psk := bytes.Repeat([]byte{5}, 32)
	s.Listen(addr, psk)
	c := dial(t, addr)
	if reason := c.handshake(psk); reason != "" {
		t.Fatal(reason)
	}
	c.hello()
	c.sendHex(typeHomeAssistantState, rainy)
	c.sync()
	if states, live := s.HomeAssistantStates(); len(states) != 0 || live {
		t.Errorf("a state was taken before the subscription request: %v, live %t", states, live)
	}
	c.send(typeSubscribeHomeAssistantStates, nil)
	for _, sub := range subs {
		f := c.expect(typeSubscribeHomeAssistantState)
		if got := (Subscription{string(f[1].bytes), string(f[2].bytes)}); got != sub || f[3].value != 0 {
			t.Errorf("subscription %+v, want %+v", f, sub)
		}
	}
	c.sendHex(typeHomeAssistantState, rainy)
	c.sendHex(typeHomeAssistantState, minusThree)
	c.sendHex(typeHomeAssistantState, fahrenheit)
	var long encoder
	long.string(1, "weather.home")
	long.string(2, strings.Repeat("é", 300)+"\x00\n")
	c.send(typeHomeAssistantState, long)
	c.sync()
	states, live := s.HomeAssistantStates()
	want := map[Subscription]string{subs[0]: strings.Repeat("é", 255), subs[1]: "-3.5"}
	if !live || !maps.Equal(states, want) {
		t.Errorf("states %q, live %t, want %q", states, live, want)
	}

	s.SetSubscriptions(subs[:1]...)
	c.expect(typeDisconnectRequest)
	if !c.closed() {
		t.Error("the session outlived the change of subscriptions")
	}
	if states, live := s.HomeAssistantStates(); len(states) != 0 || live {
		t.Errorf("states %v, live %t after the change", states, live)
	}
}

func TestStatesForgottenWhenTheSessionEnds(t *testing.T) {
	psk := bytes.Repeat([]byte{5}, 32)
	s, addr, _ := startServer(t, psk)
	s.SetSubscriptions(Subscription{"weather.home", ""})
	c := dial(t, addr)
	if reason := c.handshake(psk); reason != "" {
		t.Fatal(reason)
	}
	c.hello()
	c.send(typeSubscribeHomeAssistantStates, nil)
	c.expect(typeSubscribeHomeAssistantState)
	c.sendHex(typeHomeAssistantState, rainy)
	c.sync()
	c.send(typeDisconnectRequest, nil)
	c.expect(typeDisconnectResponse)
	c.closed()
	for range 50 {
		if states, live := s.HomeAssistantStates(); len(states) == 0 && !live {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the states outlived the session")
}
