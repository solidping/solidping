package checkminecraft

import (
	"bufio"
	"bytes"
	"testing"
)

// FuzzReadJavaStatus covers the status answer of a Java server.
func FuzzReadJavaStatus(f *testing.F) {
	doc := []byte(`{"version":{"name":"1.21"},"players":{"max":20},"description":{"text":"a","extra":["b"]}}`)
	f.Add(statusPacket(append([]byte{byte(len(doc))}, doc...)))

	f.Fuzz(func(_ *testing.T, stream []byte) {
		if status, err := readJavaStatus(bufio.NewReader(bytes.NewReader(stream))); err == nil {
			_ = chatText(status.Description)
		}
	})
}

// FuzzParseBedrockPong covers the pong datagram of a Bedrock server.
func FuzzParseBedrockPong(f *testing.F) {
	motd := "MCPE;acme;766;1.21;3;20;1;world;Survival"
	pong := append([]byte{bedrockUnconnectedPongID}, make([]byte, 32)...)
	f.Add(append(append(pong, 0, byte(len(motd))), motd...))

	f.Fuzz(func(t *testing.T, payload []byte) {
		if status, err := parseBedrockPong(payload); err == nil && status == nil {
			t.Fatal("no status and no error")
		}
	})
}
