package esphome

import "hash/fnv"

// Message types, from api.proto.
const (
	typeHelloRequest             = 1
	typeHelloResponse            = 2
	typeDisconnectRequest        = 5
	typeDisconnectResponse       = 6
	typePingRequest              = 7
	typePingResponse             = 8
	typeDeviceInfoRequest        = 9
	typeDeviceInfoResponse       = 10
	typeListEntitiesRequest      = 11
	typeListEntitiesBinarySensor = 12
	typeListEntitiesSensor       = 16
	typeListEntitiesDone         = 19
	typeSubscribeStatesRequest   = 20
	typeBinarySensorState        = 21
	typeSensorState              = 25
	typeListEntitiesEvent        = 107
	typeEvent                    = 108
	typeSetNoiseKeyRequest       = 124
	typeSetNoiseKeyResponse      = 125
)

// The API version the clock claims: 1.6 gives lights with color modes and
// 1.10 the voice assistant feature flags. Below 1.11 Home Assistant gives the
// media player its features from supports_pause instead of feature flags.
// From 1.15 on Home Assistant asks for DeviceCapabilities, which the clock
// does not answer.
const (
	apiMajor = 1
	apiMinor = 10
)

// Device is what the clock tells Home Assistant about itself. MAC is the
// Wi-Fi interface's address, the device's unique id.
type Device struct {
	Name         string
	MAC          string
	Version      string
	Model        string
	Manufacturer string
	WebPort      uint32
}

// Entity is one thing Home Assistant shows for the device.
type Entity interface {
	ObjectID() string
	listEntities(key uint32) (uint16, []byte)
}

// key is the entity's id in the API: a hash of its object id, so that it
// stays the same across restarts.
func key(e Entity) uint32 {
	h := fnv.New32()
	h.Write([]byte(e.ObjectID()))
	return h.Sum32()
}

type StateClass int

const (
	StateClassNone StateClass = iota
	StateClassMeasurement
)

const entityCategoryDiagnostic = 2

func category(diagnostic bool) uint64 {
	if diagnostic {
		return entityCategoryDiagnostic
	}
	return 0
}

// Sensor is a number with a unit, such as the light level.
type Sensor struct {
	ID          string
	Name        string
	Unit        string
	DeviceClass string
	Decimals    int32
	StateClass  StateClass
	Diagnostic  bool
}

func (s *Sensor) ObjectID() string { return s.ID }

func (s *Sensor) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, s.ID)
	e.fixed32(2, key)
	e.string(3, s.Name)
	e.string(6, s.Unit)
	e.uint(7, uint64(int64(s.Decimals)))
	e.string(9, s.DeviceClass)
	e.uint(10, uint64(s.StateClass))
	e.uint(13, category(s.Diagnostic))
	return typeListEntitiesSensor, e
}

func sensorState(key uint32, value float32) []byte {
	var e encoder
	e.fixed32(1, key)
	e.float(2, value)
	return e
}

// BinarySensor is on or off, such as the mute switch.
type BinarySensor struct {
	ID          string
	Name        string
	DeviceClass string
	Diagnostic  bool
}

func (b *BinarySensor) ObjectID() string { return b.ID }

func (b *BinarySensor) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, b.ID)
	e.fixed32(2, key)
	e.string(3, b.Name)
	e.string(5, b.DeviceClass)
	e.uint(9, category(b.Diagnostic))
	return typeListEntitiesBinarySensor, e
}

func binarySensorState(key uint32, on bool) []byte {
	var e encoder
	e.fixed32(1, key)
	e.bool(2, on)
	return e
}

// Event is something that happens, such as a button press, with one of
// Types each time. It has no state of its own.
type Event struct {
	ID          string
	Name        string
	DeviceClass string
	Types       []string
}

func (v *Event) ObjectID() string { return v.ID }

func (v *Event) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, v.ID)
	e.fixed32(2, key)
	e.string(3, v.Name)
	e.string(8, v.DeviceClass)
	for _, t := range v.Types {
		e.string(9, t)
	}
	return typeListEntitiesEvent, e
}

func eventMessage(key uint32, eventType string) []byte {
	var e encoder
	e.fixed32(1, key)
	e.string(2, eventType)
	return e
}

func helloResponse(name, version string) []byte {
	var e encoder
	e.uint(1, apiMajor)
	e.uint(2, apiMinor)
	e.string(3, "clockd "+version)
	e.string(4, name)
	return e
}

func deviceInfo(d Device, provisionable, voice bool) []byte {
	var e encoder
	e.string(2, d.Name)
	e.string(3, d.MAC)
	e.string(4, d.Version)
	e.string(6, d.Model)
	e.uint(10, uint64(d.WebPort))
	e.string(12, d.Manufacturer)
	if voice {
		e.uint(17, voiceFeatures)
	}
	e.bool(19, true)
	e.bool(26, provisionable)
	return e
}

func boolMessage(v bool) []byte {
	var e encoder
	e.bool(1, v)
	return e
}
