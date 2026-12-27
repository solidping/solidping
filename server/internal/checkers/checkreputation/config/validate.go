package config

import (
	"strings"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// ValidateSpec runs every offline rule and fills the default name and slug.
func ValidateSpec(spec *checkerdef.CheckSpec) error {
	cfg := &ReputationConfig{}
	if err := cfg.FromMap(spec.Config); err != nil {
		return err
	}

	if err := cfg.Validate(); err != nil {
		return err
	}

	host := cfg.Host()

	if spec.Name == "" {
		spec.Name = host + " reputation"
	}

	if spec.Slug == "" {
		spec.Slug = defaultSlug(host)
	}

	return nil
}

// defaultSlug is `reputation-<host>`, at most 50 characters.
func defaultSlug(host string) string {
	slug := strings.ToLower("reputation-" + host)
	slug = strings.NewReplacer(".", "-", ":", "-", "_", "-").Replace(slug)

	const maxSlugLen = 50
	if len(slug) > maxSlugLen {
		slug = slug[:maxSlugLen]
	}

	return strings.TrimRight(slug, "-")
}
