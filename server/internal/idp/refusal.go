package idp

import (
	"context"
	"crypto/rand"
	"log/slog"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

// Why somebody the provider signed in is refused, whatever the connection.
const (
	// ReasonEmailMissing: the provider sends no address.
	ReasonEmailMissing Reason = "EMAIL_MISSING"
	// ReasonEmailNotVerified: it does not say that the address is verified.
	ReasonEmailNotVerified Reason = "EMAIL_NOT_VERIFIED"
	// ReasonInternal: the server failed, and its log says why.
	ReasonInternal Reason = "INTERNAL"
)

const (
	referenceAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	referenceLen      = 8
)

// Refusal is a refused sign-in. Detail is for whoever manages the connection.
type Refusal struct {
	Reason        Reason
	Detail, Email string
	Cause         error
}

// RefusalStore keeps the refused sign-ins.
type RefusalStore interface {
	AddSSORefusal(ctx context.Context, refusal *models.SSORefusal) error
}

// Record keeps the refusal for whoever manages the connection, and returns the
// reference to give to the person.
func (r *Refusal) Record(ctx context.Context, store RefusalStore, connection *models.SSOConnection) string {
	reference := newReference()

	slog.WarnContext(ctx, "Single sign-on refused", "connectionUID", connection.UID,
		"orgUID", connection.OrgUID(), "reason", string(r.Reason), "detail", r.Detail,
		"reference", reference, "error", r.Cause)

	record := models.NewSSORefusal(connection.UID, reference, string(r.Reason), r.Email, r.Detail)
	if err := store.AddSSORefusal(ctx, record); err != nil {
		slog.WarnContext(ctx, "Failed to record a refused sign-in", "connectionUID", connection.UID, "error", err)
	}

	return reference
}

func newReference() string {
	raw := make([]byte, referenceLen)
	_, _ = rand.Read(raw) // crypto/rand.Read never fails

	for i := range raw {
		raw[i] = referenceAlphabet[int(raw[i])%len(referenceAlphabet)]
	}

	return string(raw[:referenceLen/2]) + "-" + string(raw[referenceLen/2:])
}
