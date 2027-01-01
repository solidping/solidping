package jobtypes

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/archive"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/db/sqlite"
	"github.com/fclairamb/solidping/server/internal/handlers/filestorage"
	"github.com/fclairamb/solidping/server/internal/handlers/filestorage/localfs"
	"github.com/fclairamb/solidping/server/internal/jobs/jobdef"
)

// TestSweepExpiredArchives: with a retention, the day and hour files of older
// days are deleted and nothing else; without one, every archive is kept.
func TestSweepExpiredArchives(t *testing.T) {
	t.Parallel()

	localfs.Register()

	r := require.New(t)
	ctx := t.Context()

	dbSvc, err := sqlite.New(ctx, sqlite.Config{InMemory: true})
	r.NoError(err)
	r.NoError(dbSvc.Initialize(ctx))
	t.Cleanup(func() { _ = dbSvc.Close() })

	org := models.NewOrganization("acme-archives", "Acme")
	r.NoError(dbSvc.CreateOrganization(ctx, org))

	cfg := &config.Config{}
	cfg.FileStorage.Type = "local"
	cfg.FileStorage.LocalRoot = t.TempDir()

	storage := localfs.New(cfg.FileStorage.LocalRoot)
	orgUUID := uuid.MustParse(org.UID)
	now := time.Now().UTC()

	write := func(group filestorage.GroupType, fileID string) {
		_, writeErr := storage.WriteFile(ctx, orgUUID, group, fileID, strings.NewReader("x"), filestorage.FileMetadata{})
		r.NoError(writeErr)
	}
	stored := func(group filestorage.GroupType) []string {
		files, listErr := storage.ListPrefix(ctx, orgUUID, group, "")
		r.NoError(listErr)

		ids := make([]string, 0, len(files))
		for _, file := range files {
			ids = append(ids, file.FileID)
		}

		return ids
	}

	oldDay := archive.DayFileID("check-1", now.AddDate(0, 0, -32))
	oldHour := archive.HourFileID("check-2", now.AddDate(0, 0, -32))
	// The day 30 days ago is not over for 30 days yet.
	edgeDay := archive.DayFileID("check-1", now.AddDate(0, 0, -30))
	recentHour := archive.HourFileID("check-1", now.AddDate(0, 0, -1))
	unknown := "check-1/notes.vortex"
	oldReport := archive.DayFileID("report", now.AddDate(0, 0, -32))

	all := []string{oldDay, oldHour, edgeDay, recentHour, unknown}
	for _, fileID := range all {
		write(filestorage.GroupTypeArchives, fileID)
	}

	write(filestorage.GroupTypeReports, oldReport)

	jctx := &jobdef.JobContext{DBService: dbSvc, AppConfig: cfg, Logger: slog.Default()}

	sweepExpiredArchives(ctx, jctx)
	r.ElementsMatch(all, stored(filestorage.GroupTypeArchives), "no retention by default")

	cfg.Archive.RetentionDays = 30
	sweepExpiredArchives(ctx, jctx)
	r.ElementsMatch([]string{edgeDay, recentHour, unknown}, stored(filestorage.GroupTypeArchives))
	r.Equal([]string{oldReport}, stored(filestorage.GroupTypeReports), "other groups are not touched")
}

// TestDeleteExpiredArchivesLimit: one call deletes at most limit files.
func TestDeleteExpiredArchivesLimit(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	ctx := t.Context()
	storage := localfs.New(t.TempDir())
	orgUID := uuid.New()
	now := time.Now().UTC()

	for i := range 3 {
		_, err := storage.WriteFile(ctx, orgUID, filestorage.GroupTypeArchives,
			archive.DayFileID("check-1", now.AddDate(0, 0, -40-i)), strings.NewReader("x"), filestorage.FileMetadata{})
		r.NoError(err)
	}

	for _, want := range []int{2, 1, 0} {
		count, err := archive.DeleteExpired(ctx, storage, orgUID.String(), now.AddDate(0, 0, -30), 2)
		r.NoError(err)
		r.Equal(want, count)
	}
}
