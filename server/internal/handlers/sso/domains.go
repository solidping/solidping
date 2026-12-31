package sso

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/domainverify"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/idp"
)

var (
	// ErrInvalidDomain means that the name is not one a company can own.
	ErrInvalidDomain = errors.New("enter a domain of your organization, such as acme.com")
	// ErrPublicDomain means that anybody can have an address or a name there.
	ErrPublicDomain = errors.New("anybody can have an address on this domain: it cannot belong to an organization")
	// ErrDomainExists means that the organization already added the domain.
	ErrDomainExists = errors.New("this domain was already added")
	// ErrTooManyDomains means that the organization reached maxDomains.
	ErrTooManyDomains = errors.New("too many domains")
	// ErrDomainNotFound means that the organization has no such domain.
	ErrDomainNotFound = errors.New("domain not found")
	// ErrDomainHeld means that another organization still proves the domain.
	ErrDomainHeld = errors.New("another organization has verified this domain, and its TXT value is still there: " +
		"delete that value, then check again")
)

const (
	maxDomains = 50

	// tokenPrefix says what the record is for to whoever reads the zone.
	tokenPrefix = "solidping-domain-verification="
	tokenBytes  = 16

	auditTargetDomain = "org_domain"
	auditKeyDomain    = "domain"
)

// DomainStatus sums a domain up.
type DomainStatus string

const (
	// DomainPending is a domain that is not verified.
	DomainPending DomainStatus = "pending"
	// DomainVerified is a domain whose record is there.
	DomainVerified DomainStatus = "verified"
	// DomainFailing is a verified domain whose record is gone.
	DomainFailing DomainStatus = "failing"
)

// DomainRecord is the DNS record that proves a domain.
type DomainRecord struct {
	Type string `json:"type"`
	// Name is the full name, Host the name relative to the zone.
	Name  string `json:"name"`
	Host  string `json:"host"`
	Value string `json:"value"`
}

// DomainResponse describes a domain.
type DomainResponse struct {
	UID             string                 `json:"uid"`
	Domain          string                 `json:"domain"`
	Status          DomainStatus           `json:"status"`
	Record          DomainRecord           `json:"record"`
	VerifiedAt      *time.Time             `json:"verifiedAt,omitempty"`
	LastCheckedAt   *time.Time             `json:"lastCheckedAt,omitempty"`
	LastCheckResult *models.OrgDomainCheck `json:"lastCheckResult,omitempty"`
	// ManagedAt is when the organization started to manage the accounts of the
	// domain, absent when it does not.
	ManagedAt *time.Time `json:"managedAt,omitempty"`
	// LostAt is when a failing domain stops being verified.
	LostAt    *time.Time `json:"lostAt,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	// FoundValues are the values of the record, after a check that did not
	// find the expected one.
	FoundValues []string `json:"foundValues,omitempty"`
}

// AddDomainRequest names a domain.
type AddDomainRequest struct {
	Domain string `json:"domain"`
}

func domainResponse(domain *models.OrgDomain) *DomainResponse {
	resp := &DomainResponse{
		UID: domain.UID, Domain: domain.Domain, Status: DomainPending,
		Record: DomainRecord{
			Type: "TXT", Name: idp.RecordName(domain.Domain), Host: idp.RecordHost(domain.Domain), Value: domain.Token,
		},
		VerifiedAt: domain.VerifiedAt, ManagedAt: domain.ManagedAt, LastCheckedAt: domain.LastCheckedAt,
		LastCheckResult: domain.LastCheckResult, CreatedAt: domain.CreatedAt,
	}

	switch {
	case domain.VerifiedAt == nil:
	case domain.FailingSince == nil:
		resp.Status = DomainVerified
	default:
		resp.Status = DomainFailing
		lostAt := domain.FailingSince.Add(idp.ReleaseAfter)
		resp.LostAt = &lostAt
	}

	return resp
}

// ListDomains lists the domains of the organization.
func (s *Service) ListDomains(ctx context.Context, orgSlug string) ([]*DomainResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	return s.listDomains(ctx, org.UID)
}

func (s *Service) listDomains(ctx context.Context, orgUID string) ([]*DomainResponse, error) {
	domains, err := s.DB.ListOrgDomains(ctx, orgUID)
	if err != nil {
		return nil, err
	}

	list := make([]*DomainResponse, 0, len(domains))
	for _, domain := range domains {
		list = append(list, domainResponse(domain))
	}

	return list, nil
}

// GetDomain returns one domain.
func (s *Service) GetDomain(ctx context.Context, orgSlug, uid string) (*DomainResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	domain, err := s.domain(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	return domainResponse(domain), nil
}

func (s *Service) domain(ctx context.Context, orgUID, uid string) (*models.OrgDomain, error) {
	domain, err := s.DB.GetOrgDomain(ctx, orgUID, uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrDomainNotFound
	}

	return domain, err
}

// normalizeDomain returns the domain in lower case and in punycode, or why no
// organization can own it.
func normalizeDomain(raw string) (string, error) {
	domain, err := domainverify.Normalize(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
	if err != nil {
		return "", ErrInvalidDomain
	}

	if auth.IsFreeMailDomain(domain) || idp.IsPublicSuffix(domain) {
		return "", ErrPublicDomain
	}

	return domain, nil
}

// AddDomain adds a domain, which its TXT record then proves.
func (s *Service) AddDomain(ctx context.Context, orgSlug, raw string) (*DomainResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	name, err := normalizeDomain(raw)
	if err != nil {
		return nil, err
	}

	defer s.lock(org.UID)()

	domains, err := s.DB.ListOrgDomains(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	if len(domains) >= maxDomains {
		return nil, ErrTooManyDomains
	}

	secret := make([]byte, tokenBytes)
	if _, err = rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate the value of the record: %w", err)
	}

	domain := models.NewOrgDomain(org.UID, name, tokenPrefix+hex.EncodeToString(secret))

	if err = s.DB.SaveOrgDomain(ctx, domain); err != nil {
		if db.IsUniqueViolation(err) {
			return nil, ErrDomainExists
		}

		return nil, err
	}

	return domainResponse(domain), nil
}

// CheckDomain looks for the TXT record now. It verifies a pending domain, and
// never takes a verified one away: that is for the daily check.
func (s *Service) CheckDomain(ctx context.Context, orgSlug, uid string) (*DomainResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	domain, err := s.domain(ctx, org.UID, uid)
	if err != nil {
		return nil, err
	}

	values, lookupErr := s.Resolver.Lookup(ctx, domain.Domain)

	defer s.lock(org.UID)()

	// The lookup takes seconds: the domain may have changed, or be gone.
	if domain, err = s.domain(ctx, org.UID, uid); err != nil {
		return nil, err
	}

	result := idp.Compare(values, lookupErr, domain.Token)
	verified := result == models.OrgDomainFound && domain.VerifiedAt == nil

	if verified {
		if err = s.takeOver(ctx, domain, values); err != nil {
			return nil, err
		}

		now := time.Now()
		domain.VerifiedAt = &now
	}

	idp.RecordCheck(domain, result, time.Now())

	if err = s.DB.SaveOrgDomain(ctx, domain); err != nil {
		if db.IsUniqueViolation(err) {
			return nil, ErrDomainHeld
		}

		return nil, err
	}

	if verified {
		recordDomain(ctx, s.DB, models.EventTypeOrgDomainVerified, domain, nil)
	}

	resp := domainResponse(domain)
	if result == models.OrgDomainMismatch {
		resp.FoundValues = idp.ShownValues(values)
	}

	return resp, nil
}

// takeOver releases the domain from the organization that had verified it: the
// zone now holds the value of this organization, and no longer theirs.
func (s *Service) takeOver(ctx context.Context, domain *models.OrgDomain, values []string) error {
	holder, err := s.DB.GetVerifiedOrgDomain(ctx, domain.Domain)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}

	if err != nil {
		return err
	}

	if slices.Contains(values, holder.Token) {
		return ErrDomainHeld
	}

	if err = s.DB.ReleaseOrgDomain(ctx, domain.Domain, domain.OrganizationUID); err != nil {
		return err
	}

	return idp.AnnounceLost(ctx, s.notifier(), holder, holder.ManagedAt != nil, idp.LostTakenOver)
}

// RemoveDomain removes a domain. Its accounts can no longer sign in with the
// connection.
func (s *Service) RemoveDomain(ctx context.Context, orgSlug, uid string) error {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return err
	}

	defer s.lock(org.UID)()

	domain, err := s.domain(ctx, org.UID, uid)
	if err != nil {
		return err
	}

	if domain.ManagedAt != nil {
		return ErrDomainManaged
	}

	if err = s.DB.DeleteOrgDomain(ctx, domain.UID); err != nil {
		return err
	}

	recordDomain(ctx, s.DB, models.EventTypeOrgDomainRemoved, domain, nil)

	return nil
}

func recordDomain(
	ctx context.Context, store db.Service, eventType models.EventType, domain *models.OrgDomain, payload models.JSONMap,
) {
	if payload == nil {
		payload = models.JSONMap{}
	}

	payload[auditKeyDomain] = domain.Domain

	audit.Record(ctx, store, domain.OrganizationUID, eventType,
		audit.Target{Type: auditTargetDomain, UID: domain.UID, Name: domain.Domain}, payload)
}
