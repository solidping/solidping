// Package relay carries the connections of a check over the WebSocket of a
// private-location agent that cannot run the check itself (an ESP32 board): the
// check runs on a server, the agent only opens the connection to the target and
// moves the bytes.
//
// The messages are binary WebSocket messages, next to the JSON frames of the
// agent protocol. They are the same between a server and an agent, and between
// a worker and the server that holds the agent's connection. Several streams
// share one WebSocket, each with its own flow control, so a stream nobody reads
// never holds the others back.
//
// The protocol is documented in web/docs/docs/internal/agent-websocket-protocol.md:
// change both together, and the firmware (solidping/esp32-agent) with them.
package relay

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// MessageType is the first byte of a message.
type MessageType uint8

// Types of message.
const (
	// MessageOpen asks the relay to open a connection.
	MessageOpen MessageType = 1
	// MessageOpened answers MessageOpen: opened, or why it was not.
	MessageOpened MessageType = 2
	// MessageData carries bytes of the connection.
	MessageData MessageType = 3
	// MessageWindow lets the other side send more bytes.
	MessageWindow MessageType = 4
	// MessageEnd says that the sender has no more data to send.
	MessageEnd MessageType = 5
	// MessageReset ends the stream at once, both ways.
	MessageReset MessageType = 6
)

// Network is the kind of connection asked for.
type Network uint8

// Networks.
const (
	NetworkTCP Network = 1
	NetworkUDP Network = 2
)

const (
	// headerSize is type, flags (zero, ignored) and the stream number.
	headerSize = 4
	// shortMessage is the room of a message that carries no data: most names and
	// addresses fit.
	shortMessage = 64
	// MaxData is the most bytes one MessageData carries.
	MaxData = 2048
	// maxText bounds the texts of a message: a host name, an error detail.
	maxText = 255

	openSize   = 16
	openedSize = 12
	windowSize = 4
	resetSize  = 1
)

// ErrMalformed is a message that does not follow the protocol: the WebSocket it
// came on cannot be trusted any more.
var ErrMalformed = errors.New("malformed relay message")

// Reason says why a connection was not opened, or why a stream ended.
type Reason uint8

// Reasons.
const (
	// ReasonNone is a success, or a stream closed by a side that needs it no more.
	ReasonNone Reason = 0
	// ReasonRefused is a target that refused the connection.
	ReasonRefused Reason = 1
	// ReasonUnreachable is a target the relay has no route to.
	ReasonUnreachable Reason = 2
	// ReasonTimeout is a target that did not answer in time.
	ReasonTimeout Reason = 3
	// ReasonNameNotFound is a host name that does not resolve.
	ReasonNameNotFound Reason = 4
	// ReasonNotAllowed is a target the relay's own list does not contain.
	ReasonNotAllowed Reason = 5
	// ReasonBusy is a relay with no room for one more stream.
	ReasonBusy Reason = 6
	// ReasonUnsupported is a kind of connection the relay cannot open.
	ReasonUnsupported Reason = 7
	// ReasonClosedByTarget is a connection the target broke.
	ReasonClosedByTarget Reason = 8
	// ReasonExpired is a stream that reached the time limit of its MessageOpen.
	ReasonExpired Reason = 9
	// ReasonInternal is a failure of the relay itself.
	ReasonInternal Reason = 10
	// ReasonOffline is a relay that lost its connection to the server. Only a
	// server says it, to a worker.
	ReasonOffline Reason = 11
)

func (r Reason) String() string {
	texts := map[Reason]string{
		ReasonNone:           "closed",
		ReasonRefused:        "connection refused",
		ReasonUnreachable:    "no route to host",
		ReasonTimeout:        "the target did not answer in time",
		ReasonNameNotFound:   "no such host",
		ReasonNotAllowed:     "the target is not on the relay's list of allowed addresses",
		ReasonBusy:           "the relay has too many connections open",
		ReasonUnsupported:    "the relay cannot open this kind of connection",
		ReasonClosedByTarget: "connection reset by the target",
		ReasonExpired:        "the time limit of the connection was reached",
		ReasonInternal:       "the relay failed",
		ReasonOffline:        "the relay is not connected",
	}

	if text, ok := texts[r]; ok {
		return text
	}

	return fmt.Sprintf("reason %d", uint8(r))
}

// OpenRequest is a MessageOpen.
type OpenRequest struct {
	Network Network
	// Host is an IP address or a name, resolved by the relay.
	Host string
	Port uint16
	// ConnectTimeout bounds the name resolution and the connection.
	ConnectTimeout time.Duration
	// Limit ends the stream that long after MessageOpen, zero for none.
	Limit time.Duration
	// window is how many bytes the relay may send before a MessageWindow.
	window uint32
}

// OpenResult is a MessageOpened.
type OpenResult struct {
	Reason Reason
	// Lookup and Connect are how long the relay took to resolve the name and to
	// connect, as it measured them.
	Lookup  time.Duration
	Connect time.Duration
	// Text is the address the relay connected to (`192.168.1.20:5432`), or the
	// detail of a failure.
	Text   string
	window uint32
}

type header struct {
	kind   MessageType
	stream uint16
}

func parseHeader(msg []byte) (header, []byte, error) {
	if len(msg) < headerSize {
		return header{}, nil, fmt.Errorf("%w: %d bytes", ErrMalformed, len(msg))
	}

	return header{kind: MessageType(msg[0]), stream: binary.BigEndian.Uint16(msg[2:])}, msg[headerSize:], nil
}

// newMessage starts a message, with room for the short ones.
func newMessage(kind MessageType, stream uint16) []byte {
	msg := make([]byte, headerSize, shortMessage)
	msg[0] = byte(kind)
	binary.BigEndian.PutUint16(msg[2:], stream)

	return msg
}

func encodeOpen(stream uint16, req *OpenRequest) []byte {
	msg := newMessage(MessageOpen, stream)
	msg = append(msg, byte(req.Network), 0)
	msg = binary.BigEndian.AppendUint16(msg, req.Port)
	msg = binary.BigEndian.AppendUint32(msg, millis(req.ConnectTimeout))
	msg = binary.BigEndian.AppendUint32(msg, millis(req.Limit))
	msg = binary.BigEndian.AppendUint32(msg, req.window)

	return append(msg, req.Host...)
}

func decodeOpen(payload []byte) (*OpenRequest, error) {
	if len(payload) <= openSize || len(payload) > openSize+maxText {
		return nil, fmt.Errorf("%w: open of %d bytes", ErrMalformed, len(payload))
	}

	return &OpenRequest{
		Network:        Network(payload[0]),
		Port:           binary.BigEndian.Uint16(payload[2:]),
		ConnectTimeout: time.Duration(binary.BigEndian.Uint32(payload[4:])) * time.Millisecond,
		Limit:          time.Duration(binary.BigEndian.Uint32(payload[8:])) * time.Millisecond,
		window:         binary.BigEndian.Uint32(payload[12:]),
		Host:           string(payload[openSize:]),
	}, nil
}

func encodeOpened(stream uint16, res *OpenResult) []byte {
	text := clip(res.Text)
	msg := newMessage(MessageOpened, stream)
	msg = append(msg, byte(res.Reason), 0, 0, 0)
	msg = binary.BigEndian.AppendUint16(msg, shortMillis(res.Lookup))
	msg = binary.BigEndian.AppendUint16(msg, shortMillis(res.Connect))
	msg = binary.BigEndian.AppendUint32(msg, res.window)

	return append(msg, text...)
}

func decodeOpened(payload []byte) (*OpenResult, error) {
	if len(payload) < openedSize {
		return nil, fmt.Errorf("%w: opened of %d bytes", ErrMalformed, len(payload))
	}

	return &OpenResult{
		Reason:  Reason(payload[0]),
		Lookup:  time.Duration(binary.BigEndian.Uint16(payload[4:])) * time.Millisecond,
		Connect: time.Duration(binary.BigEndian.Uint16(payload[6:])) * time.Millisecond,
		window:  binary.BigEndian.Uint32(payload[8:]),
		Text:    clip(string(payload[openedSize:])),
	}, nil
}

func encodeData(stream uint16, data []byte) []byte {
	return slices.Concat(newMessage(MessageData, stream), data)
}

func encodeWindow(stream uint16, more uint32) []byte {
	return binary.BigEndian.AppendUint32(newMessage(MessageWindow, stream), more)
}

func encodeReset(stream uint16, reason Reason, text string) []byte {
	text = clip(text)

	return append(append(newMessage(MessageReset, stream), byte(reason)), text...)
}

func clip(text string) string {
	return text[:min(len(text), maxText)]
}

// millis rounds up, so that a short time limit never becomes none.
func millis(d time.Duration) uint32 {
	if d <= 0 {
		return 0
	}

	return uint32(min((d+time.Millisecond-1)/time.Millisecond, math.MaxUint32))
}

func shortMillis(d time.Duration) uint16 {
	return uint16(max(0, min(d.Milliseconds(), math.MaxUint16)))
}

func windowOf(payload []byte) uint32 {
	return binary.BigEndian.Uint32(payload)
}
