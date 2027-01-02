package checkicmp

import (
	"net"
	"testing"
)

// FuzzSplitQuotedDatagram covers the datagram an ICMP error quotes, which any
// router on the path can forge.
func FuzzSplitQuotedDatagram(f *testing.F) {
	quote := make([]byte, 28)
	quote[0], quote[9] = 0x45, protocolICMP
	f.Add(quote, false)

	quote = make([]byte, 48)
	quote[0], quote[6] = 0x60, protocolICMPv6
	f.Add(quote, true)

	f.Fuzz(func(t *testing.T, quote []byte, overIPv6 bool) {
		proto, size := protocolICMP, net.IPv4len
		if overIPv6 {
			proto, size = protocolICMPv6, net.IPv6len
		}

		addr, message, ok := splitQuotedDatagram(quote, proto)
		if ok && (len(addr) != size || len(message) < icmpEchoHeaderLen) {
			t.Fatalf("address of %d bytes, message of %d", len(addr), len(message))
		}
	})
}
