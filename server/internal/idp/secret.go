package idp

import (
	"context"
	"errors"
	"fmt"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
)

const secretKey = "clientSecret"

// ErrSecretUnreadable means that the stored client secret cannot be opened:
// no master key, or another one.
var ErrSecretUnreadable = errors.New("the client secret of the identity provider cannot be read")

// Secrets seals the client secrets of the connections: under the key of the
// organization, or of the system for the provider of the server. Without a
// master key they are wrapped in clear, like every other credential.
type Secrets struct {
	Org    credentials.Service
	System SystemSealer
}

// SystemSealer seals under the key of the system.
type SystemSealer interface {
	Enabled() bool
	Seal(ctx context.Context, plaintext map[string]any) (string, error)
	Open(ctx context.Context, envelope string) (map[string]any, error)
}

func (s Secrets) enabled(orgUID string) bool {
	if orgUID == "" {
		return s.System != nil && s.System.Enabled()
	}

	return s.Org != nil && s.Org.Enabled()
}

// Seal seals a client secret. An empty orgUID is the provider of the server.
func (s Secrets) Seal(ctx context.Context, orgUID, secret string) (string, error) {
	values := map[string]any{secretKey: secret}

	if !s.enabled(orgUID) {
		return credentials.SealPlaintext(values)
	}

	var (
		sealed string
		err    error
	)

	if orgUID == "" {
		sealed, err = s.System.Seal(ctx, values)
	} else {
		sealed, err = s.Org.EncryptForOrg(ctx, orgUID, values)
	}

	if err != nil {
		return "", fmt.Errorf("seal the client secret: %w", err)
	}

	return sealed, nil
}

// Open opens a secret sealed by Seal.
func (s Secrets) Open(ctx context.Context, orgUID, sealed string) (string, error) {
	var (
		values map[string]any
		err    error
	)

	switch {
	case !credentials.RequiresKey(sealed):
		values, err = credentials.OpenPlaintext(sealed)
	case !s.enabled(orgUID):
		err = credentials.ErrEncryptionDisabled
	case orgUID == "":
		values, err = s.System.Open(ctx, sealed)
	default:
		values, err = s.Org.DecryptForOrg(ctx, orgUID, sealed)
	}

	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrSecretUnreadable, err)
	}

	secret, _ := values[secretKey].(string)
	if secret == "" {
		return "", ErrSecretUnreadable
	}

	return secret, nil
}
