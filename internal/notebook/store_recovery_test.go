package notebook

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestPartialReadIsolatesCorruptShardAndProtectsIndexAndGC(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	corruptClip := fmt.Sprintf("%x.png", sha256.Sum256([]byte("corrupt-book-clip")))
	healthyClip := fmt.Sprintf("%x.png", sha256.Sum256([]byte("healthy-book-clip")))
	corruptPDF := []byte("%PDF-1.7\n% corrupt book pdf\n%%EOF\n")
	corruptDocID := fmt.Sprintf("%x", sha256.Sum256(corruptPDF))

	if err := os.MkdirAll(store.mediaDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.MediaPath(corruptClip), []byte("png-corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.MediaPath(healthyClip), []byte("png-healthy"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "documents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.DocumentPath(corruptDocID), corruptPDF, 0600); err != nil {
		t.Fatal(err)
	}

	books := []Book{
		{
			ID:    "book-1",
			Title: "健康笔记本 1",
			Roots: []string{"n1"},
			Notes: []Note{{ID: "n1", Title: "笔记 1", Clip: healthyClip}},
		},
		{
			ID:        "book-corrupt",
			Title:     "损坏笔记本",
			Roots:     []string{"c1"},
			Notes:     []Note{{ID: "c1", Title: "损坏笔记", Clip: corruptClip}},
			Documents: []Document{{ID: corruptDocID, Title: "损坏文档"}},
		},
		{
			ID:    "book-2",
			Title: "健康笔记本 2",
			Roots: []string{"n2"},
			Notes: []Note{{ID: "n2", Title: "笔记 2"}},
		},
	}
	if err := store.writeAllShards(Library{Books: books}, nil); err != nil {
		t.Fatal(err)
	}

	// Corrupt one shard on disk.
	corruptShardPath := filepath.Join(store.booksDir(), bookFileName("book-corrupt"))
	if err := os.WriteFile(corruptShardPath, []byte("{corrupt json"), 0600); err != nil {
		t.Fatal(err)
	}

	// Startup Read returns both healthy books plus a PartialReadError warning.
	lib, err := store.Read()
	var partial *PartialReadError
	if !errors.As(err, &partial) {
		t.Fatalf("expected PartialReadError from Read, got: %v", err)
	}
	if partial.Failed != 1 {
		t.Fatalf("expected Failed=1, got %d", partial.Failed)
	}
	if !strings.Contains(partial.Error(), "1") {
		t.Fatalf("expected error message to name unreadable count, got %q", partial.Error())
	}
	if len(lib.Books) != 2 {
		t.Fatalf("expected 2 healthy books, got %d: %+v", len(lib.Books), lib.Books)
	}

	// ReconcileStartup also returns partial warning and must NOT delete the corrupt shard.
	lib, err = store.ReconcileStartup()
	if !errors.As(err, &partial) || partial.Failed != 1 || len(lib.Books) != 2 {
		t.Fatalf("unexpected ReconcileStartup result: books=%d err=%v", len(lib.Books), err)
	}
	if _, statErr := os.Stat(corruptShardPath); statErr != nil {
		t.Fatalf("expected corrupt shard to be preserved, stat err=%v", statErr)
	}

	// Renaming a healthy book updates index.json while preserving the corrupt shard entry.
	renamedBook, err := store.RenameBook("book-1", "健康笔记本 1（已重命名）")
	if err != nil {
		t.Fatalf("RenameBook failed: %v", err)
	}
	if renamedBook.Title != "健康笔记本 1（已重命名）" {
		t.Fatalf("expected renamed title, got %q", renamedBook.Title)
	}
	idxData, err := os.ReadFile(store.indexPath())
	if err != nil {
		t.Fatal(err)
	}
	var idx libraryIndex
	if err := json.Unmarshal(idxData, &idx); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(idx.Books, func(e bookEntry) bool { return e.ID == "book-corrupt" }) {
		t.Fatalf("expected book-corrupt entry preserved in index.json after RenameBook, got %+v", idx.Books)
	}

	// Deleting a note in a healthy book must skip destructive gcMedia so corrupt book's media survives.
	if _, err := store.DeleteNote("book-1", "n1"); err != nil {
		t.Fatalf("DeleteNote failed: %v", err)
	}
	if _, statErr := os.Stat(store.MediaPath(corruptClip)); statErr != nil {
		t.Fatalf("expected corrupt book's media to survive DeleteNote, stat err=%v", statErr)
	}

	// Deleting a healthy book must preserve corrupt shard entry and skip gcMedia & gcDocuments.
	if _, err := store.DeleteBook("book-2"); err != nil {
		t.Fatalf("DeleteBook failed: %v", err)
	}
	idxData, err = os.ReadFile(store.indexPath())
	if err != nil {
		t.Fatal(err)
	}
	idx = libraryIndex{}
	if err := json.Unmarshal(idxData, &idx); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(idx.Books, func(e bookEntry) bool { return e.ID == "book-corrupt" }) {
		t.Fatalf("expected book-corrupt entry preserved in index.json after DeleteBook, got %+v", idx.Books)
	}
	if _, statErr := os.Stat(store.MediaPath(corruptClip)); statErr != nil {
		t.Fatalf("expected corrupt book's media to survive DeleteBook, stat err=%v", statErr)
	}
	if _, statErr := os.Stat(store.DocumentPath(corruptDocID)); statErr != nil {
		t.Fatalf("expected corrupt book's PDF to survive DeleteBook, stat err=%v", statErr)
	}

	// Importing a new PDF must preserve the corrupt shard entry in index.json.
	newPDFPath := filepath.Join(t.TempDir(), "fresh.pdf")
	if err := os.WriteFile(newPDFPath, []byte("%PDF-1.7\n% fresh pdf\n%%EOF\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Import(newPDFPath); err != nil {
		t.Fatalf("Import PDF failed: %v", err)
	}
	idxData, err = os.ReadFile(store.indexPath())
	if err != nil {
		t.Fatal(err)
	}
	idx = libraryIndex{}
	if err := json.Unmarshal(idxData, &idx); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(idx.Books, func(e bookEntry) bool { return e.ID == "book-corrupt" }) {
		t.Fatalf("expected book-corrupt entry preserved in index.json after Import PDF, got %+v", idx.Books)
	}
}

func TestReadRebuildsMissingAndCorruptIndexFromShards(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, indexPath string)
	}{
		{
			name: "missing index.json",
			mutate: func(t *testing.T, indexPath string) {
				if err := os.Remove(indexPath); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "corrupt index.json",
			mutate: func(t *testing.T, indexPath string) {
				if err := os.WriteFile(indexPath, []byte("{truncated"), 0600); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := NewStore(t.TempDir())
			books := []Book{
				{ID: "book-a", Title: "笔记本 A", Roots: []string{"a1"}, Notes: []Note{{ID: "a1", Title: "A"}}},
				{ID: "book-b", Title: "笔记本 B", Roots: []string{"b1"}, Notes: []Note{{ID: "b1", Title: "B"}}},
			}
			if err := store.writeAllShards(Library{Books: books}, nil); err != nil {
				t.Fatal(err)
			}

			// Place hidden temp files that must be ignored during shard scanning.
			for _, tmpName := range []string{".mgnote-tmp.json", ".pdf-tmp", ".mgnote-media-tmp"} {
				if err := os.WriteFile(filepath.Join(store.booksDir(), tmpName), []byte("temp"), 0600); err != nil {
					t.Fatal(err)
				}
			}

			tc.mutate(t, store.indexPath())

			lib, err := store.ReconcileStartup()
			if err != nil {
				t.Fatalf("ReconcileStartup failed: %v", err)
			}
			if len(lib.Books) != 2 {
				t.Fatalf("expected 2 rebuilt books, got %d: %+v", len(lib.Books), lib.Books)
			}
			gotIDs := []string{lib.Books[0].ID, lib.Books[1].ID}
			slices.Sort(gotIDs)
			if !slices.Equal(gotIDs, []string{"book-a", "book-b"}) {
				t.Fatalf("unexpected rebuilt book IDs: %v", gotIDs)
			}

			// Verify index.json was rewritten atomically and parses cleanly.
			idxData, err := os.ReadFile(store.indexPath())
			if err != nil {
				t.Fatalf("expected rebuilt index.json on disk: %v", err)
			}
			var idx libraryIndex
			if err := json.Unmarshal(idxData, &idx); err != nil {
				t.Fatalf("rebuilt index.json is invalid JSON: %v", err)
			}
			if len(idx.Books) != 2 {
				t.Fatalf("expected 2 entries in rebuilt index.json, got %d", len(idx.Books))
			}

			// Verify hidden temp files were untouched.
			for _, tmpName := range []string{".mgnote-tmp.json", ".pdf-tmp", ".mgnote-media-tmp"} {
				if _, err := os.Stat(filepath.Join(store.booksDir(), tmpName)); err != nil {
					t.Fatalf("expected hidden temp file %s untouched, err=%v", tmpName, err)
				}
			}
		})
	}
}

func TestReconcileStartupRemovesOrphanBookShardWhenClean(t *testing.T) {
	store := NewStore(t.TempDir())
	books := []Book{
		{ID: "indexed-1", Title: "已索引 1"},
		{ID: "indexed-2", Title: "已索引 2"},
	}
	if err := store.writeAllShards(Library{Books: books}, nil); err != nil {
		t.Fatal(err)
	}

	orphanPath := filepath.Join(store.booksDir(), bookFileName("orphan-book"))
	orphanData, err := json.Marshal(Book{ID: "orphan-book", Title: "孤儿分片"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphanPath, orphanData, 0600); err != nil {
		t.Fatal(err)
	}

	// Hidden temporary files must never be removed by gcBooks.
	hiddenFiles := []string{".mgnote-1234", ".pdf-5678", ".mgnote-media-9999"}
	for _, name := range hiddenFiles {
		if err := os.WriteFile(filepath.Join(store.booksDir(), name), []byte("tmp"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	lib, err := store.ReconcileStartup()
	if err != nil {
		t.Fatalf("ReconcileStartup failed: %v", err)
	}
	if len(lib.Books) != 2 {
		t.Fatalf("expected 2 indexed books, got %d", len(lib.Books))
	}
	if _, err := os.Stat(orphanPath); !os.IsNotExist(err) {
		t.Fatalf("expected orphan shard %s to be deleted, stat err=%v", orphanPath, err)
	}
	for _, b := range books {
		p := filepath.Join(store.booksDir(), bookFileName(b.ID))
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected indexed shard %s to remain, err=%v", p, err)
		}
	}
	for _, name := range hiddenFiles {
		if _, err := os.Stat(filepath.Join(store.booksDir(), name)); err != nil {
			t.Fatalf("expected hidden temp file %s to remain, err=%v", name, err)
		}
	}
}

func TestAddExcerptNoteConcurrentWithGCMediaAndErrorCleanup(t *testing.T) {
	store := NewStore(t.TempDir())
	book := Book{
		ID:    "excerpt-stress-book",
		Title: "并发摘录测试",
		Roots: []string{"p1"},
		Notes: []Note{{ID: "p1", Title: "根卡片"}},
	}
	if err := store.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
		t.Fatal(err)
	}

	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			store.mu.Lock()
			if state, err := store.readWithState(false); err == nil {
				store.gcMedia(state.library.Books)
			}
			store.mu.Unlock()
		}
	}()

	const iterations = 25
	clips := make([]string, 0, iterations)
	for i := 0; i < iterations; i++ {
		png := makePNG(t, 16, 12, byte(i+1))
		clipName := fmt.Sprintf("%x.png", sha256.Sum256(png))
		_, noteID, err := store.AddExcerptNote(book.ID, ExcerptNoteInput{
			ParentID: "p1",
			Page:     int64(i + 1),
			ClipPNG:  png,
		})
		if err != nil {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("iteration %d AddExcerptNote failed: %v", i, err)
		}
		if noteID == "" {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("iteration %d returned empty noteID", i)
		}
		clips = append(clips, clipName)
	}

	stop.Store(true)
	wg.Wait()

	for _, clipName := range clips {
		if _, err := os.Stat(store.MediaPath(clipName)); err != nil {
			t.Fatalf("expected excerpt clip %s to survive concurrent gcMedia, stat err=%v", clipName, err)
		}
	}

	// Error path: newly created clip PNG is removed when AddExcerptNote fails.
	failPNG := makePNG(t, 10, 10, 200)
	failClip := fmt.Sprintf("%x.png", sha256.Sum256(failPNG))
	if _, _, err := store.AddExcerptNote("missing-book", ExcerptNoteInput{ClipPNG: failPNG}); err == nil {
		t.Fatalf("expected error for missing book")
	}
	if _, err := os.Stat(store.MediaPath(failClip)); !os.IsNotExist(err) {
		t.Fatalf("expected failed AddExcerptNote clip %s to be cleaned up, stat err=%v", failClip, err)
	}

	// Error path with another active holder: clip PNG must NOT be removed while held.
	sharedPNG := makePNG(t, 10, 10, 201)
	sharedClip := fmt.Sprintf("%x.png", sha256.Sum256(sharedPNG))
	store.addInFlightMedia(sharedClip)
	if _, _, err := store.AddExcerptNote("missing-book", ExcerptNoteInput{ClipPNG: sharedPNG}); err == nil {
		t.Fatalf("expected error for missing book")
	}
	if _, err := os.Stat(store.MediaPath(sharedClip)); err != nil {
		t.Fatalf("expected clip %s held by another caller to survive failed AddExcerptNote, stat err=%v", sharedClip, err)
	}
	store.releaseInFlightMedia(sharedClip)
}

func TestImportPDFAndPackagePDFsConcurrentWithGCDocuments(t *testing.T) {
	store := NewStore(t.TempDir())

	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			store.mu.Lock()
			if state, err := store.readWithState(false); err == nil {
				store.gcDocuments(state.library.Books)
			}
			store.mu.Unlock()
		}
	}()

	srcDir := t.TempDir()
	const pdfCount = 10
	importedDocIDs := make([]string, 0, pdfCount)
	for i := 0; i < pdfCount; i++ {
		payload := []byte(fmt.Sprintf("%%PDF-1.7\n%% standalone pdf %d\n%%%%EOF\n", i))
		pdfPath := filepath.Join(srcDir, fmt.Sprintf("doc-%d.pdf", i))
		if err := os.WriteFile(pdfPath, payload, 0600); err != nil {
			stop.Store(true)
			wg.Wait()
			t.Fatal(err)
		}
		res, err := store.Import(pdfPath)
		if err != nil {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("Import PDF %d failed: %v", i, err)
		}
		docID := fmt.Sprintf("%x", sha256.Sum256(payload))
		importedDocIDs = append(importedDocIDs, docID)
		if res.BookID != "pdf-"+docID {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("unexpected BookID: got %q want %q", res.BookID, "pdf-"+docID)
		}
	}

	// Stress importPackagePDFs while gcDocuments is running continuously.
	for i := 0; i < 6; i++ {
		pdfA := []byte(fmt.Sprintf("%%PDF-1.7\n%% pkg-%d-a\n%%%%EOF\n", i))
		pdfB := []byte(fmt.Sprintf("%%PDF-1.7\n%% pkg-%d-b\n%%%%EOF\n", i))
		pkgPath := makeBackupZip(t, map[string][]byte{
			"a.pdf": pdfA,
			"b.pdf": pdfB,
		})
		docs, err := store.importPackagePDFs(context.Background(), pkgPath, nil, nil)
		if err != nil {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("importPackagePDFs %d failed: %v", i, err)
		}
		if len(docs) != 2 {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("expected 2 package docs, got %d", len(docs))
		}
		// While still in flight (before releasing), files must survive concurrent gcDocuments.
		for _, d := range docs {
			if !store.isInFlightDocument(d.ID) {
				stop.Store(true)
				wg.Wait()
				t.Fatalf("expected package doc %s to be marked in-flight", d.ID)
			}
			if _, err := os.Stat(store.DocumentPath(d.ID)); err != nil {
				stop.Store(true)
				wg.Wait()
				t.Fatalf("in-flight package PDF %s was deleted by concurrent gcDocuments: %v", d.ID, err)
			}
		}
		// Persist a book referencing these docs, then release in-flight tracking.
		store.mu.Lock()
		state, readErr := store.readWithState(false)
		if readErr == nil {
			b := Book{
				ID:        fmt.Sprintf("pkg-book-%d", i),
				Title:     fmt.Sprintf("Package Book %d", i),
				Documents: docs,
			}
			state.library.Books = append(state.library.Books, b)
			readErr = store.writeAllShardsPreserving(state.library, map[string]bool{b.ID: true}, state.failedEntries)
		}
		for _, d := range docs {
			store.releaseInFlightDocument(d.ID)
			importedDocIDs = append(importedDocIDs, d.ID)
		}
		store.mu.Unlock()
		if readErr != nil {
			stop.Store(true)
			wg.Wait()
			t.Fatalf("persisting package book %d failed: %v", i, readErr)
		}
	}

	stop.Store(true)
	wg.Wait()

	for _, docID := range importedDocIDs {
		if store.isInFlightDocument(docID) {
			t.Fatalf("expected doc %s to be released from inFlightDocuments", docID)
		}
		if _, err := os.Stat(store.DocumentPath(docID)); err != nil {
			t.Fatalf("expected persisted PDF %s to remain on disk, stat err=%v", docID, err)
		}
	}
}
