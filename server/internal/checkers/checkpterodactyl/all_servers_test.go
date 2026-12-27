package checkpterodactyl

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
)

// adminPanel is a panel that answers fixed bodies and records the queries of
// its listing.
type adminPanel struct {
	list    string
	account string
	mu      sync.Mutex
	queries []url.Values
}

const (
	emptyList = `{"object":"list","data":[],"meta":{"pagination":{"total":0,"current_page":1,"total_pages":1}}}`
	oneServer = `{"object":"list","data":[{"object":"server","attributes":{"identifier":"1a2b3c4d","uuid":"u1",` +
		`"name":"Lobby","is_installing":true}}],"meta":{"pagination":{"total":1,"current_page":1,"total_pages":1}}}`
	adminAccount = `{"object":"user","attributes":{"admin":true}}`
	userAccount  = `{"object":"user","attributes":{"admin":false}}`
)

func (p *adminPanel) start(t *testing.T) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := p.list

		if r.URL.Path == "/api/client/account" {
			body = p.account
		} else {
			p.mu.Lock()
			p.queries = append(p.queries, r.URL.Query())
			p.mu.Unlock()
		}

		if _, err := w.Write([]byte(body)); err != nil {
			t.Errorf("write the fake answer: %v", err)
		}
	}))
	t.Cleanup(srv.Close)

	return srv.URL
}

// An empty answer to "all the servers" is trusted only from an administrator:
// read as a listing, it would mean that every server was removed.
func TestAllServers(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		allServers bool
		panel      *adminPanel
		wantItems  int
		wantErr    error
	}{
		{"off sends no type", false, &adminPanel{list: emptyList, account: userAccount}, 0, nil},
		{"empty for a user", true, &adminPanel{list: emptyList, account: userAccount}, 0, ErrNotAdministrator},
		{"empty for an administrator", true, &adminPanel{list: emptyList, account: adminAccount}, 0, nil},
		{"servers for a role that is not admin", true, &adminPanel{list: oneServer, account: userAccount}, 1, nil},
		{"unreadable account", true, &adminPanel{list: emptyList, account: `{}`}, 0, ErrNotAPanel},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			cfg := &PterodactylConfig{URL: tc.panel.start(t), APIKey: testKey, AllServers: tc.allServers}

			findings, err := (&PterodactylChecker{}).Discover(t.Context(), cfg, "")
			result := runCheck(t, cfg)

			if tc.wantErr != nil {
				r.ErrorIs(err, tc.wantErr)
				r.Nil(findings)
				r.Equal(checkerdef.StatusDown, result.Status)
				r.NotEmpty(result.Output[checkerdef.OutputKeyError])
			} else {
				r.NoError(err)
				r.Len(findings.Items, tc.wantItems)
				r.True(findings.IncludesStopped)
				r.Equal(checkerdef.StatusUp, result.Status)
				r.Equal(tc.wantItems, result.Output[outputKeyServersTotal])
			}

			// The listing and the count of the check ask for the same servers.
			for _, query := range tc.panel.queries {
				if tc.allServers {
					r.Equal([]string{"admin-all"}, query["type"])
				} else {
					r.NotContains(query, "type")
				}
			}
		})
	}
}

// An older panel says a server installs without a status.
func TestInstallingWithoutStatus(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	panel := &adminPanel{list: oneServer, account: userAccount}

	findings, err := (&PterodactylChecker{}).Discover(t.Context(),
		&PterodactylConfig{URL: panel.start(t), APIKey: testKey}, "")
	r.NoError(err)
	r.Equal(statusInstalling, findings.Items[0].Facts[FactStatus])
}
