package agentregistry_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/agentregistry"
)

// sharedStore is a memStore several servers use, like the one on S3.
type sharedStore struct {
	*contextStore
	*diskStore
}

func newSharedStore() *sharedStore {
	files := newMemStore()

	return &sharedStore{
		contextStore: &contextStore{memStore: files},
		diskStore:    &diskStore{memStore: files, free: 100 << 30, total: 200 << 30, modTimes: map[string]time.Time{}},
	}
}

// sharedView is what the registry sees of a sharedStore: reads that can fail,
// a listing, and no free space.
type sharedView struct {
	*contextStore
	agentregistry.Lister
}

func (sharedView) Shared() bool { return true }

func (s *sharedStore) view() sharedView {
	return sharedView{contextStore: s.contextStore, Lister: s.diskStore}
}

// TestSharedIndexKeepsWhatAnotherServerRecorded: during a deployment the old
// and the new server run side by side on the same S3 store. The old one must
// not write its own copy of the index back over the version the new one
// recorded: its layers would stay on S3 for good, unreferenced.
func TestSharedIndexKeepsWhatAnotherServerRecorded(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	up := newImageUpstream(t, "1.2.3", "1.2.4", "1.3.0")
	store := newSharedStore()
	files := store.contextStore.memStore

	before := newStoredRegistry(up, store.view(), func() string { return "1.2.3" })
	warmOnce(t, before)

	after := newStoredRegistry(up, store.view(), func() string { return "1.3.0" })
	warmOnce(t, after)
	r.Equal([]string{"1.2.3", "1.3.0"}, storedVersions(t, files))

	// The old server serves a pinned version, which rewrites the index.
	rec := do(t, before, http.MethodGet, "/v2/solidping/manifests/1.2.4")
	r.Equal(http.StatusOK, rec.Code)
	r.Eventually(func() bool { return files.hasBlob(up.image("1.2.4").layerDigest) },
		5*time.Second, 5*time.Millisecond)
	waitIdle(t, up)

	r.Equal([]string{"1.2.3", "1.2.4"}, storedVersions(t, files), "two versions are kept")
	r.False(files.has("blobs/"+strings.TrimPrefix(up.image("1.3.0").layerDigest, "sha256:")),
		"the layers of the version that left the index are deleted")
}

// TestUnreadableIndexIsNotReplaced: a storage error while reading the index is
// not an empty index. Nothing is recorded or swept until it can be read.
func TestUnreadableIndexIsNotReplaced(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	up := newImageUpstream(t, "1.2.3", "1.3.0")
	store := newSharedStore()
	files := store.contextStore.memStore

	warmOnce(t, newStoredRegistry(up, store.view(), func() string { return "1.2.3" }))

	layer := "blobs/" + strings.TrimPrefix(up.image("1.2.3").layerDigest, "sha256:")
	store.modTimes[layer] = time.Now().Add(-48 * time.Hour)

	failing := true
	store.onRead = func(key string) error {
		if failing && key == "index.json" {
			return errStoreRead
		}

		return nil
	}

	restarted := newStoredRegistry(up, store.view(), func() string { return "1.3.0" })
	restarted.SweepOrphans(t.Context())
	warmOnce(t, restarted)

	r.Equal([]string{"1.2.3"}, storedVersions(t, files), "the stored index is left alone")
	r.True(files.has(layer), "nothing is swept")

	failing = false

	warmOnce(t, restarted)
	r.Equal([]string{"1.2.3", "1.3.0"}, storedVersions(t, files), "recorded once the index can be read")
}

// TestSharedStoreSweep: on a shared store the unreferenced layers are deleted
// too, except the recent ones, which another server may be working on.
func TestSharedStoreSweep(t *testing.T) {
	t.Parallel()
	r := require.New(t)

	up := newImageUpstream(t, "1.2.3")
	store := newSharedStore()
	files := store.contextStore.memStore

	warmOnce(t, newStoredRegistry(up, store.view(), func() string { return "1.2.3" }))

	kept := up.image("1.2.3").layerDigest
	store.modTimes["blobs/"+strings.TrimPrefix(kept, "sha256:")] = time.Now().Add(-48 * time.Hour)

	old, recent := "blobs/"+strings.Repeat("ab", 32), "blobs/"+strings.Repeat("cd", 32)
	for _, key := range []string{old, old + ".ok", recent} {
		files.files[key] = []byte("orphan")
	}

	store.modTimes[old] = time.Now().Add(-48 * time.Hour)
	store.modTimes[old+".ok"] = store.modTimes[old]

	newStoredRegistry(up, store.view(), func() string { return "1.2.3" }).SweepOrphans(t.Context())

	r.False(files.has(old), "old unreferenced layer deleted")
	r.False(files.has(old + ".ok"))
	r.True(files.has(recent), "recent one kept")
	r.True(files.hasBlob(kept), "referenced layer kept, whatever its age")
}
