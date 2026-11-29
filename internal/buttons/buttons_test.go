package buttons

import (
	"encoding/binary"
	"testing"
	"time"
)

func rawEvent(sec, usec uint32, typ, code uint16, value int32) []byte {
	b := make([]byte, eventSize)
	binary.LittleEndian.PutUint32(b[0:], sec)
	binary.LittleEndian.PutUint32(b[4:], usec)
	binary.LittleEndian.PutUint16(b[8:], typ)
	binary.LittleEndian.PutUint16(b[10:], code)
	binary.LittleEndian.PutUint32(b[12:], uint32(value))
	return b
}

func TestParse(t *testing.T) {
	ev, ok := parse(rawEvent(1795957074, 250000, 1, 116, 1))
	if !ok || ev.Key != Mute || !ev.Down || !ev.Time.Equal(time.Unix(1795957074, 250000000)) {
		t.Errorf("mute down parsed as %+v %t", ev, ok)
	}
	if ev, ok := parse(rawEvent(1, 0, 1, 141, 0)); !ok || ev.Key != Alarm || ev.Down {
		t.Errorf("alarm up parsed as %+v %t", ev, ok)
	}
	if _, ok := parse(rawEvent(1, 0, 0, 0, 0)); ok {
		t.Error("EV_SYN reported")
	}
	if _, ok := parse(rawEvent(1, 0, 1, 115, 2)); ok {
		t.Error("auto-repeat reported")
	}
}
