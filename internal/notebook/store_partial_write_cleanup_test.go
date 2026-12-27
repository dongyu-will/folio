package notebook

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"howett.net/plist"
)

type testTopicMediaSpec struct {
	topicID    string
	topicTitle string
	noteTitle  string
	image      []byte
}

func createTestMultiTopicMediaMarginDB(t *testing.T, path string, topics []testTopicMediaSpec) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		"CREATE TABLE ZTOPIC (Z_PK INTEGER, ZTOPICID TEXT, ZTITLE TEXT, ZMINDLINKS TEXT)",
		"CREATE TABLE ZBOOKNOTE (Z_PK INTEGER, ZNOTEID TEXT, ZTOPICID TEXT, ZGROUPNOTEID TEXT, ZNOTETITLE TEXT, ZNOTES_TEXT TEXT, ZHIGHLIGHT_TEXT TEXT, ZSTARTPAGE INTEGER, ZMINDLINKS TEXT, ZHIGHLIGHT_PIC BLOB, ZNOTES BLOB)",
		"CREATE TABLE ZMEDIA (ZMD5 TEXT, ZDATA BLOB)",
	} {
		if _, err := db.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	archive := func(objects ...any) []byte {
		data, err := plist.Marshal(map[string]any{
			"$archiver": "NSKeyedArchiver", "$top": map[string]any{"root": plist.UID(1)},
			"$objects": append([]any{"$null"}, objects...),
		}, plist.BinaryFormat)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	for i, spec := range topics {
		noteID := fmt.Sprintf("n-%s", spec.topicID)
		if _, err := db.Exec("INSERT INTO ZTOPIC VALUES (?, ?, ?, ?)", i+1, spec.topicID, spec.topicTitle, noteID); err != nil {
			t.Fatal(err)
		}
		key := fmt.Sprintf("img-%s-%d", spec.topicID, i+1)
		clip := archive(map[string]any{
			"NS.keys": []any{plist.UID(2)}, "NS.objects": []any{plist.UID(3)},
		}, "paint", key)
		if _, err := db.Exec("INSERT INTO ZMEDIA VALUES (?, ?)", key, archive(map[string]any{"NS.data": spec.image})); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(
			"INSERT INTO ZBOOKNOTE VALUES (?, ?, ?, '', ?, ?, '', 1, '', ?, NULL)",
			i+1, noteID, spec.topicID, spec.noteTitle, "Body "+spec.noteTitle, clip,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPartialWriteAllShardsFailureCleanup(t *testing.T) {
	origSpace := availableSpaceFn
	availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
	t.Cleanup(func() { availableSpaceFn = origSpace })

	tmp := t.TempDir()
	imgA1 := makePNG(t, 12, 12, 11)
	imgB1 := makePNG(t, 12, 12, 22)
	imgA2 := makePNG(t, 14, 14, 33)
	imgB2 := makePNG(t, 14, 14, 44)
	imgNew := makePNG(t, 16, 16, 55)

	imgA2Name := fmt.Sprintf("%x.png", sha256.Sum256(imgA2))
	imgB2Name := fmt.Sprintf("%x.png", sha256.Sum256(imgB2))
	imgNewName := fmt.Sprintf("%x.png", sha256.Sum256(imgNew))

	pdfV1 := []byte("%PDF-1.7\n% v1 pdf\n%%EOF\n")
	pdfV2 := []byte("%PDF-1.7\n% v2 pdf\n%%EOF\n")
	pdfNewOnly := []byte("%PDF-1.7\n% new only pdf\n%%EOF\n")
	pdfV2ID := fmt.Sprintf("%x", sha256.Sum256(pdfV2))
	pdfNewOnlyID := fmt.Sprintf("%x", sha256.Sum256(pdfNewOnly))

	dbV1Path := filepath.Join(tmp, "v1.marginnotes")
	createTestMultiTopicMediaMarginDB(t, dbV1Path, []testTopicMediaSpec{
		{topicID: "topic-a", topicTitle: "Book A", noteTitle: "A v1", image: imgA1},
		{topicID: "topic-b", topicTitle: "Book B", noteTitle: "B v1", image: imgB1},
	})
	dbV1Bytes, err := os.ReadFile(dbV1Path)
	if err != nil {
		t.Fatal(err)
	}
	pkgV1Path := filepath.Join(tmp, "v1.marginpkg")
	if err := os.WriteFile(pkgV1Path, buildTestMarginPkg(t, dbV1Bytes, "doc-v1.pdf", pdfV1), 0600); err != nil {
		t.Fatal(err)
	}

	dbV2Path := filepath.Join(tmp, "v2.marginnotes")
	createTestMultiTopicMediaMarginDB(t, dbV2Path, []testTopicMediaSpec{
		{topicID: "topic-a", topicTitle: "Book A", noteTitle: "A v2", image: imgA2},
		{topicID: "topic-b", topicTitle: "Book B", noteTitle: "B v2", image: imgB2},
	})
	dbV2Bytes, err := os.ReadFile(dbV2Path)
	if err != nil {
		t.Fatal(err)
	}
	pkgV2Path := filepath.Join(tmp, "v2.marginpkg")
	if err := os.WriteFile(pkgV2Path, buildTestMarginPkg(t, dbV2Bytes, "doc-v2.pdf", pdfV2), 0600); err != nil {
		t.Fatal(err)
	}

	t.Run("overwritten shard preserves its media and PDF while unwritten shard media is deleted", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory permission test")
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgV1Path); err != nil {
			t.Fatalf("seed v1 import failed: %v", err)
		}

		booksDir := filepath.Clean(store.booksDir())
		booksSyncs := 0
		hookSyncFns(t, nil, func(d string) error {
			if err := syncDir(d); err != nil {
				return err
			}
			if filepath.Clean(d) == booksDir {
				booksSyncs++
				if booksSyncs == 1 {
					// topic-a shard has been overwritten; block topic-b shard creation.
					if err := os.Chmod(booksDir, 0500); err != nil {
						return err
					}
				}
			}
			return nil
		})
		t.Cleanup(func() { _ = os.Chmod(booksDir, 0700) })

		if _, err := store.Import(pkgV2Path); err == nil {
			t.Fatal("expected v2 import to fail on second shard write")
		}

		// Overwritten shard (topic-a) references imgA2 and pdfV2: both must remain on disk.
		if _, err := os.Stat(store.MediaPath(imgA2Name)); err != nil {
			t.Fatalf("expected overwritten shard media %s preserved, err=%v", imgA2Name, err)
		}
		if _, err := os.Stat(store.DocumentPath(pdfV2ID)); err != nil {
			t.Fatalf("expected overwritten shard PDF %s preserved, err=%v", pdfV2ID, err)
		}
		// Unwritten shard (topic-b) media imgB2 is not referenced by any live shard: must be removed.
		if _, err := os.Stat(store.MediaPath(imgB2Name)); !os.IsNotExist(err) {
			t.Fatalf("expected unwritten shard media %s removed, stat err=%v", imgB2Name, err)
		}

		// Verify zero dangling references across the persisted library.
		lib, err := store.Read()
		if err != nil {
			t.Fatalf("store.Read after partial write failed: %v", err)
		}
		for media := range referencedMedia(lib.Books) {
			if _, err := os.Stat(store.MediaPath(media)); err != nil {
				t.Fatalf("dangling media reference %s after partial write: %v", media, err)
			}
		}
		for docID := range referencedDocuments(lib.Books) {
			if _, err := os.Stat(store.DocumentPath(docID)); err != nil {
				t.Fatalf("dangling PDF reference %s after partial write: %v", docID, err)
			}
		}

		// Resolve write error and retry the same import: should finish cleanly and restore imgB2.
		if err := os.Chmod(booksDir, 0700); err != nil {
			t.Fatal(err)
		}
		booksSyncs = 99
		res, err := store.Import(pkgV2Path)
		if err != nil {
			t.Fatalf("retry v2 import failed: %v", err)
		}
		if res.Updated != 1 {
			t.Fatalf("expected retry to update remaining 1 book, got Updated=%d Added=%d", res.Updated, res.Added)
		}
		for _, name := range []string{imgA2Name, imgB2Name} {
			if _, err := os.Stat(store.MediaPath(name)); err != nil {
				t.Fatalf("expected media %s present after retry, err=%v", name, err)
			}
		}
		if _, err := os.Stat(store.DocumentPath(pdfV2ID)); err != nil {
			t.Fatalf("expected PDF %s present after retry, err=%v", pdfV2ID, err)
		}
	})

	t.Run("index write failure before rename preserves overwritten shard and deletes unindexed new shard media and PDF", func(t *testing.T) {
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgV1Path); err != nil {
			t.Fatalf("seed v1 import failed: %v", err)
		}

		// Case 1: Only a brand-new book (topic-new) with its own PDF; writeIndex fails before rename.
		dbNewPath := filepath.Join(tmp, "new-only.marginnotes")
		createTestMultiTopicMediaMarginDB(t, dbNewPath, []testTopicMediaSpec{
			{topicID: "topic-new", topicTitle: "Book New", noteTitle: "New v1", image: imgNew},
		})
		dbNewBytes, err := os.ReadFile(dbNewPath)
		if err != nil {
			t.Fatal(err)
		}
		pkgNewPath := filepath.Join(tmp, "new-only.marginpkg")
		if err := os.WriteFile(pkgNewPath, buildTestMarginPkg(t, dbNewBytes, "new-only.pdf", pdfNewOnly), 0600); err != nil {
			t.Fatal(err)
		}

		storeRoot := filepath.Clean(store.dir)
		boom := errors.New("simulated index file sync EIO")
		hookSyncFns(t, func(f *os.File) error {
			if filepath.Clean(filepath.Dir(f.Name())) == storeRoot {
				return boom
			}
			return f.Sync()
		}, nil)

		if _, err := store.Import(pkgNewPath); !errors.Is(err, boom) {
			t.Fatalf("expected index file sync error %v, got %v", boom, err)
		}
		// index.json was not renamed, so topic-new is unindexed; imgNew and pdfNewOnly must be removed.
		if _, err := os.Stat(store.MediaPath(imgNewName)); !os.IsNotExist(err) {
			t.Fatalf("expected unindexed shard media %s removed, stat err=%v", imgNewName, err)
		}
		if _, err := os.Stat(store.DocumentPath(pdfNewOnlyID)); !os.IsNotExist(err) {
			t.Fatalf("expected unindexed shard PDF %s removed, stat err=%v", pdfNewOnlyID, err)
		}

		// Case 2: Overwrite existing topic-a AND write unindexed topic-new; writeIndex fails before rename.
		dbMixedPath := filepath.Join(tmp, "mixed.marginnotes")
		createTestMultiTopicMediaMarginDB(t, dbMixedPath, []testTopicMediaSpec{
			{topicID: "topic-a", topicTitle: "Book A", noteTitle: "A v2", image: imgA2},
			{topicID: "topic-new", topicTitle: "Book New", noteTitle: "New v1", image: imgNew},
		})
		dbMixedBytes, err := os.ReadFile(dbMixedPath)
		if err != nil {
			t.Fatal(err)
		}
		pkgMixedPath := filepath.Join(tmp, "mixed.marginpkg")
		if err := os.WriteFile(pkgMixedPath, buildTestMarginPkg(t, dbMixedBytes, "doc-v2.pdf", pdfV2), 0600); err != nil {
			t.Fatal(err)
		}

		if _, err := store.Import(pkgMixedPath); !errors.Is(err, boom) {
			t.Fatalf("expected index file sync error %v, got %v", boom, err)
		}
		// Overwritten existing shard topic-a is live in index.json -> imgA2 and pdfV2 must be preserved.
		if _, err := os.Stat(store.MediaPath(imgA2Name)); err != nil {
			t.Fatalf("expected overwritten shard media %s preserved, err=%v", imgA2Name, err)
		}
		if _, err := os.Stat(store.DocumentPath(pdfV2ID)); err != nil {
			t.Fatalf("expected overwritten shard PDF %s preserved, err=%v", pdfV2ID, err)
		}
		// Unindexed topic-new media imgNew must be removed.
		if _, err := os.Stat(store.MediaPath(imgNewName)); !os.IsNotExist(err) {
			t.Fatalf("expected unindexed shard media %s removed, stat err=%v", imgNewName, err)
		}
	})

	t.Run("index dir sync failure after rename preserves newly indexed shard media and PDF", func(t *testing.T) {
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgV1Path); err != nil {
			t.Fatalf("seed v1 import failed: %v", err)
		}

		dbNewPath := filepath.Join(tmp, "new-post-rename.marginnotes")
		createTestMultiTopicMediaMarginDB(t, dbNewPath, []testTopicMediaSpec{
			{topicID: "topic-new", topicTitle: "Book New", noteTitle: "New v1", image: imgNew},
		})
		dbNewBytes, err := os.ReadFile(dbNewPath)
		if err != nil {
			t.Fatal(err)
		}
		pkgNewPath := filepath.Join(tmp, "new-post-rename.marginpkg")
		if err := os.WriteFile(pkgNewPath, buildTestMarginPkg(t, dbNewBytes, "new-only.pdf", pdfNewOnly), 0600); err != nil {
			t.Fatal(err)
		}

		storeRoot := filepath.Clean(store.dir)
		boom := errors.New("simulated index dir sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == storeRoot {
				return boom
			}
			return syncDir(d)
		})

		if _, err := store.Import(pkgNewPath); !errors.Is(err, boom) {
			t.Fatalf("expected index dir sync error %v, got %v", boom, err)
		}
		// index.json rename already succeeded before dir sync failed, so topic-new is live on disk.
		if _, err := os.Stat(store.MediaPath(imgNewName)); err != nil {
			t.Fatalf("expected live indexed shard media %s preserved, err=%v", imgNewName, err)
		}
		if _, err := os.Stat(store.DocumentPath(pdfNewOnlyID)); err != nil {
			t.Fatalf("expected live indexed shard PDF %s preserved, err=%v", pdfNewOnlyID, err)
		}
	})

	t.Run("fallback when on-disk read fails during cleanup preserves persisted and written shards", func(t *testing.T) {
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgV1Path); err != nil {
			t.Fatalf("seed v1 import failed: %v", err)
		}

		booksDir := filepath.Clean(store.booksDir())
		topicBPath := filepath.Join(booksDir, bookFileName("topic:topic-b"))
		booksSyncs := 0
		hookSyncFns(t, nil, func(d string) error {
			if err := syncDir(d); err != nil {
				return err
			}
			if filepath.Clean(d) == booksDir {
				booksSyncs++
				if booksSyncs == 1 {
					// topic-a shard succeeded. Now replace topic-b shard with a directory
					// so writeBook(topic-b) fails AND corrupt index.json so s.read() fails during cleanup.
					if err := os.Remove(topicBPath); err != nil {
						return err
					}
					if err := os.Mkdir(topicBPath, 0700); err != nil {
						return err
					}
					if err := os.WriteFile(store.indexPath(), []byte("{corrupt"), 0600); err != nil {
						return err
					}
				}
			}
			return nil
		})

		if _, err := store.Import(pkgV2Path); err == nil {
			t.Fatal("expected v2 import to fail on second shard write")
		}

		// Conservative fallback must preserve writtenBooks (topic-a v2 -> imgA2, pdfV2)...
		if _, err := os.Stat(store.MediaPath(imgA2Name)); err != nil {
			t.Fatalf("expected written shard media %s preserved on read fallback, err=%v", imgA2Name, err)
		}
		if _, err := os.Stat(store.DocumentPath(pdfV2ID)); err != nil {
			t.Fatalf("expected written shard PDF %s preserved on read fallback, err=%v", pdfV2ID, err)
		}
		// ...while still removing media only referenced by the unwritten shard (topic-b v2 -> imgB2).
		if _, err := os.Stat(store.MediaPath(imgB2Name)); !os.IsNotExist(err) {
			t.Fatalf("expected unwritten shard media %s removed even on read fallback, stat err=%v", imgB2Name, err)
		}
	})

	t.Run("partial writeAllShards failure respects concurrent inFlightMedia and inFlightDocuments", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory permission test")
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgV1Path); err != nil {
			t.Fatalf("seed v1 import failed: %v", err)
		}

		// Simulate another concurrent import holding imgB2 and pdfNewOnly in flight.
		store.addInFlightMedia(imgB2Name)
		t.Cleanup(func() { store.releaseInFlightMedia(imgB2Name) })
		if _, _, created, err := store.saveDocument(context.Background(), bytes.NewReader(pdfNewOnly), "Concurrent", int64(len(pdfNewOnly)), nil); err != nil || !created {
			t.Fatalf("saveDocument concurrent PDF failed: created=%v err=%v", created, err)
		}
		t.Cleanup(func() { store.releaseInFlightDocument(pdfNewOnlyID) })

		booksDir := filepath.Clean(store.booksDir())
		booksSyncs := 0
		hookSyncFns(t, nil, func(d string) error {
			if err := syncDir(d); err != nil {
				return err
			}
			if filepath.Clean(d) == booksDir {
				booksSyncs++
				if booksSyncs == 1 {
					if err := os.Chmod(booksDir, 0500); err != nil {
						return err
					}
				}
			}
			return nil
		})
		t.Cleanup(func() { _ = os.Chmod(booksDir, 0700) })

		if _, err := store.Import(pkgV2Path); err == nil {
			t.Fatal("expected v2 import to fail on second shard write")
		}
		if _, err := os.Stat(store.MediaPath(imgB2Name)); err != nil {
			t.Fatalf("expected in-flight media %s preserved, err=%v", imgB2Name, err)
		}
		if _, err := os.Stat(store.DocumentPath(pdfNewOnlyID)); err != nil {
			t.Fatalf("expected in-flight PDF %s preserved, err=%v", pdfNewOnlyID, err)
		}
	})
}

func TestRetryImportUnchangedSourceRestoresMissingMediaAndSyncs(t *testing.T) {
	origSpace := availableSpaceFn
	availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
	t.Cleanup(func() { availableSpaceFn = origSpace })

	tmp := t.TempDir()
	img1 := makePNG(t, 12, 12, 61)
	img2 := makePNG(t, 12, 12, 62)
	img1Name := fmt.Sprintf("%x.png", sha256.Sum256(img1))
	img2Name := fmt.Sprintf("%x.png", sha256.Sum256(img2))

	dbPath := filepath.Join(tmp, "retry.marginnotes")
	createTestMultiMediaMarginDB(t, dbPath, "topic-retry", "Retry Book", [][]byte{img1, img2})
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	pdfBytes := []byte("%PDF-1.7\n% retry pdf\n%%EOF\n")
	pkgPath := filepath.Join(tmp, "retry.marginpkg")
	if err := os.WriteFile(pkgPath, buildTestMarginPkg(t, dbBytes, "retry.pdf", pdfBytes), 0600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "marginpkg", path: pkgPath},
		{name: "marginnotes", path: dbPath},
	} {
		t.Run(tc.name+" restores missing referenced media and syncs media dir", func(t *testing.T) {
			store := NewStore(filepath.Join(t.TempDir(), "store"))
			if _, err := store.Import(tc.path); err != nil {
				t.Fatalf("initial import failed: %v", err)
			}
			// Delete one referenced media file to simulate missing attachment before retry.
			if err := os.Remove(store.MediaPath(img1Name)); err != nil {
				t.Fatalf("failed to remove %s: %v", img1Name, err)
			}

			mediaDir := filepath.Clean(store.mediaDir())
			var syncedDirs []string
			hookSyncFns(t, nil, func(d string) error {
				syncedDirs = append(syncedDirs, filepath.Clean(d))
				return syncDir(d)
			})

			res, err := store.Import(tc.path)
			if err != nil {
				t.Fatalf("retry import failed: %v", err)
			}
			if res.Added != 0 || res.Updated != 0 {
				t.Fatalf("expected unchanged sameSource path (Added=0, Updated=0), got Added=%d Updated=%d", res.Added, res.Updated)
			}
			gotBytes, err := os.ReadFile(store.MediaPath(img1Name))
			if err != nil {
				t.Fatalf("expected missing media %s restored on disk, err=%v", img1Name, err)
			}
			if !bytes.Equal(gotBytes, img1) {
				t.Fatalf("restored media %s content mismatch", img1Name)
			}
			if _, err := os.Stat(store.MediaPath(img2Name)); err != nil {
				t.Fatalf("expected existing media %s preserved, err=%v", img2Name, err)
			}
			if !slices.Contains(syncedDirs, mediaDir) {
				t.Fatalf("expected media dir %s to be synced on retry media restoration, synced=%v", mediaDir, syncedDirs)
			}

			// A subsequent retry when all media already exists should not redundantly sync media dir.
			syncedDirs = nil
			if _, err := store.Import(tc.path); err != nil {
				t.Fatalf("second retry import failed: %v", err)
			}
			if slices.Contains(syncedDirs, mediaDir) {
				t.Fatalf("did not expect redundant media dir sync when no media was recreated, synced=%v", syncedDirs)
			}
		})
	}

	t.Run("unchanged retry returns error when media dir sync fails while keeping referenced media", func(t *testing.T) {
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgPath); err != nil {
			t.Fatalf("initial import failed: %v", err)
		}
		if err := os.Remove(store.MediaPath(img1Name)); err != nil {
			t.Fatal(err)
		}

		mediaDir := filepath.Clean(store.mediaDir())
		boom := errors.New("simulated media dir sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == mediaDir {
				return boom
			}
			return syncDir(d)
		})

		if _, err := store.Import(pkgPath); !errors.Is(err, boom) {
			t.Fatalf("expected media dir sync error %v, got %v", boom, err)
		}
		if _, err := os.Stat(store.MediaPath(img1Name)); err != nil {
			t.Fatalf("expected recreated referenced media %s preserved even when sync fails, err=%v", img1Name, err)
		}
	})
}
