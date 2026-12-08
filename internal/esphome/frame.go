package esphome

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/flynn/noise"
)

const (
	plaintextIndicator = 0x00
	noiseIndicator     = 0x01
	maxHandshake       = 128
	maxMessage         = 8 << 10

	handshakeOK     = 0x00
	handshakeReject = 0x01
	macFailure      = "Handshake MAC failure"
	noiseName       = "Noise_NNpsk0_25519_ChaChaPoly_SHA256"
)

var cipherSuite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

// errRejected is a Noise handshake the clock refused, after telling the
// client why.
var errRejected = errors.New("handshake refused")

// transport reads and writes API messages: plaintext, or Noise after the
// handshake. The reader is buffered, so it never holds more than one
// message beyond the bufio buffer.
type transport struct {
	r          *bufio.Reader
	w          io.Writer
	recv, send *noise.CipherState
}

func (t *transport) encrypted() bool { return t.recv != nil }

// readMessage reads one message: its type and its protobuf body.
func (t *transport) readMessage() (uint16, []byte, error) {
	if !t.encrypted() {
		return t.readPlaintext()
	}
	frame, err := t.readNoiseFrame(maxMessage + 16)
	if err != nil {
		return 0, nil, err
	}
	msg, err := t.recv.Decrypt(frame[:0], nil, frame)
	if err != nil {
		return 0, nil, fmt.Errorf("decrypting a message: %w", err)
	}
	if len(msg) < 4 || int(binary.BigEndian.Uint16(msg[2:])) > len(msg)-4 {
		return 0, nil, errors.New("encrypted message too short")
	}
	return binary.BigEndian.Uint16(msg), msg[4 : 4+int(binary.BigEndian.Uint16(msg[2:]))], nil
}

func (t *transport) readPlaintext() (uint16, []byte, error) {
	indicator, err := t.r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	if indicator != plaintextIndicator {
		return 0, nil, fmt.Errorf("indicator byte %#x in a plaintext session", indicator)
	}
	size, err := binary.ReadUvarint(t.r)
	if err != nil {
		return 0, nil, err
	}
	kind, err := binary.ReadUvarint(t.r)
	if err != nil {
		return 0, nil, err
	}
	if size > maxMessage || kind > 0xffff {
		return 0, nil, fmt.Errorf("message of %d bytes, type %d, refused", size, kind)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(t.r, body); err != nil {
		return 0, nil, err
	}
	return uint16(kind), body, nil
}

// readNoiseFrame reads a frame: the indicator, a big-endian length, then
// that many bytes.
func (t *transport) readNoiseFrame(limit int) ([]byte, error) {
	var header [3]byte
	if _, err := io.ReadFull(t.r, header[:]); err != nil {
		return nil, err
	}
	if header[0] != noiseIndicator {
		return nil, fmt.Errorf("indicator byte %#x in a Noise session", header[0])
	}
	size := int(binary.BigEndian.Uint16(header[1:]))
	if size > limit {
		return nil, fmt.Errorf("frame of %d bytes refused", size)
	}
	frame := make([]byte, size)
	_, err := io.ReadFull(t.r, frame)
	return frame, err
}

func (t *transport) writeNoiseFrame(payload []byte) error {
	frame := append([]byte{noiseIndicator, byte(len(payload) >> 8), byte(len(payload))}, payload...)
	_, err := t.w.Write(frame)
	return err
}

func (t *transport) writeMessage(kind uint16, body []byte) error {
	if !t.encrypted() {
		frame := binary.AppendUvarint([]byte{plaintextIndicator}, uint64(len(body)))
		frame = binary.AppendUvarint(frame, uint64(kind))
		_, err := t.w.Write(append(frame, body...))
		return err
	}
	msg := binary.BigEndian.AppendUint16(nil, kind)
	msg = binary.BigEndian.AppendUint16(msg, uint16(len(body)))
	frame, err := t.send.Encrypt(nil, nil, append(msg, body...))
	if err != nil {
		return err
	}
	return t.writeNoiseFrame(frame)
}

// reject tells a Noise client why its handshake failed, the way ESPHome
// does; a client reports macFailure as a wrong key.
func (t *transport) reject(reason string) error {
	t.writeNoiseFrame(append([]byte{handshakeReject}, reason...))
	return fmt.Errorf("%w: %s", errRejected, reason)
}

// handshake runs the responder's side of Noise NNpsk0 after the client's
// first indicator byte: the client hello, whose payload goes into the
// prologue; the server hello with the device name and MAC; the client's
// handshake message and the answer.
func (t *transport) handshake(psk []byte, name, mac string) error {
	hello, err := t.readNoiseFrame(maxHandshake)
	if err != nil {
		return err
	}
	prologue := binary.BigEndian.AppendUint16([]byte("NoiseAPIInit"), uint16(len(hello)))
	prologue = append(prologue, hello...)
	serverHello := append([]byte{noiseIndicator}, name...)
	serverHello = append(append(append(serverHello, 0), mac...), 0)
	if err := t.writeNoiseFrame(serverHello); err != nil {
		return err
	}

	msg, err := t.readNoiseFrame(maxHandshake)
	switch {
	case err != nil:
		return err
	case len(msg) == 0:
		return t.reject("Empty handshake message")
	case msg[0] != handshakeOK:
		return t.reject("Bad handshake error byte")
	}
	hs, err := noise.NewHandshakeState(noise.Config{CipherSuite: cipherSuite, Pattern: noise.HandshakeNN, Prologue: prologue, PresharedKey: psk})
	if err != nil {
		return err
	}
	if _, _, _, err := hs.ReadMessage(nil, msg[1:]); errors.Is(err, noise.ErrShortMessage) {
		return t.reject("Bad handshake packet len")
	} else if err != nil {
		return t.reject(macFailure)
	}
	reply, recv, send, err := hs.WriteMessage([]byte{handshakeOK}, nil)
	if err != nil {
		return t.reject("Handshake failed")
	}
	if err := t.writeNoiseFrame(reply); err != nil {
		return err
	}
	t.recv, t.send = recv, send
	return nil
}
