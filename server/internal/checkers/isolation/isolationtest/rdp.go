package isolationtest

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// RDP is a fake server that takes a client through a TLS logon, up to its
// desktop. Hostile packets are sent as they are, inside TLS.
type RDP struct {
	// InsteadOfConnect replaces the answer to the first packet after TLS.
	InsteadOfConnect []byte
	// OnDesktop follows the first desktop update.
	OnDesktop []byte
	// CutPacket, when positive, is the packet after TLS (the first is 1) cut
	// to CutTo bytes, after which the server hangs up.
	CutPacket int
	CutTo     int

	cut atomic.Bool
}

// WasCut tells whether CutPacket was sent and longer than CutTo.
func (s *RDP) WasCut() bool { return s.cut.Load() }

// cuttingConn cuts one of the packets written to it.
type cuttingConn struct {
	net.Conn

	packet, cutTo int
	cut           *atomic.Bool
}

func (c *cuttingConn) Write(data []byte) (int, error) {
	c.packet--
	if c.packet != 0 || c.cutTo >= len(data) {
		return c.Conn.Write(data)
	}

	c.cut.Store(true)

	// The length in the header is the one of what is left.
	cut := append([]byte{}, data[:max(c.cutTo, 4)]...)
	binary.BigEndian.PutUint16(cut[2:], uint16(len(cut)))

	_, _ = c.Conn.Write(cut)
	_ = c.Close()

	return 0, net.ErrClosed
}

// EmptyPacket is a TPKT packet without the X.224 header it must hold.
func EmptyPacket() []byte { return []byte{3, 0, 0, 4} }

const (
	rdpUserChannel   = 1004
	rdpGlobalChannel = 1003
	mcsUserBase      = 1001
	rdpShareID       = 0x103ea

	pduDemandActive = 0x11
	pduData         = 0x17

	dataUpdate      = 2
	dataControl     = 20
	dataSynchronize = 31
	dataFontMap     = 40
)

// tpkt frames an X.224 data packet.
func tpkt(payload []byte) []byte {
	out := binary.BigEndian.AppendUint16([]byte{3, 0}, uint16(len(payload)+7))

	return append(append(out, 2, 0xf0, 0x80), payload...)
}

func words(values ...uint16) []byte {
	var out []byte
	for _, value := range values {
		out = binary.LittleEndian.AppendUint16(out, value)
	}

	return out
}

// sendData frames what the server sends on the global channel.
func sendData(payload []byte) []byte {
	out := []byte{26 << 2}
	out = binary.BigEndian.AppendUint16(out, rdpUserChannel-mcsUserBase)
	out = binary.BigEndian.AppendUint16(out, rdpGlobalChannel)
	out = append(out, 0x70)
	out = binary.BigEndian.AppendUint16(out, uint16(len(payload))|0x8000)

	return tpkt(append(out, payload...))
}

func sharePDU(kind uint16, payload []byte) []byte {
	return sendData(append(words(uint16(len(payload)+6), kind, rdpGlobalChannel), payload...))
}

func dataPDU(kind byte, payload []byte) []byte {
	head := binary.LittleEndian.AppendUint32(nil, rdpShareID)
	head = append(head, 0, 1)
	head = append(head, words(uint16(len(payload)+4))...)
	head = append(head, kind, 0, 0, 0)

	return sharePDU(pduData, append(head, payload...))
}

// connectResponse is the MCS connect response with the server's settings.
func connectResponse() []byte {
	settings := words(0x0c01, 16, 4, 8, 0, 0, 0, 0)                       // Core data.
	settings = append(settings, words(0x0c02, 12, 0, 0, 0, 0)...)         // No RDP security.
	settings = append(settings, words(0x0c03, 8, rdpGlobalChannel, 0)...) // No other channel.

	conference := []byte{0, 5, 0, 0x14, 0x7c, 0, 1, 0x2a, 0x14, 0x76, 0x0a, 1, 1, 0, 1, 0xc0, 0, 'M', 'c', 'D', 'n'}
	conference = slices.Concat(conference, []byte{byte(len(settings))}, settings)

	// The result, then eight domain parameters.
	response := slices.Concat([]byte{0x0a, 1, 0, 2, 1, 0, 0x30, 24}, bytes.Repeat([]byte{2, 1, 1}, 8),
		[]byte{4, byte(len(conference))}, conference)

	return tpkt(append([]byte{0x7f, 0x66, byte(len(response))}, response...))
}

// desktopUpdate paints a 4x4 tile.
func desktopUpdate() []byte {
	const side, bytesPerPixel = 4, 4

	update := words(1, 1, 0, 0, side-1, side-1, side, side, 8*bytesPerPixel, 0, side*side*bytesPerPixel)
	for range side * side {
		update = append(update, 10, 20, 30, 0)
	}

	return dataPDU(dataUpdate, update)
}

// Serve returns the server for Listen.
func (s *RDP) Serve(t *testing.T) func(net.Conn) {
	t.Helper()

	config := &tls.Config{Certificates: []tls.Certificate{certificate(t)}, MinVersion: tls.VersionTLS12}

	return func(raw net.Conn) {
		if _, err := readTPKT(raw); err != nil {
			return
		}

		// Connection confirm, TLS selected.
		_, _ = raw.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, 1, 0, 0, 0})

		s.logon(&cuttingConn{Conn: tls.Server(raw, config), packet: s.CutPacket, cutTo: s.CutTo, cut: &s.cut})
	}
}

func (s *RDP) logon(conn net.Conn) {
	if _, err := readTPKT(conn); err != nil {
		return
	}

	if s.InsteadOfConnect != nil {
		_, _ = conn.Write(s.InsteadOfConnect)
		_, _ = io.Copy(io.Discard, conn)

		return
	}

	_, _ = conn.Write(connectResponse())

	if !joinChannels(conn) {
		return
	}

	// The license exchange ends at once: valid client, no transition.
	_, _ = conn.Write(sendData(words(0x80, 0, 0x03ff, 16, 7, 0, 2, 0, 4, 0)))

	demand := binary.LittleEndian.AppendUint32(nil, rdpShareID)
	demand = append(demand, words(4, 4)...)
	demand = append(demand, "RDP\x00"...)
	demand = append(demand, words(0, 0, 0, 0)...)

	_, _ = conn.Write(sharePDU(pduDemandActive, demand))

	// Its answer to it, then the four PDUs that end the connection sequence.
	for range 5 {
		if _, err := readTPKT(conn); err != nil {
			return
		}
	}

	_, _ = conn.Write(dataPDU(dataSynchronize, words(1, rdpUserChannel)))
	_, _ = conn.Write(dataPDU(dataControl, words(4, 0, 0, 0)))
	_, _ = conn.Write(dataPDU(dataControl, words(2, rdpUserChannel, rdpUserChannel, 0)))
	_, _ = conn.Write(dataPDU(dataFontMap, words(0, 0, 3, 4)))

	// The client paints once it is ready.
	if _, err := readTPKT(conn); err != nil {
		return
	}

	for range 3 {
		time.Sleep(50 * time.Millisecond)

		_, _ = conn.Write(desktopUpdate())
	}

	_, _ = conn.Write(s.OnDesktop)
	_, _ = io.Copy(io.Discard, conn)
}

// joinChannels attaches the user and accepts its channels. It returns once the
// client sends its logon.
func joinChannels(conn net.Conn) bool {
	const attachRequest, joinRequest, sendRequest = 10, 14, 25

	user := binary.BigEndian.AppendUint16(nil, rdpUserChannel-mcsUserBase)

	for {
		packet, err := readTPKT(conn)
		if err != nil || len(packet) < 1 {
			return false
		}

		switch packet[0] >> 2 {
		case attachRequest:
			_, _ = conn.Write(tpkt(append([]byte{0x2e, 0}, user...)))
		case joinRequest:
			channel := packet[len(packet)-2:]
			confirm := append(append([]byte{0x3e, 0}, user...), channel...)
			_, _ = conn.Write(tpkt(append(confirm, channel...)))
		case sendRequest:
			return true
		}
	}
}

// readTPKT reads a packet and returns what follows its X.224 header.
func readTPKT(conn net.Conn) ([]byte, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil {
		return nil, err
	}

	body := make([]byte, max(int(binary.BigEndian.Uint16(header[2:]))-len(header), 3))
	if _, err := io.ReadFull(conn, body); err != nil {
		return nil, err
	}

	return body[3:], nil
}

// certificate is a self-signed one, as RDP servers present.
func certificate(t *testing.T) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "rdp.acme.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}
