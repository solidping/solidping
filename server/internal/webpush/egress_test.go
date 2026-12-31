package webpush_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/egress"
	"github.com/fclairamb/solidping/server/internal/httpclientpool"
	"github.com/fclairamb/solidping/server/internal/senderurl"
	"github.com/fclairamb/solidping/server/internal/webpush"
	"github.com/fclairamb/solidping/server/internal/webpush/webpushtest"
)

func sendTo(ctx context.Context, t *testing.T, guard *egress.Guard, serverURL string) error {
	t.Helper()

	pub, priv := realVAPIDKeys(t)

	return webpush.Send(ctx, webpush.Options{
		VAPIDPublicKey: pub, VAPIDPrivateKey: priv, Subject: "mailto:test@example.com", Guard: guard,
	}, fakeSubscription(t, serverURL), &webpush.Message{Title: "Test"})
}

// countingServer is a TLS push service that accepts every push.
func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()

	hits := &atomic.Int32{}
	server, _ := webpushtest.NewServer(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	})

	return server, hits
}

func TestSend_RefusesAPrivateEndpoint(t *testing.T) {
	t.Parallel()

	server, hits := countingServer(t)

	err := sendTo(t.Context(), t, webpushtest.Trust(egress.New(false), server), server.URL)
	require.ErrorIs(t, err, senderurl.ErrInvalid)
	require.ErrorIs(t, err, egress.ErrDenied)
	require.True(t, senderurl.IsRefused(err))
	require.Zero(t, hits.Load())
}

// TestSend_RefusesAnEndpointThatIsNotHTTPS holds without a policy too.
func TestSend_RefusesAnEndpointThatIsNotHTTPS(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(server.Close)

	for _, guard := range []*egress.Guard{nil, egress.New(true), egress.New(false)} {
		err := sendTo(t.Context(), t, guard, server.URL)
		require.ErrorIs(t, err, senderurl.ErrInvalid)
		require.ErrorContains(t, err, "https")
	}

	require.ErrorIs(t, sendTo(t.Context(), t, nil, "://"), senderurl.ErrInvalid, "an endpoint that does not parse")
	require.Zero(t, hits.Load())
}

func TestSend_RefusesANameThatTurnsPrivate(t *testing.T) {
	t.Parallel()

	server, hits := countingServer(t)
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)

	var lookups atomic.Int32

	guard := webpushtest.Trust(egress.New(false, egress.WithLookup(
		func(context.Context, string) ([]net.IPAddr, error) {
			if lookups.Add(1) == 1 {
				return []net.IPAddr{{IP: net.ParseIP("1.1.1.1")}}, nil
			}

			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		})), server)

	// example.com is a name of the test certificate.
	err = sendTo(t.Context(), t, guard, "https://example.com:"+port)
	require.ErrorIs(t, err, egress.ErrDenied)
	require.True(t, senderurl.IsRefused(err))
	require.Equal(t, int32(2), lookups.Load(), "validated once, then resolved again to connect")
	require.Zero(t, hits.Load())
}

func TestSend_DoesNotFollowARedirectToAPrivateAddress(t *testing.T) {
	t.Parallel()

	server, hits := countingServer(t)

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "[::1]:0")
	require.NoError(t, err)

	var hops atomic.Int32

	hop := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hops.Add(1)
		http.Redirect(w, req, server.URL+"/push", http.StatusTemporaryRedirect)
	}))
	_ = hop.Listener.Close()
	hop.Listener = listener
	hop.StartTLS()
	t.Cleanup(hop.Close)

	guard := webpushtest.Trust(egress.New(false, egress.WithPublicOverride(net.ParseIP("::1"))), hop)

	err = sendTo(t.Context(), t, guard, hop.URL)
	require.ErrorIs(t, err, egress.ErrDenied)
	require.Equal(t, int32(1), hops.Load())
	require.Zero(t, hits.Load())
}

// TestSend_DeliversToAnAcceptedEndpoint is the positive control: the browser
// decrypts the expected message, under an enforcing policy that accepts the
// address, and without any policy.
func TestSend_DeliversToAnAcceptedEndpoint(t *testing.T) {
	t.Parallel()

	browserKey, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	auth := []byte("0123456789abcdef")
	bodies := make(chan []byte, 1)

	server, _ := webpushtest.NewServer(t, func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		bodies <- body

		w.WriteHeader(http.StatusCreated)
	})

	subscription, err := json.Marshal(map[string]any{
		"endpoint": server.URL + "/push",
		"keys": map[string]string{
			"p256dh": base64.RawURLEncoding.EncodeToString(browserKey.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(auth),
		},
	})
	require.NoError(t, err)

	pub, priv := realVAPIDKeys(t)

	// Without a guard the client is the shared one. No other test of this
	// package connects with it.
	shared, ok := httpclientpool.NewClient(0).Transport.(*http.Transport)
	require.True(t, ok)

	shared.TLSClientConfig = webpushtest.Trust(egress.New(true), server).HTTPTransport().TLSClientConfig

	for name, guard := range map[string]*egress.Guard{
		"accepted address": webpushtest.Trust(
			egress.New(false, egress.WithPublicOverride(net.ParseIP("127.0.0.1"))), server),
		"no policy": nil,
	} {
		msg := webpush.Message{Title: name, Body: "body"}

		require.NoError(t, webpush.Send(t.Context(), webpush.Options{
			VAPIDPublicKey: pub, VAPIDPrivateKey: priv, Subject: "mailto:test@example.com", Guard: guard,
		}, string(subscription), &msg), name)

		var got webpush.Message

		require.NoError(t, json.Unmarshal(decryptPush(t, browserKey, auth, <-bodies), &got))
		require.Equal(t, msg, got)
	}
}

// decryptPush does the browser's side of RFC 8291 on a one-record body.
func decryptPush(t *testing.T, key *ecdh.PrivateKey, auth, body []byte) []byte {
	t.Helper()

	r := require.New(t)

	// salt (16), record size (4), key length (1), the sender's key (65).
	r.Greater(len(body), 86)
	salt, senderKey, ciphertext := body[:16], body[21:86], body[86:]

	public, err := ecdh.P256().NewPublicKey(senderKey)
	r.NoError(err)

	secret, err := key.ECDH(public)
	r.NoError(err)

	info := "WebPush: info\x00" + string(key.PublicKey().Bytes()) + string(senderKey)
	ikm, err := hkdf.Key(sha256.New, secret, auth, info, 32)
	r.NoError(err)

	contentKey, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	r.NoError(err)

	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	r.NoError(err)

	block, err := aes.NewCipher(contentKey)
	r.NoError(err)

	gcm, err := cipher.NewGCM(block)
	r.NoError(err)

	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	r.NoError(err)

	return []byte(strings.TrimSuffix(strings.TrimRight(string(plain), "\x00"), "\x02"))
}

// TestSend_TransportErrorHidesTheEndpoint: whoever has the endpoint can push
// to the browser, so it stays out of the error.
func TestSend_TransportErrorHidesTheEndpoint(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := sendTo(ctx, t, nil, "https://push.acme.test/s3cr3t")
	require.ErrorIs(t, err, context.Canceled)
	require.NotContains(t, err.Error(), "s3cr3t")
	require.False(t, senderurl.IsRefused(err))
}
