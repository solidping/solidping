package config

import (
	"github.com/dop251/goja"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// ValidateResultScript enforces the rules of the generic `resultScript` key
// (spec 2026-12-29-01) on the effective config: a type that takes one, a
// string within the size limit, and JavaScript that compiles. It lives here,
// next to the js check's own validation, because it needs the JS compiler.
func ValidateResultScript(checkType string, config map[string]any) error {
	raw, present := config[checkerdef.ResultScriptConfigKey]
	if !present || raw == nil {
		return nil
	}

	script, ok := raw.(string)
	if !ok {
		return checkerdef.NewConfigErrorf(checkerdef.ResultScriptConfigKey, "must be a string, got %T", raw)
	}

	// Empty clears it.
	if script == "" {
		return nil
	}

	if !checkerdef.SupportsResultScript(checkerdef.CheckType(checkType)) {
		return checkerdef.NewConfigErrorf(checkerdef.ResultScriptConfigKey,
			"check type %q cannot have a result script", checkType)
	}

	if len(script) > checkerdef.MaxResultScriptSize {
		return checkerdef.NewConfigErrorf(checkerdef.ResultScriptConfigKey,
			"must be at most %d bytes, got %d", checkerdef.MaxResultScriptSize, len(script))
	}

	wrapped := "(function() {\n" + script + "\n})()"
	if _, err := goja.Compile(checkerdef.ResultScriptConfigKey, wrapped, true); err != nil {
		return checkerdef.NewConfigError(checkerdef.ResultScriptConfigKey, "syntax error: "+err.Error())
	}

	return nil
}
