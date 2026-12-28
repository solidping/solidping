package checkerdef_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/configregistry"
)

func TestLooksAtItsAgent(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		checkType checkerdef.CheckType
		config    map[string]any
		want      bool
	}{
		{"default docker socket", checkerdef.CheckTypeDocker, map[string]any{"container_name": "db"}, true},
		{
			"named docker socket", checkerdef.CheckTypeDocker,
			map[string]any{"container_name": "db", "host": "unix:///run/docker.sock"},
			true,
		},
		{
			"remote docker", checkerdef.CheckTypeDocker,
			map[string]any{"container_name": "db", "host": "tcp://nas.acme.com:2375"},
			false,
		},
		{
			"docker over local tcp", checkerdef.CheckTypeDocker,
			map[string]any{"container_name": "db", "host": "tcp://127.0.0.1:2375"},
			true,
		},
		{"host", checkerdef.CheckTypeHost, map[string]any{}, true},
		{"systemd", checkerdef.CheckTypeSystemd, map[string]any{"unit": "nginx.service"}, true},
		{
			"unix socket", checkerdef.CheckTypeHTTP,
			map[string]any{"url": "http://acme/health", "unix_socket": "/run/app.sock"},
			true,
		},
		{
			"own cluster", checkerdef.CheckTypeKubernetes,
			map[string]any{"inCluster": true, "namespace": "default", "kind": "deployment", "name": "web"},
			true,
		},
		{"localhost url", checkerdef.CheckTypeHTTP, map[string]any{"url": "http://LocalHost:8080/"}, true},
		{"ipv6 loopback url", checkerdef.CheckTypeHTTP, map[string]any{"url": "http://[::1]:8080/"}, true},
		{"loopback host", checkerdef.CheckTypeTCP, map[string]any{"host": "127.1.2.3", "port": 22}, true},
		{"ipv6 loopback host", checkerdef.CheckTypeTCP, map[string]any{"host": "::1", "port": 22}, true},
		{
			"one local broker", checkerdef.CheckTypeKafka,
			map[string]any{"brokers": []any{"kafka.acme.com:9092", "localhost:9092"}},
			true,
		},
		{"typed brokers", checkerdef.CheckTypeKafka, map[string]any{"brokers": []string{"127.0.0.1:9092"}}, true},
		{"remote brokers", checkerdef.CheckTypeKafka, map[string]any{"brokers": []string{"kafka.acme.com:9092"}}, false},
		{"broker url", checkerdef.CheckTypeKafka, map[string]any{"brokers": []string{"tcp://localhost:9092"}}, true},
		{"broken broker url", checkerdef.CheckTypeKafka, map[string]any{"brokers": []string{"tcp://%zz"}}, false},
		{"intranet", checkerdef.CheckTypeHTTP, map[string]any{"url": "https://intranet.acme.com"}, false},
		{"a name that starts alike", checkerdef.CheckTypeHTTP, map[string]any{"url": "https://localhost.acme.com"}, false},
		{
			"tunneled localhost", checkerdef.CheckTypeTCP,
			map[string]any{"host": "localhost", "port": 5432, "tunnelCheckUid": "0198c1c0-0000-7000-8000-000000000001"},
			false,
		},
		{"passive", checkerdef.CheckTypeHeartbeat, map[string]any{}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var cfg checkerdef.Config
			if parsed, ok := configregistry.ParseConfig(tt.checkType); ok && parsed.FromMap(tt.config) == nil {
				cfg = parsed
			}

			require.Equal(t, tt.want, checkerdef.LooksAtItsAgent(tt.checkType, cfg, tt.config))
		})
	}
}
