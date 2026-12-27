package checkhttp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

func TestAllDefaultSamplesValidate(t *testing.T) {
	t.Parallel()

	checker := &HTTPChecker{}

	for _, spec := range checker.GetSampleConfigs(nil) {
		t.Run(spec.Slug, func(t *testing.T) {
			t.Parallel()

			rt := require.New(t)

			cfg := &HTTPConfig{}
			rt.NoError(cfg.FromMap(spec.Config), "spec: %s", spec.Slug)

			specCopy := &checkerdef.CheckSpec{
				Name:   spec.Name,
				Slug:   spec.Slug,
				Period: spec.Period,
				Config: spec.Config,
			}
			rt.NoError(checker.Validate(specCopy), "spec: %s", spec.Slug)
		})
	}
}

// findDefacementSample returns the defacement sample as the picker serves it.
func findDefacementSample(t *testing.T) checkerdef.CheckSpec {
	t.Helper()

	for _, spec := range (&HTTPChecker{}).GetSampleConfigs(nil) {
		if spec.Slug == "http-website-defacement" {
			return spec
		}
	}

	require.FailNow(t, "the defacement sample is not in the default samples")

	return checkerdef.CheckSpec{}
}

func TestDefacementSample_Config(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	spec := findDefacementSample(t)

	r.Equal("Website defacement", spec.Name)
	r.Equal(5*time.Minute, spec.Period)

	cfg := &HTTPConfig{}
	r.NoError(cfg.FromMap(spec.Config))
	r.Equal("https://www.acme.com", cfg.URL)
	r.Equal([]string{"2XX"}, cfg.ExpectedStatusCodes)
	r.True(cfg.CaptureFailureResponse)

	r.NotNil(cfg.BodyAssertions)
	r.Equal(NodeTypeAnd, cfg.BodyAssertions.Type)

	phrases := make([]string, 0, len(cfg.BodyAssertions.Children))

	for _, leaf := range cfg.BodyAssertions.Children {
		r.Equal(NodeTypeAssertion, leaf.Type)
		r.Equal(opNotContains, leaf.Operator)
		r.True(leaf.IgnoreCase, "phrase: %s", leaf.Value)

		phrases = append(phrases, leaf.Value)
	}

	r.Equal([]string{
		"hacked by", "h4cked by", "hack3d by", "h4ck3d by", "defaced by", "pwned by", "0wned by", "own3d by",
		"greetz to", "you have been hacked", "site has been hacked", "hackeado por", "piraté par",
		"diretas oleh", "сайт взломан",
	}, phrases)
}

// TestDefacementSample_Execute runs the sample's own config, only re-pointed at
// a test server that always answers 200.
func TestDefacementSample_Execute(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		body       string
		wantPhrase string // the one assertion that must fail, "" for an up page
	}{
		{
			name: "normal page with words the list leaves out",
			body: "<h1>News</h1><p>The housing crisis. Ransomware exploited a flaw. A free palestine march.</p>",
		},
		{
			name:       "defaced page, mixed case",
			body:       "<h1>HaCkEd By acme</h1>",
			wantPhrase: "hacked by",
		},
		{
			name:       "defaced page, upper case outside ASCII",
			body:       "<h1>САЙТ ВЗЛОМАН</h1>",
			wantPhrase: "сайт взломан",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)

			cfg := &HTTPConfig{}
			r.NoError(cfg.FromMap(findDefacementSample(t).Config))
			cfg.URL = newTextBodyServer(t, tt.body).URL

			result, err := (&HTTPChecker{}).Execute(t.Context(), cfg)
			r.NoError(err)

			if tt.wantPhrase == "" {
				r.Equal(checkerdef.StatusUp, result.Status, "output: %v", result.Output)

				return
			}

			r.Equal(checkerdef.StatusDown, result.Status)
			r.Equal(errBodyAssertionFailed, result.Output[checkerdef.OutputKeyError])

			tree, ok := result.Output[outputKeyBodyAssertions].(AssertionResult)
			r.True(ok, "got %T", result.Output[outputKeyBodyAssertions])

			var failed []string

			for _, leaf := range tree.Children {
				if !leaf.Pass {
					failed = append(failed, leaf.Expected)
				}
			}

			r.Equal([]string{tt.wantPhrase}, failed)
		})
	}
}

func TestDefacementSample_NotSeededOnFirstBoot(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	seeds := checkerdef.SamplesToSeed(nil, (&HTTPChecker{}).GetSampleConfigs(nil))
	r.NotEmpty(seeds)

	for _, spec := range seeds {
		r.NotEqual("http-website-defacement", spec.Slug)
	}
}
