package notebook

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedStoreForBackupTest(t *testing.T, dir string) (*Store, Book, string, string) {
	t.Helper()
	store := NewStore(dir)

	mediaSum := sha256.Sum256([]byte("png-payload"))
	mediaFile := hex.EncodeToString(mediaSum[:]) + ".png"
	if err := os.MkdirAll(store.mediaDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.MediaPath(mediaFile), []byte("png-payload"), 0600); err != nil {
		t.Fatal(err)
	}

	docSum := sha256.Sum256([]byte("%PDF-1.4\n%fake"))
	docID := hex.EncodeToString(docSum[:])
	if err := os.MkdirAll(filepath.Join(dir, "documents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.DocumentPath(docID), []byte("%PDF-1.4\n%fake"), 0600); err != nil {
		t.Fatal(err)
	}

	col := 2
	book := Book{
		ID:     "book-backup-1",
		Title:  "备份测试笔记本",
		Source: "test",
		Roots:  []string{"n1"},
		Documents: []Document{{
			ID:       docID,
			Title:    "讲义.pdf",
			LastPage: 2,
		}},
		Notes: []Note{{
			ID:        "n1",
			Title:     "牛顿第二定律",
			Body:      "F = ma",
			Clip:      mediaFile,
			Color:     &col,
			Tags:      []string{"物理", "重点"},
			UpdatedAt: 1700000100,
			MaskRects: []HighlightRect{{Page: 1, X: 0.1, Y: 0.2, W: 0.3, H: 0.1}},
		}},
	}
	store.mu.Lock()
	err := store.writeAllShards(Library{Books: []Book{book}}, nil)
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	if err := store.SaveSettings(Settings{
		Appearance: "dark",
		LastBookID: book.ID,
	}); err != nil {
		t.Fatal(err)
	}

	// Write an initial checkpoint plus an uncheckpointed incremental journal stroke.
	d0 := Drawing{}
	d1 := Drawing{
		Ink: []Stroke{{
			Color:  "#ff0000",
			Width:  2.5,
			Points: []InkPoint{{X: 10, Y: 20, Pressure: 0.5}, {X: 30, Y: 40, Pressure: 0.8}},
		}},
	}
	if err := store.SaveDrawing(book.ID, d0); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDrawingChange(book.ID, d0, d1); err != nil {
		t.Fatal(err)
	}
	return store, book, mediaFile, docID
}

func makeBackupZip(t *testing.T, files map[string][]byte) string {
	t.Helper()
	zipPath := filepath.Join(t.TempDir(), "test-backup.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func stringMapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func TestExportAndRestoreBackupZIP(t *testing.T) {
	srcDir := t.TempDir()
	src, book, mediaFile, docID := seedStoreForBackupTest(t, srcDir)

	backupZip := filepath.Join(t.TempDir(), "folio-backup.zip")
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

	dstDir := t.TempDir()
	dst := NewStore(dstDir)
	lib, settings, err := dst.RestoreBackupZIP(backupZip)
	if err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	if len(lib.Books) != 1 || lib.Books[0].ID != book.ID || len(lib.Books[0].Notes) != 1 {
		t.Fatalf("unexpected restored library: %+v", lib.Books)
	}
	if settings.Appearance != "dark" || settings.LastBookID != book.ID {
		t.Fatalf("unexpected restored settings: %+v", settings)
	}
	drawing, err := dst.ReadDrawing(book.ID)
	if err != nil || len(drawing.Ink) != 1 || len(drawing.Ink[0].Points) != 2 {
		t.Fatalf("expected uncheckpointed stroke in restored drawing, got %+v err=%v", drawing, err)
	}
	if data, err := os.ReadFile(dst.MediaPath(mediaFile)); err != nil || string(data) != "png-payload" {
		t.Fatalf("media missing after restore: err=%v data=%q", err, data)
	}
	if data, err := os.ReadFile(dst.DocumentPath(docID)); err != nil || !strings.HasPrefix(string(data), "%PDF-1.4") {
		t.Fatalf("document missing after restore: err=%v data=%q", err, data)
	}
}

func TestRestoreBackupZIPRejectsZipSlip(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
	}{
		{
			name:  "traversal",
			files: map[string]string{"index.json": `{"version":1,"books":[]}`, "../evil.txt": "boom"},
		},
		{
			name:  "absolute-path",
			files: map[string]string{"index.json": `{"version":1,"books":[]}`, "/tmp/evil.txt": "boom"},
		},
		{
			name:  "nested-subdir",
			files: map[string]string{"index.json": `{"version":1,"books":[]}`, "books/sub/a.json": `{}`},
		},
		{
			name:  "missing-index",
			files: map[string]string{"settings.json": `{}`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			storeDir := t.TempDir()
			sentinel := filepath.Join(storeDir, "settings.json")
			if err := os.WriteFile(sentinel, []byte(`{"appearance":"light"}`), 0600); err != nil {
				t.Fatal(err)
			}
			zipPath := filepath.Join(t.TempDir(), tc.name+".zip")
			zf, err := os.Create(zipPath)
			if err != nil {
				t.Fatal(err)
			}
			zw := zip.NewWriter(zf)
			for name, body := range tc.files {
				w, err := zw.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = w.Write([]byte(body))
			}
			_ = zw.Close()
			_ = zf.Close()

			store := NewStore(storeDir)
			if _, _, err := store.RestoreBackupZIP(zipPath); err == nil {
				t.Fatalf("expected error for invalid archive %s", tc.name)
			}
			got, err := os.ReadFile(sentinel)
			if err != nil || string(got) != `{"appearance":"light"}` {
				t.Fatalf("existing settings modified on rejected restore: err=%v got=%q", err, got)
			}
		})
	}
}

func TestExportBackupZIPSalvagesCorruptDrawingAndSkipsQuarantine(t *testing.T) {
	srcDir := t.TempDir()
	src, book, _, _ := seedStoreForBackupTest(t, srcDir)
	jDir := journalDir(src.canvasPath(book.ID))
	if err := os.WriteFile(filepath.Join(jDir, "00000000000000000002.json"), []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := src.ExportBackupZIP(&buf); err != nil {
		t.Fatalf("ExportBackupZIP failed on corrupt journal tail: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if strings.Contains(f.Name, ".quarantine") {
			t.Fatalf("backup archive must not contain quarantine files: %s", f.Name)
		}
	}

	dst := NewStore(t.TempDir())
	zipPath := filepath.Join(t.TempDir(), "salvaged.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := dst.RestoreBackupZIP(zipPath); err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	drawing, err := dst.ReadDrawing(book.ID)
	if err != nil || len(drawing.Ink) != 1 {
		t.Fatalf("expected 1 salvaged stroke in restored backup, got=%+v err=%v", drawing, err)
	}
}

func TestRestoreBackupZIPLimitsAndPreSwapValidation(t *testing.T) {
	baseIndex := []byte(`{"version":1,"books":[]}`)
	t.Run("entry-count-cap", func(t *testing.T) {
		orig := backupMaxEntries
		backupMaxEntries = 2
		t.Cleanup(func() { backupMaxEntries = orig })
		z := makeBackupZip(t, map[string][]byte{
			"index.json":    baseIndex,
			"settings.json": []byte(`{}`),
			"books/a.json":  []byte(`{"id":"a"}`),
		})
		store := NewStore(t.TempDir())
		if _, _, err := store.RestoreBackupZIP(z); err == nil {
			t.Fatal("expected entry-count cap error")
		}
	})

	t.Run("per-entry-and-total-cap", func(t *testing.T) {
		origEntry, origTotal := backupMaxEntryBytes, backupMaxTotalBytes
		backupMaxEntryBytes = 32
		backupMaxTotalBytes = 64
		t.Cleanup(func() {
			backupMaxEntryBytes = origEntry
			backupMaxTotalBytes = origTotal
		})
		zEntry := makeBackupZip(t, map[string][]byte{
			"index.json":    baseIndex,
			"settings.json": bytes.Repeat([]byte("a"), 40),
		})
		if _, _, err := NewStore(t.TempDir()).RestoreBackupZIP(zEntry); err == nil {
			t.Fatal("expected per-entry cap error")
		}
		zTotal := makeBackupZip(t, map[string][]byte{
			"index.json":    baseIndex,
			"settings.json": bytes.Repeat([]byte("a"), 25),
			"books/a.json":  bytes.Repeat([]byte("b"), 25),
		})
		if _, _, err := NewStore(t.TempDir()).RestoreBackupZIP(zTotal); err == nil {
			t.Fatal("expected cumulative cap error")
		}
	})

	t.Run("insufficient-disk-space", func(t *testing.T) {
		orig := availableSpaceFn
		availableSpaceFn = func(string) (int64, error) { return 1024, nil }
		t.Cleanup(func() { availableSpaceFn = orig })
		z := makeBackupZip(t, map[string][]byte{"index.json": baseIndex})
		if _, _, err := NewStore(t.TempDir()).RestoreBackupZIP(z); !errors.Is(err, errNoDiskSpace) {
			t.Fatalf("expected errNoDiskSpace, got %v", err)
		}
	})

	t.Run("invalid-pre-swap-files-leave-store-intact", func(t *testing.T) {
		cases := []struct {
			name  string
			files map[string][]byte
		}{
			{
				name:  "non-base-book-file",
				files: map[string][]byte{"index.json": []byte(`{"version":1,"books":[{"id":"a","file":"../evil.json"}]}`)},
			},
			{
				name:  "malformed-settings",
				files: map[string][]byte{"index.json": baseIndex, "settings.json": []byte("{bad")},
			},
			{
				name:  "malformed-drawing",
				files: map[string][]byte{"index.json": baseIndex, "drawings/abc.json": []byte("{bad")},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				storeDir := t.TempDir()
				sentinel := filepath.Join(storeDir, "settings.json")
				if err := os.WriteFile(sentinel, []byte(`{"appearance":"light"}`), 0600); err != nil {
					t.Fatal(err)
				}
				z := makeBackupZip(t, tc.files)
				if _, _, err := NewStore(storeDir).RestoreBackupZIP(z); err == nil {
					t.Fatalf("expected rejection for %s", tc.name)
				}
				got, err := os.ReadFile(sentinel)
				if err != nil || string(got) != `{"appearance":"light"}` {
					t.Fatalf("store mutated on rejected archive %s: got=%q err=%v", tc.name, got, err)
				}
			})
		}
	})
}

func TestRestoreBackupZIPRollbackAndPreserveBackupOldDir(t *testing.T) {
	prepare := func(t *testing.T) (*Store, string, string) {
		t.Helper()
		src, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
		zipPath := filepath.Join(t.TempDir(), "backup.zip")
		f, err := os.Create(zipPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := src.ExportBackupZIP(f); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()

		dstDir := t.TempDir()
		dst := NewStore(dstDir)
		if err := dst.SaveSettings(Settings{Appearance: "light", LastBookID: "orig-book"}); err != nil {
			t.Fatal(err)
		}
		if _, err := dst.SaveNoteWithMeta("orig-book", "orig-n", "原笔记", "原正文", nil, nil, nil); err != nil {
			if err := dst.writeAllShards(Library{Books: []Book{{ID: "orig-book", Title: "原笔记本"}}}, nil); err != nil {
				t.Fatal(err)
			}
		}
		return dst, dstDir, zipPath
	}

	assertOriginalIntact := func(t *testing.T, dst *Store) {
		t.Helper()
		settings, err := dst.ReadSettings()
		if err != nil || settings.Appearance != "light" || settings.LastBookID != "orig-book" {
			t.Fatalf("original settings damaged: %+v err=%v", settings, err)
		}
		lib, err := dst.Read()
		if err != nil || len(lib.Books) != 1 || lib.Books[0].ID != "orig-book" {
			t.Fatalf("original library damaged: %+v err=%v", lib.Books, err)
		}
	}

	t.Run("fail-move-dst-to-old", func(t *testing.T) {
		dst, _, zipPath := prepare(t)
		orig := backupRenameFn
		t.Cleanup(func() { backupRenameFn = orig })
		backupRenameFn = func(oldp, newp string) error {
			if strings.Contains(newp, ".mgnote-old-") && filepath.Base(oldp) == "books" {
				return errors.New("injected move-to-old error")
			}
			return orig(oldp, newp)
		}
		if _, _, err := dst.RestoreBackupZIP(zipPath); err == nil {
			t.Fatal("expected injected rename error")
		}
		assertOriginalIntact(t, dst)
	})

	t.Run("fail-promote-src-to-dst", func(t *testing.T) {
		dst, _, zipPath := prepare(t)
		orig := backupRenameFn
		t.Cleanup(func() { backupRenameFn = orig })
		backupRenameFn = func(oldp, newp string) error {
			if strings.Contains(oldp, ".mgnote-restore-") && filepath.Base(newp) == "drawings" {
				return errors.New("injected promote error")
			}
			return orig(oldp, newp)
		}
		if _, _, err := dst.RestoreBackupZIP(zipPath); err == nil {
			t.Fatal("expected injected promote error")
		}
		assertOriginalIntact(t, dst)
	})

	t.Run("fail-post-swap-reload", func(t *testing.T) {
		dst, _, zipPath := prepare(t)
		orig := backupPostSwapHook
		t.Cleanup(func() { backupPostSwapHook = orig })
		backupPostSwapHook = func() error { return errors.New("injected post-swap error") }
		if _, _, err := dst.RestoreBackupZIP(zipPath); err == nil {
			t.Fatal("expected post-swap error")
		}
		assertOriginalIntact(t, dst)
	})

	t.Run("rollback-failure-preserves-backup-old-dir", func(t *testing.T) {
		dst, dstDir, zipPath := prepare(t)
		orig := backupRenameFn
		t.Cleanup(func() { backupRenameFn = orig })
		failedPromote := false
		backupRenameFn = func(oldp, newp string) error {
			if !failedPromote && strings.Contains(oldp, ".mgnote-restore-") && filepath.Base(newp) == "books" {
				failedPromote = true
				return errors.New("injected promote error")
			}
			if failedPromote && strings.Contains(oldp, ".mgnote-old-") {
				return errors.New("injected rollback error")
			}
			return orig(oldp, newp)
		}
		_, _, err := dst.RestoreBackupZIP(zipPath)
		var partialRollback *PartialRollbackError
		if err == nil || !errors.As(err, &partialRollback) || !strings.Contains(partialRollback.BackupDir, ".mgnote-old-") {
			t.Fatalf("expected *PartialRollbackError referencing preserved backupOldDir, got %v", err)
		}
		entries, readErr := os.ReadDir(dstDir)
		if readErr != nil {
			t.Fatal(readErr)
		}
		found := false
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".mgnote-old-") && e.IsDir() {
				found = true
			}
		}
		if !found {
			t.Fatal(fmt.Sprintf("expected .mgnote-old-* preserved in %s after rollback failure", dstDir))
		}
	})
}

func TestExportBackupZIPEnforcesSameLimitsAsRestore(t *testing.T) {
	store, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
	t.Run("entry-count-cap", func(t *testing.T) {
		orig := backupMaxEntries
		backupMaxEntries = 2
		t.Cleanup(func() { backupMaxEntries = orig })
		var buf bytes.Buffer
		if err := store.ExportBackupZIP(&buf); err == nil {
			t.Fatal("expected export entry-count cap error")
		}
	})
	t.Run("per-entry-cap", func(t *testing.T) {
		orig := backupMaxEntryBytes
		backupMaxEntryBytes = 8
		t.Cleanup(func() { backupMaxEntryBytes = orig })
		var buf bytes.Buffer
		if err := store.ExportBackupZIP(&buf); err == nil {
			t.Fatal("expected export per-entry cap error")
		}
	})
	t.Run("total-bytes-cap", func(t *testing.T) {
		orig := backupMaxTotalBytes
		backupMaxTotalBytes = 64
		t.Cleanup(func() { backupMaxTotalBytes = orig })
		var buf bytes.Buffer
		if err := store.ExportBackupZIP(&buf); err == nil {
			t.Fatal("expected export total-bytes cap error")
		}
	})
}

func TestExportBackupZIPRejectsMalformedSettings(t *testing.T) {
	store, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(store.dir, "settings.json"), []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := store.ExportBackupZIP(&buf); err == nil || !strings.Contains(err.Error(), "无法解析设置文件") {
		t.Fatalf("expected ExportBackupZIP to fail closed on malformed settings.json, got %v", err)
	}
}

func TestBackupStripsLegacyWebDAVFields(t *testing.T) {
	legacySettings := []byte(`{"appearance":"dark","lastBookId":"book-backup-1","webdavUrl":"https://alice:secret@dav.example.com/dav?token=xyz","webdavUsername":"alice","webdavLastSyncUnix":1700000000}`)
	src, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(src.dir, "settings.json"), legacySettings, 0600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := src.ExportBackupZIP(&buf); err != nil {
		t.Fatalf("ExportBackupZIP failed: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "settings.json" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			var exported bytes.Buffer
			_, err = exported.ReadFrom(rc)
			_ = rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(exported.String(), "secret") || strings.Contains(exported.String(), "webdav") {
				t.Fatalf("exported settings.json retained legacy WebDAV secrets: %s", exported.String())
			}
		}
	}

	rawZip := makeBackupZip(t, map[string][]byte{
		"index.json":    []byte(`{"version":1,"books":[]}`),
		"settings.json": legacySettings,
	})
	dst := NewStore(t.TempDir())
	if _, _, err := dst.RestoreBackupZIP(rawZip); err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	restoredRaw, err := os.ReadFile(filepath.Join(dst.dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(restoredRaw), "secret") || strings.Contains(string(restoredRaw), "webdav") {
		t.Fatalf("restored settings.json retained legacy WebDAV secrets: %s", restoredRaw)
	}
}

func TestInterruptedFirstImportRemainsReadableAndRetryable(t *testing.T) {
	store := NewStore(t.TempDir())
	good := Book{ID: "topic:ok", Title: "OK"}
	// Force writeAllShards to fail on the second shard write (directory at target path).
	bad := Book{ID: "topic:bad", Title: "Bad"}
	badPath := filepath.Join(store.booksDir(), bookFileName(bad.ID))
	if err := os.MkdirAll(badPath, 0700); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	err := store.writeAllShards(Library{Books: []Book{good, bad}}, nil)
	store.mu.Unlock()
	if err == nil {
		t.Fatal("expected writeAllShards to fail on unwritable second shard")
	}
	// Because empty index.json was persisted before the first shard, Read() succeeds.
	lib, err := store.Read()
	if err != nil || len(lib.Books) != 0 {
		t.Fatalf("expected readable empty store after interrupted first import, got len=%d err=%v", len(lib.Books), err)
	}
	if err := os.Remove(badPath); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	err = store.writeAllShards(Library{Books: []Book{good, bad}}, nil)
	store.mu.Unlock()
	if err != nil {
		t.Fatalf("expected retry writeAllShards to succeed, got %v", err)
	}
	lib, err = store.Read()
	if err != nil || len(lib.Books) != 2 {
		t.Fatalf("expected 2 books after retry, got len=%d err=%v", len(lib.Books), err)
	}
}

func TestRestoreBackupZIPRejectsMissingCorruptAndMismatchedShards(t *testing.T) {
	mustJSON := func(t *testing.T, v any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	snapshotDir := func(t *testing.T, dir string) map[string]string {
		t.Helper()
		out := map[string]string{}
		if err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = sha256Hex(data)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	makeOldStore := func(t *testing.T) (*Store, map[string]string) {
		t.Helper()
		s := NewStore(t.TempDir())
		old := Book{ID: "old", Title: "Before"}
		s.mu.Lock()
		err := s.writeAllShards(Library{Books: []Book{old}}, nil)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		return s, snapshotDir(t, s.dir)
	}

	cases := []struct {
		name  string
		files map[string][]byte
	}{
		{
			name: "missing-indexed-shard",
			files: map[string][]byte{
				"index.json": mustJSON(t, makeIndex([]Book{{ID: "new", Title: "Missing"}})),
			},
		},
		{
			name: "mismatched-shard-id",
			files: map[string][]byte{
				"index.json":                           mustJSON(t, makeIndex([]Book{{ID: "expected-id", Title: "Mismatch"}})),
				"books/" + bookFileName("expected-id"): mustJSON(t, Book{ID: "wrong-id", Title: "Mismatch"}),
			},
		},
		{
			name: "manifest-book-count-mismatch",
			files: map[string][]byte{
				backupManifestFile:                  mustJSON(t, backupManifest{Version: 1, ExportedAt: 1, BookCount: 2}),
				"index.json":                        mustJSON(t, makeIndex([]Book{{ID: "only-one", Title: "One"}})),
				"books/" + bookFileName("only-one"): mustJSON(t, Book{ID: "only-one", Title: "One"}),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, before := makeOldStore(t)
			zipPath := makeBackupZip(t, tc.files)
			if _, _, err := s.RestoreBackupZIP(zipPath); err == nil {
				t.Fatalf("expected RestoreBackupZIP to reject %s", tc.name)
			}
			after := snapshotDir(t, s.dir)
			if !stringMapsEqual(before, after) {
				t.Fatalf("existing store changed after rejected restore %s:\nbefore=%v\nafter=%v", tc.name, before, after)
			}
		})
	}

	t.Run("export-fails-on-unreadable-drawings-dir", func(t *testing.T) {
		s, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
		drawPath := filepath.Join(s.dir, "drawings")
		if err := os.RemoveAll(drawPath); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(drawPath, []byte("not-a-dir"), 0600); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := s.ExportBackupZIP(&buf); err == nil {
			t.Fatal("expected ExportBackupZIP to fail when drawings directory cannot be read")
		}
	})
}

func TestIncompleteLocalStoreBlocksMutationAndGC(t *testing.T) {
	t.Run("missing-shard-blocks-read-delete-and-gc", func(t *testing.T) {
		mediaFile := strings.Repeat("a", 64) + ".png"
		a := Book{ID: "a", Title: "Book A", Roots: []string{"n"}, Notes: []Note{{ID: "n", Title: "N", Clip: mediaFile}}}
		b := Book{ID: "b", Title: "Book B", Roots: []string{"m"}, Notes: []Note{{ID: "m", Title: "M", Clip: strings.Repeat("b", 64) + ".png"}}}
		s := NewStore(t.TempDir())
		s.mu.Lock()
		err := s.writeAllShards(Library{Books: []Book{a, b}}, nil)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(s.mediaDir(), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.MediaPath(mediaFile), []byte("image-a"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(s.booksDir(), bookFileName("a"))); err != nil {
			t.Fatal(err)
		}

		if _, err := s.Read(); !errors.Is(err, ErrStoreIntegrity) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected Read to wrap ErrStoreIntegrity and os.ErrNotExist, got %v", err)
		}
		if _, err := s.DeleteBook("b"); !errors.Is(err, ErrStoreIntegrity) {
			t.Fatalf("expected DeleteBook(b) to fail closed on missing shard a, got %v", err)
		}
		if _, err := s.DeleteNote("b", "m"); err != nil {
			t.Fatalf("expected single-book DeleteNote(b) to succeed while skipping GC, got %v", err)
		}
		if _, err := os.Stat(s.MediaPath(mediaFile)); err != nil {
			t.Fatalf("expected A's media preserved when store is incomplete, stat err=%v", err)
		}
	})

	t.Run("mismatched-shard-fails-read", func(t *testing.T) {
		s := NewStore(t.TempDir())
		s.mu.Lock()
		err := s.writeAllShards(Library{Books: []Book{{ID: "A", Title: "A"}}}, nil)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		wrong, _ := json.Marshal(Book{ID: "B", Title: "B"})
		if err := os.WriteFile(filepath.Join(s.booksDir(), bookFileName("A")), wrong, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Read(); !errors.Is(err, ErrStoreIntegrity) {
			t.Fatalf("expected Read to reject mismatched shard, got %v", err)
		}
	})

	t.Run("missing-index-with-existing-shards-fails", func(t *testing.T) {
		s := NewStore(t.TempDir())
		s.mu.Lock()
		err := s.writeAllShards(Library{Books: []Book{{ID: "old", Title: "Old"}}}, nil)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(s.indexPath()); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Read(); !errors.Is(err, ErrStoreIntegrity) {
			t.Fatalf("expected Read to fail when index.json is absent but shards remain, got %v", err)
		}
	})
}

func TestSameTopicReimportAndLegacyDeletePreserveLocalInk(t *testing.T) {
	stroke := Drawing{Ink: []Stroke{{Color: "#0a66ff", Width: 2, Points: []InkPoint{{X: 1, Y: 1}, {X: 4, Y: 4}}}}}

	t.Run("reimport-uses-canonical-id-and-keeps-ink", func(t *testing.T) {
		s := NewStore(t.TempDir())
		importOne := func(body string) ImportResult {
			file := filepath.Join(t.TempDir(), "source.marginnotes")
			createTestMarginDB(t, file, "same", "book", []fixtureNote{{id: "n", body: body}}, nil)
			imp, err := s.Import(file)
			if err != nil {
				t.Fatal(err)
			}
			return imp
		}
		v1 := importOne("before")
		if v1.BookID != "topic:same" {
			t.Fatalf("expected canonical topic ID, got %q", v1.BookID)
		}
		if err := s.SaveDrawing(v1.BookID, stroke); err != nil {
			t.Fatal(err)
		}
		v2 := importOne("after")
		if v2.BookID != v1.BookID || len(v2.Library.Books) != 1 {
			t.Fatalf("expected in-place update on same canonical ID, got %q len=%d", v2.BookID, len(v2.Library.Books))
		}
		reopened, err := NewStore(s.dir).ReadDrawing("topic:same")
		if err != nil || len(reopened.Ink) != 1 {
			t.Fatalf("expected 1 stroke preserved after re-import and reopen, got %+v err=%v", reopened, err)
		}
	})

	t.Run("delete-legacy-duplicate-preserves-surviving-ink", func(t *testing.T) {
		s := NewStore(t.TempDir())
		a := Book{ID: "v1/topic", Title: "v1", UpdatedAt: 10}
		b := Book{ID: "v2/topic", Title: "v2", UpdatedAt: 20}
		s.mu.Lock()
		err := s.writeAllShards(Library{Books: []Book{a, b}}, nil)
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveDrawing(b.ID, stroke); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteBook(a.ID); err != nil {
			t.Fatal(err)
		}
		afterDel, err := s.ReadDrawing(b.ID)
		if err != nil || len(afterDel.Ink) != 1 {
			t.Fatalf("expected surviving v2 ink preserved after deleting v1, got %+v err=%v", afterDel, err)
		}
		reopen, err := NewStore(s.dir).ReadDrawing(b.ID)
		if err != nil || len(reopen.Ink) != 1 {
			t.Fatalf("expected ink preserved after reopen, got %+v err=%v", reopen, err)
		}
	})
}

func TestInspectBackupZIP(t *testing.T) {
	src, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
	validZip := filepath.Join(t.TempDir(), "valid.zip")
	f, err := os.Create(validZip)
	if err != nil {
		t.Fatal(err)
	}
	if err := src.ExportBackupZIP(f); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	summary, err := InspectBackupZIP(validZip)
	if err != nil {
		t.Fatalf("InspectBackupZIP valid: %v", err)
	}
	if summary.BookCount != 1 || summary.ExportedAt <= 0 || !summary.HasSettings {
		t.Fatalf("unexpected backup summary: %+v", summary)
	}

	writeZip := func(name string, files map[string][]byte) string {
		p := filepath.Join(t.TempDir(), name)
		zf, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(zf)
		for k, v := range files {
			w, err := zw.Create(k)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(v); err != nil {
				t.Fatal(err)
			}
		}
		if err := errors.Join(zw.Close(), zf.Close()); err != nil {
			t.Fatal(err)
		}
		return p
	}

	for _, tc := range []struct {
		name  string
		files map[string][]byte
	}{
		{"missing-index", map[string][]byte{"readme.txt": []byte("not a backup")}},
		{"corrupt-index", map[string][]byte{"index.json": []byte("{bad")}},
		{"manifest-mismatch", map[string][]byte{
			"index.json":       []byte(`{"version":1,"books":[]}`),
			backupManifestFile: []byte(`{"version":1,"exportedAt":100,"bookCount":2}`),
		}},
		{"zipslip", map[string][]byte{
			"index.json":   []byte(`{"version":1,"books":[]}`),
			"../evil.json": []byte(`{}`),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := InspectBackupZIP(writeZip(tc.name+".zip", tc.files)); err == nil {
				t.Fatalf("expected InspectBackupZIP to reject %s", tc.name)
			}
		})
	}
}

func TestBackupZIPPreservesSidecarReadingPositionsAndRollback(t *testing.T) {
	srcDir := t.TempDir()
	src, book, _, docID := seedStoreForBackupTest(t, srcDir)

	// Persist a newer page in reading_state.json without rewriting the shard.
	if err := src.SaveDocumentPage(book.ID, docID, 42); err != nil {
		t.Fatalf("SaveDocumentPage failed: %v", err)
	}

	backupZip := filepath.Join(t.TempDir(), "sidecar-backup.zip")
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

	// Verify manifest remains version 1 and reading_state.json is not embedded in archive.
	zr, err := zip.OpenReader(backupZip)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range zr.File {
		if entry.Name == readingStateFileName {
			_ = zr.Close()
			t.Fatalf("backup archive should stay v1 without %s", readingStateFileName)
		}
	}
	_ = zr.Close()

	// Seed destination store with its own book and sidecar reading position.
	dstDir := t.TempDir()
	dst := NewStore(dstDir)
	origBook := Book{
		ID:        "orig-sidecar-book",
		Title:     "原笔记本",
		Documents: []Document{{ID: "orig-doc", Title: "原讲义.pdf", LastPage: 1}},
	}
	if err := dst.writeAllShards(Library{Books: []Book{origBook}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := dst.SaveDocumentPage(origBook.ID, "orig-doc", 99); err != nil {
		t.Fatalf("seed dst SaveDocumentPage failed: %v", err)
	}

	// 1. Failed restore rolls back both on-disk reading_state.json and in-memory cache.
	origHook := backupPostSwapHook
	backupPostSwapHook = func() error { return errors.New("injected post-swap failure") }
	_, _, restoreErr := dst.RestoreBackupZIP(backupZip)
	backupPostSwapHook = origHook
	if restoreErr == nil {
		t.Fatal("expected injected post-swap restore failure")
	}
	rolledBack, err := dst.Book(origBook.ID)
	if err != nil || len(rolledBack.Documents) != 1 || rolledBack.Documents[0].LastPage != 99 {
		t.Fatalf("expected rolled-back sidecar LastPage=99, got=%+v err=%v", rolledBack.Documents, err)
	}
	if _, err := os.Stat(dst.readingStatePath()); err != nil {
		t.Fatalf("expected reading_state.json restored on rollback, stat err=%v", err)
	}

	// 2. Clean restore materializes LastPage=42 from the v1 archive and removes stale reading_state.json.
	lib, _, err := dst.RestoreBackupZIP(backupZip)
	if err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	if len(lib.Books) != 1 || len(lib.Books[0].Documents) != 1 || lib.Books[0].Documents[0].LastPage != 42 {
		t.Fatalf("expected restored LastPage=42, got %+v", lib.Books)
	}
	if _, err := os.Stat(dst.readingStatePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale reading_state.json removed after restore, stat err=%v", err)
	}
	reloaded, err := dst.Book(book.ID)
	if err != nil || len(reloaded.Documents) != 1 || reloaded.Documents[0].LastPage != 42 {
		t.Fatalf("expected dst.Book LastPage=42 after restore, got=%+v err=%v", reloaded.Documents, err)
	}
}
