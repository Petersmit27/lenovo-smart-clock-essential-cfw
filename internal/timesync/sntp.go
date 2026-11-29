package timesync

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

const ntpEpochOffset = 2208988800

func toNTP(t time.Time) uint64 {
	secs := uint64(t.Unix()+ntpEpochOffset) & 0xffffffff
	frac := uint64(t.Nanosecond()) << 32 / 1e9
	return secs<<32 | frac
}

// fromNTP puts the 32-bit seconds in the era from 1968 to 2104, as RFC 4330
// suggests: values with the top bit clear are after 2036.
func fromNTP(ts uint64) time.Time {
	secs := int64(ts >> 32)
	if secs&0x80000000 == 0 {
		secs += 1 << 32
	}
	return time.Unix(secs-ntpEpochOffset, int64((ts&0xffffffff*1e9+1<<31)>>32))
}

// query asks one server with SNTP (RFC 4330) and returns how far the local clock is behind.
func query(server string) (offset, roundTrip time.Duration, err error) {
	conn, err := net.DialTimeout("udp", net.JoinHostPort(server, "123"), 5*time.Second)
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))

	sent := time.Now()
	req := make([]byte, 48)
	req[0] = 4<<3 | 3
	binary.BigEndian.PutUint64(req[40:], toNTP(sent))
	if _, err := conn.Write(req); err != nil {
		return 0, 0, err
	}
	resp := make([]byte, 128)
	n, err := conn.Read(resp)
	if err != nil {
		return 0, 0, err
	}
	return offsetFromReply(req, resp[:n], sent, time.Since(sent))
}

// offsetFromReply computes ((T2 - T1) + (T3 - T4)) / 2 with T4 - T1 taken from
// the monotonic clock, so a clock step during the query does not count.
func offsetFromReply(req, resp []byte, sent time.Time, elapsed time.Duration) (offset, roundTrip time.Duration, err error) {
	if len(resp) < 48 {
		return 0, 0, fmt.Errorf("reply of %d bytes", len(resp))
	}
	switch leap, version, mode, stratum := resp[0]>>6, resp[0]>>3&7, resp[0]&7, resp[1]; {
	case mode != 4 || version < 1 || version > 4:
		return 0, 0, fmt.Errorf("reply with mode %d version %d", mode, version)
	case stratum == 0:
		return 0, 0, fmt.Errorf("kiss-o'-death %q", resp[12:16])
	case stratum > 15 || leap == 3:
		return 0, 0, errors.New("server clock not synchronized")
	}
	if string(resp[24:32]) != string(req[40:48]) {
		return 0, 0, errors.New("reply does not answer the request")
	}
	if binary.BigEndian.Uint64(resp[32:]) == 0 || binary.BigEndian.Uint64(resp[40:]) == 0 {
		return 0, 0, errors.New("zero timestamp in reply")
	}
	received := fromNTP(binary.BigEndian.Uint64(resp[32:]))
	transmitted := fromNTP(binary.BigEndian.Uint64(resp[40:]))
	offset = (received.Sub(sent) + transmitted.Sub(sent.Add(elapsed))) / 2
	return offset, elapsed - transmitted.Sub(received), nil
}
