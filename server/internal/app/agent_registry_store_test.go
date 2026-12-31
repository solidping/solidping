package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agentregistry"
	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/handlers/filestorage/localfs"
	"github.com/fclairamb/solidping/server/internal/handlers/filestorage/s3fs"
)

// TestAgentImageStore: the agent image is kept in the configured file
// storage, nested keys included, and a missing key is a store miss.
func TestAgentImageStore(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	localfs.Register()

	root := t.TempDir()
	store := newAgentImageStore(&config.FileStorageConfig{Type: "local", LocalRoot: root})
	r.NotNil(store)
	ctx := t.Context()

	_, err := store.Read(ctx, "blobs/abc")
	r.ErrorIs(err, agentregistry.ErrStoreMiss)

	r.NoError(store.Write(ctx, "blobs/abc", strings.NewReader("layer")))

	reader, err := store.Read(ctx, "blobs/abc")
	r.NoError(err)

	body, err := io.ReadAll(reader)
	r.NoError(err)
	r.NoError(reader.Close())
	r.Equal("layer", string(body))

	_, err = os.Stat(filepath.Join(root, "00000000-0000-0000-0000-000000000000", "agent-images", "blobs", "abc"))
	r.NoError(err, "stored under the nil org's agent-images group")

	r.NoError(store.Delete(ctx, "blobs/abc"))

	_, err = store.Read(ctx, "blobs/abc")
	r.ErrorIs(err, agentregistry.ErrStoreMiss)

	r.Nil(newAgentImageStore(&config.FileStorageConfig{Type: "ftp"}), "no cache without a file storage")
}

// TestLocalAgentImageStoreDiskAndListing: the local cache reports its volume's
// free space and lists its files, so the registry keeps a free-space margin
// and sweeps orphaned blobs (issue #1573).
func TestLocalAgentImageStoreDiskAndListing(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	localfs.Register()

	store := newAgentImageStore(&config.FileStorageConfig{Type: "local", LocalRoot: t.TempDir()})
	ctx := t.Context()

	lister, ok := store.(agentregistry.Lister)
	r.True(ok, "the local store can list")

	files, err := lister.List(ctx, "blobs")
	r.NoError(err)
	r.Empty(files, "nothing cached yet")

	r.NoError(store.Write(ctx, "blobs/abc", strings.NewReader("layer")))
	r.NoError(store.Write(ctx, "blobs/abc.ok", strings.NewReader("sha256:abc")))

	files, err = lister.List(ctx, "blobs")
	r.NoError(err)
	r.Len(files, 2)

	if _, _, unsupported := diskSpace("."); unsupported != nil {
		return
	}

	reporter, ok := store.(agentregistry.SpaceReporter)
	r.True(ok, "the local store reports its free space")

	free, total, err := reporter.FreeSpace(ctx)
	r.NoError(err)
	r.Positive(total)
	r.LessOrEqual(free, total)
}

// TestSharedAgentImageStoreListing: on S3 the store is shared between servers
// and lists its files, so the registry sweeps the orphaned layers there too.
func TestSharedAgentImageStoreListing(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	s3fs.Register()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		prefix := req.URL.Query().Get("prefix")

		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>acme</Name>`+
			`<IsTruncated>false</IsTruncated>`+
			`<Contents><Key>%sabc</Key><LastModified>2026-12-19T10:00:00.000Z</LastModified></Contents>`+
			`<Contents><Key>%snested/def</Key><LastModified>2026-12-19T10:00:00.000Z</LastModified></Contents>`+
			`</ListBucketResult>`, prefix, prefix)
	}))
	t.Cleanup(srv.Close)

	store := newAgentImageStore(&config.FileStorageConfig{
		Type: "s3", S3Bucket: "acme", S3Region: "us-east-1", S3Endpoint: srv.URL, S3UsePathStyle: true,
		S3AccessKey: "key", S3SecretKey: "secret",
	})

	shared, ok := store.(agentregistry.SharedStore)
	r.True(ok)
	r.True(shared.Shared())

	lister, ok := store.(agentregistry.Lister)
	r.True(ok, "the S3 store can list")

	files, err := lister.List(t.Context(), "blobs")
	r.NoError(err)
	r.Equal([]agentregistry.StoredFile{
		{Name: "abc", ModTime: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)},
	}, files, "only the files directly in the directory")
}

// TestAgentImageStoreUnwritable: a local storage directory the server cannot
// create or write disables the cache once at startup (issue #1483), rather
// than failing on every layer. A path under a regular file fails for every
// user, root included.
func TestAgentImageStoreUnwritable(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	localfs.Register()

	notADir := filepath.Join(t.TempDir(), "file")
	r.NoError(os.WriteFile(notADir, nil, 0o600))

	root := filepath.Join(notADir, "files")
	r.Error(checkLocalStorageWritable(root))
	r.Nil(newAgentImageStore(&config.FileStorageConfig{Type: "local", LocalRoot: root}))

	writable := filepath.Join(t.TempDir(), "files")
	r.NoError(checkLocalStorageWritable(writable), "positive control")
	r.NotNil(newAgentImageStore(&config.FileStorageConfig{Type: "local", LocalRoot: writable}))

	entries, err := os.ReadDir(writable)
	r.NoError(err)
	r.Empty(entries, "the probe file is removed")
}
