package checksip

import "testing"

// FuzzParseResponse covers the answer of a SIP server.
func FuzzParseResponse(f *testing.F) {
	f.Add("SIP/2.0 200 OK\r\nServer: acme\r\n\r\n")
	f.Add("SIP/2.0 401 Unauthorized\r\nWWW-Authenticate: Digest realm=\"acme\", qop=\"auth,auth-int\"\r\n\r\n")

	f.Fuzz(func(t *testing.T, raw string) {
		code, _, ok := parseStatusLine(raw)
		if !ok {
			return
		}

		if code < 100 || code > 699 {
			t.Fatalf("accepted the status %d", code)
		}

		challenge := parseAuthChallenge(extractChallengeHeader(raw, code))
		_ = buildDigestAuthorization(challenge, "OPTIONS", "sip:acme.com", "alice", "secret")
	})
}
