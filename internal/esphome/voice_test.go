package esphome

import (
	"bytes"
	"encoding/hex"
	"reflect"
	"testing"
	"time"
)

// The wanted bytes are SerializeToString of the same messages built with
// aioesphomeapi 46.30.0's api_pb2, and of the events its client's
// send_voice_assistant_event builds.
func TestVoiceMatchesAioesphomeapi(t *testing.T) {
	sent := func(m message) string { return hex.EncodeToString(m.body) }
	for _, c := range []struct {
		name string
		got  []byte
		want string
	}{
		{"DeviceInfoResponse with the voice flags", deviceInfo(Device{Name: "luna"}, false, true), "12046c756e61880135980101"},
		{"VoiceAssistantConfigurationResponse", configResponse(VoiceConfig{Available: []WakeWord{{"okay_nabu", "Okay Nabu", []string{"en"}}, {"hey_jarvis", "Hey Jarvis", []string{"en"}}}, Active: []string{"okay_nabu"}, Max: 2}),
			"0a1a0a096f6b61795f6e61627512094f6b6179204e6162751a02656e0a1c0a0a6865795f6a6172766973120a486579204a61727669731a02656e12096f6b61795f6e6162751802"},
		{"VoiceAssistantConfigurationResponse two active", configResponse(VoiceConfig{Available: []WakeWord{{"okay_nabu", "Okay Nabu", []string{"en"}}, {"hey_jarvis", "Hey Jarvis", []string{"en"}}}, Active: []string{"hey_jarvis", "okay_nabu"}, Max: 2}),
			"0a1a0a096f6b61795f6e61627512094f6b6179204e6162751a02656e0a1c0a0a6865795f6a6172766973120a486579204a61727669731a02656e120a6865795f6a617276697312096f6b61795f6e6162751802"},
		{"VoiceAssistantConfigurationResponse empty", configResponse(VoiceConfig{}), ""},
	} {
		if got := hex.EncodeToString(c.got); got != c.want {
			t.Errorf("%s:\n%s\nwant %s", c.name, got, c.want)
		}
	}

	s := New(testDevice)
	c := &conn{s: s, out: make(chan message, 8)}
	s.voiceConn = c
	s.VoiceStart("Okay Nabu")
	s.VoiceStart("")
	s.VoiceStop()
	s.VoiceAudio([]byte{1, 0, 255, 127})
	s.VoiceAudioEnd()
	s.VoiceAnnounceFinished(true)
	s.VoiceAnnounceFinished(false)
	for _, want := range []struct {
		kind uint16
		hex  string
	}{
		{typeVoiceAssistantRequest, "0801180122051d0000803f2a094f6b6179204e616275"},
		{typeVoiceAssistantRequest, "0801180122051d0000803f"},
		{typeVoiceAssistantRequest, ""},
		{typeVoiceAssistantAudio, "0a040100ff7f"},
		{typeVoiceAssistantAudio, "1001"},
		{typeVoiceAssistantAnnounceDone, "0801"},
		{typeVoiceAssistantAnnounceDone, ""},
	} {
		m := <-c.out
		if m.kind != want.kind || sent(m) != want.hex {
			t.Errorf("sent %d %s, want %d %s", m.kind, sent(m), want.kind, want.hex)
		}
	}

	var got []VoiceMessage
	s.Voice = func(m VoiceMessage) { got = append(got, m) }
	c.key = []byte{1}
	for _, in := range []struct {
		kind uint16
		hex  string
		want VoiceMessage
	}{
		{typeVoiceAssistantResponse, "", VoiceStarted{}},
		{typeVoiceAssistantResponse, "1001", VoiceStarted{Error: true}},
		{typeVoiceAssistantEvent, "080612170a0f636f6e766572736174696f6e5f6964120430314b43121a0a15636f6e74696e75655f636f6e766572736174696f6e120131120c0a0673706565636812024869",
			VoiceEvent{VoiceIntentEnd, map[string]string{"conversation_id": "01KC", "continue_conversation": "1", "speech": "Hi"}}},
		{typeVoiceAssistantEvent, "0802", VoiceEvent{VoiceRunEnd, map[string]string{}}},
		{typeVoiceAssistantEvent, "121e0a04636f646512167374742d6e6f2d746578742d7265636f676e697a6564121d0a076d65737361676512124e6f2074657874207265636f676e697a6564",
			VoiceEvent{VoiceError, map[string]string{"code": "stt-no-text-recognized", "message": "No text recognized"}}},
		{typeVoiceAssistantEvent, "080812250a0375726c121e687474703a2f2f68612f6170692f7474735f70726f78792f782e666c6163",
			VoiceEvent{VoiceTTSEnd, map[string]string{"url": "http://ha/api/tts_proxy/x.flac"}}},
		{typeVoiceAssistantEvent, "086412180a137474735f73746172745f73747265616d696e67120131", VoiceEvent{VoiceIntentProgress, map[string]string{"tts_start_streaming": "1"}}},
		{typeVoiceAssistantAnnounce, "0a12687474703a2f2f68612f7474732e666c6163120548656c6c6f1a12687474703a2f2f68612f7072652e666c61632001",
			VoiceAnnounce{URL: "http://ha/tts.flac", Text: "Hello", Preannounce: "http://ha/pre.flac", StartConversation: true}},
	} {
		got = nil
		b, _ := hex.DecodeString(in.hex)
		if !c.handleVoice(in.kind, b) || len(got) != 1 || !reflect.DeepEqual(got[0], in.want) {
			t.Errorf("%d %s: %+v, want %+v", in.kind, in.hex, got, in.want)
		}
	}
}

func TestVoiceConfiguration(t *testing.T) {
	s, addr, _ := startServer(t, testKey)
	s.SetVoiceConfig(VoiceConfig{Available: []WakeWord{{"okay_nabu", "Okay Nabu", []string{"en"}}, {"hey_jarvis", "Hey Jarvis", []string{"en"}}}, Max: 1})
	c := dial(t, addr)
	if reason := c.handshake(testKey); reason != "" {
		t.Fatal(reason)
	}
	c.hello()
	request, _ := hex.DecodeString("0a350a046d696e65120948657920436c6f636b1a026e6c22056d6963726f28d209320261623a10687474703a2f2f68612f772e6a736f6e")
	c.send(typeVoiceAssistantConfigReq, request)
	f := c.expect(typeVoiceAssistantConfigResp)
	if f[3].value != 1 || f[2].bytes != nil {
		t.Errorf("configuration %+v", f)
	}
	set, _ := hex.DecodeString("0a096f6b61795f6e6162750a0a6865795f6a6172766973")
	c.send(typeVoiceAssistantSetConfig, set)
	c.send(typeVoiceAssistantConfigReq, nil)
	if f := c.expect(typeVoiceAssistantConfigResp); string(f[2].bytes) != "okay_nabu" {
		t.Errorf("active wake words after setting two of max 1: %+v", f)
	}
}

// TestVoiceSetWakeWords: the set configuration's bytes are aioesphomeapi's
// for ["hey_jarvis", "okay_nabu"] and for none.
func TestVoiceSetWakeWords(t *testing.T) {
	s, addr, _ := startServer(t, testKey)
	got := make(chan VoiceMessage, 4)
	s.Voice = func(m VoiceMessage) { got <- m }
	s.SetVoiceConfig(VoiceConfig{Available: []WakeWord{{"okay_nabu", "Okay Nabu", nil}, {"hey_jarvis", "Hey Jarvis", nil}}, Active: []string{"okay_nabu"}, Max: 2})
	c := dial(t, addr)
	if reason := c.handshake(testKey); reason != "" {
		t.Fatal(reason)
	}
	c.hello()
	both, _ := hex.DecodeString("0a0a6865795f6a61727669730a096f6b61795f6e616275")
	for _, step := range []struct {
		body []byte
		want []string
	}{{both, []string{"hey_jarvis", "okay_nabu"}}, {nil, nil}} {
		c.send(typeVoiceAssistantSetConfig, step.body)
		c.send(typeVoiceAssistantConfigReq, nil)
		kind, body, err := c.tr.readMessage()
		fields, _ := decode(body)
		var active []string
		for _, field := range fields {
			if field.num == 2 {
				active = append(active, string(field.bytes))
			}
		}
		if err != nil || kind != typeVoiceAssistantConfigResp {
			t.Fatalf("message %d, %v", kind, err)
		}
		if m := <-got; !reflect.DeepEqual(m, VoiceWakeWords{step.want}) || !reflect.DeepEqual(active, step.want) {
			t.Errorf("set %q: message %+v, configuration %q", step.want, m, active)
		}
	}
}

var testKey = bytes.Repeat([]byte{7}, 32)

func TestVoiceSubscription(t *testing.T) {
	s := New(testDevice)
	got := make(chan VoiceMessage, 16)
	s.Voice = func(m VoiceMessage) { got <- m }
	if err := s.Listen("127.0.0.1:0", nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	addr := s.listener.Addr().String()
	subscribe, _ := hex.DecodeString("08011001")

	plain := dial(t, addr)
	plain.hello()
	plain.send(typeDeviceInfoRequest, nil)
	if f := plain.expect(typeDeviceInfoResponse); f[17].value != voiceFeatures {
		t.Errorf("voice feature flags %d", f[17].value)
	}
	plain.send(typeSubscribeVoiceAssistant, subscribe)
	plain.send(typePingRequest, nil)
	plain.expect(typePingResponse)
	if len(got) != 0 || s.VoiceStart("") {
		t.Fatal("a plaintext session subscribed to the voice assistant")
	}

	s.Listen(addr, testKey)
	first := dial(t, addr)
	if reason := first.handshake(testKey); reason != "" {
		t.Fatal(reason)
	}
	first.hello()
	first.send(typeSubscribeVoiceAssistant, subscribe)
	if m := <-got; m != (VoiceSubscribed{true}) {
		t.Fatalf("%+v", m)
	}
	if !s.VoiceStart("Okay Nabu") {
		t.Fatal("start not sent")
	}
	if f := first.expect(typeVoiceAssistantRequest); f[1].value != 1 || string(f[5].bytes) != "Okay Nabu" {
		t.Errorf("start %+v", f)
	}
	first.send(typeVoiceAssistantResponse, nil)
	if m := <-got; m != (VoiceStarted{}) {
		t.Errorf("%+v", m)
	}

	second := dial(t, addr)
	if reason := second.handshake(testKey); reason != "" {
		t.Fatal(reason)
	}
	second.hello()
	second.send(typeSubscribeVoiceAssistant, subscribe)
	if a, b := <-got, <-got; a != (VoiceSubscribed{false}) || b != (VoiceSubscribed{true}) {
		t.Errorf("a second subscriber: %+v %+v", a, b)
	}
	first.send(typeVoiceAssistantResponse, nil)
	first.send(typePingRequest, nil)
	first.expect(typePingResponse)
	s.VoiceAudio([]byte{1, 2})
	second.expect(typeVoiceAssistantAudio)
	select {
	case m := <-got:
		t.Errorf("a message from the session that is no longer subscribed: %+v", m)
	default:
	}

	first.nc.Close()
	second.nc.Close()
	select {
	case m := <-got:
		if m != (VoiceSubscribed{false}) {
			t.Errorf("%+v", m)
		}
	case <-time.After(2 * time.Second):
		t.Error("the end of the subscribed session was not reported")
	}
	if s.VoiceAudio([]byte{1}) {
		t.Error("audio sent without a subscriber")
	}
}
