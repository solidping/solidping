package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/checkreputation/config"
)

func spec(values map[string]any) *checkerdef.CheckSpec {
	full := map[string]any{"url": "https://acme.com/", "apiKey": "k"}
	for key, value := range values {
		if value == nil {
			delete(full, key)

			continue
		}

		full[key] = value
	}

	return &checkerdef.CheckSpec{Config: full}
}

func TestValidateSpec(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		values map[string]any
		field  string
	}{
		{name: "defaults"},
		{name: "bare host", values: map[string]any{"url": "acme.com"}},
		{name: "public ip", values: map[string]any{"url": "https://93.184.216.34/"}},
		{name: "public ipv6", values: map[string]any{"url": "https://[2606:4700::1111]/"}},
		{name: "virustotal", values: map[string]any{"provider": "virustotal", "minDetections": float64(20)}},
		{name: "int detections", values: map[string]any{"minDetections": 1}},
		{name: "param key", values: map[string]any{"apiKey": "${param:vt}"}},
		{name: "env key", values: map[string]any{"apiKey": "${env:VT_KEY}"}},
		{name: "max timeout", values: map[string]any{"timeout": "30s"}},
		{name: "no url", values: map[string]any{"url": nil}, field: "url"},
		{name: "url not a string", values: map[string]any{"url": 3}, field: "url"},
		{name: "ftp", values: map[string]any{"url": "ftp://acme.com/"}, field: "url"},
		{name: "unparsable", values: map[string]any{"url": "https://[acme"}, field: "url"},
		{name: "no host", values: map[string]any{"url": "https:///x"}, field: "url"},
		{name: "credentials", values: map[string]any{"url": "https://u:p@acme.com/"}, field: "url"},
		{name: "bare credentials", values: map[string]any{"url": "u:p@acme.com"}, field: "url"},
		{name: "param in url", values: map[string]any{"url": "https://acme.com/?k=${param:x}"}, field: "url"},
		{name: "param url", values: map[string]any{"url": "${param:x}"}, field: "url"},
		{name: "loopback", values: map[string]any{"url": "127.0.0.1"}, field: "url"},
		{name: "private", values: map[string]any{"url": "http://192.168.1.10/"}, field: "url"},
		{name: "mapped private", values: map[string]any{"url": "http://[::ffff:10.0.0.1]/"}, field: "url"},
		{name: "link local", values: map[string]any{"url": "http://169.254.169.254/"}, field: "url"},
		{name: "ipv6 loopback", values: map[string]any{"url": "http://[::1]/"}, field: "url"},
		{name: "unspecified", values: map[string]any{"url": "http://0.0.0.0/"}, field: "url"},
		{name: "localhost", values: map[string]any{"url": "localhost"}, field: "url"},
		{name: "localhost dot", values: map[string]any{"url": "http://localhost./"}, field: "url"},
		{name: "dotless", values: map[string]any{"url": "http://nas/"}, field: "url"},
		{name: "unknown provider", values: map[string]any{"provider": "yandex"}, field: "provider"},
		{name: "no key", values: map[string]any{"apiKey": nil}, field: "apiKey"},
		{name: "key not a string", values: map[string]any{"apiKey": 1}, field: "apiKey"},
		{name: "detections high", values: map[string]any{"minDetections": 21}, field: "minDetections"},
		{name: "detections negative", values: map[string]any{"minDetections": -1}, field: "minDetections"},
		{name: "detections fraction", values: map[string]any{"minDetections": 1.5}, field: "minDetections"},
		{name: "detections string", values: map[string]any{"minDetections": "2"}, field: "minDetections"},
		{name: "timeout long", values: map[string]any{"timeout": "31s"}, field: "timeout"},
		{name: "timeout negative", values: map[string]any{"timeout": "-1s"}, field: "timeout"},
		{name: "timeout bad", values: map[string]any{"timeout": "soon"}, field: "timeout"},
		{name: "timeout number", values: map[string]any{"timeout": 3}, field: "timeout"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			err := config.ValidateSpec(spec(tc.values))

			if tc.field == "" {
				r.NoError(err)

				return
			}

			var configErr *checkerdef.ConfigError
			r.ErrorAs(err, &configErr)
			r.Equal(tc.field, configErr.Parameter)
			r.NotEmpty(configErr.Message)
		})
	}
}

func TestNameAndSlug(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	s := spec(map[string]any{"url": "www.acme.com"})
	r.NoError(config.ValidateSpec(s))
	r.Equal("www.acme.com reputation", s.Name)
	r.Equal("reputation-www-acme-com", s.Slug)

	long := spec(map[string]any{"url": strings.Repeat("a", 60) + ".com"})
	r.NoError(config.ValidateSpec(long))
	r.LessOrEqual(len(long.Slug), 50)

	named := &checkerdef.CheckSpec{Name: "n", Slug: "s", Config: spec(nil).Config}
	r.NoError(config.ValidateSpec(named))
	r.Equal("n", named.Name)
	r.Equal("s", named.Slug)
}

func TestDefaultsAndRoundTrip(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	cfg := &config.ReputationConfig{}
	r.NoError(cfg.FromMap(map[string]any{"url": "acme.com", "apiKey": "k"}))
	r.Equal("https://acme.com/", cfg.URL)
	r.Equal(config.ProviderGoogleWebRisk, cfg.EffectiveProvider())
	r.Equal(2, cfg.EffectiveMinDetections())
	r.Equal(10*time.Second, cfg.ResolveTimeout())
	r.Equal("acme.com", cfg.Host())
	r.Equal(map[string]any{"url": "https://acme.com/", "apiKey": "k"}, cfg.GetConfig())
	r.Equal([]string{"apiKey"}, cfg.SecretFields())
	r.Equal([]string{"provider"}, cfg.TargetFields())
	r.Empty((&config.ReputationConfig{URL: "http://[x"}).Host())

	full := map[string]any{
		"url": "https://acme.com/a", "apiKey": "k", "provider": "virustotal",
		"minDetections": 3, "timeout": "5s",
	}
	other := &config.ReputationConfig{}
	r.NoError(other.FromMap(full))
	r.Equal(full, other.GetConfig())
	r.Equal(3, other.EffectiveMinDetections())
	r.Equal(5*time.Second, other.ResolveTimeout())
}

func TestNormalize(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	cfg := &config.ReputationConfig{}

	in := map[string]any{"url": "acme.com/blog", "apiKey": "k"}
	out, err := cfg.NormalizeConfig(in)
	r.NoError(err)
	r.Equal("https://acme.com/blog", out["url"])
	r.Equal("acme.com/blog", in["url"], "the input is not mutated")

	again, err := cfg.NormalizeConfig(out)
	r.NoError(err)
	r.Equal(out, again)

	same, err := cfg.NormalizeConfig(map[string]any{"apiKey": "k"})
	r.NoError(err)
	r.Equal(map[string]any{"apiKey": "k"}, same)
	r.Empty(config.NormalizeURL("  "))
}
