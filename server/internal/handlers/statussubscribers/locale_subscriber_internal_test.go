package statussubscribers

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/email"
	"github.com/fclairamb/solidping/server/internal/handlers/statusupdates"
	"github.com/fclairamb/solidping/server/internal/i18n"
)

// englishLabels is the English banner of every kind sent for an update.
func englishLabels() map[MailKind]string {
	return map[MailKind]string{
		MailKindIncidentOpened: "New incident",
		MailKindUpdate:         "Status update",
		MailKindResolved:       "Resolved",
		MailKindMaintenance:    "Scheduled maintenance",
	}
}

// TestLabelInEnglishIsTheEnglishLabel pins the English banner of every update
// kind.
func TestLabelInEnglishIsTheEnglishLabel(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	for kind, want := range englishLabels() {
		r.Equal(want, kind.LabelIn(i18n.English), kind)
	}

	r.Equal("Nouvel incident", MailKindIncidentOpened.LabelIn(i18n.New("fr", "")), "positive control")
}

// TestSubjectsInEnglishAreTheEnglishSubjects pins the subjects the templates
// render in English: a page name and a title only, and "Confirm your
// subscription to <page>".
func TestSubjectsInEnglishAreTheEnglishSubjects(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	formatter, err := email.NewFormatter()
	r.NoError(err)

	data := &MailData{PageName: "Search & Discovery", Title: "API <down>", ConfirmURL: "https://x.test/c"}

	subject, _, _, err := formatter.Format("status-subscriber-confirm.html", i18n.English,
		map[string]any{"PageName": data.PageName, "ConfirmURL": data.ConfirmURL})
	r.NoError(err)
	r.Equal("Confirm your subscription to Search & Discovery", subject)

	for kind := range englishLabels() {
		subject, _, _, err = formatter.Format("status-subscriber-update.html", i18n.English, map[string]any{
			"Label": kind.LabelIn(i18n.English), "Title": data.Title, "PageName": data.PageName,
			"BodyMarkdown": "", "LinkURL": "", "SubscriberUnsubscribeURL": "https://x.test/u",
		})
		r.NoError(err)
		r.Equal("Search & Discovery: API <down>", subject, kind)
	}
}

// TestMaintenanceWindowEventGetsTheMaintenanceKind pins the mapping of the
// one-shot maintenance announcement (spec 2026-12-01-03).
func TestMaintenanceWindowEventGetsTheMaintenanceKind(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	r.Equal(MailKindMaintenance, mailKindForUpdate(&UpdateEvent{Kind: statusupdates.SubscriberKindMaintenanceWindow}))
	r.Equal("Maintenance planifiée", MailKindMaintenance.LabelIn(i18n.New("fr", "")))
}
