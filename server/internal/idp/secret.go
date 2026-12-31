package idp

import (
	"context"
	"errors"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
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

// storedSecret is one client secret in the database.
type storedSecret struct {
	uid, orgUID, column, value string
}

// storedSecrets lists the client secrets of every connection, in use or being
// prepared.
func storedSecrets(ctx context.Context, store db.Service) ([]*storedSecret, error) {
	var connections []*models.SSOConnection

	if err := store.DB().NewSelect().Model(&connections).
		Column("uid", "organization_uid", "client_secret", "draft_client_secret").
		Order("uid").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list the client secrets: %w", err)
	}

	secrets := make([]*storedSecret, 0, len(connections))

	for _, connection := range connections {
		for column, value := range map[string]*string{
			"client_secret": connection.ClientSecret, "draft_client_secret": connection.DraftClientSecret,
		} {
			if value != nil && *value != "" {
				secrets = append(secrets, &storedSecret{connection.UID, connection.OrgUID(), column, *value})
			}
		}
	}

	return secrets, nil
}

// CountSecrets tells how many client secrets are stored in clear, then how many
// are sealed.
func CountSecrets(ctx context.Context, store db.Service) (int, int, error) {
	secrets, err := storedSecrets(ctx, store)
	if err != nil {
		return 0, 0, err
	}

	sealed := 0

	for _, secret := range secrets {
		if credentials.RequiresKey(secret.value) {
			sealed++
		}
	}

	return len(secrets) - sealed, sealed, nil
}

// SealStored seals the client secrets that were stored before the server had a
// master key. The secrets do not change. It returns how many it sealed, or would
// seal with dryRun.
func (s Secrets) SealStored(ctx context.Context, store db.Service, dryRun bool) (int, error) {
	secrets, err := storedSecrets(ctx, store)
	if err != nil {
		return 0, err
	}

	count := 0

	for _, secret := range secrets {
		if credentials.RequiresKey(secret.value) || !s.enabled(secret.orgUID) {
			continue
		}

		count++

		if dryRun {
			continue
		}

		value, err := s.Open(ctx, secret.orgUID, secret.value)
		if err != nil {
			return count, err
		}

		sealed, err := s.Seal(ctx, secret.orgUID, value)
		if err != nil {
			return count, err
		}

		// Nothing to do when somebody saved another secret in the meantime.
		if _, err := store.DB().NewUpdate().Model((*models.SSOConnection)(nil)).
			Set("? = ?", bun.Ident(secret.column), sealed).
			Where("uid = ?", secret.uid).Where("? = ?", bun.Ident(secret.column), secret.value).
			Exec(ctx); err != nil {
			return count, fmt.Errorf("store the sealed client secret: %w", err)
		}
	}

	return count, nil
}
