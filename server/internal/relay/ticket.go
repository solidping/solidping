package relay

import (
	"context"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/fclairamb/solidping/server/internal/signingkeys"
)

const (
	// ticketTTL is how long a ticket opens a connection: it is used at once.
	ticketTTL = time.Minute
	// ticketKeyInfo derives the key of the tickets, so that no other token
	// signed with the same key ring is one.
	ticketKeyInfo = "solidping-relay-ticket"
	ticketKeyLen  = 32
)

// ErrBadTicket is a ticket that is missing, forged or expired.
var ErrBadTicket = errors.New("invalid relay ticket")

// Ticket lets a worker use the relay of one agent, for one check.
type Ticket struct {
	jwt.RegisteredClaims

	OrgUID   string `json:"org"`
	AgentUID string `json:"agent"`
	CheckUID string `json:"check"`
}

// Tickets signs and verifies the tickets, with the keys every server and worker
// of the installation shares.
type Tickets struct {
	// Keys is read at each use: the server installs its key ring after its
	// services.
	Keys func() signingkeys.Source
}

func ticketKey(key signingkeys.Key) ([]byte, error) {
	derived, err := hkdf.Key(sha256.New, key.Secret, nil, ticketKeyInfo, ticketKeyLen)
	if err != nil {
		return nil, fmt.Errorf("derive the relay ticket key: %w", err)
	}

	return derived, nil
}

// Sign makes a ticket.
func (t Tickets) Sign(ctx context.Context, orgUID, agentUID, checkUID string) (string, error) {
	ringKey, err := t.Keys().Active(ctx)
	if err != nil {
		return "", fmt.Errorf("signing key: %w", err)
	}

	key, err := ticketKey(ringKey)
	if err != nil {
		return "", err
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, &Ticket{
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(ticketTTL))},
		OrgUID:           orgUID, AgentUID: agentUID, CheckUID: checkUID,
	})
	token.Header["kid"] = ringKey.KID

	signed, err := token.SignedString(key)
	if err != nil {
		return "", fmt.Errorf("sign the relay ticket: %w", err)
	}

	return signed, nil
}

// Verify opens a ticket.
func (t Tickets) Verify(ctx context.Context, signed string) (*Ticket, error) {
	ticket := &Ticket{}

	_, err := jwt.ParseWithClaims(signed, ticket, func(token *jwt.Token) (any, error) {
		kid, _ := token.Header["kid"].(string)

		ringKey, err := t.Keys().Lookup(ctx, kid)
		if err != nil {
			return nil, err
		}

		return ticketKey(ringKey)
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBadTicket, err)
	}

	return ticket, nil
}
