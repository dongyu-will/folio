package notebook

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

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
			if lib, err := store.read(); err == nil {
				store.gcMedia(lib.Books)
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
			if lib, err := store.read(); err == nil {
				store.gcDocuments(lib.Books)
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
		docs, _, err := store.importPackagePDFs(context.Background(), pkgPath, nil, nil)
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
		lib, readErr := store.read()
		if readErr == nil {
			b := Book{
				ID:        fmt.Sprintf("pkg-book-%d", i),
				Title:     fmt.Sprintf("Package Book %d", i),
				Documents: docs,
			}
			lib.Books = append(lib.Books, b)
			readErr = store.writeAllShards(lib, map[string]bool{b.ID: true})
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

func TestInFlightRefs(t *testing.T) {
	t.Run("uninitialized and empty keys", func(t *testing.T) {
		var refs inFlightRefs
		cleanupCalls := 0
		onZero := func() { cleanupCalls++ }

		if refs.has("") {
			t.Fatal("expected empty key to not be tracked")
		}
		if refs.has("missing") {
			t.Fatal("expected missing key on uninitialized refs to return false")
		}
		if got := refs.release(""); got != 0 {
			t.Fatalf("release empty key = %d, want 0", got)
		}
		if got := refs.release("missing"); got != 0 {
			t.Fatalf("release missing key on uninitialized refs = %d, want 0", got)
		}
		if got := refs.releaseWithCleanup("", onZero); got != 0 {
			t.Fatalf("releaseWithCleanup empty key = %d, want 0", got)
		}
		if got := refs.releaseWithCleanup("missing", onZero); got != 0 {
			t.Fatalf("releaseWithCleanup missing key on uninitialized refs = %d, want 0", got)
		}
		if cleanupCalls != 0 {
			t.Fatalf("cleanup callback called %d times, want 0", cleanupCalls)
		}

		refs.add("")
		if refs.has("") {
			t.Fatal("expected add(\"\") to be a no-op")
		}
		if refs.counts != nil {
			t.Fatal("expected add(\"\") not to allocate counts map")
		}
	})

	t.Run("reference counting and zero-count deletion", func(t *testing.T) {
		var refs inFlightRefs
		refs.add("k1")
		refs.add("k1")
		if !refs.has("k1") {
			t.Fatal("expected k1 to be tracked")
		}
		if got := refs.release("k1"); got != 1 {
			t.Fatalf("first release = %d, want 1", got)
		}
		if !refs.has("k1") {
			t.Fatal("expected k1 to remain tracked while count is 1")
		}
		if got := refs.release("k1"); got != 0 {
			t.Fatalf("second release = %d, want 0", got)
		}
		if refs.has("k1") {
			t.Fatal("expected k1 to be untracked after reaching zero")
		}
		if _, exists := refs.counts["k1"]; exists {
			t.Fatal("expected zero-count key k1 to be deleted from counts map")
		}
		// Extra release on absent key after map initialization must not invoke cleanup.
		cleanupCalls := 0
		if got := refs.releaseWithCleanup("k1", func() { cleanupCalls++ }); got != 0 {
			t.Fatalf("extra releaseWithCleanup = %d, want 0", got)
		}
		if cleanupCalls != 0 {
			t.Fatalf("cleanup callback called %d times on absent key, want 0", cleanupCalls)
		}
	})

	t.Run("atomic zero-count cleanup holds mutex", func(t *testing.T) {
		var refs inFlightRefs
		refs.add("clip.png")
		refs.add("clip.png")

		cleanupCalls := 0
		if got := refs.releaseWithCleanup("clip.png", func() { cleanupCalls++ }); got != 1 {
			t.Fatalf("releaseWithCleanup with remaining holder = %d, want 1", got)
		}
		if cleanupCalls != 0 {
			t.Fatalf("cleanup callback ran early: %d times", cleanupCalls)
		}

		enteredCleanup := make(chan struct{})
		allowCleanupFinish := make(chan struct{})
		addDone := make(chan struct{})

		var cleanupDone atomic.Bool
		var releaseWG sync.WaitGroup
		releaseWG.Add(1)
		go func() {
			defer releaseWG.Done()
			got := refs.releaseWithCleanup("clip.png", func() {
				cleanupCalls++
				close(enteredCleanup)
				<-allowCleanupFinish
				cleanupDone.Store(true)
			})
			if got != 0 {
				t.Errorf("final releaseWithCleanup = %d, want 0", got)
			}
		}()

		<-enteredCleanup
		if refs.mu.TryLock() {
			refs.mu.Unlock()
			t.Fatal("expected inFlightRefs mutex to be held during zero-count cleanup")
		}

		go func() {
			refs.add("clip.png")
			close(addDone)
		}()

		select {
		case <-addDone:
			t.Fatal("concurrent add completed before zero-count cleanup finished")
		default:
		}

		close(allowCleanupFinish)
		releaseWG.Wait()
		<-addDone

		if !cleanupDone.Load() || cleanupCalls != 1 {
			t.Fatalf("expected cleanup to run once before concurrent add, done=%v calls=%d", cleanupDone.Load(), cleanupCalls)
		}
		if !refs.has("clip.png") {
			t.Fatal("expected concurrent add after cleanup to track clip.png")
		}
	})
}
