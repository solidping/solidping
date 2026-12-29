package config

import (
	"github.com/dop251/goja"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// ValidateResultScript enforces the rules of the generic `resultScript` key
// (spec 2026-12-29-01) on the effective config: a type that takes one, a
// string within the size limit, no JSONPath assertions beside it, and
// JavaScript that compiles. It lives here,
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

	for _, key := range jsonPathAssertionKeys() {
		if !isEmptyValue(config[key]) {
			return checkerdef.NewConfigError(checkerdef.ResultScriptConfigKey,
				"a check has either JSONPath assertions or a result script, not both: "+
					"remove the assertions, or move them into the script")
		}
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

// jsonPathAssertionKeys are the config keys of the JSONPath assertions, in the
// two spellings the http check reads.
func jsonPathAssertionKeys() []string {
	return []string{"jsonPathAssertions", "json_path_assertions"}
}

// isEmptyValue reports whether a config value is absent, null or an empty object.
func isEmptyValue(value any) bool {
	if value == nil {
		return true
	}

	object, ok := value.(map[string]any)

	return ok && len(object) == 0
}
