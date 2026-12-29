package checkminecraft

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkminecraft/config"
)

// The Java Edition status ping (1.7 and later), written here because the
// library that did it reserved the length the server announced, up to 4 GB,
// and the size of the icon it announced (spec 2026-12-29-02).

const (
	// maxStatusBytes bounds a status reply. The game's own limit is 32767
	// characters; a modded server lists its mods on top.
	maxStatusBytes = 2 << 20

	statusPacketID  = 0
	nextStateStatus = 1
	// undefinedProtocol, -1 as 32 bits, tells the server that the client has
	// no version yet.
	undefinedProtocol = math.MaxUint32
)

var (
	errStatusTooLarge = errors.New("the status reply is over the limit")
	errStatusInvalid  = errors.New("invalid status reply")
)

// javaStatus is the status reply, as far as the check reads it.
type javaStatus struct {
	Version struct {
		Name     string `json:"name"`
		Protocol int    `json:"protocol"`
	} `json:"version"`
	Players struct {
		Max    int `json:"max"`
		Online int `json:"online"`
		Sample []struct {
			Name string `json:"name"`
		} `json:"sample"`
	} `json:"players"`
	Description any `json:"description"`
}

// queryJava pings the server the SRV record of host names, else host itself.
func queryJava(ctx context.Context, host string, port int, timeout time.Duration) (*javaStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if net.ParseIP(host) == nil {
		_, records, err := net.DefaultResolver.LookupSRV(ctx, "minecraft", "tcp", host)
		if err == nil && len(records) > 0 {
			status, srvErr := pingJavaServer(ctx, records[0].Target, int(records[0].Port))
			if srvErr == nil {
				return status, nil
			}
		}
	}

	return pingJavaServer(ctx, host, port)
}

func pingJavaServer(ctx context.Context, host string, port int) (*javaStatus, error) {
	conn, err := checkerdef.GuardDialerOr(ctx, &net.Dialer{}).
		DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("connection failed: %w", err)
	}

	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	handshake := binary.AppendUvarint(nil, undefinedProtocol)
	handshake = binary.AppendUvarint(handshake, uint64(len(host)))
	handshake = append(handshake, host...)
	handshake = binary.BigEndian.AppendUint16(handshake, uint16(port))
	handshake = binary.AppendUvarint(handshake, nextStateStatus)

	request := append(statusPacket(handshake), statusPacket(nil)...)
	if _, err = conn.Write(request); err != nil {
		return nil, fmt.Errorf("could not send the status request: %w", err)
	}

	return readJavaStatus(bufio.NewReader(conn))
}

// statusPacket frames a packet: its length, its id (0 for both of ours), its
// payload.
func statusPacket(payload []byte) []byte {
	body := append(binary.AppendUvarint(nil, statusPacketID), payload...)

	return append(binary.AppendUvarint(nil, uint64(len(body))), body...)
}

// readJavaStatus reads the reply: a packet that holds one JSON string.
func readJavaStatus(reader *bufio.Reader) (*javaStatus, error) {
	packet, err := readSized(reader)
	if err != nil {
		return nil, err
	}

	src := bytes.NewReader(packet)

	packetID, err := binary.ReadUvarint(src)
	if err != nil || packetID != statusPacketID {
		return nil, fmt.Errorf("%w: unexpected packet", errStatusInvalid)
	}

	raw, err := readSized(src)
	if err != nil {
		return nil, err
	}

	status := &javaStatus{}
	if err = json.Unmarshal(raw, status); err != nil {
		return nil, fmt.Errorf("%w: %w", errStatusInvalid, err)
	}

	return status, nil
}

// readSized reads a length, then that many bytes. Only the bytes that arrive
// take memory, not the length.
func readSized(src interface {
	io.Reader
	io.ByteReader
},
) ([]byte, error) {
	size, err := binary.ReadUvarint(src)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errStatusInvalid, err)
	}

	if size > maxStatusBytes {
		return nil, fmt.Errorf("%w: %d bytes", errStatusTooLarge, size)
	}

	buf := &bytes.Buffer{}
	if _, err = io.CopyN(buf, src, int64(size)); err != nil {
		return nil, fmt.Errorf("%w: %w", errStatusInvalid, err)
	}

	return buf.Bytes(), nil
}

// chatText is the plain text of a chat component: a string, a list, or an
// object with its text and extra parts.
func chatText(component any) string {
	switch value := component.(type) {
	case string:
		return value
	case []any:
		var text strings.Builder
		for _, part := range value {
			text.WriteString(chatText(part))
		}

		return text.String()
	case map[string]any:
		text, ok := value["text"]
		if !ok {
			text = value["translate"]
		}

		return chatText(text) + chatText(value["extra"])
	default:
		return ""
	}
}

func pingJava(ctx context.Context, cfg *checkconfig.MinecraftConfig, metrics, output map[string]any) error {
	status, err := queryJava(ctx, cfg.Host, cfg.ResolvePort(), cfg.ResolveTimeout())
	if err != nil {
		return err
	}

	metrics["players"] = status.Players.Online
	metrics["maxPlayers"] = status.Players.Max
	metrics["protocol"] = status.Version.Protocol

	output["motd"] = chatText(status.Description)
	output["version"] = status.Version.Name
	output["protocol"] = status.Version.Protocol
	output["players"] = status.Players.Online
	output["maxPlayers"] = status.Players.Max

	if len(status.Players.Sample) > 0 {
		names := make([]string, 0, len(status.Players.Sample))
		for i := range status.Players.Sample {
			names = append(names, status.Players.Sample[i].Name)
		}

		output["samplePlayers"] = names
	}

	return nil
}
