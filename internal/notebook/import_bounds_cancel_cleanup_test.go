package notebook

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCheckAvailableSpaceEnforcesReserveOnNonPositiveNeeded(t *testing.T) {
	origSpace := availableSpaceFn
	t.Cleanup(func() { availableSpaceFn = origSpace })

	dir := t.TempDir()
	availableSpaceFn = func(string) (int64, error) { return minFreeSpaceReserve - 1, nil }
	if err := CheckAvailableSpace(dir, 0); !errors.Is(err, errNoDiskSpace) {
		t.Fatalf("expected errNoDiskSpace for needed=0 below reserve, got: %v", err)
	}
	if err := CheckAvailableSpace(dir, -1); !errors.Is(err, errNoDiskSpace) {
		t.Fatalf("expected errNoDiskSpace for needed=-1 below reserve, got: %v", err)
	}

	availableSpaceFn = func(string) (int64, error) { return minFreeSpaceReserve, nil }
	if err := CheckAvailableSpace(dir, 0); err != nil {
		t.Fatalf("expected nil for needed=0 at reserve, got: %v", err)
	}
	if err := CheckAvailableSpace(dir, -1); err != nil {
		t.Fatalf("expected nil for needed=-1 at reserve, got: %v", err)
	}
}

func buildTestMarginPkg(t *testing.T, dbBytes []byte, pdfName string, pdfBytes []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if len(dbBytes) > 0 {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "notes.marginnotes", Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(dbBytes); err != nil {
			t.Fatal(err)
		}
	}
	if pdfName != "" && len(pdfBytes) > 0 {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: pdfName, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(pdfBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// patchZipUncompressedSize rewrites the uncompressed size field in the central
// directory header so archive/zip observes the forged UncompressedSize64 while
// still streaming the full compressed payload.
func patchZipUncompressedSize(t *testing.T, data []byte, targetName string, forgedSize uint32) []byte {
	t.Helper()
	out := append([]byte(nil), data...)
	patchedCD := 0

	// Patch central directory headers (PK\x01\x02)
	for i := 0; i+46 <= len(out); i++ {
		if out[i] == 'P' && out[i+1] == 'K' && out[i+2] == 1 && out[i+3] == 2 {
			nameLen := int(binary.LittleEndian.Uint16(out[i+28 : i+30]))
			if i+46+nameLen <= len(out) && string(out[i+46:i+46+nameLen]) == targetName {
				binary.LittleEndian.PutUint32(out[i+24:i+28], forgedSize)
				patchedCD++
			}
		}
	}
	if patchedCD == 0 {
		t.Fatalf("failed to patch zip entry %q", targetName)
	}
	return out
}

func TestBoundedZipExtractionRejectsZeroSizeAndSpoofedHeaders(t *testing.T) {
	if importMaxEntryBytes <= 512<<20 || importMaxArchiveBytes <= 512<<20 {
		t.Fatalf("expected hard archive caps > 512 MiB, got entry=%d archive=%d", importMaxEntryBytes, importMaxArchiveBytes)
	}

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "sample.marginnotes")
	createTestMarginDB(t, dbPath, "topic-1", "测试笔记本", []struct{ id, title, body, parent, links string }{
		{id: "n1", title: "节点一", body: strings.Repeat("内容测试", 256)},
	}, nil)
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	pdfBytes := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("A"), 16<<10)...)
	pdfBytes = append(pdfBytes, []byte("\n%%EOF\n")...)

	t.Run("bounded reader enforces zero-size dynamic disk cap and spoofed size mismatch", func(t *testing.T) {
		dir := t.TempDir()
		origSpace := availableSpaceFn
		availableSpaceFn = func(string) (int64, error) { return minFreeSpaceReserve + 1024, nil }
		t.Cleanup(func() { availableSpaceFn = origSpace })

		rem := importMaxArchiveBytes
		zeroEntry := &zip.File{FileHeader: zip.FileHeader{Name: "notes.marginnotes", UncompressedSize64: 0}}
		br, err := newBoundedZipEntryReader(context.Background(), zeroEntry, bytes.NewReader(bytes.Repeat([]byte("A"), 4096)), dir, &rem)
		if err != nil {
			t.Fatalf("unexpected setup error: %v", err)
		}
		var out bytes.Buffer
		_, copyErr := out.ReadFrom(br)
		if !errors.Is(copyErr, errNoDiskSpace) {
			t.Fatalf("expected errNoDiskSpace when zero-size stream exceeds dynamic disk cap, got: %v", copyErr)
		}
		if out.Len() > 1024 {
			t.Fatalf("expected bounded reader to stop at dynamic cap 1024, wrote %d bytes", out.Len())
		}

		availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
		spoofEntry := &zip.File{FileHeader: zip.FileHeader{Name: "book.pdf", UncompressedSize64: 64}}
		br2, err := newBoundedZipEntryReader(context.Background(), spoofEntry, bytes.NewReader(bytes.Repeat([]byte("B"), 4096)), dir, &rem)
		if err != nil {
			t.Fatalf("unexpected setup error: %v", err)
		}
		out.Reset()
		_, copyErr = out.ReadFrom(br2)
		if !errors.Is(copyErr, errArchiveSizeMismatch) {
			t.Fatalf("expected errArchiveSizeMismatch when stream exceeds declared size, got: %v", copyErr)
		}
		if out.Len() > 64 {
			t.Fatalf("expected bounded reader to stop at declared size 64, wrote %d bytes", out.Len())
		}
	})

	t.Run("zero-size marginnotes below reserve fails disk space check", func(t *testing.T) {
		origSpace := availableSpaceFn
		availableSpaceFn = func(string) (int64, error) { return minFreeSpaceReserve - 1, nil }
		t.Cleanup(func() { availableSpaceFn = origSpace })

		pkg := patchZipUncompressedSize(t, buildTestMarginPkg(t, dbBytes, "", nil), "notes.marginnotes", 0)
		pkgPath := filepath.Join(t.TempDir(), "zero-db.marginpkg")
		if err := os.WriteFile(pkgPath, pkg, 0600); err != nil {
			t.Fatal(err)
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgPath); !errors.Is(err, errNoDiskSpace) {
			t.Fatalf("expected errNoDiskSpace for zero-size .marginnotes below reserve, got: %v", err)
		}
		entries, _ := os.ReadDir(store.dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".mgnote-import-") {
				t.Fatalf("expected partial temp db cleaned up, found %s", e.Name())
			}
		}
	})

	t.Run("spoofed small marginnotes fails cleanly without leaving temp db", func(t *testing.T) {
		origSpace := availableSpaceFn
		availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
		t.Cleanup(func() { availableSpaceFn = origSpace })

		pkg := patchZipUncompressedSize(t, buildTestMarginPkg(t, dbBytes, "", nil), "notes.marginnotes", 64)
		pkgPath := filepath.Join(t.TempDir(), "spoof-db.marginpkg")
		if err := os.WriteFile(pkgPath, pkg, 0600); err != nil {
			t.Fatal(err)
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgPath); !errors.Is(err, errArchiveSizeMismatch) && !errors.Is(err, zip.ErrFormat) {
			t.Fatalf("expected errArchiveSizeMismatch or zip.ErrFormat for spoofed .marginnotes, got: %v", err)
		}
		entries, _ := os.ReadDir(store.dir)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".mgnote-import-") {
				t.Fatalf("expected partial temp db cleaned up, found %s", e.Name())
			}
		}
	})

	t.Run("zero-size PDF below reserve fails disk space check and leaves no orphans", func(t *testing.T) {
		origSpace := availableSpaceFn
		availableSpaceFn = func(dir string) (int64, error) {
			if strings.HasSuffix(dir, "documents") {
				return minFreeSpaceReserve - 1, nil
			}
			return 1 << 30, nil
		}
		t.Cleanup(func() { availableSpaceFn = origSpace })

		pkg := patchZipUncompressedSize(t, buildTestMarginPkg(t, dbBytes, "book.pdf", pdfBytes), "book.pdf", 0)
		pkgPath := filepath.Join(t.TempDir(), "zero-pdf.marginpkg")
		if err := os.WriteFile(pkgPath, pkg, 0600); err != nil {
			t.Fatal(err)
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgPath); !errors.Is(err, errNoDiskSpace) {
			t.Fatalf("expected errNoDiskSpace for zero-size PDF below reserve, got: %v", err)
		}
		docs, _ := os.ReadDir(filepath.Join(store.dir, "documents"))
		if len(docs) != 0 {
			t.Fatalf("expected no leaked PDF or temp files in documents/, found %d", len(docs))
		}
	})

	t.Run("spoofed small PDF fails cleanly and leaves no orphans", func(t *testing.T) {
		origSpace := availableSpaceFn
		availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
		t.Cleanup(func() { availableSpaceFn = origSpace })

		pkg := patchZipUncompressedSize(t, buildTestMarginPkg(t, dbBytes, "book.pdf", pdfBytes), "book.pdf", 32)
		pkgPath := filepath.Join(t.TempDir(), "spoof-pdf.marginpkg")
		if err := os.WriteFile(pkgPath, pkg, 0600); err != nil {
			t.Fatal(err)
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgPath); !errors.Is(err, errArchiveSizeMismatch) && !errors.Is(err, zip.ErrFormat) {
			t.Fatalf("expected errArchiveSizeMismatch or zip.ErrFormat for spoofed PDF, got: %v", err)
		}
		docs, _ := os.ReadDir(filepath.Join(store.dir, "documents"))
		if len(docs) != 0 {
			t.Fatalf("expected no leaked PDF in documents/, found %d", len(docs))
		}
	})

	t.Run("entry exceeding importMaxEntryBytes fails cleanly", func(t *testing.T) {
		origEntryCap := importMaxEntryBytes
		importMaxEntryBytes = int64(len(pdfBytes) - 1)
		t.Cleanup(func() { importMaxEntryBytes = origEntryCap })
		origSpace := availableSpaceFn
		availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
		t.Cleanup(func() { availableSpaceFn = origSpace })

		pkg := buildTestMarginPkg(t, dbBytes, "book.pdf", pdfBytes)
		pkgPath := filepath.Join(t.TempDir(), "huge-pdf.marginpkg")
		if err := os.WriteFile(pkgPath, pkg, 0600); err != nil {
			t.Fatal(err)
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(pkgPath); !errors.Is(err, errArchiveEntryTooLarge) {
			t.Fatalf("expected errArchiveEntryTooLarge, got: %v", err)
		}
	})
}

func TestCancelStopsAttachNotesAndInkSubprocessPromptly(t *testing.T) {
	t.Run("attachNotesParallel stops when ctx is canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		media := newMediaImportWithCtx(ctx, "", nil)
		media.sources["img"] = &sourceBlob{data: makePNG(t, 8, 8, 1)}
		notes := make([]rawSourceNote, 20)
		for i := range notes {
			notes[i] = rawSourceNote{
				note: sourceNote{Note: Note{ID: fmt.Sprintf("n%d", i)}},
				clip: map[string]any{"paint": "img"},
			}
		}
		attachNotesParallel(ctx, notes, media)
		for i, n := range notes {
			if n.note.Clip != "" {
				t.Fatalf("expected note %d not to be attached after cancel, got clip=%q", i, n.note.Clip)
			}
		}
	})

	t.Run("renderInkCandidate cancels running m.ink subprocess", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX shell script test")
		}
		script := filepath.Join(t.TempDir(), "slow-ink.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nexec sleep 10\n"), 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		media := newMediaImportWithCtx(ctx, script, nil)
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		pngBytes, rgba := media.renderInkCandidate([]byte("not-a-pkdrawing"), 100, 100, 100, true)
		elapsed := time.Since(start)
		if pngBytes != nil || rgba != nil {
			t.Fatalf("expected nil output on canceled ink subprocess, got png=%d rgba=%v", len(pngBytes), rgba != nil)
		}
		if elapsed > 1500*time.Millisecond {
			t.Fatalf("expected canceled m.ink subprocess to exit promptly, took %v", elapsed)
		}
	})

	t.Run("renderInkMemoized unblocks waiter on ctx cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		media := newMediaImportWithCtx(ctx, "", nil)
		key := inkCacheKey{width: 10, height: 10, pixels: 10}
		media.inkCache = map[inkCacheKey]*inkCacheEntry{
			key: {ready: make(chan struct{})},
		}
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		res := media.renderInkMemoized(key, []byte("x"), 10, 10, 10)
		if res != nil {
			t.Fatalf("expected nil result on canceled memoized wait, got %d bytes", len(res))
		}
		if time.Since(start) > time.Second {
			t.Fatalf("expected memoized waiter to unblock promptly")
		}
	})

	t.Run("acquireLargeCanvas unblocks on ctx cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		media := newMediaImportWithCtx(ctx, "", nil)
		media.largeCanvasSem = make(chan struct{}, 1)
		media.largeCanvasSem <- struct{}{}
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		_, ok := media.acquireLargeCanvas(largeCanvasPixels + 1)
		if ok {
			t.Fatal("expected acquireLargeCanvas to return false when canceled")
		}
		if time.Since(start) > time.Second {
			t.Fatalf("expected acquireLargeCanvas to unblock promptly")
		}
	})
}

func TestCleanupStaleTempFilesSweepsStoreImportAndLegacyTempDir(t *testing.T) {
	storeDir := t.TempDir()
	fakeTmpDir := t.TempDir()
	origTempDir := osTempDirFn
	osTempDirFn = func() string { return fakeTmpDir }
	t.Cleanup(func() { osTempDirFn = origTempDir })

	store := NewStore(storeDir)
	staleStoreDB := filepath.Join(storeDir, ".mgnote-import-stale.sqlite")
	freshStoreDB := filepath.Join(storeDir, ".mgnote-import-fresh.sqlite")
	staleLegacyDB := filepath.Join(fakeTmpDir, "mgnote-import-legacy-stale.sqlite")
	freshLegacyDB := filepath.Join(fakeTmpDir, "mgnote-import-legacy-fresh.sqlite")
	unrelatedTmp := filepath.Join(fakeTmpDir, "other-app.sqlite")

	for _, p := range []string{staleStoreDB, freshStoreDB, staleLegacyDB, freshLegacyDB, unrelatedTmp} {
		if err := os.WriteFile(p, []byte("tmp"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	staleTime := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{staleStoreDB, staleLegacyDB, unrelatedTmp} {
		if err := os.Chtimes(p, staleTime, staleTime); err != nil {
			t.Fatal(err)
		}
	}

	store.CleanupStaleTempFiles(time.Hour)

	for _, removed := range []string{staleStoreDB, staleLegacyDB} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected stale temp %s removed, err=%v", removed, err)
		}
	}
	for _, kept := range []string{freshStoreDB, freshLegacyDB, unrelatedTmp} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s preserved, err=%v", kept, err)
		}
	}
}

func TestImportFileOrphanPDFCleanupOnReadOrWriteShardFailure(t *testing.T) {
	origSpace := availableSpaceFn
	availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
	t.Cleanup(func() { availableSpaceFn = origSpace })

	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "book.marginnotes")
	createTestMarginDB(t, dbPath, "topic-orphan", "孤儿测试", []struct{ id, title, body, parent, links string }{
		{id: "n1", title: "标题", body: "正文"},
	}, nil)
	dbBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	newPDF := []byte("%PDF-1.7\n% new package pdf\n%%EOF\n")
	newPDFID := fmt.Sprintf("%x", sha256.Sum256(newPDF))
	pkgPath := filepath.Join(tmp, "pkg.marginpkg")
	if err := os.WriteFile(pkgPath, buildTestMarginPkg(t, dbBytes, "attached.pdf", newPDF), 0600); err != nil {
		t.Fatal(err)
	}

	existingPDF := []byte("%PDF-1.7\n% existing library pdf\n%%EOF\n")
	existingPDFPath := filepath.Join(tmp, "existing.pdf")
	if err := os.WriteFile(existingPDFPath, existingPDF, 0600); err != nil {
		t.Fatal(err)
	}
	existingPDFID := fmt.Sprintf("%x", sha256.Sum256(existingPDF))

	concurrentCommittedPDF := []byte("%PDF-1.7\n% concurrent committed pdf\n%%EOF\n")
	concurrentCommittedPDFPath := filepath.Join(tmp, "concurrent-committed.pdf")
	if err := os.WriteFile(concurrentCommittedPDFPath, concurrentCommittedPDF, 0600); err != nil {
		t.Fatal(err)
	}
	concurrentCommittedPDFID := fmt.Sprintf("%x", sha256.Sum256(concurrentCommittedPDF))

	concurrentInFlightPDF := []byte("%PDF-1.7\n% concurrent in-flight pdf\n%%EOF\n")
	concurrentInFlightPDFID := fmt.Sprintf("%x", sha256.Sum256(concurrentInFlightPDF))

	t.Run("writeAllShards failure removes newly written PDF and preserves concurrent PDF", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX directory permission test")
		}
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(existingPDFPath); err != nil {
			t.Fatal(err)
		}
		if _, _, created, err := store.saveDocument(context.Background(), bytes.NewReader(concurrentInFlightPDF), "Concurrent", int64(len(concurrentInFlightPDF)), nil); err != nil || !created {
			t.Fatalf("expected concurrent in-flight PDF saved, created=%v err=%v", created, err)
		}
		if err := os.Chmod(store.booksDir(), 0500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(store.booksDir(), 0700) })

		if _, err := store.Import(pkgPath); err == nil {
			t.Fatal("expected writeAllShards to fail on read-only books dir")
		}
		if _, err := os.Stat(store.DocumentPath(newPDFID)); !os.IsNotExist(err) {
			t.Fatalf("expected newly extracted unreferenced PDF %s removed after writeAllShards failure, stat err=%v", newPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(existingPDFID)); err != nil {
			t.Fatalf("expected existing referenced PDF %s preserved, err=%v", existingPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(concurrentInFlightPDFID)); err != nil {
			t.Fatalf("expected concurrent in-flight PDF %s preserved, err=%v", concurrentInFlightPDFID, err)
		}
	})

	t.Run("read failure after importPackagePDFs removes newly written PDF and preserves concurrent PDFs", func(t *testing.T) {
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(existingPDFPath); err != nil {
			t.Fatal(err)
		}
		injected := false
		_, err := store.ImportWithOptions(pkgPath, ImportOptions{
			OnProgress: func(p ImportProgress) {
				if !injected && p.Stage == ImportStageImportPDF && p.Done > 0 {
					injected = true
					// Simulate another import committing a new PDF and another writing an
					// in-flight PDF before index.json becomes corrupted mid-import.
					if _, impErr := store.Import(concurrentCommittedPDFPath); impErr != nil {
						t.Errorf("concurrent import failed: %v", impErr)
					}
					if _, _, _, saveErr := store.saveDocument(context.Background(), bytes.NewReader(concurrentInFlightPDF), "ConcurrentInFlight", int64(len(concurrentInFlightPDF)), nil); saveErr != nil {
						t.Errorf("concurrent in-flight saveDocument failed: %v", saveErr)
					}
					_ = os.WriteFile(store.indexPath(), []byte("{corrupt json"), 0600)
				}
			},
		})
		if err == nil {
			t.Fatal("expected import to fail when readIndexAndLibraryLocked encounters corrupt index.json")
		}
		if _, err := os.Stat(store.DocumentPath(newPDFID)); !os.IsNotExist(err) {
			t.Fatalf("expected newly extracted unreferenced PDF %s removed after read failure, stat err=%v", newPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(existingPDFID)); err != nil {
			t.Fatalf("expected existing referenced PDF %s preserved, err=%v", existingPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(concurrentCommittedPDFID)); err != nil {
			t.Fatalf("expected concurrently committed PDF %s preserved, err=%v", concurrentCommittedPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(concurrentInFlightPDFID)); err != nil {
			t.Fatalf("expected concurrent in-flight PDF %s preserved, err=%v", concurrentInFlightPDFID, err)
		}
	})

	t.Run("partial importPackagePDFs failure cleans up only newly created PDF and preserves concurrent PDF", func(t *testing.T) {
		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(existingPDFPath); err != nil {
			t.Fatal(err)
		}
		if _, _, created, err := store.saveDocument(context.Background(), bytes.NewReader(concurrentInFlightPDF), "Concurrent", int64(len(concurrentInFlightPDF)), nil); err != nil || !created {
			t.Fatalf("expected concurrent in-flight PDF saved, created=%v err=%v", created, err)
		}

		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "notes.marginnotes", Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(dbBytes); err != nil {
			t.Fatal(err)
		}
		w1, err := zw.CreateHeader(&zip.FileHeader{Name: "01-valid.pdf", Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w1.Write(newPDF); err != nil {
			t.Fatal(err)
		}
		w2, err := zw.CreateHeader(&zip.FileHeader{Name: "02-corrupt.pdf", Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w2.Write([]byte("not a valid pdf payload")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		partialPkgPath := filepath.Join(tmp, "partial.marginpkg")
		if err := os.WriteFile(partialPkgPath, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}

		if _, err := store.Import(partialPkgPath); err == nil {
			t.Fatal("expected importPackagePDFs to fail on corrupt second PDF")
		}
		if _, err := os.Stat(store.DocumentPath(newPDFID)); !os.IsNotExist(err) {
			t.Fatalf("expected first newly created PDF %s cleaned up after second PDF failed, stat err=%v", newPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(existingPDFID)); err != nil {
			t.Fatalf("expected existing referenced PDF %s preserved, err=%v", existingPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(concurrentInFlightPDFID)); err != nil {
			t.Fatalf("expected concurrent in-flight PDF %s preserved, err=%v", concurrentInFlightPDFID, err)
		}
	})
}

func TestImportCommitBoundaryCancellationCleansUpWithoutPersisting(t *testing.T) {
	origSpace := availableSpaceFn
	availableSpaceFn = func(string) (int64, error) { return 1 << 30, nil }
	t.Cleanup(func() { availableSpaceFn = origSpace })

	tmp := t.TempDir()
	existingPDF := []byte("%PDF-1.7\n% existing book pdf\n%%EOF\n")
	existingPDFPath := filepath.Join(tmp, "existing.pdf")
	if err := os.WriteFile(existingPDFPath, existingPDF, 0600); err != nil {
		t.Fatal(err)
	}
	existingPDFID := fmt.Sprintf("%x", sha256.Sum256(existingPDF))

	t.Run("Store.importFile canceled before s.mu.Lock leaves index, books, media, and documents unchanged", func(t *testing.T) {
		dbPath := filepath.Join(tmp, "cancel-commit.marginnotes")
		createTestMarginDB(t, dbPath, "topic-cancel-commit", "取消提交测试", []struct{ id, title, body, parent, links string }{
			{id: "n1", title: "标题", body: "正文"},
		}, makePNG(t, 8, 8, 1))
		dbBytes, err := os.ReadFile(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		newPDF := []byte("%PDF-1.7\n% cancel importFile package pdf\n%%EOF\n")
		newPDFID := fmt.Sprintf("%x", sha256.Sum256(newPDF))
		pkgPath := filepath.Join(tmp, "cancel-commit.marginpkg")
		if err := os.WriteFile(pkgPath, buildTestMarginPkg(t, dbBytes, "attached.pdf", newPDF), 0600); err != nil {
			t.Fatal(err)
		}

		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(existingPDFPath); err != nil {
			t.Fatal(err)
		}
		indexBefore, err := os.ReadFile(store.indexPath())
		if err != nil {
			t.Fatal(err)
		}
		booksBefore, err := os.ReadDir(store.booksDir())
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		// Hold store.mu while readMarginNoteWithCtx and importPackagePDFs finish
		// so Store.importFile deterministically blocks right before commit.
		store.mu.Lock()
		done := make(chan error, 1)
		go func() {
			_, impErr := store.ImportWithOptions(pkgPath, ImportOptions{Ctx: ctx})
			done <- impErr
		}()

		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, statErr := os.Stat(store.DocumentPath(newPDFID)); statErr == nil {
				break
			}
			if time.Now().After(deadline) {
				store.mu.Unlock()
				t.Fatal("timed out waiting for importPackagePDFs to stage PDF before s.mu.Lock")
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		store.mu.Unlock()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from Store.importFile, got: %v", err)
		}
		indexAfter, err := os.ReadFile(store.indexPath())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(indexBefore, indexAfter) {
			t.Fatalf("expected index.json unchanged after canceled importFile")
		}
		booksAfter, err := os.ReadDir(store.booksDir())
		if err != nil {
			t.Fatal(err)
		}
		if len(booksAfter) != len(booksBefore) {
			t.Fatalf("expected books/ count %d unchanged, got %d", len(booksBefore), len(booksAfter))
		}
		if _, err := os.Stat(store.DocumentPath(newPDFID)); !os.IsNotExist(err) {
			t.Fatalf("expected newly created package PDF %s removed, stat err=%v", newPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(existingPDFID)); err != nil {
			t.Fatalf("expected existing PDF %s preserved, err=%v", existingPDFID, err)
		}
		if store.isInFlightDocument(newPDFID) {
			t.Fatalf("expected in-flight document lock released for %s", newPDFID)
		}
		mediaEntries, err := os.ReadDir(store.mediaDir())
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if len(mediaEntries) != 0 {
			t.Fatalf("expected staged media cleaned up, found %d entries in media/", len(mediaEntries))
		}
	})

	t.Run("Store.importPDF canceled before s.mu.Lock removes newly created PDF and preserves store", func(t *testing.T) {
		newPDF := []byte("%PDF-1.7\n% cancel importPDF standalone\n%%EOF\n")
		newPDFID := fmt.Sprintf("%x", sha256.Sum256(newPDF))
		newPDFPath := filepath.Join(tmp, "cancel-standalone.pdf")
		if err := os.WriteFile(newPDFPath, newPDF, 0600); err != nil {
			t.Fatal(err)
		}

		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(existingPDFPath); err != nil {
			t.Fatal(err)
		}
		indexBefore, err := os.ReadFile(store.indexPath())
		if err != nil {
			t.Fatal(err)
		}
		booksBefore, err := os.ReadDir(store.booksDir())
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		store.mu.Lock()
		done := make(chan error, 1)
		go func() {
			_, impErr := store.ImportWithOptions(newPDFPath, ImportOptions{Ctx: ctx})
			done <- impErr
		}()

		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, statErr := os.Stat(store.DocumentPath(newPDFID)); statErr == nil {
				break
			}
			if time.Now().After(deadline) {
				store.mu.Unlock()
				t.Fatal("timed out waiting for saveDocumentFromPath to stage PDF before s.mu.Lock")
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		store.mu.Unlock()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from Store.importPDF, got: %v", err)
		}
		if _, err := os.Stat(store.DocumentPath(newPDFID)); !os.IsNotExist(err) {
			t.Fatalf("expected newly created PDF %s removed, stat err=%v", newPDFID, err)
		}
		if _, err := os.Stat(store.DocumentPath(existingPDFID)); err != nil {
			t.Fatalf("expected existing PDF %s preserved, err=%v", existingPDFID, err)
		}
		if store.isInFlightDocument(newPDFID) {
			t.Fatalf("expected in-flight document lock released for %s", newPDFID)
		}
		indexAfter, err := os.ReadFile(store.indexPath())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(indexBefore, indexAfter) {
			t.Fatalf("expected index.json unchanged after canceled importPDF")
		}
		booksAfter, err := os.ReadDir(store.booksDir())
		if err != nil {
			t.Fatal(err)
		}
		if len(booksAfter) != len(booksBefore) {
			t.Fatalf("expected books/ count %d unchanged, got %d", len(booksBefore), len(booksAfter))
		}
	})

	t.Run("saveDocument and saveDocumentFromPath abort before renaming into documents/ when ctx is canceled", func(t *testing.T) {
		pdfPayload := []byte("%PDF-1.7\n% pre-rename cancel test\n%%EOF\n")
		docID := fmt.Sprintf("%x", sha256.Sum256(pdfPayload))

		store := NewStore(filepath.Join(t.TempDir(), "store"))
		ctx, cancel := context.WithCancel(context.Background())
		_, _, created, err := store.saveDocument(ctx, bytes.NewReader(pdfPayload), "PreRename", int64(len(pdfPayload)), func(done, total int64) {
			if done >= total {
				cancel()
			}
		})
		if !errors.Is(err, context.Canceled) || created {
			t.Fatalf("expected saveDocument context.Canceled with created=false, got created=%v err=%v", created, err)
		}
		if _, statErr := os.Stat(store.DocumentPath(docID)); !os.IsNotExist(statErr) {
			t.Fatalf("expected saveDocument not to rename PDF into documents/, stat err=%v", statErr)
		}
		if store.isInFlightDocument(docID) {
			t.Fatalf("expected no leaked in-flight lock for %s", docID)
		}
		entries, _ := os.ReadDir(filepath.Join(store.dir, "documents"))
		if len(entries) != 0 {
			t.Fatalf("expected no temp or pdf files in documents/, found %d", len(entries))
		}

		// Also verify saveDocumentFromPath with canMove=true does not move source into documents/.
		srcPath := filepath.Join(t.TempDir(), "movable.pdf")
		if err := os.WriteFile(srcPath, pdfPayload, 0600); err != nil {
			t.Fatal(err)
		}
		ctx2, cancel2 := context.WithCancel(context.Background())
		_, _, created2, err2 := store.saveDocumentFromPath(ctx2, srcPath, "Movable", true, func(done, total int64) {
			if done >= total {
				cancel2()
			}
		})
		if !errors.Is(err2, context.Canceled) || created2 {
			t.Fatalf("expected saveDocumentFromPath context.Canceled with created=false, got created=%v err=%v", created2, err2)
		}
		if _, statErr := os.Stat(store.DocumentPath(docID)); !os.IsNotExist(statErr) {
			t.Fatalf("expected saveDocumentFromPath not to rename PDF into documents/, stat err=%v", statErr)
		}
		if _, statErr := os.Stat(srcPath); statErr != nil {
			t.Fatalf("expected source PDF preserved when canceled before rename, stat err=%v", statErr)
		}
		if store.isInFlightDocument(docID) {
			t.Fatalf("expected no leaked in-flight lock for %s", docID)
		}
	})

	t.Run("Store.importFile cancel preserves live-shard referenced media and cleans unreferenced new media", func(t *testing.T) {
		sharedImg := makePNG(t, 12, 12, 71)
		newOnlyImg := makePNG(t, 14, 14, 72)
		sharedImgName := fmt.Sprintf("%x.png", sha256.Sum256(sharedImg))
		newOnlyImgName := fmt.Sprintf("%x.png", sha256.Sum256(newOnlyImg))

		seedDBPath := filepath.Join(tmp, "seed-live-media.marginnotes")
		createTestMultiTopicMediaMarginDB(t, seedDBPath, []testTopicMediaSpec{
			{topicID: "topic-live-media", topicTitle: "Live Book", noteTitle: "Live Note", image: sharedImg},
		})
		cancelDBPath := filepath.Join(tmp, "cancel-live-media.marginnotes")
		createTestMultiTopicMediaMarginDB(t, cancelDBPath, []testTopicMediaSpec{
			{topicID: "topic-live-media", topicTitle: "Live Book", noteTitle: "Live Note", image: sharedImg},
			{topicID: "topic-new-media", topicTitle: "New Book", noteTitle: "New Note", image: newOnlyImg},
		})

		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(seedDBPath); err != nil {
			t.Fatalf("seed import failed: %v", err)
		}
		// Remove sharedImg from media/ so the subsequent import's sink marks it
		// as newly created while the live shard on disk still references it.
		if err := os.Remove(store.MediaPath(sharedImgName)); err != nil {
			t.Fatalf("remove seeded media failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		store.mu.Lock()
		done := make(chan error, 1)
		go func() {
			_, impErr := store.ImportWithOptions(cancelDBPath, ImportOptions{Ctx: ctx})
			done <- impErr
		}()

		deadline := time.Now().Add(5 * time.Second)
		for {
			_, errShared := os.Stat(store.MediaPath(sharedImgName))
			_, errNew := os.Stat(store.MediaPath(newOnlyImgName))
			if errShared == nil && errNew == nil {
				break
			}
			if time.Now().After(deadline) {
				store.mu.Unlock()
				t.Fatal("timed out waiting for media sink to stage shared and new media before s.mu.Lock")
			}
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		store.mu.Unlock()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from Store.importFile, got: %v", err)
		}
		if _, err := os.Stat(store.MediaPath(sharedImgName)); err != nil {
			t.Fatalf("expected live-shard referenced media %s preserved on cancel, err=%v", sharedImgName, err)
		}
		if _, err := os.Stat(store.MediaPath(newOnlyImgName)); !os.IsNotExist(err) {
			t.Fatalf("expected unreferenced new media %s removed on cancel, stat err=%v", newOnlyImgName, err)
		}
		if store.isInFlightMedia(sharedImgName) || store.isInFlightMedia(newOnlyImgName) {
			t.Fatalf("expected in-flight media locks released after cancel")
		}
	})

	t.Run("Store.importFile cancel fails closed when reading live shards fails", func(t *testing.T) {
		sharedImg := makePNG(t, 12, 12, 81)
		newOnlyImg := makePNG(t, 14, 14, 82)
		sharedImgName := fmt.Sprintf("%x.png", sha256.Sum256(sharedImg))
		newOnlyImgName := fmt.Sprintf("%x.png", sha256.Sum256(newOnlyImg))

		seedDBPath := filepath.Join(tmp, "seed-failclosed-media.marginnotes")
		createTestMultiTopicMediaMarginDB(t, seedDBPath, []testTopicMediaSpec{
			{topicID: "topic-fc-live", topicTitle: "Live Book", noteTitle: "Live Note", image: sharedImg},
		})
		cancelDBPath := filepath.Join(tmp, "cancel-failclosed-media.marginnotes")
		createTestMultiTopicMediaMarginDB(t, cancelDBPath, []testTopicMediaSpec{
			{topicID: "topic-fc-live", topicTitle: "Live Book", noteTitle: "Live Note", image: sharedImg},
			{topicID: "topic-fc-new", topicTitle: "New Book", noteTitle: "New Note", image: newOnlyImg},
		})

		store := NewStore(filepath.Join(t.TempDir(), "store"))
		if _, err := store.Import(seedDBPath); err != nil {
			t.Fatalf("seed import failed: %v", err)
		}
		if err := os.Remove(store.MediaPath(sharedImgName)); err != nil {
			t.Fatalf("remove seeded media failed: %v", err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		store.mu.Lock()
		done := make(chan error, 1)
		go func() {
			_, impErr := store.ImportWithOptions(cancelDBPath, ImportOptions{Ctx: ctx})
			done <- impErr
		}()

		deadline := time.Now().Add(5 * time.Second)
		for {
			_, errShared := os.Stat(store.MediaPath(sharedImgName))
			_, errNew := os.Stat(store.MediaPath(newOnlyImgName))
			if errShared == nil && errNew == nil {
				break
			}
			if time.Now().After(deadline) {
				store.mu.Unlock()
				t.Fatal("timed out waiting for media sink to stage media before s.mu.Lock")
			}
			time.Sleep(5 * time.Millisecond)
		}
		// Corrupt index.json so live shard reading fails during cancel cleanup.
		if err := os.WriteFile(store.indexPath(), []byte("{corrupt json"), 0600); err != nil {
			store.mu.Unlock()
			t.Fatal(err)
		}
		cancel()
		store.mu.Unlock()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled from Store.importFile, got: %v", err)
		}
		if _, err := os.Stat(store.MediaPath(sharedImgName)); err != nil {
			t.Fatalf("expected fail-closed cancel to preserve %s, err=%v", sharedImgName, err)
		}
		if _, err := os.Stat(store.MediaPath(newOnlyImgName)); err != nil {
			t.Fatalf("expected fail-closed cancel to preserve %s, err=%v", newOnlyImgName, err)
		}
		if store.isInFlightMedia(sharedImgName) || store.isInFlightMedia(newOnlyImgName) {
			t.Fatalf("expected in-flight media locks released after fail-closed cancel")
		}
	})
}
