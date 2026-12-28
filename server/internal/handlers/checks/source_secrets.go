package checks

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/db/dbctx"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/discovery"
	"github.com/fclairamb/solidping/server/internal/teamaccess"
)

// ErrSourceSecretsSealed means a check suggested by discovery needs the
// secrets of the check that listed it, and those are sealed for the agents
// of a private location: the server cannot read them to copy them.
var ErrSourceSecretsSealed = errors.New("the source check's secrets are encrypted in the browser")

// InheritSourceSecrets fills the secret fields of checkType that config
// leaves empty with the values stored on the source check. Discovery uses it
// when it promotes a check its source listed: a server found on a
// Pterodactyl panel is watched with the panel check's API key, which the
// suggestion never carries.
//
// It copies nothing unless the source has the same type and sends its
// secrets to the same place: every target field of the type (the keys that
// decide where the secrets go, spec 2026-11-11-01) must be equal in config
// and in the source's config. A secret config already carries is kept.
func (s *Service) InheritSourceSecrets(
	ctx context.Context, orgUID, sourceUID, checkType string, config map[string]any,
) error {
	cfg, ok := s.parseConfigFor(ctx, orgUID, checkType)
	if !ok {
		return nil
	}

	missing := missingSecrets(credentials.SecretFieldsFor(cfg), config)
	if len(missing) == 0 {
		return nil
	}

	source, err := s.db.GetCheck(ctx, orgUID, sourceUID)
	if err != nil || source == nil || source.Type != checkType {
		return nil //nolint:nilerr // no source, or another type: nothing to inherit
	}

	if !sameTarget(credentials.TargetFieldsFor(cfg), config, source.Config) {
		return nil
	}

	if source.ConfigPrivate == nil || *source.ConfigPrivate == "" {
		if hasSealedSecrets(source.ConfigPrivateKeys) {
			return ErrSourceSecretsSealed
		}

		return nil
	}

	stored, err := s.loadDecryptedConfig(ctx, source)
	if err != nil {
		return fmt.Errorf("read the source check's secrets: %w", err)
	}

	for _, key := range missing {
		if value, present := stored[key]; present {
			config[key] = value
		}
	}

	return nil
}

// missingSecrets lists the secret fields config leaves empty.
func missingSecrets(secrets []string, config map[string]any) []string {
	missing := make([]string, 0, len(secrets))

	for _, key := range secrets {
		if value, present := config[key]; !present || value == nil || value == "" {
			missing = append(missing, key)
		}
	}

	return missing
}

// sameTarget reports whether two configs send their secrets to the same place.
func sameTarget(targets []string, config, sourceConfig map[string]any) bool {
	for _, key := range targets {
		if !reflect.DeepEqual(config[key], sourceConfig[key]) {
			return false
		}
	}

	return true
}

// hasSealedSecrets reports whether a check without a server-side envelope
// still holds secrets: then they are sealed for the agents.
func hasSealedSecrets(keys *string) bool {
	return keys != nil && *keys != "" && *keys != "[]"
}

// reasonSecretShared is the reason of the change a check gets when the secret it
// took from its source changed there. The history of a check holds no secret, so
// a new one alone writes no version.
const reasonSecretShared = "discovery: secret changed on its source"

// secretChange is one secret field that changed on a source check.
type secretChange struct {
	previous any
	next     any
}

// shareChangedSecrets gives the checks discovery created from a source the
// secrets that just changed on it (spec 2026-12-27-01): InheritSourceSecrets
// copied the previous ones at creation. It follows the same rule, a secret never
// goes to another target, and replaces only the value the source had before: a
// person set any other one.
//
// The source is saved: a failure is logged, never returned. Nothing logged here
// carries an error text, which can quote the config of a check.
func (s *Service) shareChangedSecrets(ctx context.Context, before, after *models.Check) {
	meta := checkerdef.GetCheckTypeMeta(checkerdef.CheckType(after.Type))
	if meta == nil || !meta.SupportsAutoCreate || !secretsReadable(before) || !secretsReadable(after) {
		return
	}

	cfg, ok := s.parseConfigFor(ctx, after.OrganizationUID, after.Type)
	targets := credentials.TargetFieldsFor(cfg)

	if !ok || !sameTarget(targets, before.Config, after.Config) {
		return
	}

	changes, err := s.changedSecrets(ctx, credentials.SecretFieldsFor(cfg), before, after)
	if err != nil {
		slog.WarnContext(ctx, "Failed to read the secrets of a source check", "check_uid", after.UID)

		return
	}

	if len(changes) == 0 {
		return
	}

	// The source already holds the new secret, so saving it again would find
	// nothing to share: a caller that goes away does not stop this halfway. It
	// is a system change, whatever groups the caller may edit.
	ctx = teamaccess.WithScope(context.WithoutCancel(ctx), teamaccess.Full())

	uids, err := discovery.AutomaticCheckUIDs(ctx, s.db.DB(), after.UID)
	if err != nil {
		slog.WarnContext(ctx, "Failed to load the checks created from a source", "check_uid", after.UID)

		return
	}

	for _, uid := range uids {
		if shareErr := s.shareSecretsWith(ctx, after, uid, targets, changes); shareErr != nil {
			slog.WarnContext(ctx, "Failed to give a changed secret to a check created by discovery",
				"check_uid", uid, "source_check_uid", after.UID)
		}
	}
}

// changedSecrets returns the secret fields that hold another value after a
// save. A secret that was removed is not one: there is nothing to give.
func (s *Service) changedSecrets(
	ctx context.Context, secrets []string, before, after *models.Check,
) (map[string]*secretChange, error) {
	previous, err := s.loadDecryptedConfig(ctx, before)
	if err != nil {
		return nil, err
	}

	next, err := s.loadDecryptedConfig(ctx, after)
	if err != nil {
		return nil, err
	}

	changes := map[string]*secretChange{}

	for _, key := range secrets {
		if hasSecretValue(next[key]) && !reflect.DeepEqual(previous[key], next[key]) {
			changes[key] = &secretChange{previous: previous[key], next: next[key]}
		}
	}

	return changes, nil
}

// shareSecretsWith updates one check created from source with the changed
// secrets it still shares. A check it must not touch is left alone, without an
// error.
func (s *Service) shareSecretsWith(
	ctx context.Context, source *models.Check, checkUID string, targets []string, changes map[string]*secretChange,
) error {
	check, err := s.db.GetCheck(ctx, source.OrganizationUID, checkUID)
	if err != nil {
		return fmt.Errorf("load the check: %w", err)
	}

	if check.Type != source.Type || !sameTarget(targets, check.Config, source.Config) || !secretsReadable(check) {
		return nil
	}

	labels, err := s.storedLabelMap(ctx, check.UID)
	if err != nil {
		return err
	}

	if _, managed := labels[ManagedLabelKey]; managed {
		return nil
	}

	stored, err := s.loadDecryptedConfig(ctx, check)
	if err != nil {
		return err
	}

	patch := make(map[string]any, len(check.Config)+len(changes))
	for key, value := range check.Config {
		patch[key] = value
	}

	shared := false

	for key, change := range changes {
		if reflect.DeepEqual(stored[key], change.previous) {
			patch[key] = change.next
			shared = true
		}
	}

	if !shared {
		return nil
	}

	org, err := s.db.GetOrganization(ctx, check.OrganizationUID)
	if err != nil {
		return fmt.Errorf("load the organization: %w", err)
	}

	ctx = WithDiscoverySystem(dbctx.WithChange(ctx, &dbctx.ChangeSource{
		Origin: string(models.CheckVersionOriginSystem),
		Reason: reasonSecretShared,
	}))

	_, err = s.UpdateCheck(ctx, org.Slug, check.UID, &UpdateCheckRequest{Config: &patch})

	return err
}

// secretsReadable reports whether the server can read the secrets of a check:
// none are sealed for the agents only.
func secretsReadable(check *models.Check) bool {
	return (check.ConfigPrivate != nil && *check.ConfigPrivate != "") || !hasSealedSecrets(check.ConfigPrivateKeys)
}
