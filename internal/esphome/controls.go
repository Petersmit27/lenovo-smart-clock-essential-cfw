package esphome

import (
	"math"
	"slices"
)

const (
	typeListEntitiesLight      = 15
	typeListEntitiesSwitch     = 17
	typeListEntitiesTextSensor = 18
	typeLightState             = 24
	typeSwitchState            = 26
	typeTextSensorState        = 27
	typeLightCommand           = 32
	typeSwitchCommand          = 33
	typeListEntitiesNumber     = 49
	typeNumberState            = 50
	typeNumberCommand          = 51
	typeListEntitiesSelect     = 52
	typeSelectState            = 53
	typeSelectCommand          = 54
	typeListEntitiesTime       = 103
	typeTimeState              = 104
	typeTimeCommand            = 105
)

const (
	entityCategoryConfig = 1
	colorModeBrightness  = 3
)

func configCategory(config bool) uint64 {
	if config {
		return entityCategoryConfig
	}
	return 0
}

// control is an entity that Home Assistant can change. command gets the
// fields of a command message of its kind and calls the entity's Set.
type control interface {
	Entity
	commandType() uint16
	command(fields map[int]field)
}

// fieldMap keeps the last of each field, as protobuf does.
func fieldMap(fields []field) map[int]field {
	m := map[int]field{}
	for _, f := range fields {
		m[f.num] = f
	}
	return m
}

func float32Field(f field) float32 { return math.Float32frombits(uint32(f.value)) }

// Number is a value in a range, such as the volume. Set gets the value Home
// Assistant asks for, which may be outside the range or not a number.
type Number struct {
	ID       string
	Name     string
	Unit     string
	Min, Max float32
	Step     float32
	Config   bool
	Set      func(value float32)
}

func (n *Number) ObjectID() string { return n.ID }

func (n *Number) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, n.ID)
	e.fixed32(2, key)
	e.string(3, n.Name)
	e.float(6, n.Min)
	e.float(7, n.Max)
	e.float(8, n.Step)
	e.uint(10, configCategory(n.Config))
	e.string(11, n.Unit)
	return typeListEntitiesNumber, e
}

func (n *Number) commandType() uint16 { return typeNumberCommand }

func (n *Number) command(f map[int]field) { n.Set(float32Field(f[2])) }

func numberState(key uint32, value float32) []byte {
	var e encoder
	e.fixed32(1, key)
	e.float(2, value)
	return e
}

// Select is one of Options. Set only gets one of them.
type Select struct {
	ID      string
	Name    string
	Options []string
	Config  bool
	Set     func(option string)
}

func (s *Select) ObjectID() string { return s.ID }

func (s *Select) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, s.ID)
	e.fixed32(2, key)
	e.string(3, s.Name)
	for _, o := range s.Options {
		e.string(6, o)
	}
	e.uint(8, configCategory(s.Config))
	return typeListEntitiesSelect, e
}

func (s *Select) commandType() uint16 { return typeSelectCommand }

func (s *Select) command(f map[int]field) {
	if option := string(f[2].bytes); slices.Contains(s.Options, option) {
		s.Set(option)
	}
}

func selectState(key uint32, option string) []byte {
	var e encoder
	e.fixed32(1, key)
	e.string(2, option)
	return e
}

// Switch is on or off, such as an alarm.
type Switch struct {
	ID   string
	Name string
	Set  func(on bool)
}

func (s *Switch) ObjectID() string { return s.ID }

func (s *Switch) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, s.ID)
	e.fixed32(2, key)
	e.string(3, s.Name)
	return typeListEntitiesSwitch, e
}

func (s *Switch) commandType() uint16 { return typeSwitchCommand }

func (s *Switch) command(f map[int]field) { s.Set(f[2].value != 0) }

func switchState(key uint32, on bool) []byte {
	var e encoder
	e.fixed32(1, key)
	e.bool(2, on)
	return e
}

// Light is a dimmable light, brightness 0 to 1. Set gets nil for what the
// command leaves as it is.
type Light struct {
	ID   string
	Name string
	Set  func(on *bool, brightness *float32)
}

func (l *Light) ObjectID() string { return l.ID }

func (l *Light) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, l.ID)
	e.fixed32(2, key)
	e.string(3, l.Name)
	e.string(12, string([]byte{colorModeBrightness}))
	return typeListEntitiesLight, e
}

func (l *Light) commandType() uint16 { return typeLightCommand }

func (l *Light) command(f map[int]field) {
	var on *bool
	var brightness *float32
	if f[2].value != 0 {
		v := f[3].value != 0
		on = &v
	}
	if f[4].value != 0 {
		v := float32Field(f[5])
		brightness = &v
	}
	l.Set(on, brightness)
}

func lightState(key uint32, on bool, brightness float32) []byte {
	var e encoder
	e.fixed32(1, key)
	e.bool(2, on)
	e.float(3, brightness)
	e.uint(11, colorModeBrightness)
	return e
}

// Time is a time of day, such as an alarm's. Set gets the hour and minute
// as sent, which may be out of range; the seconds are left out.
type Time struct {
	ID   string
	Name string
	Set  func(hour, minute uint64)
}

func (t *Time) ObjectID() string { return t.ID }

func (t *Time) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, t.ID)
	e.fixed32(2, key)
	e.string(3, t.Name)
	return typeListEntitiesTime, e
}

func (t *Time) commandType() uint16 { return typeTimeCommand }

func (t *Time) command(f map[int]field) { t.Set(f[2].value, f[3].value) }

func timeState(key uint32, hour, minute int) []byte {
	var e encoder
	e.fixed32(1, key)
	e.uint(3, uint64(hour))
	e.uint(4, uint64(minute))
	return e
}

// TextSensor is a text, such as the weather warning in force.
type TextSensor struct {
	ID   string
	Name string
}

func (t *TextSensor) ObjectID() string { return t.ID }

func (t *TextSensor) listEntities(key uint32) (uint16, []byte) {
	var e encoder
	e.string(1, t.ID)
	e.fixed32(2, key)
	e.string(3, t.Name)
	return typeListEntitiesTextSensor, e
}

func textSensorState(key uint32, text string) []byte {
	var e encoder
	e.fixed32(1, key)
	e.string(2, text)
	return e
}

func (s *Server) SetNumber(e *Number, value float32) {
	k := key(e)
	s.setState(k, typeNumberState, numberState(k, value))
}

func (s *Server) SetSelect(e *Select, option string) {
	k := key(e)
	s.setState(k, typeSelectState, selectState(k, option))
}

func (s *Server) SetSwitch(e *Switch, on bool) {
	k := key(e)
	s.setState(k, typeSwitchState, switchState(k, on))
}

func (s *Server) SetLight(e *Light, on bool, brightness float32) {
	k := key(e)
	s.setState(k, typeLightState, lightState(k, on, brightness))
}

func (s *Server) SetTime(e *Time, hour, minute int) {
	k := key(e)
	s.setState(k, typeTimeState, timeState(k, hour, minute))
}

func (s *Server) SetText(e *TextSensor, text string) {
	k := key(e)
	s.setState(k, typeTextSensorState, textSensorState(k, text))
}
