package esphome

import (
	"encoding/hex"
	"testing"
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
	} {
		if got := hex.EncodeToString(c.got); got != c.want {
			t.Errorf("%s:\n%s\nwant %s", c.name, got, c.want)
		}
	}
}
