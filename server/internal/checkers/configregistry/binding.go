package configregistry

import (
	"errors"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/crypto/credentials"
	"github.com/fclairamb/solidping/server/internal/secretref"
)

// BindingCheckFor describes the job a sealed plaintext is about to be used
// for: its type, public config, target and secret fields (specs 2026-11-11-01
// and 2026-11-11-02). A type unknown to this process has no secret field
// list: only keys absent from its public config are then allowed.
func BindingCheckFor(checkType string, config map[string]any) credentials.BindingCheck {
	check := credentials.BindingCheck{Type: checkType, Config: config}

	cfg, known := ParseConfig(checkerdef.CheckType(checkType))
	if known {
		check.TargetFields = credentials.TargetFieldsFor(cfg)
		check.SecretFields = append([]string{}, credentials.SecretFieldsFor(cfg)...)
	} else {
		check.TargetFields = credentials.TargetFieldsFor(nil)
	}

	return check
}

// ErrParamInSealedTarget refuses a `${param:…}` reference in the target of a
// check whose sealed secrets are bound to it (issue #1885): the parameter can
// change after the secrets were sealed, and with it the host they are sent to.
var ErrParamInSealedTarget = errors.New(
	"a ${param:…} reference cannot be used in the target (URL, host, port, database) " +
		"of a check with secrets encrypted for its agents: write the target itself")

// TargetHasParamRef reports whether a target field of a public config holds a
// `${param:…}` reference.
func TargetHasParamRef(targetFields []string, config map[string]any) bool {
	target := credentials.CanonicalTarget(targetFields, config)

	return len(secretref.ParamNames(map[string]any{"target": target})) > 0
}
