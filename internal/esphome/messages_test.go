package esphome

import (
	"encoding/hex"
	"math"
	"testing"
)

var (
	testNightLight = &Light{ID: "night_light", Name: "Night light"}
	testVolume     = &Number{ID: "volume", Name: "Volume", Min: 1, Max: 10, Step: 1, Config: true}
	testTimeFormat = &Select{ID: "time_format", Name: "Time format", Options: []string{"24h", "12h"}, Config: true}
	testAlarmOn    = &Switch{ID: "alarm_1", Name: "Alarm 1"}
	testAlarmTime  = &Time{ID: "alarm_1_time", Name: "Alarm 1 time"}
)

// The wanted bytes are SerializeToString of the same messages built with
// aioesphomeapi 46.30.0's api_pb2, the classes Home Assistant decodes with.
func TestMessagesMatchAioesphomeapi(t *testing.T) {
	synced := &BinarySensor{ID: "time_synced", Name: "Time synced", Diagnostic: true}
	door := &BinarySensor{ID: "door", Name: "Door", DeviceClass: "door"}
	mute := &BinarySensor{ID: "mute"}
	button := &Event{ID: "alarm_button", Name: "Alarm button", DeviceClass: "button", Types: []string{"press", "hold"}}
	signal := &Sensor{ID: "wifi_signal", Name: "Wi-Fi signal", Unit: "dBm", DeviceClass: "signal_strength", StateClass: StateClassMeasurement, Diagnostic: true}
	list := func(e Entity) []byte {
		_, b := e.listEntities(key(e))
		return b
	}
	for _, c := range []struct {
		name string
		got  []byte
		want string
	}{
		{"ListEntitiesBinarySensorResponse", list(synced), "0a0b74696d655f73796e636564152723196c1a0b54696d652073796e6365644802"},
		{"ListEntitiesBinarySensorResponse with device class", list(door), "0a04646f6f72154daeed6f1a04446f6f722a04646f6f72"},
		{"BinarySensorStateResponse on", binarySensorState(key(mute), true), "0dd23845b11001"},
		{"BinarySensorStateResponse off", binarySensorState(key(mute), false), "0dd23845b1"},
		{"ListEntitiesEventResponse", list(button), "0a0c616c61726d5f627574746f6e156758716b1a0c416c61726d20627574746f6e4206627574746f6e4a0570726573734a04686f6c64"},
		{"EventResponse", eventMessage(key(button), "hold"), "0d6758716b1204686f6c64"},
		{"ListEntitiesSensorResponse", list(signal), "0a0b776966695f7369676e616c157521a52f1a0c57692d4669207369676e616c320364426d4a0f7369676e616c5f737472656e67746850016802"},
		{"SensorStateResponse", sensorState(key(signal), -56), "0d7521a52f15000060c2"},
		{"ListEntitiesLightResponse", list(testNightLight), "0a0b6e696768745f6c6967687415f488494f1a0b4e69676874206c69676874620103"},
		{"LightStateResponse on", lightState(key(testNightLight), true, 64.0/255), "0df488494f10011d8180803e5803"},
		{"LightStateResponse off", lightState(key(testNightLight), false, 1), "0df488494f1d0000803f5803"},
		{"ListEntitiesNumberResponse", list(&Number{ID: "display_off_below_lux", Name: "Display off below", Unit: "lx", Max: 50, Step: 0.1, Config: true}),
			"0a15646973706c61795f6f66665f62656c6f775f6c757815d71925621a11446973706c6179206f66662062656c6f773d0000484245cdcccc3d50015a026c78"},
		{"ListEntitiesNumberResponse with a negative minimum", list(&Number{ID: "brightness_offset", Name: "Brightness offset", Min: -9, Max: 9, Step: 1, Config: true}),
			"0a116272696768746e6573735f6f6666736574152a508c891a114272696768746e657373206f666673657435000010c13d00001041450000803f5001"},
		{"NumberStateResponse", numberState(key(testVolume), 7), "0d43befe8f150000e040"},
		{"ListEntitiesSelectResponse", list(testTimeFormat), "0a0b74696d655f666f726d61741584ce5cbe1a0b54696d6520666f726d6174320332346832033132684001"},
		{"SelectStateResponse", selectState(key(&Select{ID: "alarm_1_repeat"}), "weekdays"), "0da608d14d12087765656b64617973"},
		{"ListEntitiesSwitchResponse", list(testAlarmOn), "0a07616c61726d5f3115e03445271a07416c61726d2031"},
		{"SwitchStateResponse", switchState(key(testAlarmOn), true), "0de03445271001"},
		{"ListEntitiesTextSensorResponse", list(&TextSensor{ID: "weather_warning", Name: "Weather warning"}), "0a0f776561746865725f7761726e696e67150a0ef4101a0f57656174686572207761726e696e67"},
		{"TextSensorStateResponse", textSensorState(key(&TextSensor{ID: "weather_warning"}), "none"), "0d0a0ef41012046e6f6e65"},
		{"ListEntitiesTimeResponse", list(testAlarmTime), "0a0c616c61726d5f315f74696d6515a498d4041a0c416c61726d20312074696d65"},
		{"TimeStateResponse", timeState(key(testAlarmTime), 6, 45), "0da498d4041806202d"},
		{"TimeStateResponse at midnight", timeState(key(testAlarmTime), 0, 0), "0da498d404"},
	} {
		if got := hex.EncodeToString(c.got); got != c.want {
			t.Errorf("%s:\n%s\nwant %s", c.name, got, c.want)
		}
	}
}

// The commands are SerializeToString of the requests that aioesphomeapi
// 46.30.0's client builds for Home Assistant's service calls.
func TestCommandsFromAioesphomeapi(t *testing.T) {
	var got []any
	testNightLight.Set = func(on *bool, brightness *float32) { got = append(got, on, brightness) }
	testVolume.Set = func(v float32) { got = append(got, v) }
	testTimeFormat.Set = func(o string) { got = append(got, o) }
	testAlarmOn.Set = func(on bool) { got = append(got, on) }
	testAlarmTime.Set = func(h, m uint64) { got = append(got, h, m) }
	for _, c := range []struct {
		name    string
		control control
		hex     string
		want    []any
	}{
		{"light on, brightness 128, transition 1 s", testNightLight, "0df488494f1001180120012d8180003f700178e807b00101b80103", []any{true, float32(128.0 / 255)}},
		{"light off", testNightLight, "0df488494f1001", []any{false, nil}},
		{"number", testVolume, "0d43befe8f150000e040", []any{float32(7)}},
		{"number NaN", testVolume, "0d43befe8f150000c07f", []any{"NaN"}},
		{"select", testTimeFormat, "0d84ce5cbe1203313268", []any{"12h"}},
		{"select, an unknown option", testTimeFormat, "0d84ce5cbe1203333668", nil},
		{"switch on", testAlarmOn, "0de03445271001", []any{true}},
		{"switch off", testAlarmOn, "0de0344527", []any{false}},
		{"time 06:45:30", testAlarmTime, "0da498d4041006182d201e", []any{uint64(6), uint64(45)}},
		{"time 99:00", testAlarmTime, "0da498d4041063", []any{uint64(99), uint64(0)}},
	} {
		got = nil
		b, _ := hex.DecodeString(c.hex)
		fields, err := decode(b)
		if err != nil {
			t.Fatal(c.name, err)
		}
		f := fieldMap(fields)
		if uint32(f[1].value) != key(c.control) {
			t.Errorf("%s: key %08x", c.name, f[1].value)
		}
		c.control.command(f)
		if len(got) != len(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
			continue
		}
		for i, w := range c.want {
			var v any
			switch g := got[i].(type) {
			case *bool:
				v = any(nil)
				if g != nil {
					v = *g
				}
			case *float32:
				v = any(nil)
				if g != nil {
					v = *g
				}
			case float32:
				v = g
				if math.IsNaN(float64(g)) {
					v = "NaN"
				}
			default:
				v = g
			}
			if v != w {
				t.Errorf("%s: %v, want %v", c.name, v, w)
			}
		}
	}
}
