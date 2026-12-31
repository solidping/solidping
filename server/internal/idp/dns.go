// Package idp holds what the OpenID Connect providers need outside their HTTP
// side (spec 2026-12-31-01): the DNS proof that a mail domain belongs to an
// organization, the sealed client secret, and the daily upkeep. The API and the
// sign-in are internal/handlers/sso.
package idp

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/publicsuffix"

	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/egress"
)

const (
	// recordLabel is the label of the TXT record, under the domain it proves.
	recordLabel = "_solidping-challenge"

	lookupTimeout = 10 * time.Second
	serverTimeout = 2 * time.Second
	// maxServersAsked bounds the name servers of a zone asked in one lookup.
	maxServersAsked = 3

	// maxValuesShown and maxValueLen bound what is shown of a record: anybody
	// can put anything there.
	maxValuesShown = 5
	maxValueLen    = 255
)

// errNoAnswer means that no name server of the zone gave a usable answer.
var errNoAnswer = errors.New("no usable answer from the name servers of the zone")

// RecordName is the full name of the TXT record of a domain.
func RecordName(domain string) string {
	return recordLabel + "." + domain
}

// RecordHost is the name of the record relative to its zone, which is what
// most DNS panels ask for. The zone is assumed to be the registrable domain.
func RecordHost(domain string) string {
	zone, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		zone = domain
	}

	return strings.TrimSuffix(RecordName(domain), "."+zone)
}

// IsPublicSuffix reports whether anybody can register a name under the domain:
// co.uk, but also github.io.
func IsPublicSuffix(domain string) bool {
	suffix, _ := publicsuffix.PublicSuffix(domain)

	return suffix == domain
}

// Resolver looks a TXT record up. The functions are fields so that a test can
// run without DNS.
type Resolver struct {
	// LookupNS returns the name servers of a zone, an error for a name that is not one.
	LookupNS func(ctx context.Context, zone string) ([]string, error)
	// AskServer asks one name server. A nil slice without an error means that
	// the name has no TXT record.
	AskServer func(ctx context.Context, server, name string) ([]string, error)
	// LookupTXT asks the usual resolver.
	LookupTXT func(ctx context.Context, name string) ([]string, error)
}

// NewResolver builds a resolver whose direct requests go through the egress
// policy: the owner of the zone chooses the addresses of its name servers.
func NewResolver(guard *egress.Guard) *Resolver {
	system := &net.Resolver{}

	return &Resolver{
		LookupNS: func(ctx context.Context, zone string) ([]string, error) {
			records, err := system.LookupNS(ctx, zone)
			names := make([]string, 0, len(records))

			for _, record := range records {
				names = append(names, record.Host)
			}

			if len(names) == 0 && err == nil {
				err = errNoAnswer
			}

			return names, err
		},
		AskServer: func(ctx context.Context, server, name string) ([]string, error) {
			return askServer(ctx, guard, server, name)
		},
		LookupTXT: system.LookupTXT,
	}
}

func askServer(ctx context.Context, guard *egress.Guard, server, name string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, serverTimeout)
	defer cancel()

	address, err := guard.ResolveOne(ctx, strings.TrimSuffix(server, "."))
	if err != nil {
		return nil, err
	}

	msg := new(dns.Msg)
	msg.SetQuestion(dns.Fqdn(name), dns.TypeTXT)

	target := net.JoinHostPort(address.String(), "53")

	answer, _, err := new(dns.Client).ExchangeContext(ctx, msg, target)
	if err == nil && answer.Truncated {
		answer, _, err = (&dns.Client{Net: "tcp"}).ExchangeContext(ctx, msg, target)
	}

	if err != nil {
		return nil, err
	}

	return txtValues(answer)
}

// txtValues reads an authoritative answer. An alias is not followed here: the
// usual resolver does it.
func txtValues(answer *dns.Msg) ([]string, error) {
	if !answer.Authoritative || (answer.Rcode != dns.RcodeSuccess && answer.Rcode != dns.RcodeNameError) {
		return nil, errNoAnswer
	}

	var values []string

	for _, record := range answer.Answer {
		txt, ok := record.(*dns.TXT)
		if !ok {
			return nil, errNoAnswer
		}

		values = append(values, strings.Join(txt.Txt, ""))
	}

	// A referral: the record is in a zone below this one.
	if len(values) == 0 {
		for _, record := range answer.Ns {
			if _, ok := record.(*dns.NS); ok {
				return nil, errNoAnswer
			}
		}
	}

	return values, nil
}

// Lookup returns the values of the TXT record of a domain, none when there is
// no record. It asks the name servers of the zone first: the usual resolver
// remembers for a while that the record did not exist.
func (r *Resolver) Lookup(ctx context.Context, domain string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()

	name := RecordName(domain)

	if values, err := r.askZone(ctx, domain, name); err == nil {
		return cleanValues(values), nil
	}

	values, err := r.LookupTXT(ctx, name)

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	return cleanValues(values), nil
}

func (r *Resolver) askZone(ctx context.Context, domain, name string) ([]string, error) {
	for zone := domain; strings.Contains(zone, "."); _, zone, _ = strings.Cut(zone, ".") {
		if IsPublicSuffix(zone) {
			break
		}

		servers, err := r.LookupNS(ctx, zone)
		if err != nil || len(servers) == 0 {
			continue
		}

		for _, server := range servers[:min(len(servers), maxServersAsked)] {
			if values, askErr := r.AskServer(ctx, server, name); askErr == nil {
				return values, nil
			}
		}

		break
	}

	return nil, errNoAnswer
}

// cleanValues trims what DNS panels add: spaces, and quotes that became part of
// the value.
func cleanValues(values []string) []string {
	cleaned := make([]string, 0, len(values))

	for _, value := range values {
		value = strings.TrimSpace(value)
		if len(value) > 1 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
			value = strings.TrimSpace(value[1 : len(value)-1])
		}

		cleaned = append(cleaned, value)
	}

	return cleaned
}

// ShownValues bounds the values of a record before they are shown.
func ShownValues(values []string) []string {
	shown := make([]string, 0, min(len(values), maxValuesShown))

	for _, value := range values[:min(len(values), maxValuesShown)] {
		if runes := []rune(value); len(runes) > maxValueLen {
			value = string(runes[:maxValueLen]) + "…"
		}

		shown = append(shown, value)
	}

	return shown
}

// Compare says what a lookup found for the expected value.
func Compare(values []string, err error, token string) models.OrgDomainCheck {
	switch {
	case err != nil:
		return models.OrgDomainError
	case len(values) == 0:
		return models.OrgDomainMissing
	}

	for _, value := range values {
		if value == token {
			return models.OrgDomainFound
		}
	}

	return models.OrgDomainMismatch
}
