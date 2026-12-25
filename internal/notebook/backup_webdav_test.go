package notebook

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
		Appearance:     "dark",
		LastBookID:     book.ID,
		WebDAVURL:      "https://dav.example.com/dav",
		WebDAVUsername: "alice",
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
	if settings.Appearance != "dark" || settings.WebDAVUsername != "alice" {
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
			// Existing store content must remain untouched.
			got, err := os.ReadFile(sentinel)
			if err != nil || string(got) != `{"appearance":"light"}` {
				t.Fatalf("existing settings modified on rejected restore: err=%v got=%q", err, got)
			}
		})
	}
}

type mockWebDAVServer struct {
	mu        sync.Mutex
	dirs      map[string]bool
	files     map[string][]byte
	putCount  map[string]int
	reqCount  map[string]int
	totalReqs int
	latency   time.Duration
	onGet     func(path string)
	onPut     func(path string) int
	onDelete  func(path string) int
}

func (m *mockWebDAVServer) resetCounts() {
	m.mu.Lock()
	m.reqCount = map[string]int{}
	m.totalReqs = 0
	m.mu.Unlock()
}

func (m *mockWebDAVServer) setLatency(d time.Duration) {
	m.mu.Lock()
	m.latency = d
	m.mu.Unlock()
}

func newMockWebDAVServer() (*httptest.Server, *mockWebDAVServer) {
	state := &mockWebDAVServer{
		dirs:     map[string]bool{"/dav/": true},
		files:    map[string][]byte{},
		putCount: map[string]int{},
		reqCount: map[string]int{},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "alice" || pass != "secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="dav"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		state.mu.Lock()
		delay := state.latency
		hook := state.onGet
		state.totalReqs++
		state.reqCount[r.Method]++
		state.mu.Unlock()
		if delay > 0 {
			time.Sleep(delay)
		}
		if r.Method == http.MethodGet && hook != nil {
			hook(r.URL.Path)
		}
		state.mu.Lock()
		defer state.mu.Unlock()

		p := r.URL.Path
		switch r.Method {
		case "PROPFIND", http.MethodOptions:
			w.WriteHeader(http.StatusMultiStatus)
		case "MKCOL":
			state.dirs[strings.TrimRight(p, "/")+"/"] = true
			w.WriteHeader(http.StatusCreated)
		case http.MethodHead:
			if _, exists := state.files[p]; !exists {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, exists := state.files[p]
			if !exists {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodPut:
			if state.onPut != nil {
				if code := state.onPut(p); code > 0 {
					http.Error(w, "injected put error", code)
					return
				}
			}
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			state.files[p] = buf.Bytes()
			state.putCount[p]++
			w.WriteHeader(http.StatusCreated)
		case http.MethodDelete:
			if state.onDelete != nil {
				if code := state.onDelete(p); code > 0 {
					http.Error(w, "injected delete error", code)
					return
				}
			}
			if _, exists := state.files[p]; !exists {
				http.NotFound(w, r)
				return
			}
			delete(state.files, p)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}))
	return srv, state
}

func TestWebDAVSyncBidirectionalAndHeadSkip(t *testing.T) {
	srv, dav := newMockWebDAVServer()
	defer srv.Close()

	cfg := WebDAVConfig{
		BaseURL:  srv.URL + "/dav",
		Username: "alice",
		Password: "secret",
		Client:   srv.Client(),
	}
	ctx := context.Background()

	if err := TestWebDAV(ctx, WebDAVConfig{
		BaseURL:  srv.URL + "/dav",
		Username: "alice",
		Password: "wrong",
		Client:   srv.Client(),
	}); err == nil {
		t.Fatal("expected auth failure on wrong password")
	}
	if err := TestWebDAV(ctx, cfg); err != nil {
		t.Fatalf("TestWebDAV failed: %v", err)
	}

	storeA, book1, mediaFile, docID := seedStoreForBackupTest(t, t.TempDir())
	res1, err := storeA.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatalf("storeA initial sync failed: %v", err)
	}
	if res1.UploadedBooks != 1 || res1.UploadedFiles < 3 {
		t.Fatalf("unexpected initial upload counts: %+v", res1)
	}

	// Second sync on storeA must skip re-uploading unchanged media/doc thanks to HEAD check.
	res2, err := storeA.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatalf("storeA repeat sync failed: %v", err)
	}
	if res2.UploadedBooks != 0 || res2.UploadedFiles != 0 {
		t.Fatalf("expected no uploads on clean repeat sync, got %+v", res2)
	}
	dav.mu.Lock()
	mediaPuts := dav.putCount["/dav/FolioSync/media/"+mediaFile]
	docPuts := dav.putCount["/dav/FolioSync/documents/"+docID+".pdf"]
	dav.mu.Unlock()
	if mediaPuts != 1 || docPuts != 1 {
		t.Fatalf("expected single PUT for media/doc across two syncs, got media=%d doc=%d", mediaPuts, docPuts)
	}

	// Store B pulls Book 1, adds Book 2 and edits Note n1 with newer timestamp.
	storeB := NewStore(t.TempDir())
	resB1, err := storeB.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatalf("storeB initial pull failed: %v", err)
	}
	if len(resB1.Library.Books) != 1 || resB1.DownloadedBooks != 1 {
		t.Fatalf("unexpected storeB pull result: %+v", resB1)
	}
	if _, err := os.ReadFile(storeB.MediaPath(mediaFile)); err != nil {
		t.Fatalf("expected media downloaded to storeB: %v", err)
	}
	if _, err := os.ReadFile(storeB.DocumentPath(docID)); err != nil {
		t.Fatalf("expected document downloaded to storeB: %v", err)
	}

	// Edit n1 in storeB and sync up.
	if _, err := storeB.SaveNoteWithMeta(book1.ID, "n1", "牛顿第二定律（修订）", "F = ma 重点公式", nil, []string{"物理", "必考"}, nil); err != nil {
		t.Fatalf("storeB SaveNoteWithMeta failed: %v", err)
	}
	// Sync back to storeA.
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatalf("storeB push failed: %v", err)
	}
	resA3, err := storeA.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatalf("storeA sync after storeB edit failed: %v", err)
	}
	if len(resA3.Library.Books) != 1 || resA3.Library.Books[0].Notes[0].Title != "牛顿第二定律（修订）" {
		t.Fatalf("expected storeA to receive updated note from storeB, got %+v", resA3.Library.Books[0].Notes[0])
	}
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
		if err := dst.SaveSettings(Settings{Appearance: "light", WebDAVUsername: "original"}); err != nil {
			t.Fatal(err)
		}
		if _, err := dst.SaveNoteWithMeta("orig-book", "orig-n", "原笔记", "原正文", nil, nil, nil); err != nil {
			// Book may not exist yet; create explicitly.
			if err := dst.writeAllShards(Library{Books: []Book{{ID: "orig-book", Title: "原笔记本"}}}, nil); err != nil {
				t.Fatal(err)
			}
		}
		return dst, dstDir, zipPath
	}

	assertOriginalIntact := func(t *testing.T, dst *Store) {
		t.Helper()
		settings, err := dst.ReadSettings()
		if err != nil || settings.Appearance != "light" || settings.WebDAVUsername != "original" {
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
		if err == nil || !strings.Contains(err.Error(), ".mgnote-old-") {
			t.Fatalf("expected error referencing preserved backupOldDir, got %v", err)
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

func TestSyncWebDAVDoesNotOverwriteRemoteWithSalvagedPrefix(t *testing.T) {
	srv, _ := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret"}
	ctx := context.Background()

	s1 := Stroke{Color: "#1e2530", Width: 2, Points: []InkPoint{{X: 1, Y: 1}}}
	s2 := Stroke{Color: "#0a66ff", Width: 2, Points: []InkPoint{{X: 2, Y: 2}}}
	s3 := Stroke{Color: "#dc2626", Width: 2, Points: []InkPoint{{X: 3, Y: 3}}}
	book := Book{ID: "sync-salvage", Title: "同步手写", Roots: []string{"n1"}, Notes: []Note{{ID: "n1", Title: "卡"}}}

	// Push intact 2-stroke drawing from storeA to WebDAV.
	storeA := NewStore(t.TempDir())
	if err := storeA.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
		t.Fatal(err)
	}
	d1 := Drawing{Ink: []Stroke{s1}}
	d2 := Drawing{Ink: []Stroke{s1, s2}}
	if err := storeA.SaveDrawingChange(book.ID, Drawing{}, d1); err != nil {
		t.Fatal(err)
	}
	if err := storeA.SaveDrawingChange(book.ID, d1, d2); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}

	// Corrupt journal entry 2 locally (both immediate sync and open-then-sync must repair from remote).
	seedCorruptStore := func(t *testing.T) *Store {
		t.Helper()
		st := NewStore(t.TempDir())
		if err := st.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveDrawingChange(book.ID, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveDrawingChange(book.ID, d1, d2); err != nil {
			t.Fatal(err)
		}
		jDir := journalDir(st.canvasPath(book.ID))
		if err := os.WriteFile(filepath.Join(jDir, "00000000000000000002.json"), []byte("{corrupt"), 0600); err != nil {
			t.Fatal(err)
		}
		return NewStore(st.dir)
	}

	t.Run("sync-immediately-on-corrupt-journal", func(t *testing.T) {
		reopened := seedCorruptStore(t)
		if _, err := reopened.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatalf("sync after corruption failed: %v", err)
		}
		got, rec, err := NewStore(reopened.dir).ReadDrawingWithRecovery(book.ID)
		if err != nil || rec.Recovered || rec.FromSalvage || len(got.Ink) != 2 {
			t.Fatalf("expected repaired 2-stroke clean drawing, got=%+v rec=%+v err=%v", got, rec, err)
		}
	})

	t.Run("salvage-locally-edit-then-sync", func(t *testing.T) {
		reopened := seedCorruptStore(t)
		salvaged, rec, err := reopened.ReadDrawingWithRecovery(book.ID)
		if err != nil || !rec.Recovered || !rec.FromSalvage || len(salvaged.Ink) != 1 {
			t.Fatalf("expected 1-stroke salvage, got=%+v rec=%+v err=%v", salvaged, rec, err)
		}
		// Add a post-salvage stroke locally before syncing.
		withLocal := Drawing{Ink: []Stroke{s1, s3}}
		if err := reopened.SaveDrawingChange(book.ID, salvaged, withLocal); err != nil {
			t.Fatal(err)
		}
		if _, err := reopened.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatalf("sync after local salvage edit failed: %v", err)
		}
		got, rec2, err := NewStore(reopened.dir).ReadDrawingWithRecovery(book.ID)
		if err != nil || rec2.FromSalvage || len(got.Ink) != 3 {
			t.Fatalf("expected remote s1,s2 plus local s3 merged and flag cleared, got=%+v rec=%+v err=%v", got, rec2, err)
		}
		// Verify a clean second device receives all 3 strokes.
		storeB := NewStore(t.TempDir())
		if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		gotB, err := storeB.ReadDrawing(book.ID)
		if err != nil || len(gotB.Ink) != 3 {
			t.Fatalf("expected storeB to get 3 strokes, got=%+v err=%v", gotB, err)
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

func TestMergeBooksForSyncKeepsReimportedLocalMetadataEdit(t *testing.T) {
	store, seededBook, _, _ := seedStoreForBackupTest(t, t.TempDir())
	remote := seededBook

	editedCol := 5
	lib, err := store.SaveNoteWithMeta(seededBook.ID, "n1", "牛顿第二定律", "F = ma", &editedCol, []string{"重点", "同步"}, nil)
	if err != nil {
		t.Fatalf("SaveNoteWithMeta failed: %v", err)
	}
	local := lib.Books[0]

	incomingCol := 3
	incoming := Book{
		ID:        local.ID,
		Title:     local.Title,
		Source:    local.Source,
		Roots:     []string{"n1"},
		Documents: slices.Clone(local.Documents),
		Notes: []Note{{
			ID:        "n1",
			Title:     "牛顿第二定律",
			Body:      "F = ma",
			Color:     &incomingCol,
			Tags:      []string{"旧导出"},
			UpdatedAt: 1700000100,
		}},
	}
	mergeBookUpdate(&local, incoming)

	merged, localChanged, remoteChanged := mergeBooksForSync(local, remote)
	if localChanged || !remoteChanged {
		t.Fatalf("expected local metadata edit to win over older remote without pulling stale tags (localChanged=%v remoteChanged=%v)", localChanged, remoteChanged)
	}
	if len(merged.Notes) != 1 || !merged.Notes[0].MetaEdited || merged.Notes[0].Color == nil || *merged.Notes[0].Color != editedCol {
		t.Fatalf("expected color=%d and MetaEdited=true after sync merge, got %+v", editedCol, merged.Notes)
	}
	wantTags := []string{"重点", "同步"}
	if !slices.Equal(merged.Notes[0].Tags, wantTags) {
		t.Fatalf("expected winner-takes-field tags %v (without resurrecting older remote tag), got %v", wantTags, merged.Notes[0].Tags)
	}
}

func TestWebDAVURLValidationRedirectGuardAndBoundedReads(t *testing.T) {
	// 1. URL validation.
	for _, bad := range []string{
		"https://user:pass@dav.example.com/dav",
		"https://dav.example.com/dav?password=secret",
		"https://dav.example.com/dav#token=xyz",
		"http://dav.example.com/dav",
		"ftp://dav.example.com/dav",
		"",
	} {
		if err := ValidateWebDAVBaseURL(bad); err == nil {
			t.Fatalf("expected ValidateWebDAVBaseURL(%q) to fail", bad)
		}
		if _, _, err := (WebDAVConfig{BaseURL: bad}).normalize(); err == nil {
			t.Fatalf("expected normalize(%q) to fail", bad)
		}
	}
	for _, okURL := range []string{
		"https://dav.example.com/dav",
		"http://127.0.0.1:8080/dav",
		"http://localhost:8080/dav",
		"http://[::1]:8080/dav",
	} {
		if err := ValidateWebDAVBaseURL(okURL); err != nil {
			t.Fatalf("expected ValidateWebDAVBaseURL(%q) to succeed, got %v", okURL, err)
		}
	}

	// 2. Cross-origin redirect blocked without leaking Authorization.
	var mu sync.Mutex
	var targetHits int
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		targetHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srvB.Close()

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srvB.URL+"/steal", http.StatusFound)
	}))
	defer srvA.Close()

	cfgA := WebDAVConfig{BaseURL: srvA.URL + "/dav", Username: "alice", Password: "secret"}
	_, clientA, err := cfgA.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfgA.getBytes(context.Background(), clientA, srvA.URL+"/dav/a", 1024); err == nil || !strings.Contains(err.Error(), "跨主机") {
		t.Fatalf("expected cross-origin redirect error, got %v", err)
	}
	mu.Lock()
	if targetHits != 0 {
		t.Fatalf("expected target server to receive 0 requests on blocked cross-origin redirect, got %d", targetHits)
	}
	mu.Unlock()

	// 3. HTTPS -> HTTP downgrade redirect blocked.
	var httpDowngradeHits int
	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		httpDowngradeHits++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer httpTarget.Close()

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dav/downgrade":
			http.Redirect(w, r, httpTarget.URL+"/plain", http.StatusFound)
		case "/dav/same1":
			http.Redirect(w, r, "/dav/same2", http.StatusFound)
		case "/dav/same2":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok-redirect"))
		case "/dav/loop":
			http.Redirect(w, r, "/dav/loop", http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tlsSrv.Close()

	cfgTLS := WebDAVConfig{BaseURL: tlsSrv.URL + "/dav", Username: "alice", Password: "secret", Client: tlsSrv.Client()}
	_, clientTLS, err := cfgTLS.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfgTLS.getBytes(context.Background(), clientTLS, tlsSrv.URL+"/dav/downgrade", 1024); err == nil || !strings.Contains(err.Error(), "非 HTTPS") {
		t.Fatalf("expected HTTPS->HTTP downgrade error, got %v", err)
	}
	mu.Lock()
	if httpDowngradeHits != 0 {
		t.Fatalf("expected HTTP downgrade target to receive 0 requests, got %d", httpDowngradeHits)
	}
	mu.Unlock()

	// Same-origin redirect <= 5 hops succeeds; > 5 hops fails.
	if body, found, err := cfgTLS.getBytes(context.Background(), clientTLS, tlsSrv.URL+"/dav/same1", 1024); err != nil || !found || string(body) != "ok-redirect" {
		t.Fatalf("expected same-origin redirect to succeed, found=%v body=%q err=%v", found, body, err)
	}
	if _, _, err := cfgTLS.getBytes(context.Background(), clientTLS, tlsSrv.URL+"/dav/loop", 1024); err == nil || !strings.Contains(err.Error(), "重定向次数过多") {
		t.Fatalf("expected redirect hop limit error, got %v", err)
	}

	// 4. Bounded read cap for metadata and binary downloads.
	origMeta, origBin := webdavMaxMetadataBytes, webdavMaxBinaryBytes
	webdavMaxMetadataBytes, webdavMaxBinaryBytes = 128, 256
	t.Cleanup(func() {
		webdavMaxMetadataBytes, webdavMaxBinaryBytes = origMeta, origBin
	})
	bigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "meta") {
			_, _ = w.Write(bytes.Repeat([]byte("m"), 200))
			return
		}
		_, _ = w.Write(bytes.Repeat([]byte("b"), 400))
	}))
	defer bigSrv.Close()
	cfgBig := WebDAVConfig{BaseURL: bigSrv.URL + "/dav"}
	_, clientBig, err := cfgBig.normalize()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfgBig.getBytes(context.Background(), clientBig, bigSrv.URL+"/dav/meta", webdavMaxMetadataBytes); err == nil || !strings.Contains(err.Error(), "体积超出安全上限") {
		t.Fatalf("expected metadata bounded-read error, got %v", err)
	}
	if _, _, err := cfgBig.getBytes(context.Background(), clientBig, bigSrv.URL+"/dav/bin", webdavMaxBinaryBytes); err == nil || !strings.Contains(err.Error(), "体积超出安全上限") {
		t.Fatalf("expected binary bounded-read error, got %v", err)
	}

	// 5. SanitizeWebDAVURL, ExportBackupZIP, and RestoreBackupZIP scrub embedded userinfo/query/fragment.
	if got, stripped := SanitizeWebDAVURL("https://dav.example.com/dav?password=secret#frag"); !stripped || got != "https://dav.example.com/dav" {
		t.Fatalf("SanitizeWebDAVURL query/fragment = (%q, %v), want (\"https://dav.example.com/dav\", true)", got, stripped)
	}
	srcStore, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
	legacyJSON := `{"appearance":"light","webdavUrl":"https://alice:topsecret@dav.example.com/dav?password=qsecret","webdavUsername":"alice"}`
	if err := os.WriteFile(filepath.Join(srcStore.dir, "settings.json"), []byte(legacyJSON), 0600); err != nil {
		t.Fatal(err)
	}
	var zipBuf bytes.Buffer
	if err := srcStore.ExportBackupZIP(&zipBuf); err != nil {
		t.Fatalf("ExportBackupZIP failed: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var exportedSettings []byte
	for _, f := range zr.File {
		if f.Name == "settings.json" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			exportedSettings, err = io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if strings.Contains(string(exportedSettings), "topsecret") || strings.Contains(string(exportedSettings), "qsecret") || !strings.Contains(string(exportedSettings), "https://dav.example.com/dav") {
		t.Fatalf("expected ExportBackupZIP settings scrubbed, got %s", exportedSettings)
	}

	// Malformed settings.json with embedded password must fail closed during ExportBackupZIP.
	badStore, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(badStore.dir, "settings.json"), []byte(`{"webdavUrl":"https://u:secret@dav.example.com/dav", broken`), 0600); err != nil {
		t.Fatal(err)
	}
	var badBuf bytes.Buffer
	if err := badStore.ExportBackupZIP(&badBuf); err == nil || !strings.Contains(err.Error(), "无法解析设置文件") {
		t.Fatalf("expected ExportBackupZIP to fail closed on malformed settings.json, got %v", err)
	}
	if badBuf.Len() > 0 && strings.Contains(badBuf.String(), "secret") {
		t.Fatal("expected aborted backup not to leak malformed settings.json contents")
	}
	if zr, err := zip.NewReader(bytes.NewReader(badBuf.Bytes()), int64(badBuf.Len())); err == nil {
		for _, f := range zr.File {
			if f.Name == "settings.json" {
				t.Fatal("expected aborted backup not to contain settings.json")
			}
		}
	}

	// Craft a ZIP containing embedded credentials directly and verify RestoreBackupZIP scrubs it.
	restoreZipPath := filepath.Join(t.TempDir(), "dirty-settings.zip")
	zf, err := os.Create(restoreZipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for name, body := range map[string]string{
		"index.json":    `{"version":1,"books":[]}`,
		"settings.json": legacyJSON,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(body))
	}
	if err := errors.Join(zw.Close(), zf.Close()); err != nil {
		t.Fatal(err)
	}
	dstStore := NewStore(t.TempDir())
	_, restoredSettings, err := dstStore.RestoreBackupZIP(restoreZipPath)
	if err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	if restoredSettings.WebDAVURL != "https://dav.example.com/dav" {
		t.Fatalf("expected restored WebDAVURL scrubbed, got %q", restoredSettings.WebDAVURL)
	}
	onDisk, err := os.ReadFile(filepath.Join(dstStore.dir, "settings.json"))
	if err != nil || strings.Contains(string(onDisk), "topsecret") || strings.Contains(string(onDisk), "qsecret") {
		t.Fatalf("expected on-disk restored settings.json scrubbed, err=%v data=%s", err, onDisk)
	}
	var parsedOnDisk Settings
	if err := json.Unmarshal(onDisk, &parsedOnDisk); err != nil || parsedOnDisk.WebDAVURL != "https://dav.example.com/dav" {
		t.Fatalf("unexpected on-disk restored settings: %+v err=%v", parsedOnDisk, err)
	}
}

func TestWebDAVDrawingSyncBaselineClearsAndStrokeUnion(t *testing.T) {
	srv, _ := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}
	ctx := context.Background()

	storeA, book, _, _ := seedStoreForBackupTest(t, t.TempDir())
	s1 := Stroke{Color: "#111111", Width: 2, Points: []InkPoint{{X: 1, Y: 1}, {X: 2, Y: 2}}}
	s2 := Stroke{Color: "#222222", Width: 2, Points: []InkPoint{{X: 3, Y: 3}, {X: 4, Y: 4}}}
	s3 := Stroke{Color: "#333333", Width: 2, Points: []InkPoint{{X: 5, Y: 5}, {X: 6, Y: 6}}}
	p1 := Stroke{Color: "#aa0000", Width: 3, Points: []InkPoint{{X: 0.1, Y: 0.1}}}
	p2 := Stroke{Color: "#00aa00", Width: 3, Points: []InkPoint{{X: 0.2, Y: 0.2}}}
	p3 := Stroke{Color: "#0000aa", Width: 3, Points: []InkPoint{{X: 0.3, Y: 0.3}}}

	// 1. Two-device sequential update: untouched Device B pulls A's newer drawing with 0 uploads.
	if err := storeA.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	storeB := NewStore(t.TempDir())
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := storeA.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1, s2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	resB, err := storeB.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if resB.UploadedFiles != 0 || resB.DownloadedFiles != 1 {
		t.Fatalf("expected untouched storeB to download newer drawing with 0 uploads, got %+v", resB)
	}
	gotB, err := storeB.ReadDrawing(book.ID)
	if err != nil || len(gotB.Ink) != 2 {
		t.Fatalf("expected storeB to hold 2 strokes after pull, got %+v err=%v", gotB, err)
	}

	// 2. Bidirectional intentional clears.
	if err := storeA.SaveDrawing(book.ID, Drawing{}); err != nil {
		t.Fatal(err)
	}
	resClearA, err := storeA.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if resClearA.UploadedFiles != 1 {
		t.Fatalf("expected intentional clear on storeA to upload, got %+v", resClearA)
	}
	resPullClearB, err := storeB.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	gotClearedB, err := storeB.ReadDrawing(book.ID)
	if err != nil || resPullClearB.DownloadedFiles != 1 || !isEmptyDrawing(gotClearedB) {
		t.Fatalf("expected storeB cleared after pulling storeA clear, res=%+v got=%+v err=%v", resPullClearB, gotClearedB, err)
	}
	// Reverse direction: B adds s3, A pulls s3, B clears, A becomes empty.
	if err := storeB.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s3}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveDrawing(book.ID, Drawing{}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if gotClearedA, err := storeA.ReadDrawing(book.ID); err != nil || !isEmptyDrawing(gotClearedA) {
		t.Fatalf("expected storeA cleared after reverse clear sync, got=%+v err=%v", gotClearedA, err)
	}

	// 3. Concurrent canvas + PDF page stroke-union merge without duplicates.
	baseDrawing := Drawing{Ink: []Stroke{s1}, Pages: map[string][]Stroke{"doc:0": {p1}}}
	if err := storeA.SaveDrawing(book.ID, baseDrawing); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := storeA.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1, s2}, Pages: map[string][]Stroke{"doc:0": {p1, p2}}}); err != nil {
		t.Fatal(err)
	}
	if err := storeB.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1, s3, s1}, Pages: map[string][]Stroke{"doc:0": {p1, p3}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	for label, st := range map[string]*Store{"storeA": storeA, "storeB": storeB} {
		got, err := st.ReadDrawing(book.ID)
		if err != nil {
			t.Fatalf("%s ReadDrawing: %v", label, err)
		}
		if len(got.Ink) != 3 || !slices.ContainsFunc(got.Ink, func(x Stroke) bool { return sameStroke(x, s1) }) ||
			!slices.ContainsFunc(got.Ink, func(x Stroke) bool { return sameStroke(x, s2) }) ||
			!slices.ContainsFunc(got.Ink, func(x Stroke) bool { return sameStroke(x, s3) }) {
			t.Fatalf("%s expected canvas union {s1,s2,s3} without dupes, got %+v", label, got.Ink)
		}
		pg := got.Pages["doc:0"]
		if len(pg) != 3 || !slices.ContainsFunc(pg, func(x Stroke) bool { return sameStroke(x, p1) }) ||
			!slices.ContainsFunc(pg, func(x Stroke) bool { return sameStroke(x, p2) }) ||
			!slices.ContainsFunc(pg, func(x Stroke) bool { return sameStroke(x, p3) }) {
			t.Fatalf("%s expected page union {p1,p2,p3}, got %+v", label, pg)
		}
	}

	// 4. Backup isolation: webdav-sync-state.json excluded from ExportBackupZIP and cleared on RestoreBackupZIP.
	var zipBuf bytes.Buffer
	if err := storeA.ExportBackupZIP(&zipBuf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == webdavSyncStateFile {
			t.Fatalf("ExportBackupZIP must not contain %s", webdavSyncStateFile)
		}
	}
	backupFile := filepath.Join(t.TempDir(), "backup.zip")
	if err := os.WriteFile(backupFile, zipBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(storeB.dir, webdavSyncStateFile)
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("expected %s present before restore: %v", webdavSyncStateFile, err)
	}
	if _, _, err := storeB.RestoreBackupZIP(backupFile); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s removed after restore, err=%v", webdavSyncStateFile, err)
	}
}

func TestWebDAVDrawingSyncSafetyGuards(t *testing.T) {
	ctx := context.Background()
	s1 := Stroke{Color: "#111111", Width: 2, Points: []InkPoint{{X: 1, Y: 1}, {X: 2, Y: 2}}}
	s2 := Stroke{Color: "#222222", Width: 2, Points: []InkPoint{{X: 3, Y: 3}, {X: 4, Y: 4}}}

	// 1. Local ReadDrawingWithRecovery error must abort sync without wiping remote or baseline.
	srv, dav := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}
	storeA, book, _, _ := seedStoreForBackupTest(t, t.TempDir())
	if err := storeA.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1, s2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	drawPath := storeA.canvasPath(book.ID)
	drawBackup, err := os.ReadFile(drawPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(drawPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(drawPath, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err == nil {
		t.Fatal("expected SyncWebDAV to fail when local drawing read errors")
	}
	fileKey := drawingFileName(book.ID)
	dav.mu.Lock()
	remoteAfterErr := slices.Clone(dav.files["/dav/FolioSync/drawings/"+fileKey])
	dav.mu.Unlock()
	var parsedRemote Drawing
	if err := json.Unmarshal(remoteAfterErr, &parsedRemote); err != nil || len(parsedRemote.Ink) != 2 {
		t.Fatalf("expected remote drawing preserved on local read error, got %s err=%v", remoteAfterErr, err)
	}
	if err := os.Remove(drawPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(drawPath, drawBackup, 0600); err != nil {
		t.Fatal(err)
	}

	// 2. Remote-only book ignores stale baseline left over from an older client.
	srvKeyAlice := webdavServerKey(srv.URL+"/dav/FolioSync", "alice")
	storeC := NewStore(t.TempDir())
	if err := storeC.writeWebDAVDrawingBaseline(srvKeyAlice, map[string]string{fileKey: sha256Hex(remoteAfterErr)}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeC.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if gotC, err := storeC.ReadDrawing(book.ID); err != nil || len(gotC.Ink) != 2 {
		t.Fatalf("expected remote-only book to ignore stale baseline and pull 2 strokes, got %+v err=%v", gotC, err)
	}

	// 3. Invalid remote drawing payloads (null, unknown fields) must not wipe local drawing.
	for _, badPayload := range []string{"null", `{"unexpected":true}`} {
		dav.mu.Lock()
		dav.files["/dav/FolioSync/drawings/"+fileKey] = []byte(badPayload)
		var m webdavManifest
		if json.Unmarshal(dav.files["/dav/FolioSync/sync-manifest.json"], &m) == nil {
			if m.Drawings == nil {
				m.Drawings = map[string]string{}
			}
			// Mark manifest hash stale so hash-skip does not bypass GET + decodeRemoteDrawing.
			m.Drawings[fileKey] = "stale-hash"
			if raw, err := json.Marshal(m); err == nil {
				dav.files["/dav/FolioSync/sync-manifest.json"] = raw
			}
		}
		dav.mu.Unlock()
		if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatalf("expected invalid remote payload %s skipped without failing sync, got %v", badPayload, err)
		}
		gotLocal, err := storeA.ReadDrawing(book.ID)
		if err != nil || len(gotLocal.Ink) != 2 {
			t.Fatalf("expected local drawing preserved against invalid payload %s, got %+v err=%v", badPayload, gotLocal, err)
		}
	}

	// 4. Deleting a book locally clears its drawing baseline and removes remote shard via tombstone.
	dav.mu.Lock()
	dav.files["/dav/FolioSync/drawings/"+fileKey] = remoteAfterErr
	dav.mu.Unlock()
	if _, err := storeA.DeleteBook(book.ID); err != nil {
		t.Fatal(err)
	}
	if base := storeA.readWebDAVDrawingBaseline(srvKeyAlice); base[fileKey] != "" {
		t.Fatalf("expected DeleteBook to remove baseline key %q, got %v", fileKey, base)
	}
	resAfterDel, err := storeA.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(resAfterDel.Library.Books) != 0 {
		t.Fatalf("expected deleted book not resurrected, got %+v", resAfterDel.Library.Books)
	}
	dav.mu.Lock()
	_, bookStillRemote := dav.files["/dav/FolioSync/books/"+bookFileName(book.ID)]
	dav.mu.Unlock()
	if bookStillRemote {
		t.Fatal("expected deleted book removed from remote WebDAV server")
	}

	// 4. Same-URL WebDAV account switch must isolate drawing sync baselines by username.
	var acctMu sync.Mutex
	acctFiles := map[string]map[string][]byte{
		"alice": {},
		"bob":   {},
	}
	acctSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || pass != "secret" || (user != "alice" && user != "bob") {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		acctMu.Lock()
		defer acctMu.Unlock()
		bucket := acctFiles[user]
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case http.MethodHead:
			if _, exists := bucket[r.URL.Path]; exists {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodGet:
			data, exists := bucket[r.URL.Path]
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			bucket[r.URL.Path] = body
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer acctSrv.Close()

	storeSwitch, switchBook, _, _ := seedStoreForBackupTest(t, t.TempDir())
	if err := storeSwitch.SaveDrawing(switchBook.ID, Drawing{Ink: []Stroke{s1}}); err != nil {
		t.Fatal(err)
	}
	cfgAlice := WebDAVConfig{BaseURL: acctSrv.URL + "/dav", Username: "alice", Password: "secret", Client: acctSrv.Client()}
	cfgBob := WebDAVConfig{BaseURL: acctSrv.URL + "/dav", Username: "bob", Password: "secret", Client: acctSrv.Client()}
	if _, err := storeSwitch.SyncWebDAV(ctx, cfgAlice); err != nil {
		t.Fatal(err)
	}
	// Seed Bob's remote storage with the same book carrying s2 (different from Alice's s1).
	bobIdx, _ := json.Marshal(makeIndex([]Book{switchBook}))
	bobBook, _ := json.Marshal(switchBook)
	bobDraw, _ := json.Marshal(Drawing{Ink: []Stroke{s2}})
	acctMu.Lock()
	acctFiles["bob"]["/dav/FolioSync/index.json"] = bobIdx
	acctFiles["bob"]["/dav/FolioSync/books/"+bookFileName(switchBook.ID)] = bobBook
	acctFiles["bob"]["/dav/FolioSync/drawings/"+drawingFileName(switchBook.ID)] = bobDraw
	acctMu.Unlock()

	if _, err := storeSwitch.SyncWebDAV(ctx, cfgBob); err != nil {
		t.Fatal(err)
	}
	gotSwitch, err := storeSwitch.ReadDrawing(switchBook.ID)
	if err != nil || len(gotSwitch.Ink) != 2 {
		t.Fatalf("expected same-URL account switch to merge {s1,s2} without reusing Alice's baseline, got %+v err=%v", gotSwitch, err)
	}
}

func TestWebDAVTombstonesReparentingAndConcurrentWrites(t *testing.T) {
	now := int64(1700001000)
	origNow := webdavNowUnix
	webdavNowUnix = func() int64 { return now }
	t.Cleanup(func() { webdavNowUnix = origNow })

	srv, dav := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}
	ctx := context.Background()

	// Seed Store A with imported notes (p1 -> c1, p2) + user note.
	storeA, book, _, docID := seedStoreForBackupTest(t, t.TempDir())
	book.Roots = []string{"p1", "p2"}
	book.Notes = []Note{
		{ID: "p1", Title: "父1", Children: []string{"c1"}, UpdatedAt: now},
		{ID: "p2", Title: "父2", UpdatedAt: now},
		{ID: "c1", Title: "子1", Tags: []string{"保留", "待删"}, MaskRects: []HighlightRect{{Page: 1, X: 0.1, Y: 0.1, W: 0.2, H: 0.1}}, UpdatedAt: now},
		{ID: "n1", Title: "待删导入", UpdatedAt: now},
	}
	book.Roots = append(book.Roots, "n1")
	storeA.mu.Lock()
	if err := storeA.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
		storeA.mu.Unlock()
		t.Fatal(err)
	}
	storeA.mu.Unlock()
	_, userNoteID, err := storeA.AddNoteWithMeta(book.ID, "p1", "用户笔记", "正文", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	storeB := NewStore(t.TempDir())
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	// 1. Delete imported + user-* notes, remove tag + clear MaskRects, and reparent c1 from p1 -> p2.
	now += 10
	if _, err := storeA.DeleteNote(book.ID, "n1"); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.DeleteNote(book.ID, userNoteID); err != nil {
		t.Fatal(err)
	}
	newParent := "p2"
	if _, err := storeA.SaveNoteWithMeta(book.ID, "c1", "子1", "已更新", nil, []string{"保留"}, &newParent); err != nil {
		t.Fatal(err)
	}
	storeA.mu.Lock()
	bk, _, err := storeA.readBookShard(book.ID)
	if err == nil {
		if ci := indexNote(&bk, "c1"); ci >= 0 {
			bk.Notes[ci].MaskRects = nil
			err = storeA.writeBook(bk)
		}
	}
	storeA.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	resB, err := storeB.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for label, lib := range map[string]Library{"storeA": func() Library { l, _ := storeA.Read(); return l }(), "storeB": resB.Library} {
		if len(lib.Books) != 1 {
			t.Fatalf("%s expected 1 book, got %d", label, len(lib.Books))
		}
		b := lib.Books[0]
		if indexNote(&b, "n1") >= 0 || indexNote(&b, userNoteID) >= 0 {
			t.Fatalf("%s deleted notes resurrected: %+v", label, b.Notes)
		}
		c1 := b.Notes[indexNote(&b, "c1")]
		if !slices.Equal(c1.Tags, []string{"保留"}) {
			t.Fatalf("%s removed tag resurrected: %v", label, c1.Tags)
		}
		if len(c1.MaskRects) != 0 {
			t.Fatalf("%s cleared MaskRects resurrected: %+v", label, c1.MaskRects)
		}
		p1 := b.Notes[indexNote(&b, "p1")]
		p2 := b.Notes[indexNote(&b, "p2")]
		if slices.Contains(b.Roots, "c1") || slices.Contains(p1.Children, "c1") || !slices.Contains(p2.Children, "c1") {
			t.Fatalf("%s expected c1 strictly under p2, roots=%v p1=%v p2=%v", label, b.Roots, p1.Children, p2.Children)
		}
	}

	// 2. Concurrent SaveDocumentPage during slow WebDAV GET survives atomic commit re-merge.
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	bookPath := "/dav/FolioSync/books/" + bookFileName(book.ID)
	dav.mu.Lock()
	dav.onGet = func(p string) {
		if p == "/dav/FolioSync/index.json" {
			once.Do(func() {
				close(started)
				<-release
			})
		}
	}
	dav.mu.Unlock()

	type syncRes struct {
		res WebDAVSyncResult
		err error
	}
	done := make(chan syncRes, 1)
	go func() {
		r, e := storeA.SyncWebDAV(ctx, cfg)
		done <- syncRes{r, e}
	}()
	<-started
	now += 20
	if err := storeA.SaveDocumentPage(book.ID, docID, 9); err != nil {
		t.Fatal(err)
	}
	close(release)
	sr := <-done
	dav.mu.Lock()
	dav.onGet = nil
	dav.mu.Unlock()
	if sr.err != nil {
		t.Fatalf("concurrent SyncWebDAV failed: %v", sr.err)
	}
	if sr.res.Library.Books[0].Documents[0].LastPage != 9 {
		t.Fatalf("expected concurrent LastPage=9 in returned Library, got %d", sr.res.Library.Books[0].Documents[0].LastPage)
	}
	reloadedA, err := storeA.Read()
	if err != nil || reloadedA.Books[0].Documents[0].LastPage != 9 {
		t.Fatalf("expected concurrent LastPage=9 persisted on disk, got %+v err=%v", reloadedA.Books, err)
	}

	// 3. Book deletion tombstone propagates across stores and survives ZIP backup/restore.
	now += 30
	if _, err := storeA.DeleteBook(book.ID); err != nil {
		t.Fatal(err)
	}
	var backupBuf bytes.Buffer
	if err := storeA.ExportBackupZIP(&backupBuf); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "tombstone.zip")
	if err := os.WriteFile(backupPath, backupBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	restoredStore := NewStore(t.TempDir())
	if _, _, err := restoredStore.RestoreBackupZIP(backupPath); err != nil {
		t.Fatal(err)
	}
	restoredStore.mu.Lock()
	restoredDeleted := restoredStore.readDeletedBooksLocked()
	restoredStore.mu.Unlock()
	if restoredDeleted[book.ID] == 0 {
		t.Fatalf("expected book tombstone preserved through backup/restore, got %v", restoredDeleted)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	resBDel, err := storeB.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(resBDel.Library.Books) != 0 {
		t.Fatalf("expected storeB to remove tombstoned book, got %+v", resBDel.Library.Books)
	}
	dav.mu.Lock()
	_, bookExists := dav.files[bookPath]
	_, drawExists := dav.files["/dav/FolioSync/drawings/"+drawingFileName(book.ID)]
	dav.mu.Unlock()
	if bookExists || drawExists {
		t.Fatalf("expected remote book and drawing deleted (book=%v draw=%v)", bookExists, drawExists)
	}

	// 4. 90-day tombstone pruning drops expired book & note tombstones.
	expiredAt := now + tombstoneRetentionSec + 10
	if got := pruneTombstones(map[string]int64{"old": now, "fresh": now + 100}, expiredAt); len(got) != 1 || got["fresh"] == 0 {
		t.Fatalf("expected expired tombstone pruned, got %v", got)
	}
}

func TestWebDAVTombstoneConflictAndCrashRecovery(t *testing.T) {
	now := int64(1700002000)
	origNow := webdavNowUnix
	webdavNowUnix = func() int64 { return now }
	t.Cleanup(func() { webdavNowUnix = origNow })
	ctx := context.Background()

	s1 := Stroke{Color: "#111111", Width: 2, Points: []InkPoint{{X: 1, Y: 1}}}
	s2 := Stroke{Color: "#222222", Width: 2, Points: []InkPoint{{X: 2, Y: 2}}}

	// 1. Unsynced offline ink on Device B protects book from remote deletion tombstone.
	srv, dav := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}

	storeA, book, _, _ := seedStoreForBackupTest(t, t.TempDir())
	if err := storeA.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	storeB := NewStore(t.TempDir())
	if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	// Device A deletes the book and publishes tombstone.
	now += 10
	if _, err := storeA.DeleteBook(book.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	// Device B offline adds stroke s2 WITHOUT editing any notes, then syncs.
	if err := storeB.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1, s2}}); err != nil {
		t.Fatal(err)
	}
	resB, err := storeB.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(resB.Library.Books) != 1 {
		t.Fatalf("expected unsynced offline ink to rescue book from remote tombstone, got %+v", resB.Library.Books)
	}
	gotBDraw, err := storeB.ReadDrawing(book.ID)
	if err != nil || len(gotBDraw.Ink) != 2 {
		t.Fatalf("expected both strokes preserved on storeB, got %+v err=%v", gotBDraw, err)
	}
	dav.mu.Lock()
	_, rescuedRemote := dav.files["/dav/FolioSync/books/"+bookFileName(book.ID)]
	dav.mu.Unlock()
	if !rescuedRemote {
		t.Fatal("expected rescued book uploaded back to remote WebDAV server")
	}

	// 2. reconcileLibraryForSync cancels deletion when the other side is strictly newer than tombstone.
	stale := Book{ID: "b-race", Title: "旧", UpdatedAt: 100}
	newer := Book{ID: "b-race", Title: "新", UpdatedAt: 300}
	planRemoteWins := reconcileLibraryForSync(Library{Books: []Book{stale}}, nil, map[string]Book{"b-race": newer}, map[string]int64{"b-race": 200}, nil, 400)
	if len(planRemoteWins.deletedLocalBooks) != 0 || len(planRemoteWins.toDeleteRemoteBooks) != 0 || len(planRemoteWins.mergedBooks) != 1 {
		t.Fatalf("expected newer remote to cancel deletions and survive, got %+v", planRemoteWins)
	}
	planLocalWins := reconcileLibraryForSync(Library{Books: []Book{newer}}, map[string]int64{"b-race": 200}, map[string]Book{"b-race": stale}, nil, nil, 400)
	if len(planLocalWins.deletedLocalBooks) != 0 || len(planLocalWins.toDeleteRemoteBooks) != 0 || len(planLocalWins.mergedBooks) != 1 {
		t.Fatalf("expected newer local to cancel deletions and survive, got %+v", planLocalWins)
	}

	// 3. Tombstone & PendingDeletes published BEFORE DELETE; partial drawing DELETE failure retries idempotently.
	srv2, dav2 := newMockWebDAVServer()
	defer srv2.Close()
	cfg2 := WebDAVConfig{BaseURL: srv2.URL + "/dav", Username: "alice", Password: "secret", Client: srv2.Client()}
	storeC, bookC, _, _ := seedStoreForBackupTest(t, t.TempDir())
	if err := storeC.SaveDrawing(bookC.ID, Drawing{Ink: []Stroke{s1}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeC.SyncWebDAV(ctx, cfg2); err != nil {
		t.Fatal(err)
	}
	now += 20
	if _, err := storeC.DeleteBook(bookC.ID); err != nil {
		t.Fatal(err)
	}
	drawPath := "/dav/FolioSync/drawings/" + drawingFileName(bookC.ID)
	bookPath := "/dav/FolioSync/books/" + bookFileName(bookC.ID)
	sawManifestBeforeDelete := false
	sawIndexBeforeDelete := false
	failDrawingDelete := true
	dav2.mu.Lock()
	dav2.onDelete = func(p string) int {
		var m webdavManifest
		if json.Unmarshal(dav2.files["/dav/FolioSync/sync-manifest.json"], &m) == nil && m.DeletedBooks[bookC.ID] > 0 {
			sawManifestBeforeDelete = true
		}
		var idx libraryIndex
		if json.Unmarshal(dav2.files["/dav/FolioSync/index.json"], &idx) == nil && idx.DeletedBooks[bookC.ID] > 0 {
			sawIndexBeforeDelete = true
		}
		if p == drawPath && failDrawingDelete {
			failDrawingDelete = false
			return http.StatusInternalServerError
		}
		return 0
	}
	dav2.mu.Unlock()

	if _, err := storeC.SyncWebDAV(ctx, cfg2); err == nil {
		t.Fatal("expected first sync to fail on injected drawing DELETE 500")
	}
	if !sawManifestBeforeDelete || !sawIndexBeforeDelete {
		t.Fatalf("expected index & manifest tombstones published BEFORE DELETE (manifest=%v index=%v)", sawManifestBeforeDelete, sawIndexBeforeDelete)
	}
	dav2.mu.Lock()
	var midManifest webdavManifest
	if err := json.Unmarshal(dav2.files["/dav/FolioSync/sync-manifest.json"], &midManifest); err != nil {
		dav2.mu.Unlock()
		t.Fatal(err)
	}
	_, bookStillExists := dav2.files[bookPath]
	_, drawStillExists := dav2.files[drawPath]
	dav2.mu.Unlock()
	if !slices.Contains(midManifest.PendingDeletes, bookC.ID) || bookStillExists || !drawStillExists {
		t.Fatalf("expected PendingDeletes recorded with orphaned drawing still present, pending=%v book=%v draw=%v",
			midManifest.PendingDeletes, bookStillExists, drawStillExists)
	}

	// Retry sync clears PendingDeletes and removes orphaned drawing.
	if _, err := storeC.SyncWebDAV(ctx, cfg2); err != nil {
		t.Fatalf("expected retry sync to finish pending deletes cleanly, got %v", err)
	}
	dav2.mu.Lock()
	var finalManifest webdavManifest
	if err := json.Unmarshal(dav2.files["/dav/FolioSync/sync-manifest.json"], &finalManifest); err != nil {
		dav2.mu.Unlock()
		t.Fatal(err)
	}
	_, drawAfterRetry := dav2.files[drawPath]
	dav2.mu.Unlock()
	if len(finalManifest.PendingDeletes) != 0 || drawAfterRetry {
		t.Fatalf("expected PendingDeletes cleared and remote drawing removed, pending=%v draw=%v",
			finalManifest.PendingDeletes, drawAfterRetry)
	}
}

func TestWebDAVIdleSyncUsesTwoRequests(t *testing.T) {
	srv, dav := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}
	ctx := context.Background()

	storeA, _, _, _ := seedStoreForBackupTest(t, t.TempDir())
	book2 := Book{ID: "book-2", Title: "第二本", Roots: []string{"n2"}, Notes: []Note{{ID: "n2", Title: "节点", UpdatedAt: 1700000200}}}
	storeA.mu.Lock()
	if err := storeA.writeBook(book2); err != nil {
		storeA.mu.Unlock()
		t.Fatal(err)
	}
	lib, err := storeA.read()
	if err == nil {
		lib.Books = append(lib.Books, book2)
		err = storeA.writeIndex(makeIndex(lib.Books))
	}
	storeA.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := storeA.SaveDrawing(book2.ID, Drawing{Ink: []Stroke{{Color: "#123456", Width: 2, Points: []InkPoint{{X: 1, Y: 2}}}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	dav.resetCounts()
	res, err := storeA.SyncWebDAV(ctx, cfg)
	if err != nil {
		t.Fatalf("idle sync failed: %v", err)
	}
	if res.UploadedBooks != 0 || res.DownloadedBooks != 0 || res.UploadedFiles != 0 || res.DownloadedFiles != 0 {
		t.Fatalf("expected zero transfers on idle sync, got %+v", res)
	}
	dav.mu.Lock()
	total, gets, mkcols, heads, puts, deletes := dav.totalReqs, dav.reqCount[http.MethodGet], dav.reqCount["MKCOL"], dav.reqCount[http.MethodHead], dav.reqCount[http.MethodPut], dav.reqCount[http.MethodDelete]
	dav.mu.Unlock()
	if total != 2 || gets != 2 || mkcols != 0 || heads != 0 || puts != 0 || deletes != 0 {
		t.Fatalf("expected exactly 2 GET requests on idle sync, got total=%d GET=%d MKCOL=%d HEAD=%d PUT=%d DELETE=%d",
			total, gets, mkcols, heads, puts, deletes)
	}
}

func TestWebDAVV1ManifestUpgradeCompatibility(t *testing.T) {
	srv, dav := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}
	ctx := context.Background()

	storeA, book, mediaFile, docID := seedStoreForBackupTest(t, t.TempDir())
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	// Replace remote manifest with a legacy v1 manifest omitting book Hash, Media, and Documents.
	v1 := webdavManifest{
		Version:   1,
		UpdatedAt: 1700000100,
		Books: map[string]webdavBookMeta{
			book.ID: {ID: book.ID, Title: book.Title, UpdatedAt: bookMaxUpdatedAt(book)},
		},
	}
	v1Bytes, _ := json.Marshal(v1)
	dav.mu.Lock()
	dav.files["/dav/FolioSync/sync-manifest.json"] = v1Bytes
	dav.mu.Unlock()

	dav.resetCounts()
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatalf("v1 manifest upgrade sync failed: %v", err)
	}
	dav.mu.Lock()
	heads := dav.reqCount[http.MethodHead]
	var upgraded webdavManifest
	if err := json.Unmarshal(dav.files["/dav/FolioSync/sync-manifest.json"], &upgraded); err != nil {
		dav.mu.Unlock()
		t.Fatal(err)
	}
	dav.mu.Unlock()
	if heads < 2 {
		t.Fatalf("expected fallback HEAD checks for v1 manifest missing inventories, got %d", heads)
	}
	if upgraded.Books[book.ID].Hash == "" || !slices.Contains(upgraded.Media, mediaFile) || !slices.Contains(upgraded.Documents, docID) {
		t.Fatalf("expected upgraded manifest with hash and inventories, got %+v", upgraded)
	}

	// Next idle sync after upgrade drops straight to 2 requests.
	dav.resetCounts()
	if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	dav.mu.Lock()
	total := dav.totalReqs
	dav.mu.Unlock()
	if total != 2 {
		t.Fatalf("expected 2 requests after v1 manifest upgrade, got %d", total)
	}
}

func TestWebDAVKeepAliveReusesSingleConnection(t *testing.T) {
	var newConns atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("missing body payload"))
		case http.MethodDelete:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("deleted body payload"))
		default:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("ok body payload"))
		}
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: sharedWebDAVClient.Transport,
	}
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: client}
	_, c, err := cfg.normalize()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := TestWebDAV(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	if err := cfg.ensureDir(ctx, c, srv.URL+"/dav/FolioSync"); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.headExists(ctx, c, srv.URL+"/dav/FolioSync/x"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.putBytes(ctx, c, srv.URL+"/dav/FolioSync/x", []byte("hi"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfg.getBytes(ctx, c, srv.URL+"/dav/FolioSync/missing", 1024); err != nil {
		t.Fatal(err)
	}
	if err := cfg.deleteResource(ctx, c, srv.URL+"/dav/FolioSync/x"); err != nil {
		t.Fatal(err)
	}
	if got := newConns.Load(); got != 1 {
		t.Fatalf("expected 1 reused TCP connection across drained WebDAV ops, got %d", got)
	}
}

func seedLargeWebDAVStore(tb testing.TB) (*Store, []Book, []string) {
	tb.Helper()
	dir := tb.TempDir()
	st := NewStore(dir)
	if err := os.MkdirAll(st.mediaDir(), 0700); err != nil {
		tb.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "documents"), 0700); err != nil {
		tb.Fatal(err)
	}
	mediaFiles := make([]string, 500)
	for i := range 500 {
		name := sha256Hex([]byte(fmt.Sprintf("media-%d", i))) + ".png"
		mediaFiles[i] = name
		if err := os.WriteFile(st.MediaPath(name), []byte{0x89, 'P', 'N', 'G', byte(i)}, 0600); err != nil {
			tb.Fatal(err)
		}
	}
	docIDs := make([]string, 50)
	for i := range 50 {
		id := sha256Hex([]byte(fmt.Sprintf("doc-%d", i)))
		docIDs[i] = id
		if err := os.WriteFile(st.DocumentPath(id), []byte("%PDF-1.4\n"), 0600); err != nil {
			tb.Fatal(err)
		}
	}
	books := make([]Book, 50)
	for i := range 50 {
		notes := make([]Note, 10)
		roots := make([]string, 10)
		for j := range 10 {
			nid := fmt.Sprintf("n-%d-%d", i, j)
			roots[j] = nid
			notes[j] = Note{
				ID:        nid,
				Title:     fmt.Sprintf("笔记 %d-%d", i, j),
				Clip:      mediaFiles[i*10+j],
				UpdatedAt: 1700000100,
			}
		}
		books[i] = Book{
			ID:        fmt.Sprintf("large-book-%d", i),
			Title:     fmt.Sprintf("大库笔记本 %d", i),
			Roots:     roots,
			Notes:     notes,
			Documents: []Document{{ID: docIDs[i], Title: fmt.Sprintf("doc-%d.pdf", i)}},
		}
	}
	st.mu.Lock()
	err := st.writeAllShards(Library{Books: books}, nil)
	st.mu.Unlock()
	if err != nil {
		tb.Fatal(err)
	}
	return st, books, mediaFiles
}

func TestWebDAVIncrementalSync50Books500Media50PDFsUnder1s(t *testing.T) {
	srv, dav := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}
	ctx := context.Background()

	store, books, _ := seedLargeWebDAVStore(t)
	if _, err := store.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatalf("initial large sync failed: %v", err)
	}

	// Idle repeat sync with 150ms per-request RTT must use 2 requests and finish well under 1s.
	dav.setLatency(150 * time.Millisecond)
	dav.resetCounts()
	start := time.Now()
	if _, err := store.SyncWebDAV(ctx, cfg); err != nil {
		t.Fatalf("idle large sync failed: %v", err)
	}
	idleElapsed := time.Since(start)
	dav.mu.Lock()
	idleReqs := dav.totalReqs
	dav.mu.Unlock()
	if idleReqs != 2 || idleElapsed >= time.Second {
		t.Fatalf("expected idle sync 2 reqs in <1s at 150ms RTT, got reqs=%d elapsed=%v", idleReqs, idleElapsed)
	}

	// Dirty sync: edit 1 book and attach 12 new media files; verify bounded concurrency speeds up transfers.
	dav.setLatency(40 * time.Millisecond)
	for i := range 12 {
		name := sha256Hex([]byte(fmt.Sprintf("new-media-%d", i))) + ".png"
		if err := os.WriteFile(store.MediaPath(name), []byte{1, 2, 3, byte(i)}, 0600); err != nil {
			t.Fatal(err)
		}
		nid := fmt.Sprintf("new-note-%d", i)
		books[0].Roots = append(books[0].Roots, nid)
		books[0].Notes = append(books[0].Notes, Note{ID: nid, Title: "新增", Clip: name, UpdatedAt: 1700000500})
	}
	store.mu.Lock()
	err := store.writeBook(books[0])
	store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	dav.resetCounts()
	dirtyStart := time.Now()
	resDirty, err := store.SyncWebDAV(ctx, cfg)
	dirtyElapsed := time.Since(dirtyStart)
	if err != nil {
		t.Fatalf("dirty large sync failed: %v", err)
	}
	if resDirty.UploadedBooks != 1 || resDirty.UploadedFiles != 12 {
		t.Fatalf("expected 1 book + 12 media uploaded on dirty sync, got %+v", resDirty)
	}
	// Serial 12 HEAD + 12 PUT + overhead at 40ms/req would exceed 1100ms; concurrency 6 finishes much faster.
	if dirtyElapsed >= 850*time.Millisecond {
		t.Fatalf("expected concurrent dirty sync faster than serial (<850ms at 40ms RTT), got %v", dirtyElapsed)
	}
}

func BenchmarkWebDAVSync50Books500Media50PDFs(b *testing.B) {
	srv, dav := newMockWebDAVServer()
	defer srv.Close()
	cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}
	ctx := context.Background()

	store, books, _ := seedLargeWebDAVStore(b)
	if _, err := store.SyncWebDAV(ctx, cfg); err != nil {
		b.Fatal(err)
	}
	dav.setLatency(2 * time.Millisecond)

	b.Run("idle", func(b *testing.B) {
		dav.resetCounts()
		b.ResetTimer()
		for range b.N {
			if _, err := store.SyncWebDAV(ctx, cfg); err != nil {
				b.Fatal(err)
			}
		}
		dav.mu.Lock()
		reqs := dav.totalReqs
		dav.mu.Unlock()
		b.ReportMetric(float64(reqs)/float64(b.N), "reqs/op")
	})

	b.Run("dirty", func(b *testing.B) {
		dav.resetCounts()
		b.ResetTimer()
		for i := range b.N {
			books[0].Notes[0].Title = fmt.Sprintf("编辑 %d", i)
			books[0].Notes[0].UpdatedAt = int64(1700001000 + i)
			store.mu.Lock()
			err := store.writeBook(books[0])
			store.mu.Unlock()
			if err != nil {
				b.Fatal(err)
			}
			if _, err := store.SyncWebDAV(ctx, cfg); err != nil {
				b.Fatal(err)
			}
		}
		dav.mu.Lock()
		reqs := dav.totalReqs
		dav.mu.Unlock()
		b.ReportMetric(float64(reqs)/float64(b.N), "reqs/op")
	})
}

func TestWebDAVManifestWriteAheadRecoveryOnInterruptedCommit(t *testing.T) {
	ctx := context.Background()
	s1 := Stroke{Color: "#111111", Width: 2, Points: []InkPoint{{X: 1, Y: 1}, {X: 2, Y: 2}}}

	t.Run("interrupted-book-commit", func(t *testing.T) {
		srv, dav := newMockWebDAVServer()
		defer srv.Close()
		cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}

		storeA, book, _, _ := seedStoreForBackupTest(t, t.TempDir())
		if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		storeB := NewStore(t.TempDir())
		if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		// Edit book note on storeA, then fail the 2nd PUT to sync-manifest.json (final commit).
		if _, err := storeA.SaveNoteWithMeta(book.ID, "n1", "中断后新标题", "F = ma", nil, []string{"物理", "重点"}, nil); err != nil {
			t.Fatal(err)
		}
		manifestPuts := 0
		dav.mu.Lock()
		dav.onPut = func(p string) int {
			if p == "/dav/FolioSync/sync-manifest.json" {
				manifestPuts++
				if manifestPuts == 2 {
					return http.StatusInternalServerError
				}
			}
			return 0
		}
		dav.mu.Unlock()

		if _, err := storeA.SyncWebDAV(ctx, cfg); err == nil {
			t.Fatal("expected SyncWebDAV to fail on injected 2nd manifest PUT 500")
		}
		dav.mu.Lock()
		dav.onPut = nil
		var mid webdavManifest
		if err := json.Unmarshal(dav.files["/dav/FolioSync/sync-manifest.json"], &mid); err != nil {
			dav.mu.Unlock()
			t.Fatal(err)
		}
		dav.mu.Unlock()
		if !slices.Contains(mid.PendingBooks, book.ID) {
			t.Fatalf("expected PendingBooks to contain %q after interrupted commit, got %+v", book.ID, mid.PendingBooks)
		}

		// storeB must bypass book hash-skip, fetch the updated title, and clear PendingBooks.
		resB, err := storeB.SyncWebDAV(ctx, cfg)
		if err != nil {
			t.Fatalf("storeB recovery sync failed: %v", err)
		}
		if len(resB.Library.Books) != 1 || resB.Library.Books[0].Notes[0].Title != "中断后新标题" {
			t.Fatalf("expected storeB to download updated title despite stale manifest hash, got %+v", resB.Library.Books)
		}
		dav.mu.Lock()
		var cleared webdavManifest
		if err := json.Unmarshal(dav.files["/dav/FolioSync/sync-manifest.json"], &cleared); err != nil {
			dav.mu.Unlock()
			t.Fatal(err)
		}
		dav.mu.Unlock()
		if len(cleared.PendingBooks) != 0 {
			t.Fatalf("expected PendingBooks cleared after recovery sync, got %+v", cleared.PendingBooks)
		}
	})

	t.Run("interrupted-drawing-commit", func(t *testing.T) {
		srv, dav := newMockWebDAVServer()
		defer srv.Close()
		cfg := WebDAVConfig{BaseURL: srv.URL + "/dav", Username: "alice", Password: "secret", Client: srv.Client()}

		storeA, book, _, _ := seedStoreForBackupTest(t, t.TempDir())
		if err := storeA.SaveDrawing(book.ID, Drawing{Ink: []Stroke{s1}}); err != nil {
			t.Fatal(err)
		}
		if _, err := storeA.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		storeB := NewStore(t.TempDir())
		if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatal(err)
		}

		fileKey := drawingFileName(book.ID)
		// Clear drawing on storeA, then fail the 2nd PUT to sync-manifest.json (final commit).
		if err := storeA.SaveDrawing(book.ID, Drawing{}); err != nil {
			t.Fatal(err)
		}
		manifestPuts := 0
		dav.mu.Lock()
		dav.onPut = func(p string) int {
			if p == "/dav/FolioSync/sync-manifest.json" {
				manifestPuts++
				if manifestPuts == 2 {
					return http.StatusInternalServerError
				}
			}
			return 0
		}
		dav.mu.Unlock()

		if _, err := storeA.SyncWebDAV(ctx, cfg); err == nil {
			t.Fatal("expected SyncWebDAV to fail on injected 2nd manifest PUT 500")
		}
		dav.mu.Lock()
		dav.onPut = nil
		var mid webdavManifest
		if err := json.Unmarshal(dav.files["/dav/FolioSync/sync-manifest.json"], &mid); err != nil {
			dav.mu.Unlock()
			t.Fatal(err)
		}
		dav.mu.Unlock()
		if !slices.Contains(mid.PendingDrawings, fileKey) {
			t.Fatalf("expected PendingDrawings to contain %q after interrupted commit, got %+v", fileKey, mid.PendingDrawings)
		}

		// storeB must bypass drawing hash-skip, pull the cleared drawing, and clear PendingDrawings.
		if _, err := storeB.SyncWebDAV(ctx, cfg); err != nil {
			t.Fatalf("storeB recovery sync failed: %v", err)
		}
		gotB, err := storeB.ReadDrawing(book.ID)
		if err != nil || !isEmptyDrawing(gotB) {
			t.Fatalf("expected storeB drawing cleared after recovery sync, got %+v err=%v", gotB, err)
		}
		dav.mu.Lock()
		var cleared webdavManifest
		if err := json.Unmarshal(dav.files["/dav/FolioSync/sync-manifest.json"], &cleared); err != nil {
			dav.mu.Unlock()
			t.Fatal(err)
		}
		dav.mu.Unlock()
		if len(cleared.PendingDrawings) != 0 {
			t.Fatalf("expected PendingDrawings cleared after recovery sync, got %+v", cleared.PendingDrawings)
		}
	})
}
