package esphome

import (
	"encoding/binary"
	"errors"
	"math"
)

// The protobuf wire types the API uses.
const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

var errMalformed = errors.New("malformed protobuf message")

// encoder appends protobuf fields. Zero values are left out, as proto3 does.
type encoder []byte

func (e *encoder) tag(field, wire int) {
	*e = binary.AppendUvarint(*e, uint64(field<<3|wire))
}

func (e *encoder) uint(field int, v uint64) {
	if v != 0 {
		e.tag(field, wireVarint)
		*e = binary.AppendUvarint(*e, v)
	}
}

func (e *encoder) bool(field int, v bool) {
	if v {
		e.uint(field, 1)
	}
}

func (e *encoder) string(field int, s string) {
	if s != "" {
		e.tag(field, wireBytes)
		*e = binary.AppendUvarint(*e, uint64(len(s)))
		*e = append(*e, s...)
	}
}

func (e *encoder) fixed32(field int, v uint32) {
	if v != 0 {
		e.tag(field, wireFixed32)
		*e = binary.LittleEndian.AppendUint32(*e, v)
	}
}

func (e *encoder) float(field int, f float32) {
	e.fixed32(field, math.Float32bits(f))
}

// field is one decoded field: the value of a varint or fixed field, or the
// bytes of a length-delimited one.
type field struct {
	num   int
	wire  int
	value uint64
	bytes []byte
}

// decode splits a message into its fields.
func decode(b []byte) ([]field, error) {
	var fields []field
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 || key>>3 == 0 || key>>3 > math.MaxInt32 {
			return nil, errMalformed
		}
		b = b[n:]
		f := field{num: int(key >> 3), wire: int(key & 7)}
		switch f.wire {
		case wireVarint:
			f.value, n = binary.Uvarint(b)
			if n <= 0 {
				return nil, errMalformed
			}
			b = b[n:]
		case wireFixed64:
			if len(b) < 8 {
				return nil, errMalformed
			}
			f.value, b = binary.LittleEndian.Uint64(b), b[8:]
		case wireFixed32:
			if len(b) < 4 {
				return nil, errMalformed
			}
			f.value, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		case wireBytes:
			size, n := binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return nil, errMalformed
			}
			f.bytes, b = b[n:n+int(size)], b[n+int(size):]
		default:
			return nil, errMalformed
		}
		fields = append(fields, f)
	}
	return fields, nil
}
