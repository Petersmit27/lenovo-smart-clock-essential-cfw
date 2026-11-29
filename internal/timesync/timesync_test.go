package timesync

import (
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTimestampRoundTrip(t *testing.T) {
	for _, tm := range []time.Time{
		time.Date(2015, 1, 1, 0, 0, 9, 0, time.UTC),
		time.Date(2026, 11, 29, 12, 34, 56, 789_000_000, time.UTC),
		time.Date(2040, 6, 1, 0, 0, 0, 500_000_000, time.UTC),
	} {
		if got := fromNTP(toNTP(tm)); got.Sub(tm).Abs() > time.Microsecond {
			t.Errorf("%s came back as %s", tm, got)
		}
	}
}

func reply(req []byte, first, stratum byte, receive, transmit time.Time) []byte {
	b := make([]byte, 48)
	b[0], b[1] = first, stratum
	copy(b[24:32], req[40:48])
	binary.BigEndian.PutUint64(b[32:], toNTP(receive))
	binary.BigEndian.PutUint64(b[40:], toNTP(transmit))
	return b
}

func TestOffset(t *testing.T) {
	sent := time.Date(2015, 1, 1, 0, 0, 10, 0, time.UTC)
	actual := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	oneWay, held := 15*time.Millisecond, 2*time.Millisecond
	req := make([]byte, 48)
	binary.BigEndian.PutUint64(req[40:], toNTP(sent))
	resp := reply(req, 0x24, 2, actual.Add(oneWay), actual.Add(oneWay+held))
	offset, roundTrip, err := offsetFromReply(req, resp, sent, 2*oneWay+held)
	if err != nil {
		t.Fatal(err)
	}
	if (offset-actual.Sub(sent)).Abs() > time.Microsecond || (roundTrip-2*oneWay).Abs() > time.Microsecond {
		t.Errorf("offset %s round trip %s", offset, roundTrip)
	}
}

func TestRejectedReplies(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	req := make([]byte, 48)
	binary.BigEndian.PutUint64(req[40:], toNTP(now))
	for _, tc := range []struct {
		name, error string
		edit        func(b []byte) []byte
	}{
		{"short", "bytes", func(b []byte) []byte { return b[:20] }},
		{"client mode", "mode", func(b []byte) []byte { b[0] = 0x23; return b }},
		{"kiss of death", "RATE", func(b []byte) []byte { b[1] = 0; copy(b[12:], "RATE"); return b }},
		{"unsynchronized", "not synchronized", func(b []byte) []byte { b[0] = 0xe4; return b }},
		{"other request", "does not answer", func(b []byte) []byte { b[30] ^= 1; return b }},
		{"zero receive", "zero timestamp", func(b []byte) []byte { clear(b[32:40]); return b }},
	} {
		resp := tc.edit(reply(req, 0x24, 1, now, now))
		_, _, err := offsetFromReply(req, resp, now, 0)
		if err == nil || !strings.Contains(err.Error(), tc.error) {
			t.Errorf("%s: error %v, want %q", tc.name, err, tc.error)
		}
	}
}

func TestNTPServersFromLease(t *testing.T) {
	msg := func(options ...byte) []byte {
		return append(append(make([]byte, 236), 0x63, 0x82, 0x53, 0x63), options...)
	}
	got := ntpServersFromLease(msg(53, 1, 5, 0, 1, 4, 255, 255, 255, 0, 42, 8, 192, 0, 2, 1, 192, 0, 2, 2, 255))
	if want := []string{"192.0.2.1", "192.0.2.2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	for name, b := range map[string][]byte{
		"no option 42": msg(53, 1, 5, 3, 4, 192, 0, 2, 1, 255),
		"truncated":    msg(42, 8, 192, 0),
		"no cookie":    make([]byte, 300),
		"empty":        nil,
	} {
		if got := ntpServersFromLease(b); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}
