package sso

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/fclairamb/solidping/server/internal/audit"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/auth"
	"github.com/fclairamb/solidping/server/internal/idp"
)

// Why somebody the provider signed in is refused here.
const (
	// ReasonEmailOutside: the address is neither on a verified domain nor the one
	// of a member.
	ReasonEmailOutside idp.Reason = "EMAIL_OUTSIDE_DOMAINS"
	// ReasonManagedElsewhere: another organization manages the account, which
	// only signs in with its provider.
	ReasonManagedElsewhere idp.Reason = "MANAGED_ELSEWHERE"
	// ReasonHostedDomain: a Google account outside the Workspace of the organization.
	ReasonHostedDomain idp.Reason = "HOSTED_DOMAIN_MISMATCH"
	// ReasonAccountProtected: a super admin, a service account or the demo user.
	ReasonAccountProtected idp.Reason = "ACCOUNT_PROTECTED"
	// ReasonOtherPerson: the account of the address belongs to another person of
	// the provider.
	ReasonOtherPerson idp.Reason = "OTHER_PERSON"
	// ReasonDeprovisioned: SCIM took the access of this person away.
	ReasonDeprovisioned idp.Reason = "DEPROVISIONED"
	// ReasonNoSeat: they got in without joining, for lack of a seat.
	ReasonNoSeat idp.Reason = "NO_SEAT"
	// ReasonSettingsChanged: the draft changed during its test.
	ReasonSettingsChanged idp.Reason = "SETTINGS_CHANGED"
)

// refusal is a sign-in refused on what the provider said.
type refusal struct {
	Reason idp.Reason
	Detail string
	// account is true when the settings are right, and the account is not.
	account bool
}

type accountAction string

const (
	accountCreate  accountAction = "create"
	accountLink    accountAction = "link"
	accountOpen    accountAction = "open"
	accountConfirm accountAction = "confirm"
)

// decision is what a sign-in does once it is accepted.
type decision struct {
	// user is nil when the account has to be created.
	user *models.User
	// identity is the link of the person, nil when there is none.
	identity *models.SSOIdentity
	// stale is a link that no longer holds.
	stale *models.SSOIdentity
	// unverified is true when somebody else may have created the account.
	unverified bool
	// address is the new address of the account, "" when it does not change.
	address string
	// confirm is true when only the holder of the account can link it: the
	// organization does not own its domain.
	confirm bool
}

func (d *decision) action() accountAction {
	switch {
	case d.user == nil:
		return accountCreate
	case d.confirm:
		return accountConfirm
	case d.identity == nil:
		return accountLink
	default:
		return accountOpen
	}
}

// onOwnDomain reports whether the address is on a domain the organization proved.
func (s *Service) onOwnDomain(ctx context.Context, orgUID, address string) (bool, error) {
	name := auth.MailDomain(address)
	if name == "" {
		return false, nil
	}

	domain, err := s.DB.GetVerifiedOrgDomain(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("get the domain: %w", err)
	}

	return domain.OrganizationUID == orgUID, nil
}

// decide works out what the sign-in of a person does, without doing it: the
// test of a connection shows the same answer.
func (s *Service) decide(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection,
	settings *models.SSOSettings, person *idp.Person,
) (*decision, *refusal, error) {
	own, refused, err := s.checkPerson(ctx, org, settings, person)
	if refused != nil || err != nil {
		return nil, refused, err
	}

	decided := &decision{}

	// A sub means nothing at another application: a draft that changes it is
	// tested as if nobody was linked.
	if connection.Settings == nil || sameApplication(connection.Settings, settings) {
		refused, err = s.findLinked(ctx, org, connection, person, own, decided)
		if refused != nil || err != nil {
			return nil, refused, err
		}
	}

	if decided.user == nil {
		if own {
			refused, err = s.findByAddress(ctx, connection, settings, person, decided)
		} else {
			refused, err = s.findOutside(ctx, org, person, decided)
		}

		if refused != nil || err != nil {
			return nil, refused, err
		}
	}

	// Without an account yet, the address tells whether SCIM removed the person:
	// a new account does not bring them back.
	candidate := decided.user
	if candidate == nil {
		candidate = &models.User{Email: person.Email}
	}

	err = db.CheckNotDeprovisioned(ctx, s.DB, org.UID, candidate)
	if errors.Is(err, db.ErrDeprovisioned) {
		return nil, &refusal{Reason: ReasonDeprovisioned, account: true}, nil
	}

	return decided, nil, err
}

// checkPerson applies the rules on the address alone, and reports whether it is
// on a domain of the organization. Its provider can assert any address: it only
// speaks for the others once their holder agreed (see findOutside).
func (s *Service) checkPerson(
	ctx context.Context, org *models.Organization, settings *models.SSOSettings, person *idp.Person,
) (bool, *refusal, error) {
	address, err := auth.NormalizeEmail(person.Email)
	if err != nil {
		//nolint:nilerr // that is the reason
		return false, &refusal{Reason: idp.ReasonEmailMissing, Detail: person.Email}, nil
	}

	person.Email = address

	// Entra ID never says it, and the domain is verified: only a no is a no.
	if person.EmailCheck == idp.EmailUnverified {
		return false, &refusal{Reason: idp.ReasonEmailNotVerified}, nil
	}

	own, err := s.onOwnDomain(ctx, org.UID, person.Email)
	if err != nil {
		return false, nil, err
	}

	// A personal Google account can carry a work address, and keeps it after
	// the person left. Only the Workspace of the organization speaks for it.
	if isGoogle(settings.Issuer) {
		hosted, hostedErr := s.onOwnDomain(ctx, org.UID, "@"+person.HostedDomain)
		if hostedErr != nil {
			return false, nil, hostedErr
		}

		if !hosted && !own {
			return false, outsideDomains(person), nil
		}

		if !hosted {
			return false, &refusal{Reason: ReasonHostedDomain, Detail: person.HostedDomain}, nil
		}
	}

	return own, nil, nil
}

func outsideDomains(person *idp.Person) *refusal {
	return &refusal{Reason: ReasonEmailOutside, Detail: auth.MailDomain(person.Email)}
}

// findLinked looks for the account the person signed in to before. own is true
// for an address of the organization.
func (s *Service) findLinked(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection,
	person *idp.Person, own bool, decided *decision,
) (*refusal, error) {
	identity, err := s.DB.GetSSOIdentity(ctx, connection.UID, person.Subject)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // nothing to refuse
	}

	if err != nil {
		return nil, fmt.Errorf("get the link: %w", err)
	}

	user, err := s.DB.GetUser(ctx, identity.UserUID)
	if errors.Is(err, sql.ErrNoRows) {
		decided.stale = identity

		return nil, nil //nolint:nilnil // nothing to refuse
	}

	if err != nil {
		return nil, fmt.Errorf("get the linked account: %w", err)
	}

	if refused := protected(user); refused != nil {
		return refused, nil
	}

	// The placeholder is an account that gave its address up, and gets a new one.
	released := user.Email == db.ReleasedUserEmail(user.UID)

	mine, err := s.onOwnDomain(ctx, org.UID, user.Email)
	if err != nil {
		return nil, err
	}

	if !mine && !released {
		// The account left the domain: the provider no longer speaks for it,
		// unless its holder agreed to the link.
		if identity.ConfirmedAt == nil {
			decided.stale = identity

			return nil, nil //nolint:nilnil // nothing to refuse
		}

		// Its address is its own: it never follows the provider.
		decided.user, decided.identity = user, identity

		return s.checkOutside(ctx, org, user, person)
	}

	if !own {
		return outsideDomains(person), nil
	}

	decided.user, decided.identity = user, identity

	if !strings.EqualFold(user.Email, person.Email) {
		return nil, s.checkNewAddress(ctx, person, decided)
	}

	return nil, nil //nolint:nilnil // nothing to refuse
}

// checkNewAddress makes the account follow the address the provider now sends,
// unless another account has it.
func (s *Service) checkNewAddress(ctx context.Context, person *idp.Person, decided *decision) error {
	holder, err := s.DB.GetUserByEmail(ctx, person.Email)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && holder == nil) {
		decided.address = person.Email

		return nil
	}

	if err != nil {
		return fmt.Errorf("get user by email: %w", err)
	}

	slog.InfoContext(ctx, "The provider sent a new address that another account has: the account keeps its own",
		"userUID", decided.user.UID, "holderUID", holder.UID)

	return nil
}

// findByAddress looks for an account to link.
func (s *Service) findByAddress(
	ctx context.Context, connection *models.SSOConnection, settings *models.SSOSettings,
	person *idp.Person, decided *decision,
) (*refusal, error) {
	user, err := s.DB.GetUserByEmail(ctx, person.Email)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user == nil) {
		return nil, nil //nolint:nilnil // nothing to refuse
	}

	if err != nil {
		return nil, fmt.Errorf("get user by email: %w", err)
	}

	if refused := protected(user); refused != nil {
		return refused, nil
	}

	links, err := s.DB.ListSSOIdentitiesByUsers(ctx, []string{user.UID})
	if err != nil {
		return nil, fmt.Errorf("list the links: %w", err)
	}

	for _, link := range links {
		if link.ConnectionUID == connection.UID && link.Subject != person.Subject &&
			sameApplication(connection.Settings, settings) {
			return &refusal{Reason: ReasonOtherPerson, account: true}, nil
		}
	}

	decided.user, decided.unverified = user, user.EmailVerifiedAt == nil

	return nil, nil //nolint:nilnil // nothing to refuse
}

// protected refuses the accounts no organization can sign in to, whatever their
// address: the provider of a customer would open the whole server.
func protected(user *models.User) *refusal {
	if user.SuperAdmin || user.Demo || user.IsServiceAccount() {
		return &refusal{Reason: ReasonAccountProtected, account: true}
	}

	return nil
}

// apply does what decide decided, and returns the account to sign in to.
func (s *Service) apply(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection,
	person *idp.Person, decided *decision,
) (*models.User, error) {
	if err := s.dropStale(ctx, connection, decided); err != nil {
		return nil, err
	}

	user := decided.user

	if decided.identity != nil {
		if decided.address != "" {
			previous := user.Email
			if err := s.Auth.MoveAddress(ctx, user, decided.address); err != nil {
				return nil, err
			}

			s.auditAccount(ctx, org.UID, models.EventTypeOrgSSOAccountRenamed, user,
				models.JSONMap{auditKeyEmail: user.Email, "previous_email": previous})
		}

		decided.identity.Email, decided.identity.LastSignInAt = person.Email, time.Now()

		return user, s.DB.SaveSSOIdentity(ctx, decided.identity)
	}

	created := user == nil

	switch {
	case created:
		account, err := s.Auth.CreateSSOUser(ctx, connection, person.Email, person.Name, "")
		if err != nil {
			return nil, err
		}

		user = account
	case decided.unverified:
		if err := s.Auth.TakeOverUnverified(ctx, user); err != nil {
			return nil, err
		}
	}

	identity := models.NewSSOIdentity(connection.UID, user.UID, person.Subject, person.Email)
	if err := s.DB.SaveSSOIdentity(ctx, identity); err != nil {
		return nil, fmt.Errorf("link the account: %w", err)
	}

	s.auditAccount(ctx, org.UID, models.EventTypeOrgSSOAccountLinked, user, models.JSONMap{
		auditKeyEmail: user.Email, "created": created, "cleaned": decided.unverified,
	})

	return user, nil
}

func (s *Service) dropStale(ctx context.Context, connection *models.SSOConnection, decided *decision) error {
	if decided.stale == nil {
		return nil
	}

	if err := s.DB.DeleteSSOIdentities(ctx, connection.UID, decided.stale.UserUID); err != nil {
		return fmt.Errorf("drop the old link: %w", err)
	}

	return nil
}

func (s *Service) auditAccount(
	ctx context.Context, orgUID string, eventType models.EventType, user *models.User, payload models.JSONMap,
) {
	audit.Record(ctx, s.DB, orgUID, eventType, audit.Target{Type: "user", UID: user.UID, Name: user.Email}, payload)
}

// SignInError is a refused sign-in, as the person sees it: a reference to give
// to whoever manages the connection, who finds the reason in the settings.
type SignInError struct {
	Reason    idp.Reason
	Reference string
}

func (e *SignInError) Error() string { return "sign-in refused: " + string(e.Reason) }

// signedIn is where a sign-in ends: a session, or a link that its holder has to
// confirm first.
type signedIn struct {
	outcome *auth.ProviderOutcome
	// link is the token of the link to confirm, "" when there is a session.
	link string
}

// signIn finishes a sign-in: the account, the membership and the session.
// returnTo is where the person wants to land.
func (s *Service) signIn(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection, person *idp.Person, returnTo string,
) (*signedIn, error) {
	if !connection.Active() {
		return nil, ErrNoConnection
	}

	// Not the lock of the settings, which waits for the DNS.
	defer s.lock("sign-in:" + org.UID)()

	decided, refused, err := s.decide(ctx, org, connection, connection.Settings, person)
	if err != nil {
		return nil, s.refuse(ctx, connection, idp.ReasonInternal, "", person.Email, err)
	}

	if refused != nil {
		return nil, s.refuse(ctx, connection, refused.Reason, refused.Detail, person.Email, nil)
	}

	if decided.confirm {
		token, askErr := s.askConfirmation(ctx, connection, person, decided.user, returnTo)
		if askErr != nil {
			return nil, s.refuse(ctx, connection, idp.ReasonInternal, "", person.Email, askErr)
		}

		return &signedIn{link: token}, nil
	}

	user, err := s.apply(ctx, org, connection, person, decided)
	if err != nil {
		return nil, s.refuse(ctx, connection, idp.ReasonInternal, "", person.Email, err)
	}

	login, err := s.Auth.CompleteOrgLogin(ctx, org, user, auth.WithConnection(connection))
	if err != nil {
		return nil, s.refuse(ctx, connection, idp.ReasonInternal, "", person.Email, err)
	}

	if login.Pending && connection.JoinMode == models.SSOJoinAuto {
		_ = s.refuse(ctx, connection, ReasonNoSeat, "", person.Email, nil)
	}

	return &signedIn{outcome: login.Outcome(org.Slug, user.UID)}, nil
}

// refuse records a refused sign-in for whoever manages the connection.
func (s *Service) refuse(
	ctx context.Context, connection *models.SSOConnection, reason idp.Reason, detail, address string, cause error,
) *SignInError {
	refused := idp.Refusal{Reason: reason, Detail: detail, Email: address, Cause: cause}

	return &SignInError{Reason: reason, Reference: refused.Record(ctx, s.DB, connection)}
}

// RefusalResponse is a refused sign-in.
type RefusalResponse struct {
	UID       string     `json:"uid"`
	Reference string     `json:"reference"`
	Reason    idp.Reason `json:"reason"`
	Email     *string    `json:"email,omitempty"`
	Detail    *string    `json:"detail,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
}

// ListRefusals lists the last refused sign-ins.
func (s *Service) ListRefusals(ctx context.Context, orgSlug string) ([]*RefusalResponse, error) {
	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return nil, err
	}

	connection, err := s.connection(ctx, org.UID)
	if err != nil {
		return nil, err
	}

	list := []*RefusalResponse{}
	if connection == nil {
		return list, nil
	}

	refusals, err := s.DB.ListSSORefusals(ctx, connection.UID)
	if err != nil {
		return nil, fmt.Errorf("list the refused sign-ins: %w", err)
	}

	for _, refused := range refusals {
		list = append(list, &RefusalResponse{
			UID: refused.UID, Reference: refused.Reference, Reason: idp.Reason(refused.Reason),
			Email: refused.Email, Detail: refused.Detail, CreatedAt: refused.CreatedAt,
		})
	}

	return list, nil
}

// Decisions on an address that two people of the provider have had.
const (
	// SamePerson was deleted and created again at the provider.
	SamePerson = "same_person"
	// NewPerson got the address of somebody who left.
	NewPerson = "new_person"
)

var (
	// ErrRefusalNotFound means that there is no such refusal, or nothing to decide on it.
	ErrRefusalNotFound = errors.New("refused sign-in not found")
	errInvalidDecision = &FieldError{fieldDecision, "INVALID_DECISION", "must be same_person or new_person"}
)

// ResolveRequest settles a refusal.
type ResolveRequest struct {
	Decision string `json:"decision"`
}

// ResolveRefusal settles an address that two people of the provider have had:
// the newcomer opens the account at the next sign-in, or gets a new one.
func (s *Service) ResolveRefusal(ctx context.Context, orgSlug, uid string, req ResolveRequest) error {
	if req.Decision != SamePerson && req.Decision != NewPerson {
		return errInvalidDecision
	}

	org, err := s.org(ctx, orgSlug)
	if err != nil {
		return err
	}

	defer s.lock(org.UID)()

	connection, err := s.connection(ctx, org.UID)
	if err != nil {
		return err
	}

	if connection == nil {
		return ErrRefusalNotFound
	}

	refusals, err := s.DB.ListSSORefusals(ctx, connection.UID)
	if err != nil {
		return fmt.Errorf("list the refused sign-ins: %w", err)
	}

	// Those that wait for the same decision go with it.
	refusals = slices.DeleteFunc(refusals, func(refused *models.SSORefusal) bool {
		return refused.Reason != string(ReasonOtherPerson) || refused.Email == nil
	})

	chosen := slices.IndexFunc(refusals, func(refused *models.SSORefusal) bool { return refused.UID == uid })
	if chosen < 0 {
		return ErrRefusalNotFound
	}

	address := *refusals[chosen].Email
	if err = s.settleAddress(ctx, org, connection, address, req.Decision); err != nil {
		return err
	}

	for _, refused := range refusals {
		if !strings.EqualFold(*refused.Email, address) {
			continue
		}

		if err = s.DB.DeleteSSORefusal(ctx, refused.UID); err != nil {
			return fmt.Errorf("delete the refusal: %w", err)
		}
	}

	return nil
}

func (s *Service) settleAddress(
	ctx context.Context, org *models.Organization, connection *models.SSOConnection, address, decided string,
) error {
	user, err := s.DB.GetUserByEmail(ctx, address)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user == nil) {
		return nil // nobody has the address any more: the next sign-in creates the account
	}

	if err != nil {
		return fmt.Errorf("get user by email: %w", err)
	}

	own, err := s.onOwnDomain(ctx, org.UID, address)
	if err != nil {
		return err
	}

	links, err := s.DB.ListSSOIdentitiesByUsers(ctx, []string{user.UID})
	if err != nil {
		return fmt.Errorf("list the links: %w", err)
	}

	linked := false
	for _, link := range links {
		linked = linked || link.ConnectionUID == connection.UID
	}

	if !own || !linked || protected(user) != nil {
		return ErrRefusalNotFound
	}

	if decided == SamePerson {
		err = s.DB.DeleteSSOIdentities(ctx, connection.UID, user.UID)
	} else {
		// The link stays: the former owner may only have a new address, and
		// their account takes it at their next sign-in.
		err = s.DB.ReleaseUserAddress(ctx, user.UID, time.Now())
	}

	if err != nil {
		return fmt.Errorf("settle the address: %w", err)
	}

	s.auditAccount(ctx, org.UID, models.EventTypeOrgSSOAccountReleased, user,
		models.JSONMap{auditKeyEmail: address, fieldDecision: decided})

	return nil
}
