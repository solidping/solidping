package idp

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/miekg/dns"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db/models"
)

var errTestDNS = errors.New("dns is down")

func TestRecordNames(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	r.Equal("_solidping-challenge.eu.acme.co.uk", RecordName("eu.acme.co.uk"))
	r.Equal("_solidping-challenge.eu", RecordHost("eu.acme.co.uk"))
	r.Equal("_solidping-challenge", RecordHost("acme.com"))
}

func TestIsPublicSuffix(t *testing.T) {
	t.Parallel()

	for domain, want := range map[string]bool{
		"co.uk": true, "github.io": true, "com": true, "acme.com": false, "acme.github.io": false, "acme.local": false,
	} {
		require.Equal(t, want, IsPublicSuffix(domain), domain)
	}
}

// fakeResolver answers from maps: zone → servers, server → values.
func fakeResolver(zones map[string][]string, answers map[string][]string, usual []string, usualErr error) *Resolver {
	return &Resolver{
		LookupNS: func(_ context.Context, zone string) ([]string, error) {
			if servers, ok := zones[zone]; ok {
				return servers, nil
			}

			return nil, errTestDNS
		},
		AskServer: func(_ context.Context, server, _ string) ([]string, error) {
			if values, ok := answers[server]; ok {
				return values, nil
			}

			return nil, errTestDNS
		},
		LookupTXT: func(context.Context, string) ([]string, error) { return usual, usualErr },
	}
}

func TestLookup(t *testing.T) {
	t.Parallel()

	zones := map[string][]string{"acme.com": {"ns1", "ns2"}}
	notFound := &net.DNSError{IsNotFound: true}

	for name, test := range map[string]struct {
		resolver *Resolver
		domain   string
		want     []string
		err      error
	}{
		"the zone answers": {
			fakeResolver(zones, map[string][]string{"ns1": {` "token" `}}, []string{"old"}, nil),
			"acme.com",
			[]string{"token"},
			nil,
		},
		"the zone above answers": {
			fakeResolver(zones, map[string][]string{"ns1": {"token"}}, nil, notFound), "eu.acme.com", []string{"token"}, nil,
		},
		"the second server answers": {
			fakeResolver(zones, map[string][]string{"ns2": {"token"}}, nil, notFound), "acme.com", []string{"token"}, nil,
		},
		"the zone has no record, whatever a cache says": {
			fakeResolver(zones, map[string][]string{"ns1": nil}, []string{"token"}, nil), "acme.com", []string{}, nil,
		},
		"the servers cannot be reached": {
			fakeResolver(zones, nil, []string{"token"}, nil), "acme.com", []string{"token"}, nil,
		},
		"no record at all": {fakeResolver(nil, nil, nil, notFound), "acme.com", nil, nil},
		"no answer":        {fakeResolver(nil, nil, nil, errTestDNS), "acme.com", nil, errTestDNS},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			values, err := test.resolver.Lookup(t.Context(), test.domain)
			r.ErrorIs(err, test.err)
			r.Equal(test.want, values)
		})
	}
}

func TestCompare(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	r.Equal(models.OrgDomainFound, Compare([]string{"other", "token"}, nil, "token"))
	r.Equal(models.OrgDomainMismatch, Compare([]string{"other"}, nil, "token"))
	r.Equal(models.OrgDomainMissing, Compare(nil, nil, "token"))
	r.Equal(models.OrgDomainError, Compare(nil, errTestDNS, "token"))
}

func TestTXTValues(t *testing.T) {
	t.Parallel()

	record := func(text string) dns.RR {
		parsed, err := dns.NewRR(text)
		require.NoError(t, err)

		return parsed
	}

	answer := func(authoritative bool, rcode int, answers, authority []dns.RR) *dns.Msg {
		msg := &dns.Msg{Answer: answers, Ns: authority}
		msg.Authoritative, msg.Rcode = authoritative, rcode

		return msg
	}

	split := []dns.RR{record(`a.acme.com. 60 IN TXT "tok" "en"`)}
	alias := []dns.RR{record("a.acme.com. 60 IN CNAME b.acme.com.")}
	referral := []dns.RR{record("a.acme.com. 60 IN NS ns.acme.com.")}

	for name, test := range map[string]struct {
		msg    *dns.Msg
		want   []string
		usable bool
	}{
		"a value in two strings":    {answer(true, dns.RcodeSuccess, split, nil), []string{"token"}, true},
		"no record":                 {answer(true, dns.RcodeNameError, nil, nil), nil, true},
		"an alias":                  {answer(true, dns.RcodeSuccess, alias, nil), nil, false},
		"a referral":                {answer(true, dns.RcodeSuccess, nil, referral), nil, false},
		"an answer from a cache":    {answer(false, dns.RcodeSuccess, split, nil), nil, false},
		"a server that has a fault": {answer(true, dns.RcodeServerFailure, nil, nil), nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			values, err := txtValues(test.msg)
			r.Equal(test.usable, err == nil)
			r.Equal(test.want, values)
		})
	}
}

func TestShownValues(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	shown := ShownValues([]string{strings.Repeat("é", 300), "b", "c", "d", "e", "f"})
	r.Len(shown, maxValuesShown)
	r.Len([]rune(shown[0]), maxValueLen+1)
}
