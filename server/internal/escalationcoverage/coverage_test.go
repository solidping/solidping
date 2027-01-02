package escalationcoverage_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/escalationcoverage"
)

type fixture struct {
	db     db.Service
	org    *models.Organization
	admin  *models.User
	member *models.User
}

func newFixture(t *testing.T) *fixture {
	t.Helper()

	ctx := context.Background()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	require.NoError(t, err)
	require.NoError(t, dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("acme", "Acme")
	require.NoError(t, dbSvc.CreateOrganization(ctx, org))

	mk := func(email string, role models.MemberRole) *models.User {
		user := models.NewUser(email)
		require.NoError(t, dbSvc.CreateUser(ctx, user))
		require.NoError(t, dbSvc.CreateOrganizationMember(ctx, models.NewOrganizationMember(org.UID, user.UID, role)))

		return user
	}

	return &fixture{
		db: dbSvc, org: org,
		admin:  mk("admin@acme.test", models.MemberRoleAdmin),
		member: mk("member@acme.test", models.MemberRoleUser),
	}
}

// policy creates a one-step policy with one target.
func (f *fixture) policy(t *testing.T, tt models.EscalationTargetType, targetUID *string) *models.EscalationPolicy {
	t.Helper()

	ctx := context.Background()
	pol := models.NewEscalationPolicy(f.org.UID, "p-"+string(tt))
	require.NoError(t, f.db.CreateEscalationPolicy(ctx, pol))

	step := models.NewEscalationPolicyStep(pol.UID, 0, 0)
	target := models.NewEscalationPolicyTarget(step.UID, tt, targetUID, 0)
	require.NoError(t, f.db.ReplaceEscalationPolicySteps(ctx, pol.UID,
		[]*models.EscalationPolicyStep{step}, map[int][]*models.EscalationPolicyTarget{0: {target}}))

	return pol
}

func (f *fixture) setDefault(t *testing.T, pol *models.EscalationPolicy) {
	t.Helper()
	require.NoError(t, f.db.UpdateOrganization(context.Background(), f.org.UID,
		models.OrganizationUpdate{DefaultEscalationPolicyUID: &pol.UID}))
}

func (f *fixture) coverage(t *testing.T, user *models.User) *escalationcoverage.Paging {
	t.Helper()

	paging, err := escalationcoverage.Compute(context.Background(), f.db, f.org.UID, user.UID)
	require.NoError(t, err)

	return paging
}

func TestCompute_NoPolicy(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	got := f.coverage(t, f.admin)
	require.Equal(t, escalationcoverage.CoveredByNone, got.CoveredBy)
	require.Equal(t, 0, got.PolicyCount)
}

func TestCompute_OrgDefaultAllAdmins(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.setDefault(t, f.policy(t, models.EscalationTargetAllAdmins, nil))

	require.Equal(t, escalationcoverage.CoveredByOrgDefault, f.coverage(t, f.admin).CoveredBy)
	require.Equal(t, escalationcoverage.CoveredByNone, f.coverage(t, f.member).CoveredBy)
}

func TestCompute_OrgDefaultUserTarget(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.setDefault(t, f.policy(t, models.EscalationTargetUser, &f.member.UID))

	require.Equal(t, escalationcoverage.CoveredByOrgDefault, f.coverage(t, f.member).CoveredBy)
	require.Equal(t, escalationcoverage.CoveredByNone, f.coverage(t, f.admin).CoveredBy)
}

func TestCompute_OrgDefaultScheduleMember(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()
	sched := models.NewOnCallSchedule(f.org.UID, "primary", "UTC", models.RotationTypeDaily)
	require.NoError(t, f.db.CreateOnCallSchedule(ctx, sched))
	require.NoError(t, f.db.ReplaceOnCallScheduleUsers(ctx, sched.UID, []string{f.member.UID}))
	f.setDefault(t, f.policy(t, models.EscalationTargetSchedule, &sched.UID))

	require.Equal(t, escalationcoverage.CoveredByOrgDefault, f.coverage(t, f.member).CoveredBy)
	require.Equal(t, escalationcoverage.CoveredByNone, f.coverage(t, f.admin).CoveredBy)
}

// The step job pages nobody outside the organization, so neither a schedule of
// another one nor a user who is not a member counts as covered.
func TestCompute_OutsideTheOrganization(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()

	other := models.NewOrganization("other", "Other")
	require.NoError(t, f.db.CreateOrganization(ctx, other))

	sched := models.NewOnCallSchedule(other.UID, "foreign", "UTC", models.RotationTypeDaily)
	require.NoError(t, f.db.CreateOnCallSchedule(ctx, sched))
	require.NoError(t, f.db.ReplaceOnCallScheduleUsers(ctx, sched.UID, []string{f.member.UID}))
	f.setDefault(t, f.policy(t, models.EscalationTargetSchedule, &sched.UID))
	require.Equal(t, escalationcoverage.CoveredByNone, f.coverage(t, f.member).CoveredBy)

	stranger := models.NewUser("stranger@other.test")
	require.NoError(t, f.db.CreateUser(ctx, stranger))
	f.setDefault(t, f.policy(t, models.EscalationTargetUser, &stranger.UID))

	got := f.coverage(t, stranger)
	require.Equal(t, escalationcoverage.CoveredByNone, got.CoveredBy)
	require.Equal(t, 2, got.PolicyCount)
}

// A member of the schedule that takes over outside the hours is covered, and not
// any more once that schedule is deleted.
func TestCompute_FollowsTheScheduleThatTakesOver(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()

	nights := models.NewOnCallSchedule(f.org.UID, "nights", "UTC", models.RotationTypeDaily)
	require.NoError(t, f.db.CreateOnCallSchedule(ctx, nights))
	require.NoError(t, f.db.ReplaceOnCallScheduleUsers(ctx, nights.UID, []string{f.member.UID}))

	office := models.NewOnCallSchedule(f.org.UID, "office", "UTC", models.RotationTypeDaily)
	office.ActiveHours = models.ActiveHours{{Days: []int{0}, From: "09:00", To: "18:00"}}
	office.OffHoursScheduleUID = &nights.UID
	require.NoError(t, f.db.CreateOnCallSchedule(ctx, office))
	require.NoError(t, f.db.ReplaceOnCallScheduleUsers(ctx, office.UID, []string{f.admin.UID}))

	f.setDefault(t, f.policy(t, models.EscalationTargetSchedule, &office.UID))
	require.Equal(t, escalationcoverage.CoveredByOrgDefault, f.coverage(t, f.member).CoveredBy)
	require.Equal(t, escalationcoverage.CoveredByOrgDefault, f.coverage(t, f.admin).CoveredBy)

	_, err := escalationcoverage.Compute(ctx, failingSchedule{f.db, nights.UID}, f.org.UID, f.member.UID)
	require.ErrorIs(t, err, errLookup)

	_, err = f.db.DB().NewUpdate().Model((*models.OnCallSchedule)(nil)).
		Set("deleted_at = ?", time.Now()).Where("uid = ?", nights.UID).Exec(ctx)
	require.NoError(t, err)
	require.Equal(t, escalationcoverage.CoveredByNone, f.coverage(t, f.member).CoveredBy)
}

// failingSchedule fails the lookup of one schedule.
type failingSchedule struct {
	db.Service

	uid string
}

func (s failingSchedule) GetOnCallSchedule(ctx context.Context, orgUID, uid string) (*models.OnCallSchedule, error) {
	if uid == s.uid {
		return nil, errLookup
	}

	return s.Service.GetOnCallSchedule(ctx, orgUID, uid)
}

var errLookup = errors.New("lookup unavailable")

// failingLookups fails the lookups that say what belongs to the organization.
type failingLookups struct{ db.Service }

func (failingLookups) GetMemberByUserAndOrg(context.Context, string, string) (*models.OrganizationMember, error) {
	return nil, errLookup
}

func (failingLookups) GetOnCallSchedule(context.Context, string, string) (*models.OnCallSchedule, error) {
	return nil, errLookup
}

func TestCompute_LookupFailures(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()

	_, err := escalationcoverage.Compute(ctx, failingLookups{f.db}, f.org.UID, f.member.UID)
	require.ErrorIs(t, err, errLookup)
	require.ErrorContains(t, err, "get member")

	sched := models.NewOnCallSchedule(f.org.UID, "primary", "UTC", models.RotationTypeDaily)
	require.NoError(t, f.db.CreateOnCallSchedule(ctx, sched))
	f.policy(t, models.EscalationTargetSchedule, &sched.UID)

	_, err = escalationcoverage.Compute(ctx, failingLookups{f.db}, f.org.UID, f.member.UID)
	require.ErrorIs(t, err, errLookup)
	require.ErrorContains(t, err, "get schedule")
}

func TestCompute_PolicyOnlyOnOneCheck(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := context.Background()
	pol := f.policy(t, models.EscalationTargetUser, &f.member.UID)

	// A policy that nothing uses does not page anybody.
	require.Equal(t, escalationcoverage.CoveredByNone, f.coverage(t, f.member).CoveredBy)
	require.Equal(t, 1, f.coverage(t, f.member).PolicyCount)

	check := models.NewCheck(f.org.UID, "api", "http")
	check.EscalationPolicyUID = &pol.UID
	require.NoError(t, f.db.CreateCheck(ctx, check))

	require.Equal(t, escalationcoverage.CoveredBySomeChecks, f.coverage(t, f.member).CoveredBy)
}

func TestCompute_SoftDeletedPolicyIgnored(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	pol := f.policy(t, models.EscalationTargetAllAdmins, nil)
	f.setDefault(t, pol)
	require.Equal(t, escalationcoverage.CoveredByOrgDefault, f.coverage(t, f.admin).CoveredBy)

	require.NoError(t, f.db.DeleteEscalationPolicy(context.Background(), pol.UID))

	got := f.coverage(t, f.admin)
	require.Equal(t, escalationcoverage.CoveredByNone, got.CoveredBy)
	require.Equal(t, 0, got.PolicyCount)
}

func TestResolvePolicy_NilCheck(t *testing.T) {
	t.Parallel()

	uid, source := escalationcoverage.ResolvePolicy(nil, nil)
	require.Empty(t, uid)
	require.Equal(t, escalationcoverage.PolicySourceNone, source)
}
