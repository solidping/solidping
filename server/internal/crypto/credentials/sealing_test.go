package credentials_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
)

// newAgentKeypair returns a fresh (identity, recipient) age keypair for one
// simulated agent.
func newAgentKeypair(t *testing.T) (string, string) {
	t.Helper()

	id, rec, err := credentials.GenerateSealingKeypair()
	require.NoError(t, err)
	require.NotEmpty(t, id)
	require.NotEmpty(t, rec)

	return id, rec
}

func TestSealUnsealRoundTrip(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	id, rec := newAgentKeypair(t)

	secrets := map[string]any{"password": "hunter2", "token": "abc"}
	env, err := credentials.SealForRecipients([]string{rec}, secrets)
	r.NoError(err)
	r.True(credentials.IsSealedEnvelope(env))

	got, err := credentials.UnsealWithIdentity(id, env)
	r.NoError(err)
	r.Equal("hunter2", got["password"])
	r.Equal("abc", got["token"])
}

// TestSealMultiRecipient asserts every recipient (HA agents in a region) can
// independently unseal the same blob.
func TestSealMultiRecipient(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	id1, rec1 := newAgentKeypair(t)
	id2, rec2 := newAgentKeypair(t)
	id3, rec3 := newAgentKeypair(t)

	env, err := credentials.SealForRecipients([]string{rec1, rec2, rec3}, map[string]any{"k": "v"})
	r.NoError(err)

	for _, id := range []string{id1, id2, id3} {
		got, err := credentials.UnsealWithIdentity(id, env)
		r.NoError(err)
		r.Equal("v", got["k"])
	}
}

func TestSealRequiresRecipients(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	_, err := credentials.SealForRecipients(nil, map[string]any{"k": "v"})
	r.ErrorIs(err, credentials.ErrNoRecipients)
}

// TestUnsealWrongIdentityFails asserts an agent not among the recipients cannot
// decrypt (the "needs re-seal" / decrypt-failure job error path).
func TestUnsealWrongIdentityFails(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	_, rec := newAgentKeypair(t)
	otherID, _ := newAgentKeypair(t)

	env, err := credentials.SealForRecipients([]string{rec}, map[string]any{"k": "v"})
	r.NoError(err)

	_, err = credentials.UnsealWithIdentity(otherID, env)
	r.Error(err)
}

// TestSealedEnvelopeDistinctFromV1 asserts the sealed blob is recognizably
// distinct from the v1 symmetric envelope and that the symmetric decrypt path
// rejects it (the server cannot recover a sealed-only credential).
func TestSealedEnvelopeDistinctFromV1(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	_, rec := newAgentKeypair(t)

	env, err := credentials.SealForRecipients([]string{rec}, map[string]any{"k": "v"})
	r.NoError(err)

	// It is a sealed envelope, not a v1 symmetric one.
	r.True(credentials.IsSealedEnvelope(env))

	// A v1 symmetric envelope is not a sealed one.
	svc, err := credentials.NewService(newKey(t), newFakeStore())
	r.NoError(err)
	v1, err := svc.EncryptForOrg(t.Context(), "org-1", map[string]any{"k": "v"})
	r.NoError(err)
	r.False(credentials.IsSealedEnvelope(v1))

	// The symmetric decrypt path cannot open a sealed blob (unknown version).
	_, err = svc.DecryptForOrg(t.Context(), "org-1", env)
	r.Error(err)
}

func TestNeedsReseal(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	_, recA := newAgentKeypair(t)
	_, recB := newAgentKeypair(t)

	env, err := credentials.SealForRecipients([]string{recA}, map[string]any{"k": "v"})
	r.NoError(err)

	fpA := credentials.RecipientFingerprint(recA)
	fpB := credentials.RecipientFingerprint(recB)

	// Blob was sealed to A only.
	sealed, err := credentials.SealedRecipientFingerprints(env)
	r.NoError(err)
	r.Equal([]string{fpA}, sealed)

	// Active set == {A}: no re-seal.
	need, err := credentials.NeedsReseal(env, []string{fpA})
	r.NoError(err)
	r.False(need)

	// A new agent B joined: needs re-seal (B cannot decrypt the old blob).
	need, err = credentials.NeedsReseal(env, []string{fpA, fpB})
	r.NoError(err)
	r.True(need)

	// A was revoked (active set now {B} or empty): needs re-seal — the blob is
	// still decryptable by the revoked agent and unreadable by the active one.
	need, err = credentials.NeedsReseal(env, []string{fpB})
	r.NoError(err)
	r.True(need)

	need, err = credentials.NeedsReseal(env, nil)
	r.NoError(err)
	r.True(need)
}

// TestSealedParamRefs: the names recorded on a blob are readable without its
// key, and survive a re-wrap for new recipients (issue #1885).
func TestSealedParamRefs(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	identity, recipient := newAgentKeypair(t)
	secrets := map[string]any{"community": "${param:snmp}"}

	envelope, err := credentials.SealForRecipients([]string{recipient}, secrets)
	r.NoError(err)
	r.Empty(credentials.SealedParamRefs(envelope))

	marked, err := credentials.MarkSealedParamRefs(envelope, []string{"snmp", "a", "snmp"})
	r.NoError(err)
	r.Equal([]string{"a", "snmp"}, credentials.SealedParamRefs(marked))

	opened, err := credentials.UnsealWithIdentity(identity, marked)
	r.NoError(err)
	r.Equal(secrets, opened)

	var blob struct {
		CT string `json:"ct"`
	}
	r.NoError(json.Unmarshal([]byte(marked), &blob))

	kind, err := credentials.KeyKind(recipient)
	r.NoError(err)

	rewrapped, err := credentials.RewrapSealedEnvelope(marked, kind, []string{"f"}, blob.CT)
	r.NoError(err)
	r.Equal([]string{"a", "snmp"}, credentials.SealedParamRefs(rewrapped))

	cleared, err := credentials.MarkSealedParamRefs(marked, nil)
	r.NoError(err)
	r.NotContains(cleared, "paramRefs")

	_, err = credentials.MarkSealedParamRefs("not an envelope", []string{"a"})
	r.Error(err)
	r.Empty(credentials.SealedParamRefs("not an envelope"))
}
