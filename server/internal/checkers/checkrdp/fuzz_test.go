package checkrdp

import "testing"

// FuzzParseConnectionConfirm covers the first answer of an RDP server.
func FuzzParseConnectionConfirm(f *testing.F) {
	f.Add([]byte{3, 0, 0, 11, 6, 0xd0, 0, 0, 0, 0, 0})
	f.Add([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 2, 0, 8, 0, 2, 0, 0, 0})
	f.Add([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0, 0, 0, 3, 0, 8, 0, 5, 0, 0, 0})

	f.Fuzz(func(t *testing.T, packet []byte) {
		result, err := parseConnectionConfirm(packet)
		if err == nil && protocolName(result.SelectedProtocol) == "" {
			t.Fatalf("protocol %d has no name", result.SelectedProtocol)
		}
	})
}
