package notebook

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"howett.net/plist"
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
		bookUnpublishedDuringBooksSync := false
		hookSyncFns(t, nil, func(d string) error {
			clean := filepath.Clean(d)
			syncedDirs = append(syncedDirs, clean)
			if clean == booksDir {
				raw, err := os.ReadFile(store.indexPath())
				if errors.Is(err, os.ErrNotExist) {
					bookUnpublishedDuringBooksSync = true
				} else if err == nil {
					var idx libraryIndex
					if json.Unmarshal(raw, &idx) == nil && len(idx.Books) == 0 {
						bookUnpublishedDuringBooksSync = true
					}
				}
			}
			return syncDir(d)
		})

		lib := Library{Books: []Book{{ID: "book-1", Title: "Book One"}}}
		if err := store.writeAllShards(lib, map[string]bool{"book-1": true}); err != nil {
			t.Fatalf("writeAllShards failed: %v", err)
		}
		booksIdx := slices.Index(syncedDirs, booksDir)
		lastRootIdx := -1
		for i, d := range syncedDirs {
			if d == rootDir {
				lastRootIdx = i
			}
		}
		if booksIdx < 0 || lastRootIdx < 0 || booksIdx >= lastRootIdx {
			t.Fatalf("expected books/ sync before final root index dir sync, got %v", syncedDirs)
		}
		if !bookUnpublishedDuringBooksSync {
			t.Fatal("expected book-1 not to be published in index.json before books/ sync completed")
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
		if raw, err := os.ReadFile(store.indexPath()); err == nil {
			var idx libraryIndex
			if err := json.Unmarshal(raw, &idx); err != nil {
				t.Fatalf("unexpected invalid index.json: %v", err)
			}
			if len(idx.Books) != 0 {
				t.Fatalf("index.json must not publish book-fail if books/ sync fails, got %+v", idx.Books)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected index.json stat error: %v", err)
		}
	})
}

func createTestMultiMediaMarginDB(t *testing.T, path, topicID, topicTitle string, images [][]byte) {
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
	if _, err := db.Exec("INSERT INTO ZTOPIC VALUES (1, ?, ?, ?)", topicID, topicTitle, "n1"); err != nil {
		t.Fatal(err)
	}
	for i, img := range images {
		key := fmt.Sprintf("img-key-%d", i+1)
		clip := archive(map[string]any{
			"NS.keys": []any{plist.UID(2)}, "NS.objects": []any{plist.UID(3)},
		}, "paint", key)
		if _, err := db.Exec("INSERT INTO ZMEDIA VALUES (?, ?)", key, archive(map[string]any{"NS.data": img})); err != nil {
			t.Fatal(err)
		}
		noteID := fmt.Sprintf("n%d", i+1)
		if _, err := db.Exec(
			"INSERT INTO ZBOOKNOTE VALUES (?, ?, ?, '', ?, ?, '', 1, '', ?, NULL)",
			i+1, noteID, topicID, fmt.Sprintf("Note %d", i+1), fmt.Sprintf("Body %d", i+1), clip,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWriteImmutableFileAndBatchImportMediaSync(t *testing.T) {
	t.Run("writeImmutableFile-skips-per-file-sync", func(t *testing.T) {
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
		if len(events) != 0 {
			t.Fatalf("writeImmutableFile should not perform per-file file/dir sync, got %v", events)
		}

		created, err = writeImmutableFile(target, payload)
		if err != nil || created {
			t.Fatalf("second writeImmutableFile = (%v, %v), want (false, nil)", created, err)
		}
		if len(events) != 0 {
			t.Fatalf("expected existing immutable target to skip sync, got %v", events)
		}
	})

	t.Run("batch-import-syncs-media-dir-once-before-shards", func(t *testing.T) {
		srcDir := t.TempDir()
		dbPath := filepath.Join(srcDir, "batch.marginnotes")
		images := [][]byte{
			makePNG(t, 4, 4, 1),
			makePNG(t, 4, 4, 2),
			makePNG(t, 4, 4, 3),
		}
		createTestMultiMediaMarginDB(t, dbPath, "topic-batch", "Batch Media", images)

		storeDir := t.TempDir()
		store := NewStore(storeDir)
		mediaDir := filepath.Clean(store.mediaDir())
		booksDir := filepath.Clean(store.booksDir())
		rootDir := filepath.Clean(storeDir)

		var mediaFileSyncs int
		var mediaDirSyncs int
		var syncedDirs []string
		indexMissingDuringMediaSync := false
		hookSyncFns(
			t,
			func(f *os.File) error {
				if filepath.Clean(filepath.Dir(f.Name())) == mediaDir {
					mediaFileSyncs++
				}
				return f.Sync()
			},
			func(d string) error {
				clean := filepath.Clean(d)
				syncedDirs = append(syncedDirs, clean)
				if clean == mediaDir {
					mediaDirSyncs++
					if _, err := os.Stat(store.indexPath()); errors.Is(err, os.ErrNotExist) {
						indexMissingDuringMediaSync = true
					}
				}
				return syncDir(d)
			},
		)

		if _, err := store.Import(dbPath); err != nil {
			t.Fatalf("Import failed: %v", err)
		}
		if mediaFileSyncs != 0 {
			t.Fatalf("expected 0 per-file fsyncs in media/, got %d", mediaFileSyncs)
		}
		if mediaDirSyncs != 1 {
			t.Fatalf("expected exactly 1 dir fsync on media/, got %d (dirs=%v)", mediaDirSyncs, syncedDirs)
		}
		mediaIdx := slices.Index(syncedDirs, mediaDir)
		booksIdx := slices.Index(syncedDirs, booksDir)
		lastRootIdx := -1
		for i, d := range syncedDirs {
			if d == rootDir {
				lastRootIdx = i
			}
		}
		if mediaIdx < 0 || booksIdx < 0 || lastRootIdx < 0 || !(mediaIdx < booksIdx && booksIdx < lastRootIdx) {
			t.Fatalf("expected sync order media/ -> books/ -> final root index, got %v", syncedDirs)
		}
		if !indexMissingDuringMediaSync {
			t.Fatal("expected index.json not to exist when media/ was synced")
		}
	})

	t.Run("batch-import-media-sync-error-aborts-shards", func(t *testing.T) {
		srcDir := t.TempDir()
		dbPath := filepath.Join(srcDir, "batch-err.marginnotes")
		createTestMultiMediaMarginDB(t, dbPath, "topic-batch-err", "Batch Err", [][]byte{makePNG(t, 4, 4, 9)})

		store := NewStore(t.TempDir())
		mediaDir := filepath.Clean(store.mediaDir())
		boom := errors.New("simulated media dir sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == mediaDir {
				return boom
			}
			return syncDir(d)
		})

		if _, err := store.Import(dbPath); !errors.Is(err, boom) {
			t.Fatalf("Import error = %v, want %v", err, boom)
		}
		if _, err := os.Stat(store.indexPath()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("index.json must not be written if media/ sync fails, got err=%v", err)
		}
	})
}

func TestAddExcerptNoteSyncsClipAndMediaBeforeBook(t *testing.T) {
	storeDir := t.TempDir()
	store := NewStore(storeDir)
	lib := Library{Books: []Book{{ID: "book-excerpt", Title: "Excerpt Book"}}}
	if err := store.writeAllShards(lib, map[string]bool{"book-excerpt": true}); err != nil {
		t.Fatalf("seed writeAllShards failed: %v", err)
	}

	mediaDir := filepath.Clean(store.mediaDir())
	booksDir := filepath.Clean(store.booksDir())
	rootDir := filepath.Clean(storeDir)
	clipPNG := makePNG(t, 8, 8, 7)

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

	if _, _, err := store.AddExcerptNote("book-excerpt", ExcerptNoteInput{
		Title:   "First Clip",
		ClipPNG: clipPNG,
	}); err != nil {
		t.Fatalf("AddExcerptNote first failed: %v", err)
	}
	wantFirst := []string{"file:" + mediaDir, "dir:" + mediaDir, "file:" + booksDir, "dir:" + booksDir, "file:" + rootDir, "dir:" + rootDir}
	if !slices.Equal(events, wantFirst) {
		t.Fatalf("first AddExcerptNote sync events = %v, want %v", events, wantFirst)
	}

	// Reusing the same clip PNG skips clip file and media/ dir sync.
	events = nil
	if _, _, err := store.AddExcerptNote("book-excerpt", ExcerptNoteInput{
		Title:   "Second Clip Same PNG",
		ClipPNG: clipPNG,
	}); err != nil {
		t.Fatalf("AddExcerptNote second failed: %v", err)
	}
	wantSecond := []string{"file:" + booksDir, "dir:" + booksDir, "file:" + rootDir, "dir:" + rootDir}
	if !slices.Equal(events, wantSecond) {
		t.Fatalf("second AddExcerptNote sync events = %v, want %v", events, wantSecond)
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

		doc, _, _, err := store.saveDocument(context.Background(), bytes.NewReader(pdfBytes), "Test PDF", int64(len(pdfBytes)), nil)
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
		if _, _, _, err := store.saveDocument(context.Background(), bytes.NewReader(pdfBytes), "Test PDF", int64(len(pdfBytes)), nil); err != nil {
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
		dstMissingDuringFileSync := false
		dstPresentDuringDirSync := false
		hookSyncFns(
			t,
			func(f *os.File) error {
				events = append(events, "file:"+filepath.Clean(f.Name()))
				entries, _ := os.ReadDir(docsDir)
				dstMissingDuringFileSync = len(entries) == 0
				return f.Sync()
			},
			func(d string) error {
				events = append(events, "dir:"+filepath.Clean(d))
				entries, _ := os.ReadDir(docsDir)
				dstPresentDuringDirSync = len(entries) == 1
				return syncDir(d)
			},
		)

		doc, _, _, err := store.saveDocumentFromPath(context.Background(), src1, "Moved PDF", true, nil)
		if err != nil {
			t.Fatalf("saveDocumentFromPath(canMove=true) failed: %v", err)
		}
		if _, err := os.Stat(store.DocumentPath(doc.ID)); err != nil {
			t.Fatalf("moved PDF missing: %v", err)
		}
		want := []string{"file:" + filepath.Clean(src1), "dir:" + docsDir}
		if !slices.Equal(events, want) {
			t.Fatalf("saveDocumentFromPath(canMove=true) sync events = %v, want %v", events, want)
		}
		if !dstMissingDuringFileSync {
			t.Fatal("expected source file sync to happen before os.Rename into documents/")
		}
		if !dstPresentDuringDirSync {
			t.Fatal("expected documents/ dir sync to happen after os.Rename")
		}

		// Duplicate import with canMove=true skips both file and dir sync.
		src2 := filepath.Join(dir, "source2.pdf")
		if err := os.WriteFile(src2, pdfBytes, 0600); err != nil {
			t.Fatal(err)
		}
		events = nil
		if _, _, _, err := store.saveDocumentFromPath(context.Background(), src2, "Moved PDF", true, nil); err != nil {
			t.Fatalf("duplicate saveDocumentFromPath(canMove=true) failed: %v", err)
		}
		if len(events) != 0 {
			t.Fatalf("duplicate saveDocumentFromPath(canMove=true) should skip syncs, got %v", events)
		}
	})

	t.Run("saveDocumentFromPath-canMove-sync-error-before-rename", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		docsDir := filepath.Clean(filepath.Join(dir, "documents"))

		src := filepath.Join(dir, "source-fail.pdf")
		if err := os.WriteFile(src, pdfBytes, 0600); err != nil {
			t.Fatal(err)
		}

		boom := errors.New("simulated source file sync EIO")
		dirSynced := false
		hookSyncFns(
			t,
			func(f *os.File) error { return boom },
			func(d string) error {
				dirSynced = true
				return syncDir(d)
			},
		)

		if _, _, _, err := store.saveDocumentFromPath(context.Background(), src, "Fail PDF", true, nil); !errors.Is(err, boom) {
			t.Fatalf("saveDocumentFromPath error = %v, want %v", err, boom)
		}
		if dirSynced {
			t.Fatal("documents/ dir must not be synced when source file sync fails")
		}
		if entries, _ := os.ReadDir(docsDir); len(entries) != 0 {
			t.Fatalf("documents/ must remain empty when source file sync fails, got %d entries", len(entries))
		}
		if _, err := os.Stat(src); err != nil {
			t.Fatalf("source file should remain in place when sync fails before rename: %v", err)
		}
	})
}

func TestSaveDrawingChangeSyncsDrawingsOnlyWhenRecreatingJournal(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	const bookID = "book-journal-recreate"
	path := store.canvasPath(bookID)
	rootDir := filepath.Clean(dir)
	drawingsDir := filepath.Clean(filepath.Dir(path))
	jDir := filepath.Clean(journalDir(path))

	var syncedDirs []string
	hookSyncFns(t, nil, func(d string) error {
		syncedDirs = append(syncedDirs, filepath.Clean(d))
		return syncDir(d)
	})

	stroke := func(x float32) Stroke {
		return Stroke{Color: "#1e2530", Points: []InkPoint{{X: x, Y: x + 1, Pressure: 0.5}}}
	}

	// First stroke creates drawings/ and drawings/<hash>.journal.
	d1 := Drawing{Ink: []Stroke{stroke(1)}}
	if err := store.SaveDrawingChange(bookID, Drawing{}, d1); err != nil {
		t.Fatalf("first SaveDrawingChange failed: %v", err)
	}
	wantFirst := []string{rootDir, drawingsDir, jDir}
	if !slices.Equal(syncedDirs, wantFirst) {
		t.Fatalf("first SaveDrawingChange synced dirs = %v, want %v", syncedDirs, wantFirst)
	}

	// Second stroke in the same journal must NOT re-sync drawings/ or root.
	syncedDirs = nil
	d2 := Drawing{Ink: []Stroke{stroke(1), stroke(2)}}
	if err := store.SaveDrawingChange(bookID, d1, d2); err != nil {
		t.Fatalf("second SaveDrawingChange failed: %v", err)
	}
	wantSecond := []string{jDir}
	if !slices.Equal(syncedDirs, wantSecond) {
		t.Fatalf("second SaveDrawingChange synced dirs = %v, want %v", syncedDirs, wantSecond)
	}

	// Compact via checkpoint (deletes journalDir).
	if err := store.writeDrawingCheckpoint(path, d2, 2); err != nil {
		t.Fatalf("writeDrawingCheckpoint failed: %v", err)
	}
	if _, err := os.Stat(jDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected journal dir removed after checkpoint, got err=%v", err)
	}

	// Next stroke recreates journalDir: must sync drawings/ once, not root.
	syncedDirs = nil
	d3 := Drawing{Ink: []Stroke{stroke(1), stroke(2), stroke(3)}}
	if err := store.SaveDrawingChange(bookID, d2, d3); err != nil {
		t.Fatalf("post-compaction SaveDrawingChange failed: %v", err)
	}
	wantRecreate := []string{drawingsDir, jDir}
	if !slices.Equal(syncedDirs, wantRecreate) {
		t.Fatalf("post-compaction SaveDrawingChange synced dirs = %v, want %v", syncedDirs, wantRecreate)
	}

	// Subsequent stroke in the recreated journal skips drawings/ sync again.
	syncedDirs = nil
	d4 := Drawing{Ink: []Stroke{stroke(1), stroke(2), stroke(3), stroke(4)}}
	if err := store.SaveDrawingChange(bookID, d3, d4); err != nil {
		t.Fatalf("subsequent post-compaction SaveDrawingChange failed: %v", err)
	}
	if !slices.Equal(syncedDirs, []string{jDir}) {
		t.Fatalf("subsequent SaveDrawingChange synced dirs = %v, want [%s]", syncedDirs, jDir)
	}
}

func TestWriteDrawingCheckpointSyncsRootWhenCreatingDrawings(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	path := store.canvasPath("book-fresh-checkpoint")
	rootDir := filepath.Clean(dir)
	drawingsDir := filepath.Clean(filepath.Dir(path))

	var syncedDirs []string
	hookSyncFns(t, nil, func(d string) error {
		syncedDirs = append(syncedDirs, filepath.Clean(d))
		return syncDir(d)
	})

	if err := store.writeDrawingCheckpoint(path, Drawing{}, 1); err != nil {
		t.Fatalf("first writeDrawingCheckpoint failed: %v", err)
	}
	wantFirst := []string{rootDir, drawingsDir}
	if !slices.Equal(syncedDirs, wantFirst) {
		t.Fatalf("first writeDrawingCheckpoint synced dirs = %v, want %v", syncedDirs, wantFirst)
	}

	// Second checkpoint with existing drawings/ should not re-sync s.dir.
	syncedDirs = nil
	if err := store.writeDrawingCheckpoint(path, Drawing{}, 2); err != nil {
		t.Fatalf("second writeDrawingCheckpoint failed: %v", err)
	}
	if !slices.Equal(syncedDirs, []string{drawingsDir}) {
		t.Fatalf("second writeDrawingCheckpoint synced dirs = %v, want [%s]", syncedDirs, drawingsDir)
	}
}

func TestQuarantineDrawingFilesSyncsBeforeCheckpointRemovesJournal(t *testing.T) {
	t.Run("corrupt-journal-tail-sync-order", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const bookID = "book-quarantine-tail"
		path := store.canvasPath(bookID)
		drawingsDir := filepath.Clean(filepath.Dir(path))
		quarantineRoot := filepath.Clean(filepath.Join(drawingsDir, ".quarantine"))
		jDir := filepath.Clean(journalDir(path))

		d1 := Drawing{Ink: []Stroke{{Color: "#1e2530", Points: []InkPoint{{X: 1, Y: 2, Pressure: 0.5}}}}}
		if err := store.SaveDrawingChange(bookID, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(jDir, "00000000000000000002.json"), []byte("{corrupt"), 0600); err != nil {
			t.Fatal(err)
		}

		type dirSyncEvent struct {
			dir           string
			journalExists bool
		}
		var events []dirSyncEvent
		hookSyncFns(t, nil, func(d string) error {
			_, statErr := os.Stat(jDir)
			events = append(events, dirSyncEvent{
				dir:           filepath.Clean(d),
				journalExists: statErr == nil,
			})
			return syncDir(d)
		})

		got, rec, err := store.ReadDrawingWithRecovery(bookID)
		if err != nil {
			t.Fatalf("ReadDrawingWithRecovery failed: %v", err)
		}
		if !rec.Recovered || len(got.Ink) != 1 {
			t.Fatalf("unexpected recovery result: rec=%+v ink=%d", rec, len(got.Ink))
		}
		if _, err := os.Stat(jDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected journalDir removed after recovery checkpoint, got err=%v", err)
		}

		var sawDrawings, sawDestDir, sawQuarantineRoot, sawJournalSrc bool
		for _, ev := range events {
			if !ev.journalExists {
				t.Fatalf("sync on %q occurred after journalDir was already deleted (events=%+v)", ev.dir, events)
			}
			switch {
			case ev.dir == drawingsDir:
				sawDrawings = true
			case ev.dir == quarantineRoot:
				sawQuarantineRoot = true
			case ev.dir == jDir:
				sawJournalSrc = true
			case filepath.Dir(ev.dir) == quarantineRoot:
				sawDestDir = true
			}
		}
		if !sawDrawings || !sawDestDir || !sawQuarantineRoot || !sawJournalSrc {
			t.Fatalf("missing expected quarantine dir syncs (drawings=%v dest=%v root=%v journalSrc=%v), events=%+v",
				sawDrawings, sawDestDir, sawQuarantineRoot, sawJournalSrc, events)
		}
	})

	t.Run("corrupt-checkpoint-syncs-drawings-source-dir", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const bookID = "book-quarantine-base"
		path := store.canvasPath(bookID)
		drawingsDir := filepath.Clean(filepath.Dir(path))
		quarantineRoot := filepath.Clean(filepath.Join(drawingsDir, ".quarantine"))
		jDir := filepath.Clean(journalDir(path))

		d1 := Drawing{Ink: []Stroke{{Color: "#1e2530", Points: []InkPoint{{X: 1, Y: 2, Pressure: 0.5}}}}}
		if err := store.SaveDrawingChange(bookID, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{corrupt-checkpoint"), 0600); err != nil {
			t.Fatal(err)
		}

		var syncedDirs []string
		hookSyncFns(t, nil, func(d string) error {
			if _, err := os.Stat(jDir); err != nil {
				t.Errorf("journalDir missing during sync of %q: %v", d, err)
			}
			syncedDirs = append(syncedDirs, filepath.Clean(d))
			return syncDir(d)
		})

		_, rec, err := store.ReadDrawingWithRecovery(bookID)
		if err != nil {
			t.Fatalf("ReadDrawingWithRecovery failed: %v", err)
		}
		if !rec.Recovered {
			t.Fatalf("expected Recovered=true, got %+v", rec)
		}
		if !slices.Contains(syncedDirs, quarantineRoot) || !slices.Contains(syncedDirs, drawingsDir) || !slices.Contains(syncedDirs, jDir) {
			t.Fatalf("expected quarantine root, drawings/, and journalDir syncs, got %v", syncedDirs)
		}
	})

	t.Run("quarantine-sync-error-preserves-journal", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const bookID = "book-quarantine-err"
		path := store.canvasPath(bookID)
		quarantineRoot := filepath.Clean(filepath.Join(filepath.Dir(path), ".quarantine"))
		jDir := filepath.Clean(journalDir(path))

		d1 := Drawing{Ink: []Stroke{{Color: "#1e2530", Points: []InkPoint{{X: 1, Y: 2, Pressure: 0.5}}}}}
		if err := store.SaveDrawingChange(bookID, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(jDir, "00000000000000000002.json"), []byte("{corrupt"), 0600); err != nil {
			t.Fatal(err)
		}

		boom := errors.New("simulated quarantine sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == quarantineRoot {
				return boom
			}
			return syncDir(d)
		})

		if _, _, err := store.ReadDrawingWithRecovery(bookID); !errors.Is(err, boom) {
			t.Fatalf("ReadDrawingWithRecovery error = %v, want %v", err, boom)
		}
		if _, err := os.Stat(jDir); err != nil {
			t.Fatalf("journalDir must remain intact when quarantine sync fails: %v", err)
		}
	})
}

func TestRestoreBackupZIPSyncBarriers(t *testing.T) {
	exportBackup := func(t *testing.T) (string, Book, string, string) {
		t.Helper()
		srcDir := t.TempDir()
		src, book, mediaFile, docID := seedStoreForBackupTest(t, srcDir)
		backupZip := filepath.Join(t.TempDir(), "backup.zip")
		f, err := os.Create(backupZip)
		if err != nil {
			t.Fatal(err)
		}
		if err := src.ExportBackupZIP(f); err != nil {
			_ = f.Close()
			t.Fatalf("ExportBackupZIP failed: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return backupZip, book, mediaFile, docID
	}

	seedExistingDest := func(t *testing.T, dstDir string) *Store {
		t.Helper()
		dst := NewStore(dstDir)
		dst.mu.Lock()
		err := dst.writeAllShards(Library{Books: []Book{{ID: "existing-book", Title: "Prior Library"}}}, nil)
		dst.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if err := dst.SaveSettings(Settings{Appearance: "light", LastBookID: "existing-book"}); err != nil {
			t.Fatal(err)
		}
		return dst
	}

	findOldBackupDirs := func(dir string) []string {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		var out []string
		for _, entry := range entries {
			if entry.IsDir() && strings.HasPrefix(entry.Name(), ".mgnote-old-") {
				out = append(out, filepath.Join(dir, entry.Name()))
			}
		}
		return out
	}

	t.Run("syncs-files-staged-subdirs-and-root-before-deleting-old-backup", func(t *testing.T) {
		backupZip, book, mediaFile, docID := exportBackup(t)
		dstDir := t.TempDir()
		dst := seedExistingDest(t, dstDir)
		cleanDst := filepath.Clean(dstDir)

		var syncedFiles []string
		var syncedDirs []string
		oldDirExistedDuringRootSync := false
		hookSyncFns(
			t,
			func(f *os.File) error {
				syncedFiles = append(syncedFiles, filepath.Clean(f.Name()))
				return f.Sync()
			},
			func(d string) error {
				clean := filepath.Clean(d)
				syncedDirs = append(syncedDirs, clean)
				if clean == cleanDst && len(findOldBackupDirs(dstDir)) > 0 {
					oldDirExistedDuringRootSync = true
				}
				return syncDir(d)
			},
		)

		lib, settings, err := dst.RestoreBackupZIP(backupZip)
		if err != nil {
			t.Fatalf("RestoreBackupZIP failed: %v", err)
		}
		if len(lib.Books) != 1 || lib.Books[0].ID != book.ID || settings.Appearance != "dark" {
			t.Fatalf("unexpected restored state: lib=%+v settings=%+v", lib, settings)
		}

		// Every extracted file should have been synced via syncFileFn.
		wantFileSuffixes := []string{
			"index.json",
			"settings.json",
			filepath.Join("books", bookFileName(book.ID)),
			filepath.Join("drawings", drawingFileName(book.ID)),
			filepath.Join("media", mediaFile),
			filepath.Join("documents", docID+".pdf"),
		}
		for _, suffix := range wantFileSuffixes {
			if !slices.ContainsFunc(syncedFiles, func(p string) bool { return strings.HasSuffix(p, string(filepath.Separator)+suffix) }) {
				t.Fatalf("expected extracted file %q to be synced via syncFileFn, got %v", suffix, syncedFiles)
			}
		}

		// Every staged subdir must be synced before s.dir.
		rootIdx := slices.Index(syncedDirs, cleanDst)
		if rootIdx < 0 {
			t.Fatalf("expected s.dir %q to be synced, got %v", cleanDst, syncedDirs)
		}
		for _, sub := range backupDirs {
			subIdx := slices.IndexFunc(syncedDirs, func(d string) bool {
				return filepath.Base(d) == sub && strings.HasPrefix(filepath.Base(filepath.Dir(d)), ".mgnote-restore-")
			})
			if subIdx < 0 || subIdx >= rootIdx {
				t.Fatalf("expected staged subdir %q synced before s.dir (subIdx=%d rootIdx=%d dirs=%v)", sub, subIdx, rootIdx, syncedDirs)
			}
		}
		if !oldDirExistedDuringRootSync {
			t.Fatal("expected backupOldDir (.mgnote-old-*) to still exist when s.dir was synced")
		}
		if left := findOldBackupDirs(dstDir); len(left) != 0 {
			t.Fatalf("expected backupOldDir removed after successful restore, found %v", left)
		}
	})

	t.Run("file-sync-error-aborts-before-swap", func(t *testing.T) {
		backupZip, _, _, _ := exportBackup(t)
		dstDir := t.TempDir()
		dst := seedExistingDest(t, dstDir)

		boom := errors.New("simulated extract file sync EIO")
		hookSyncFns(t, func(f *os.File) error {
			if filepath.Base(f.Name()) == "index.json" {
				return boom
			}
			return f.Sync()
		}, nil)

		if _, _, err := dst.RestoreBackupZIP(backupZip); !errors.Is(err, boom) {
			t.Fatalf("RestoreBackupZIP error = %v, want %v", err, boom)
		}
		lib, err := dst.Read()
		if err != nil || len(lib.Books) != 1 || lib.Books[0].ID != "existing-book" {
			t.Fatalf("previous library should remain intact after extract file sync error: lib=%+v err=%v", lib, err)
		}
	})

	t.Run("staged-subdir-sync-error-preserves-previous-library", func(t *testing.T) {
		backupZip, _, _, _ := exportBackup(t)
		dstDir := t.TempDir()
		dst := seedExistingDest(t, dstDir)

		boom := errors.New("simulated staged books dir sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Base(d) == "books" && strings.HasPrefix(filepath.Base(filepath.Dir(d)), ".mgnote-restore-") {
				return boom
			}
			return syncDir(d)
		})

		if _, _, err := dst.RestoreBackupZIP(backupZip); !errors.Is(err, boom) {
			t.Fatalf("RestoreBackupZIP error = %v, want %v", err, boom)
		}
		lib, err := dst.Read()
		if err != nil || len(lib.Books) != 1 || lib.Books[0].ID != "existing-book" {
			t.Fatalf("previous library should remain intact after staged subdir sync error: lib=%+v err=%v", lib, err)
		}
		if left := findOldBackupDirs(dstDir); len(left) != 0 {
			t.Fatalf("expected empty backupOldDir cleaned up on rollback, found %v", left)
		}
	})

	t.Run("root-dir-sync-error-rolls-back-to-previous-library", func(t *testing.T) {
		backupZip, _, _, _ := exportBackup(t)
		dstDir := t.TempDir()
		dst := seedExistingDest(t, dstDir)
		cleanDst := filepath.Clean(dstDir)

		boom := errors.New("simulated s.dir sync EIO")
		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == cleanDst {
				return boom
			}
			return syncDir(d)
		})

		if _, _, err := dst.RestoreBackupZIP(backupZip); !errors.Is(err, boom) {
			t.Fatalf("RestoreBackupZIP error = %v, want %v", err, boom)
		}
		lib, err := dst.Read()
		if err != nil || len(lib.Books) != 1 || lib.Books[0].ID != "existing-book" {
			t.Fatalf("expected rollback to restore previous library, got lib=%+v err=%v", lib, err)
		}
		settings, err := dst.ReadSettings()
		if err != nil || settings.Appearance != "light" || settings.LastBookID != "existing-book" {
			t.Fatalf("expected rollback to restore previous settings, got %+v err=%v", settings, err)
		}
	})

	t.Run("root-dir-sync-error-with-rollback-failure-keeps-backupOldDir", func(t *testing.T) {
		backupZip, _, _, _ := exportBackup(t)
		dstDir := t.TempDir()
		dst := seedExistingDest(t, dstDir)
		cleanDst := filepath.Clean(dstDir)

		boomSync := errors.New("simulated s.dir sync EIO")
		boomRollback := errors.New("simulated rollback rename EIO")
		failRenames := false

		origRename := backupRenameFn
		backupRenameFn = func(oldpath, newpath string) error {
			if failRenames {
				return boomRollback
			}
			return origRename(oldpath, newpath)
		}
		t.Cleanup(func() { backupRenameFn = origRename })

		hookSyncFns(t, nil, func(d string) error {
			if filepath.Clean(d) == cleanDst {
				failRenames = true
				return boomSync
			}
			return syncDir(d)
		})

		_, _, err := dst.RestoreBackupZIP(backupZip)
		if !errors.Is(err, boomSync) || !errors.Is(err, boomRollback) {
			t.Fatalf("RestoreBackupZIP error = %v, want both sync and rollback errors", err)
		}
		if left := findOldBackupDirs(dstDir); len(left) != 1 {
			t.Fatalf("expected backupOldDir preserved on disk when rollback fails, found %v", left)
		}
	})
}
