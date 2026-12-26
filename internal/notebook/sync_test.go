package notebook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func hookSyncFns(t *testing.T, onFile func(*os.File) error, onDir func(string) error) {
	t.Helper()
	origFile := syncFileFn
	origDir := syncDirFn
	if onFile != nil {
		syncFileFn = onFile
	}
	if onDir != nil {
		syncDirFn = onDir
	}
	t.Cleanup(func() {
		syncFileFn = origFile
		syncDirFn = origDir
	})
}

func TestWriteDrawingCheckpointSyncsDrawingsBeforeRemovingJournal(t *testing.T) {
	t.Run("sync-before-remove", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const bookID = "book-sync-order"
		path := store.canvasPath(bookID)
		drawingsDir := filepath.Dir(path)
		jDir := journalDir(path)

		d1 := Drawing{Ink: []Stroke{{Color: "#1e2530", Points: []InkPoint{{X: 1, Y: 2, Pressure: 0.5}}}}}
		if err := store.SaveDrawingChange(bookID, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(jDir); err != nil {
			t.Fatalf("expected journal dir to exist before checkpoint: %v", err)
		}

		var syncedDirs []string
		journalExistedDuringDrawingsSync := false
		hookSyncFns(t, nil, func(d string) error {
			syncedDirs = append(syncedDirs, filepath.Clean(d))
			if filepath.Clean(d) == filepath.Clean(drawingsDir) {
				if _, err := os.Stat(jDir); err == nil {
					journalExistedDuringDrawingsSync = true
				}
			}
			return syncDir(d)
		})

		if err := store.writeDrawingCheckpoint(path, d1, 1); err != nil {
			t.Fatalf("writeDrawingCheckpoint failed: %v", err)
		}
		if !slices.Contains(syncedDirs, filepath.Clean(drawingsDir)) {
			t.Fatalf("expected drawings dir %q to be synced, got %v", drawingsDir, syncedDirs)
		}
		if !journalExistedDuringDrawingsSync {
			t.Fatal("expected journalDir to still exist when drawings/ was synced")
		}
		if _, err := os.Stat(jDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected journalDir to be removed after checkpoint sync, got err=%v", err)
		}
	})

	t.Run("sync-error-preserves-journal", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const bookID = "book-sync-error"
		path := store.canvasPath(bookID)
		drawingsDir := filepath.Dir(path)
		jDir := journalDir(path)

		d1 := Drawing{Ink: []Stroke{{Color: "#1e2530", Points: []InkPoint{{X: 3, Y: 4, Pressure: 0.5}}}}}
		if err := store.SaveDrawingChange(bookID, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}

		boom := errors.New("simulated drawings dir sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == filepath.Clean(drawingsDir) {
				return boom
			}
			return syncDir(d)
		})

		if err := store.writeDrawingCheckpoint(path, d1, 1); !errors.Is(err, boom) {
			t.Fatalf("writeDrawingCheckpoint error = %v, want %v", err, boom)
		}
		if _, err := os.Stat(jDir); err != nil {
			t.Fatalf("journalDir should remain intact when drawings/ sync fails: %v", err)
		}
	})
}

func TestWriteAllShardsSyncsBooksBeforeUpdatingIndex(t *testing.T) {
	t.Run("books-synced-before-index", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		booksDir := filepath.Clean(store.booksDir())
		rootDir := filepath.Clean(dir)

		var syncedDirs []string
		indexMissingDuringBooksSync := false
		hookSyncFns(t, nil, func(d string) error {
			clean := filepath.Clean(d)
			syncedDirs = append(syncedDirs, clean)
			if clean == booksDir {
				if _, err := os.Stat(store.indexPath()); errors.Is(err, os.ErrNotExist) {
					indexMissingDuringBooksSync = true
				}
			}
			return syncDir(d)
		})

		lib := Library{Books: []Book{{ID: "book-1", Title: "Book One"}}}
		if err := store.writeAllShards(lib, map[string]bool{"book-1": true}); err != nil {
			t.Fatalf("writeAllShards failed: %v", err)
		}
		booksIdx := slices.Index(syncedDirs, booksDir)
		rootIdx := slices.Index(syncedDirs, rootDir)
		if booksIdx < 0 || rootIdx < 0 || booksIdx >= rootIdx {
			t.Fatalf("expected books/ sync before root index dir sync, got %v", syncedDirs)
		}
		if !indexMissingDuringBooksSync {
			t.Fatal("expected index.json not to be written before books/ sync completed")
		}
		raw, err := os.ReadFile(store.indexPath())
		if err != nil {
			t.Fatalf("expected index.json after writeAllShards: %v", err)
		}
		var idx libraryIndex
		if err := json.Unmarshal(raw, &idx); err != nil || len(idx.Books) != 1 || idx.Books[0].ID != "book-1" {
			t.Fatalf("unexpected index.json: %+v, err=%v", idx, err)
		}
	})

	t.Run("books-sync-error-aborts-index-update", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		booksDir := filepath.Clean(store.booksDir())

		boom := errors.New("simulated books dir sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == booksDir {
				return boom
			}
			return syncDir(d)
		})

		lib := Library{Books: []Book{{ID: "book-fail", Title: "Will Fail"}}}
		if err := store.writeAllShards(lib, map[string]bool{"book-fail": true}); !errors.Is(err, boom) {
			t.Fatalf("writeAllShards error = %v, want %v", err, boom)
		}
		if _, err := os.Stat(store.indexPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("index.json must not be written if books/ sync fails, got err=%v", err)
		}
	})
}

func TestWriteImmutableFileSyncsNewAndSkipsExisting(t *testing.T) {
	mediaDir := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(mediaDir, "abcd1234.png")
	payload := []byte("fake-png-bytes")

	var events []string
	hookSyncFns(
		t,
		func(f *os.File) error {
			events = append(events, "file:"+filepath.Dir(f.Name()))
			return f.Sync()
		},
		func(d string) error {
			events = append(events, "dir:"+filepath.Clean(d))
			return syncDir(d)
		},
	)

	created, err := writeImmutableFile(target, payload)
	if err != nil || !created {
		t.Fatalf("first writeImmutableFile = (%v, %v), want (true, nil)", created, err)
	}
	wantEvents := []string{"file:" + filepath.Clean(mediaDir), "dir:" + filepath.Clean(mediaDir)}
	if !slices.Equal(events, wantEvents) {
		t.Fatalf("first write sync events = %v, want %v", events, wantEvents)
	}

	events = nil
	created, err = writeImmutableFile(target, payload)
	if err != nil || created {
		t.Fatalf("second writeImmutableFile = (%v, %v), want (false, nil)", created, err)
	}
	if len(events) != 0 {
		t.Fatalf("expected existing immutable target to skip file and dir sync, got %v", events)
	}
}

func TestSaveDocumentAndSaveDocumentFromPathSyncFileAndDir(t *testing.T) {
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF\n")

	t.Run("saveDocument", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		docsDir := filepath.Clean(filepath.Join(dir, "documents"))

		var events []string
		hookSyncFns(
			t,
			func(f *os.File) error {
				events = append(events, "file:"+filepath.Clean(filepath.Dir(f.Name())))
				return f.Sync()
			},
			func(d string) error {
				events = append(events, "dir:"+filepath.Clean(d))
				return syncDir(d)
			},
		)

		doc, _, err := store.saveDocument(context.Background(), bytes.NewReader(pdfBytes), "Test PDF", int64(len(pdfBytes)), nil)
		if err != nil {
			t.Fatalf("saveDocument failed: %v", err)
		}
		if _, err := os.Stat(store.DocumentPath(doc.ID)); err != nil {
			t.Fatalf("saved PDF missing: %v", err)
		}
		want := []string{"file:" + docsDir, "dir:" + docsDir}
		if !slices.Equal(events, want) {
			t.Fatalf("saveDocument sync events = %v, want %v", events, want)
		}

		// Duplicate PDF does not rename or re-sync documents/.
		events = nil
		if _, _, err := store.saveDocument(context.Background(), bytes.NewReader(pdfBytes), "Test PDF", int64(len(pdfBytes)), nil); err != nil {
			t.Fatalf("duplicate saveDocument failed: %v", err)
		}
		if slices.Contains(events, "dir:"+docsDir) {
			t.Fatalf("duplicate saveDocument should not re-sync documents/, got %v", events)
		}
	})

	t.Run("saveDocumentFromPath-canMove", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		docsDir := filepath.Clean(filepath.Join(dir, "documents"))

		src1 := filepath.Join(dir, "source1.pdf")
		if err := os.WriteFile(src1, pdfBytes, 0600); err != nil {
			t.Fatal(err)
		}

		var events []string
		hookSyncFns(
			t,
			func(f *os.File) error {
				events = append(events, "file:"+filepath.Clean(f.Name()))
				return f.Sync()
			},
			func(d string) error {
				events = append(events, "dir:"+filepath.Clean(d))
				return syncDir(d)
			},
		)

		doc, _, err := store.saveDocumentFromPath(context.Background(), src1, "Moved PDF", true, nil)
		if err != nil {
			t.Fatalf("saveDocumentFromPath(canMove=true) failed: %v", err)
		}
		dst := filepath.Clean(store.DocumentPath(doc.ID))
		want := []string{"file:" + dst, "dir:" + docsDir}
		if !slices.Equal(events, want) {
			t.Fatalf("saveDocumentFromPath(canMove=true) sync events = %v, want %v", events, want)
		}

		// Duplicate import with canMove=true skips both file and dir sync.
		src2 := filepath.Join(dir, "source2.pdf")
		if err := os.WriteFile(src2, pdfBytes, 0600); err != nil {
			t.Fatal(err)
		}
		events = nil
		if _, _, err := store.saveDocumentFromPath(context.Background(), src2, "Moved PDF", true, nil); err != nil {
			t.Fatalf("duplicate saveDocumentFromPath(canMove=true) failed: %v", err)
		}
		if len(events) != 0 {
			t.Fatalf("duplicate saveDocumentFromPath(canMove=true) should skip syncs, got %v", events)
		}
	})
}
