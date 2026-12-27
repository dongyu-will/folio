package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func TestDarwinPDFSlotDaemonReuseCrashRecoveryAndClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock renderer not supported on Windows")
	}
	dir := t.TempDir()
	pidLog := filepath.Join(dir, "pids.log")
	countFile := filepath.Join(dir, "count.txt")
	script := filepath.Join(dir, "mock-pdf")
	src := `#!/bin/sh
if [ "$1" = "--daemon" ]; then
  while IFS= read -r line; do
    n=0
    if [ -f "` + countFile + `" ]; then
      n=$(cat "` + countFile + `")
    fi
    n=$((n + 1))
    echo "$n" > "` + countFile + `"
    echo "$$:$n" >> "` + pidLog + `"
    if [ "$n" -eq 3 ]; then
      exit 1
    fi
    printf '{"count":12,"width":595,"height":842}\n'
  done
  exit 0
fi
echo "oneshot:$$" >> "` + pidLog + `"
printf '{"count":12,"width":595,"height":842}\n'
`
	if err := os.WriteFile(script, []byte(src), 0700); err != nil {
		t.Fatal(err)
	}

	slot := &darwinPDFSlot{idleTTL: time.Minute}
	defer slot.close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Request 1 & 2 reuse the same daemon PID.
	for i := range 2 {
		res, err := slot.render(ctx, script, "/tmp/doc.pdf", i, 1200, "/tmp/out.png")
		if err != nil || res.Count != 12 {
			t.Fatalf("request %d failed: res=%+v err=%v", i+1, res, err)
		}
	}
	// Request 3 triggers simulated daemon crash on request #3; slot transparently restarts & retries (#4).
	res, err := slot.render(ctx, script, "/tmp/doc.pdf", 2, 1200, "/tmp/out.png")
	if err != nil || res.Count != 12 {
		t.Fatalf("crash recovery failed: res=%+v err=%v", res, err)
	}

	slot.close()

	data, err := os.ReadFile(pidLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 daemon invocations (including 1 crash+retry), got %v", lines)
	}
	pid1, _, _ := strings.Cut(lines[0], ":")
	pid2, _, _ := strings.Cut(lines[1], ":")
	pid3, _, _ := strings.Cut(lines[2], ":")
	pid4, _, _ := strings.Cut(lines[3], ":")
	if pid1 != pid2 || pid1 != pid3 {
		t.Fatalf("expected requests 1..3 to share daemon PID, got %v", lines)
	}
	if pid4 == pid1 || strings.HasPrefix(lines[3], "oneshot:") {
		t.Fatalf("expected request 4 to restart daemon with new PID, got %v", lines)
	}
}

func TestPDFDaemonSlotSearchAndError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock daemon not supported on Windows")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "mock-search-pdf")
	src := `#!/bin/sh
if [ "$1" = "--daemon" ]; then
  while IFS= read -r line; do
    case "$line" in
      *bad-query*)
        printf '{"error":"索引损坏"}\n'
        ;;
      *)
        printf '{"count":8,"hits":[{"page":2,"snippet":"Euler identity"}]}\n'
        ;;
    esac
  done
fi
`
	if err := os.WriteFile(script, []byte(src), 0700); err != nil {
		t.Fatal(err)
	}

	slot := &pdfDaemonSlot{idleTTL: time.Minute}
	defer slot.close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	hits, err := slot.search(ctx, script, "/tmp/doc.pdf", "euler", 50)
	if err != nil {
		t.Fatalf("search failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Page != 2 || hits[0].Snippet != "Euler identity" {
		t.Fatalf("unexpected search hits: %+v", hits)
	}

	if _, err := slot.search(ctx, script, "/tmp/doc.pdf", "bad-query", 50); err == nil || !strings.Contains(err.Error(), "索引损坏") {
		t.Fatalf("expected error from daemon search, got %v", err)
	}
}

func TestWindowsPDFCLIParsing(t *testing.T) {
	count, w, h := parsePDFInfoOutput("Title: Notes\nPages:          42\nPage size:      595.28 x 841.89 pts (A4)\n")
	if count != 42 || w < 595 || h < 841 {
		t.Fatalf("unexpected pdfinfo parse: count=%d w=%g h=%g", count, w, h)
	}

	mCount, mw, mh := parseMutoolInfoOutput("Pages: 18\nMediaBox [ 0 0 612 792 ]\n")
	if mCount != 18 || mw != 612 || mh != 792 {
		t.Fatalf("unexpected mutool parse: count=%d w=%g h=%g", mCount, mw, mh)
	}
}

func TestPDFSearchSlotIsolationAndCancellation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock daemon not supported on Windows")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "mock-iso-pdf")
	src := `#!/bin/sh
if [ "$1" = "--daemon" ]; then
  while IFS= read -r line; do
    case "$line" in
      *slow-search*)
        sleep 0.45
        printf '{"count":10,"hits":[{"page":1,"snippet":"slow"}]}\n'
        ;;
      *\"action\":\"search\"*)
        printf '{"count":10,"hits":[{"page":3,"snippet":"fast"}]}\n'
        ;;
      *)
        printf '{"count":10,"width":595,"height":842}\n'
        ;;
    esac
  done
fi
`
	if err := os.WriteFile(script, []byte(src), 0700); err != nil {
		t.Fatal(err)
	}

	searchSlot := &pdfDaemonSlot{idleTTL: time.Minute}
	pool := newPDFDaemonPool(pdfBackgroundPoolSize, time.Minute)
	defer searchSlot.close()
	defer pool.close()

	// Warm daemons so macOS script spawn overhead does not skew concurrency timings.
	if _, err := searchSlot.search(context.Background(), script, "/tmp/doc.pdf", "warm", 50); err != nil {
		t.Fatalf("search daemon warmup failed: %v", err)
	}
	if _, err := pool.render(context.Background(), script, "/tmp/doc.pdf", 0, 160, "/tmp/out.png"); err != nil {
		t.Fatalf("pool daemon warmup failed: %v", err)
	}

	// 1. Slow search on searchSlot must not block background pool renders.
	searchStarted := make(chan struct{})
	searchDone := make(chan error, 1)
	go func() {
		close(searchStarted)
		_, err := searchSlot.search(context.Background(), script, "/tmp/doc.pdf", "slow-search", 50)
		searchDone <- err
	}()
	<-searchStarted
	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	if res, err := pool.render(context.Background(), script, "/tmp/doc.pdf", 0, 160, "/tmp/out.png"); err != nil || res.Count != 10 {
		t.Fatalf("background render failed during search: res=%+v err=%v", res, err)
	}
	if elapsed := time.Since(start); elapsed >= 250*time.Millisecond {
		t.Fatalf("expected render to finish without waiting for 450ms search, took %v", elapsed)
	}
	if err := <-searchDone; err != nil {
		t.Fatalf("slow search failed: %v", err)
	}

	// 2. Cancelling search context returns promptly and allows an immediate follow-up search.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelStart := time.Now()
	errCh := make(chan error, 1)
	go func() {
		_, err := searchSlot.search(cancelCtx, script, "/tmp/doc.pdf", "slow-search", 50)
		errCh <- err
	}()
	time.Sleep(40 * time.Millisecond)
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("expected canceled search to return error")
	}
	if elapsed := time.Since(cancelStart); elapsed >= 250*time.Millisecond {
		t.Fatalf("expected canceled search to unblock quickly, took %v", elapsed)
	}
	hits, err := searchSlot.search(context.Background(), script, "/tmp/doc.pdf", "fast", 50)
	if err != nil || len(hits) != 1 || hits[0].Snippet != "fast" {
		t.Fatalf("expected follow-up search to succeed after cancel, hits=%+v err=%v", hits, err)
	}

	// 3. Verify all workspace lifecycle hooks cancel the active search context.
	dataDir := t.TempDir()
	store := notebook.NewStore(dataDir)
	docID := strings.Repeat("a", 64)
	if err := os.MkdirAll(filepath.Join(dataDir, "documents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "documents", docID+".pdf"), []byte("%PDF-1.4\n"), 0600); err != nil {
		t.Fatal(err)
	}

	newSearchApp := func(t *testing.T, hookName string) (*workspace, <-chan struct{}, chan func()) {
		t.Helper()
		app := &workspace{store: store}
		book := notebook.Book{
			ID:        "b-" + hookName,
			Title:     "搜索取消",
			Documents: []notebook.Document{{ID: docID, Title: "sample.pdf", LastPage: 1}},
			Roots:     []string{"n1"},
			Notes:     []notebook.Note{{ID: "n1", Title: "笔记"}},
		}
		app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
		posted := make(chan func(), 8)
		app.postUI = func(fn func()) { posted <- fn }
		canceled := make(chan struct{})
		started := make(chan struct{})
		app.searchPDFFn = func(ctx context.Context, _, _ string, _ int) ([]pdfSearchHit, bool, error) {
			close(started)
			<-ctx.Done()
			close(canceled)
			return nil, false, ctx.Err()
		}
		app.pdf.searchOpen = true
		app.pdf.searchQuery = "first"
		app.startPDFSearch()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatalf("%s: search goroutine did not start", hookName)
		}
		return app, canceled, posted
	}

	hooks := []struct {
		name string
		run  func(*workspace)
	}{
		{"startPDFSearch", func(a *workspace) {
			a.searchPDFFn = func(context.Context, string, string, int) ([]pdfSearchHit, bool, error) {
				return nil, false, nil
			}
			a.pdf.searchQuery = "second"
			a.startPDFSearch()
		}},
		{"clearPDFSearch", func(a *workspace) { a.clearPDFSearch() }},
		{"togglePDFSearch", func(a *workspace) { a.togglePDFSearch() }},
		{"resetPDF", func(a *workspace) { a.resetPDF(nil) }},
		{"releaseMemoryCaches", func(a *workspace) { a.releaseMemoryCaches() }},
	}
	for _, h := range hooks {
		app, canceled, posted := newSearchApp(t, h.name)
		h.run(app)
		select {
		case <-canceled:
		case <-time.After(time.Second):
			t.Fatalf("hook %s did not cancel active search context", h.name)
		}
		// Drain posted callbacks cleanly.
		for {
			select {
			case fn := <-posted:
				fn()
			default:
				goto drained
			}
		}
	drained:
	}

	// 4. Verify stale pre-reset search callback cannot overwrite a post-reset search on the same docID.
	app, canceled, posted := newSearchApp(t, "stale-reset")
	oldSeq := app.pdf.searchSeq
	app.resetPDF([]notebook.Document{{ID: docID, Title: "sample.pdf", LastPage: 1}})
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("resetPDF did not cancel active search context")
	}
	newStarted := make(chan struct{})
	newRelease := make(chan struct{})
	app.searchPDFFn = func(ctx context.Context, _, _ string, _ int) ([]pdfSearchHit, bool, error) {
		close(newStarted)
		<-newRelease
		return []pdfSearchHit{{Page: 1, Snippet: "fresh"}}, false, nil
	}
	app.pdf.searchOpen = true
	app.pdf.searchQuery = "second"
	app.startPDFSearch()
	<-newStarted
	if app.pdf.searchSeq <= oldSeq {
		t.Fatalf("expected searchSeq to increase monotonically across resetPDF: old=%d new=%d", oldSeq, app.pdf.searchSeq)
	}
	// Drain old search callback first; it must not clear searchCancel or overwrite busy state.
	oldCB := <-posted
	oldCB()
	if !app.pdf.searchBusy || app.pdf.searchCancel == nil || app.pdf.searchErr != "" {
		t.Fatalf("stale pre-reset callback clobbered new search: busy=%v cancelNil=%v err=%q",
			app.pdf.searchBusy, app.pdf.searchCancel == nil, app.pdf.searchErr)
	}
	close(newRelease)
	newCB := <-posted
	newCB()
	if app.pdf.searchBusy || len(app.pdf.searchHits) != 1 || app.pdf.searchHits[0].Snippet != "fresh" {
		t.Fatalf("expected fresh post-reset search result, busy=%v hits=%+v", app.pdf.searchBusy, app.pdf.searchHits)
	}
}

func TestPDFBackgroundPoolAndControllerParallelThumbnails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock daemon not supported on Windows")
	}
	// 1. Verify pdfDaemonPool runs 3 mock daemon renders concurrently across distinct PIDs.
	dir := t.TempDir()
	pidLog := filepath.Join(dir, "pool-pids.log")
	script := filepath.Join(dir, "mock-pool-pdf")
	src := `#!/bin/sh
if [ "$1" = "--daemon" ]; then
  while IFS= read -r line; do
    echo "$$" >> "` + pidLog + `"
    case "$line" in
      *\"page\":99*)
        printf '{"count":12,"width":595,"height":842}\n'
        ;;
      *)
        sleep 0.15
        printf '{"count":12,"width":595,"height":842}\n'
        ;;
    esac
  done
fi
`
	if err := os.WriteFile(script, []byte(src), 0700); err != nil {
		t.Fatal(err)
	}
	pool := newPDFDaemonPool(pdfBackgroundPoolSize, time.Minute)
	defer pool.close()

	// Pre-warm all 3 pool slots so macOS shell spawn latency is excluded from timing.
	for _, slot := range pool.slots {
		if _, err := slot.render(context.Background(), script, "/tmp/doc.pdf", 99, 160, "/tmp/out.png"); err != nil {
			t.Fatalf("pool warmup failed: %v", err)
		}
	}

	start := time.Now()
	var wg sync.WaitGroup
	wg.Add(3)
	for i := range 3 {
		go func() {
			defer wg.Done()
			if _, err := pool.render(context.Background(), script, "/tmp/doc.pdf", i, 160, "/tmp/out.png"); err != nil {
				t.Errorf("pool render %d failed: %v", i, err)
			}
		}()
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed >= 340*time.Millisecond {
		t.Fatalf("expected 3 x 150ms pool renders to run concurrently, took %v", elapsed)
	}
	pidBytes, err := os.ReadFile(pidLog)
	if err != nil {
		t.Fatal(err)
	}
	uniq := make(map[string]bool)
	for pid := range strings.SplitSeq(strings.TrimSpace(string(pidBytes)), "\n") {
		if pid != "" {
			uniq[pid] = true
		}
	}
	if len(uniq) < 2 {
		t.Fatalf("expected multiple daemon worker PIDs in pool, got %v", uniq)
	}

	// 2. Deterministic controller test: 2 non-upgrade slots + 1 reserved pdfUpgrade slot.
	dataDir := t.TempDir()
	store := notebook.NewStore(dataDir)
	docID := strings.Repeat("b", 64)
	if err := os.MkdirAll(filepath.Join(dataDir, "documents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "documents", docID+".pdf"), []byte("%PDF-1.4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	doc := notebook.Document{ID: docID, Title: "pool.pdf", LastPage: 1}
	app := &workspace{store: store}
	book := notebook.Book{
		ID:        "b-pool",
		Title:     "并发缩略图",
		Documents: []notebook.Document{{ID: doc.ID, Title: "pool.pdf", LastPage: 1}},
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "笔记"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	posted := make(chan func(), 16)
	app.postUI = func(fn func()) { posted <- fn }

	startedCh := make(chan int, 8)
	release := make(chan struct{})
	app.renderPDFFn = func(_ context.Context, _ string, page, side int, _ bool) (renderedPDFPage, error) {
		startedCh <- page
		<-release
		return renderedPDFPage{
			light:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 20))),
			count:  30,
			side:   side,
			aspect: 1.25,
		}, nil
	}

	for page := range 4 {
		if err := app.loadPDFPage(pageRef{doc.ID, page}, pdfThumbnail, false, 160); err != nil {
			t.Fatal(err)
		}
	}
	if len(app.pdf.background) != pdfBackgroundPoolSize-1 {
		t.Fatalf("expected %d non-upgrade background slots claimed, got %d", pdfBackgroundPoolSize-1, len(app.pdf.background))
	}
	for i := range pdfBackgroundPoolSize - 1 {
		select {
		case <-startedCh:
		case <-time.After(time.Second):
			t.Fatalf("expected thumbnail %d to start concurrently", i)
		}
	}
	// Reserved 3rd slot must accept pdfUpgrade immediately while thumbnails are blocked.
	if err := app.loadPDFPage(pageRef{doc.ID, 10}, pdfUpgrade, false, 1600); err != nil {
		t.Fatal(err)
	}
	select {
	case page := <-startedCh:
		if page != 10 {
			t.Fatalf("expected reserved slot to start upgrade page 10, got %d", page)
		}
	case <-time.After(time.Second):
		t.Fatal("expected pdfUpgrade to start immediately in reserved background slot")
	}
	// A 4th job must wait while all 3 slots are occupied.
	if err := app.loadPDFPage(pageRef{doc.ID, 11}, pdfUpgrade, false, 1600); err != nil {
		t.Fatal(err)
	}
	if len(app.pdf.background) != pdfBackgroundPoolSize {
		t.Fatalf("expected background map capped at %d, got %d", pdfBackgroundPoolSize, len(app.pdf.background))
	}
	close(release)
	for i := range 3 {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for render completion callback %d", i)
		}
	}
	if len(app.pdf.background) != 0 {
		t.Fatalf("expected background slots cleared after completion, got %d", len(app.pdf.background))
	}
}

func TestPDFForegroundIndependentFromBackground(t *testing.T) {
	dataDir := t.TempDir()
	store := notebook.NewStore(dataDir)
	docID := strings.Repeat("c", 64)
	if err := os.MkdirAll(filepath.Join(dataDir, "documents"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "documents", docID+".pdf"), []byte("%PDF-1.4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	doc := notebook.Document{ID: docID, Title: "fg-bg.pdf", LastPage: 1}
	app := &workspace{store: store}
	book := notebook.Book{
		ID:        "b-fg-bg",
		Title:     "前后台解耦",
		Documents: []notebook.Document{{ID: doc.ID, Title: "fg-bg.pdf", LastPage: 1}},
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "笔记"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	posted := make(chan func(), 64)
	app.postUI = func(fn func()) { posted <- fn }

	fgStarted := make(chan struct{})
	fgRelease := make(chan struct{})
	var fgCalls atomic.Int32
	var fgCanceled atomic.Bool
	var bgStarted atomic.Int32
	bgDone := make(chan int, 2)
	app.renderPDFFn = func(ctx context.Context, _ string, page, side int, background bool) (renderedPDFPage, error) {
		if !background {
			fgCalls.Add(1)
			close(fgStarted)
			<-fgRelease
			if ctx.Err() != nil {
				fgCanceled.Store(true)
			}
		} else {
			bgStarted.Add(1)
			bgDone <- page
		}
		return renderedPDFPage{
			light:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 20))),
			count:  40,
			side:   side,
			aspect: 1.25,
		}, nil
	}

	if err := app.loadPDFPage(pageRef{doc.ID, 0}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	<-fgStarted
	// Duplicate foreground render for the same page must remain gated without cancelling.
	if err := app.loadPDFPage(pageRef{doc.ID, 0}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	if fgCalls.Load() != 1 {
		t.Fatalf("expected duplicate foreground render to be gated, got %d calls", fgCalls.Load())
	}
	// Background thumbnail and upgrade must start & finish while foreground is blocked.
	if err := app.loadPDFPage(pageRef{doc.ID, 2}, pdfThumbnail, false, 160); err != nil {
		t.Fatal(err)
	}
	if err := app.loadPDFPage(pageRef{doc.ID, 3}, pdfUpgrade, false, 1600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-bgDone:
		case <-time.After(time.Second):
			t.Fatal("background render stalled waiting for foreground render")
		}
	}
	if bgStarted.Load() != 2 {
		t.Fatalf("expected both background renders to start while foreground active, got %d", bgStarted.Load())
	}
	close(fgRelease)
	for range 3 {
		fn := <-posted
		fn()
	}
	if fgCanceled.Load() {
		t.Fatal("duplicate same-page foreground request unexpectedly cancelled active render")
	}

	// Verify eviction limits remain 3 for full pages and 24 for thumbnails.
	app.renderPDFFn = func(_ context.Context, _ string, page, side int, _ bool) (renderedPDFPage, error) {
		return renderedPDFPage{
			light:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 8, 10))),
			count:  40,
			side:   side,
			aspect: 1.25,
		}, nil
	}
	app.pdf.page = 0
	for p := range 5 {
		if err := app.loadPDFPage(pageRef{doc.ID, p}, pdfUpgrade, false, 1024); err != nil {
			t.Fatal(err)
		}
		fn := <-posted
		fn()
	}
	if len(app.pdf.cache) != 3 {
		t.Fatalf("expected full-page cache limit 3, got %d", len(app.pdf.cache))
	}
	for p := range 28 {
		if err := app.loadPDFPage(pageRef{doc.ID, p}, pdfThumbnail, false, 160); err != nil {
			t.Fatal(err)
		}
		fn := <-posted
		fn()
	}
	if len(app.pdf.thumbs) != 24 {
		t.Fatalf("expected thumbnail cache limit 24, got %d", len(app.pdf.thumbs))
	}
}

func TestBitmapReleasePixelsWithPNGAndPDFNight(t *testing.T) {
	if !isSafeReleaseMediaFormat([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0}) {
		t.Fatal("expected PNG signature to be safe for ReleasePixelsWith")
	}
	if !isSafeReleaseMediaFormat([]byte("GIF89a")) {
		t.Fatal("expected GIF signature to be safe for ReleasePixelsWith")
	}
	if isSafeReleaseMediaFormat([]byte{0xFF, 0xD8, 0xFF, 0xE0}) {
		t.Fatal("expected JPEG signature not to use ReleasePixelsWith")
	}

	// 1. PNG thumbnail ReleasePixelsWith draws identical pixels.
	srcImg := image.NewRGBA(image.Rect(0, 0, 180, 120))
	for y := range 120 {
		for x := range 180 {
			srcImg.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y * 2), B: 140, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, srcImg); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(t.TempDir(), "thumb.png")
	if err := os.WriteFile(pngPath, pngBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	thumb, fail, canRelease := decodeMediaBitmapMeta(pngPath, 128)
	if fail != mediaFailNone || !canRelease || thumb == nil {
		t.Fatalf("unexpected decodeMediaBitmapMeta: fail=%v canRelease=%v thumb=%v", fail, canRelease, thumb)
	}
	renderBmp := func(bm *ui.Bitmap) []byte {
		tt := ui.NewTester(func() { ui.Image(bm) }, 160, 120)
		return append([]byte(nil), tt.Image().Pix...)
	}
	wantThumb := renderBmp(thumb)
	releaseMediaThumbnailPixels(thumb, pngPath)
	gotThumb := renderBmp(thumb)
	if !bytes.Equal(wantThumb, gotThumb) {
		t.Fatal("released PNG thumbnail rendered different pixels")
	}

	// 2. PDF night bitmap ReleasePixelsWith draws identical pixels.
	page := renderedPDFPage{
		raster: srcImg,
		night:  ui.NewBitmap(nightPDF(srcImg)),
	}
	wantNight := renderBmp(page.night)
	releasePDFNightPixels(page)
	gotNight := renderBmp(page.night)
	if !bytes.Equal(wantNight, gotNight) {
		t.Fatal("released PDF night bitmap rendered different pixels")
	}
}

func makeBenchSearchAndRenderScript(b *testing.B) string {
	b.Helper()
	if runtime.GOOS == "windows" {
		b.Skip("POSIX shell mock daemon not supported on Windows")
	}
	script := filepath.Join(b.TempDir(), "bench-pdf")
	src := `#!/bin/sh
if [ "$1" = "--daemon" ]; then
  while IFS= read -r line; do
    case "$line" in
      *\"action\":\"search\"*)
        sleep 0.30
        printf '{"count":16,"hits":[{"page":1,"snippet":"bench"}]}\n'
        ;;
      *)
        sleep 0.03
        printf '{"count":16,"width":595,"height":842}\n'
        ;;
    esac
  done
fi
`
	if err := os.WriteFile(script, []byte(src), 0700); err != nil {
		b.Fatal(err)
	}
	return script
}

func BenchmarkPDFSearchAndThumbsSerialBaseline(b *testing.B) {
	script := makeBenchSearchAndRenderScript(b)
	shared := &pdfDaemonSlot{idleTTL: time.Minute}
	defer shared.close()
	b.ResetTimer()
	var totalRenders time.Duration
	for i := 0; i < b.N; i++ {
		searchDone := make(chan struct{})
		go func() {
			defer close(searchDone)
			if _, err := shared.search(context.Background(), script, "/tmp/doc.pdf", "bench", 50); err != nil {
				b.Error(err)
			}
		}()
		time.Sleep(10 * time.Millisecond)
		renderStart := time.Now()
		var wg sync.WaitGroup
		wg.Add(8)
		for p := range 8 {
			go func() {
				defer wg.Done()
				if _, err := shared.render(context.Background(), script, "/tmp/doc.pdf", p, 160, "/tmp/out.png"); err != nil {
					b.Error(err)
				}
			}()
		}
		wg.Wait()
		totalRenders += time.Since(renderStart)
		<-searchDone
	}
	b.ReportMetric(float64(totalRenders.Milliseconds())/float64(b.N), "renders_ms/op")
}

func BenchmarkPDFSearchAndThumbsIsolatedPool(b *testing.B) {
	script := makeBenchSearchAndRenderScript(b)
	searchSlot := &pdfDaemonSlot{idleTTL: time.Minute}
	pool := newPDFDaemonPool(pdfBackgroundPoolSize, time.Minute)
	defer searchSlot.close()
	defer pool.close()
	b.ResetTimer()
	var totalRenders time.Duration
	for i := 0; i < b.N; i++ {
		searchDone := make(chan struct{})
		go func() {
			defer close(searchDone)
			if _, err := searchSlot.search(context.Background(), script, "/tmp/doc.pdf", "bench", 50); err != nil {
				b.Error(err)
			}
		}()
		time.Sleep(10 * time.Millisecond)
		renderStart := time.Now()
		var wg sync.WaitGroup
		wg.Add(8)
		for p := range 8 {
			go func() {
				defer wg.Done()
				if _, err := pool.render(context.Background(), script, "/tmp/doc.pdf", p, 160, "/tmp/out.png"); err != nil {
					b.Error(err)
				}
			}()
		}
		wg.Wait()
		totalRenders += time.Since(renderStart)
		<-searchDone
	}
	b.ReportMetric(float64(totalRenders.Milliseconds())/float64(b.N), "renders_ms/op")
}

func TestPDFDaemonSlotFor(t *testing.T) {
	if got := pdfDaemonSlotFor(false); got != pdfDaemonForeground {
		t.Fatalf("pdfDaemonSlotFor(false) = %p, want pdfDaemonForeground (%p)", got, pdfDaemonForeground)
	}
	if got := pdfDaemonSlotFor(true); got != pdfDaemonBackground {
		t.Fatalf("pdfDaemonSlotFor(true) = %p, want pdfDaemonBackground (%p)", got, pdfDaemonBackground)
	}
}

func TestSearchPDFDaemonEmptyPathGuardsAndDispatch(t *testing.T) {
	ctx := context.Background()
	if hits, ok := searchPDFDaemon(ctx, "", "/tmp/doc.pdf", "query", 10); ok || hits != nil {
		t.Fatalf("expected empty renderer to return (nil, false), got (%v, %v)", hits, ok)
	}
	if hits, ok := searchPDFDaemon(ctx, "/bin/true", "", "query", 10); ok || hits != nil {
		t.Fatalf("expected empty docPath to return (nil, false), got (%v, %v)", hits, ok)
	}
	if hits, ok := searchPDFDaemon(ctx, "", "", "query", 10); ok || hits != nil {
		t.Fatalf("expected both empty to return (nil, false), got (%v, %v)", hits, ok)
	}

	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "mock-search-helper")
	src := `#!/bin/sh
if [ "$1" = "--daemon" ]; then
  while IFS= read -r line; do
    case "$line" in
      *fail*)
        printf '{"error":"boom"}\n'
        ;;
      *)
        printf '{"count":4,"hits":[{"page":1,"snippet":"shared search"}]}\n'
        ;;
    esac
  done
fi
`
	if err := os.WriteFile(script, []byte(src), 0700); err != nil {
		t.Fatal(err)
	}
	defer closePDFRendererCache()

	hits, ok := searchPDFDaemon(ctx, script, "/tmp/doc.pdf", "shared", 10)
	if !ok || len(hits) != 1 || hits[0].Page != 1 || hits[0].Snippet != "shared search" {
		t.Fatalf("unexpected searchPDFDaemon result: hits=%+v ok=%v", hits, ok)
	}
	if hits, ok := searchPDFDaemon(ctx, script, "/tmp/doc.pdf", "fail", 10); ok || hits != nil {
		t.Fatalf("expected daemon error to return (nil, false), got (%+v, %v)", hits, ok)
	}
}

func TestLookupPDFHelperBinaryPrecedence(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)

	resourcesRoot := t.TempDir()
	exeDir := t.TempDir()
	exePath := filepath.Join(exeDir, "folio.exe")

	subdir := "windows"
	binaryName := "mgnote-pdf.exe"

	candidateRoot := filepath.Join(resourcesRoot, binaryName)
	candidateRootSubdir := filepath.Join(resourcesRoot, subdir, binaryName)
	candidateExeDir := filepath.Join(exeDir, binaryName)
	candidateRel := filepath.Join("resources", subdir, binaryName)

	writeCandidate := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("bin"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	// Empty when no candidate exists.
	if got := lookupPDFHelperBinary(resourcesRoot, exePath, subdir, binaryName); got != "" {
		t.Fatalf("expected empty path when no binary exists, got %q", got)
	}

	// Populate all four tiers and verify strict precedence:
	// resourcesRoot > resourcesRoot/<subdir> > filepath.Dir(exePath) > resources/<subdir>.
	writeCandidate(candidateRel)
	writeCandidate(candidateExeDir)
	writeCandidate(candidateRootSubdir)
	writeCandidate(candidateRoot)

	if got := lookupPDFHelperBinary(resourcesRoot, exePath, subdir, binaryName); got != candidateRoot {
		t.Fatalf("tier 1: got %q, want %q", got, candidateRoot)
	}

	if err := os.Remove(candidateRoot); err != nil {
		t.Fatal(err)
	}
	if got := lookupPDFHelperBinary(resourcesRoot, exePath, subdir, binaryName); got != candidateRootSubdir {
		t.Fatalf("tier 2: got %q, want %q", got, candidateRootSubdir)
	}

	if err := os.Remove(candidateRootSubdir); err != nil {
		t.Fatal(err)
	}
	if got := lookupPDFHelperBinary(resourcesRoot, exePath, subdir, binaryName); got != candidateExeDir {
		t.Fatalf("tier 3 (exe dir): got %q, want %q", got, candidateExeDir)
	}

	// Skipping exePath falls straight through to resources/<subdir>.
	if got := lookupPDFHelperBinary(resourcesRoot, "", subdir, binaryName); got != candidateRel {
		t.Fatalf("skip exe dir: got %q, want %q", got, candidateRel)
	}

	if err := os.Remove(candidateExeDir); err != nil {
		t.Fatal(err)
	}
	if got := lookupPDFHelperBinary(resourcesRoot, exePath, subdir, binaryName); got != candidateRel {
		t.Fatalf("tier 4 (relative resources): got %q, want %q", got, candidateRel)
	}

	// Empty resourcesRoot still resolves relative resources/<subdir>.
	if got := lookupPDFHelperBinary("", "", subdir, binaryName); got != candidateRel {
		t.Fatalf("empty resourcesRoot: got %q, want %q", got, candidateRel)
	}
}

func TestWindowsPDFFallbackOrderAndCancellation(t *testing.T) {
	t.Run("prefers bundled helper before WinRT and CLI", func(t *testing.T) {
		var calls []string
		res, err := renderWindowsPDFWithFallback(context.Background(), windowsPDFRenderBackends{
			helperPath: func() string { return "mgnote-pdf.exe" },
			lookPath: func(name string) (string, error) {
				calls = append(calls, "look:"+name)
				return "/bin/" + name, nil
			},
			runHelper: func(_ context.Context, helper string) (pdfRenderResult, error) {
				calls = append(calls, "helper:"+helper)
				return pdfRenderResult{Count: 5, Width: 595, Height: 842}, nil
			},
			runWinRT: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "winrt")
				return pdfRenderResult{}, nil
			},
			runMutool: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "mutool")
				return pdfRenderResult{}, nil
			},
			runPdftoppm: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "pdftoppm")
				return pdfRenderResult{}, nil
			},
		})
		if err != nil || res.Count != 5 {
			t.Fatalf("unexpected helper result: res=%+v err=%v", res, err)
		}
		if !slices.Equal(calls, []string{"helper:mgnote-pdf.exe"}) {
			t.Fatalf("expected only helper to run, got %v", calls)
		}
	})

	t.Run("prefers WinRT daemon before mutool and pdftoppm when helper absent", func(t *testing.T) {
		var calls []string
		res, err := renderWindowsPDFWithFallback(context.Background(), windowsPDFRenderBackends{
			helperPath: func() string { return "" },
			lookPath: func(name string) (string, error) {
				calls = append(calls, "look:"+name)
				return `C:\Windows\` + name + ".exe", nil
			},
			runHelper: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "helper")
				return pdfRenderResult{}, errors.New("should not run")
			},
			runWinRT: func(_ context.Context, ps string) (pdfRenderResult, error) {
				calls = append(calls, "winrt:"+ps)
				return pdfRenderResult{Count: 12, Width: 612, Height: 792}, nil
			},
			runMutool: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "mutool")
				return pdfRenderResult{Count: 12}, nil
			},
			runPdftoppm: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "pdftoppm")
				return pdfRenderResult{Count: 12}, nil
			},
		})
		if err != nil || res.Count != 12 {
			t.Fatalf("unexpected winrt result: res=%+v err=%v", res, err)
		}
		want := []string{"look:powershell", `winrt:C:\Windows\powershell.exe`}
		if !slices.Equal(calls, want) {
			t.Fatalf("unexpected call order: got %v, want %v", calls, want)
		}
	})

	t.Run("falls back from WinRT to mutool and pdftoppm on error or res.Error", func(t *testing.T) {
		cases := []struct {
			name      string
			psMissing bool
			winrtRes  pdfRenderResult
			winrtErr  error
			mutoolErr error
			wantCalls []string
			wantCount int
		}{
			{
				name:      "powershell missing falls back to mutool",
				psMissing: true,
				wantCalls: []string{"look:powershell", "look:mutool", "mutool"},
				wantCount: 9,
			},
			{
				name:      "winrt transport error falls back to mutool",
				winrtErr:  errors.New("daemon crashed"),
				wantCalls: []string{"look:powershell", "winrt", "look:mutool", "mutool"},
				wantCount: 9,
			},
			{
				name:      "winrt response error falls back through mutool to pdftoppm",
				winrtRes:  pdfRenderResult{Error: "WinRT unavailable"},
				mutoolErr: errors.New("mutool failed"),
				wantCalls: []string{"look:powershell", "winrt", "look:mutool", "mutool", "look:pdftoppm", "pdftoppm"},
				wantCount: 7,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var calls []string
				res, err := renderWindowsPDFWithFallback(context.Background(), windowsPDFRenderBackends{
					helperPath: func() string { return "" },
					lookPath: func(name string) (string, error) {
						calls = append(calls, "look:"+name)
						if name == "powershell" && tc.psMissing {
							return "", exec.ErrNotFound
						}
						return "/bin/" + name, nil
					},
					runWinRT: func(_ context.Context, _ string) (pdfRenderResult, error) {
						calls = append(calls, "winrt")
						return tc.winrtRes, tc.winrtErr
					},
					runMutool: func(_ context.Context, _ string) (pdfRenderResult, error) {
						calls = append(calls, "mutool")
						if tc.mutoolErr != nil {
							return pdfRenderResult{}, tc.mutoolErr
						}
						return pdfRenderResult{Count: 9, Width: 595, Height: 842}, nil
					},
					runPdftoppm: func(_ context.Context, _ string) (pdfRenderResult, error) {
						calls = append(calls, "pdftoppm")
						return pdfRenderResult{Count: 7, Width: 595, Height: 842}, nil
					},
				})
				if err != nil || res.Count != tc.wantCount {
					t.Fatalf("unexpected result: res=%+v err=%v", res, err)
				}
				if !slices.Equal(calls, tc.wantCalls) {
					t.Fatalf("unexpected call order: got %v, want %v", calls, tc.wantCalls)
				}
			})
		}
	})

	t.Run("preserves error when no renderer succeeds", func(t *testing.T) {
		_, err := renderWindowsPDFWithFallback(context.Background(), windowsPDFRenderBackends{
			helperPath: func() string { return "" },
			lookPath:   func(string) (string, error) { return "", exec.ErrNotFound },
		})
		if !errors.Is(err, errNoWindowsPDFRenderer) {
			t.Fatalf("expected errNoWindowsPDFRenderer, got %v", err)
		}
	})

	t.Run("returns real backend error instead of errNoWindowsPDFRenderer when backends exist", func(t *testing.T) {
		// 1. Single WinRT backend returning res.Error (e.g. page out of range) must not be masked.
		_, err := renderWindowsPDFWithFallback(context.Background(), windowsPDFRenderBackends{
			helperPath: func() string { return "" },
			lookPath: func(name string) (string, error) {
				if name == "powershell" {
					return "/bin/powershell", nil
				}
				return "", exec.ErrNotFound
			},
			runWinRT: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{Error: "页码超出范围"}, nil
			},
			runMutool: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{}, errors.New("should not run")
			},
		})
		if err == nil || errors.Is(err, errNoWindowsPDFRenderer) || !strings.Contains(err.Error(), "页码超出范围") {
			t.Fatalf("expected WinRT res.Error to be preserved, got %v", err)
		}

		// 2. Multiple attempted backends return the last real backend error.
		mutoolCorruptErr := errors.New("mutool: corrupt pdf xref")
		_, err = renderWindowsPDFWithFallback(context.Background(), windowsPDFRenderBackends{
			helperPath: func() string { return "mgnote-pdf.exe" },
			lookPath: func(name string) (string, error) {
				if name == "powershell" || name == "mutool" {
					return "/bin/" + name, nil
				}
				return "", exec.ErrNotFound
			},
			runHelper: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{Error: "helper: invalid header"}, nil
			},
			runWinRT: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{Error: "winrt: file is corrupted"}, nil
			},
			runMutool: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{}, mutoolCorruptErr
			},
		})
		if !errors.Is(err, mutoolCorruptErr) || errors.Is(err, errNoWindowsPDFRenderer) {
			t.Fatalf("expected last backend error %v, got %v", mutoolCorruptErr, err)
		}

		// 3. Context cancellation still takes priority over earlier recorded backend errors.
		ctx, cancel := context.WithCancel(context.Background())
		_, err = renderWindowsPDFWithFallback(ctx, windowsPDFRenderBackends{
			helperPath: func() string { return "" },
			lookPath: func(name string) (string, error) {
				return "/bin/" + name, nil
			},
			runWinRT: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{Error: "winrt: corrupt pdf"}, nil
			},
			runMutool: func(context.Context, string) (pdfRenderResult, error) {
				cancel()
				return pdfRenderResult{}, errors.New("mutool interrupted")
			},
			runPdftoppm: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{Count: 1}, nil
			},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled to take priority, got %v", err)
		}
	})

	t.Run("winrt unavailability circuit breaker skips PowerShell until closePDFRendererCachePlatform resets it", func(t *testing.T) {
		closePDFRendererCachePlatform()
		defer closePDFRendererCachePlatform()

		var winrtCalls, mutoolCalls int
		var winrtFailInit bool
		var winrtDocErr string
		var calls []string

		render := func(ctx context.Context) (pdfRenderResult, error) {
			calls = nil
			return renderWindowsPDFWithFallback(ctx, windowsPDFRenderBackends{
				helperPath:    func() string { return "" },
				winrtDisabled: &windowsWinRTDisabled,
				lookPath: func(name string) (string, error) {
					calls = append(calls, "look:"+name)
					if name == "powershell" || name == "mutool" {
						return "/bin/" + name, nil
					}
					return "", exec.ErrNotFound
				},
				runWinRT: func(ctx context.Context, _ string) (pdfRenderResult, error) {
					calls = append(calls, "winrt")
					winrtCalls++
					if err := ctx.Err(); err != nil {
						return pdfRenderResult{}, err
					}
					if winrtFailInit {
						return pdfRenderResult{}, errors.New("PDF 渲染进程无响应")
					}
					if winrtDocErr != "" {
						return pdfRenderResult{Error: winrtDocErr}, nil
					}
					return pdfRenderResult{Count: 15, Width: 595, Height: 842}, nil
				},
				runMutool: func(_ context.Context, _ string) (pdfRenderResult, error) {
					calls = append(calls, "mutool")
					mutoolCalls++
					return pdfRenderResult{Count: 9, Width: 595, Height: 842}, nil
				},
			})
		}

		// 1. Per-document JSON error (res.Error) must NOT trip the circuit breaker.
		winrtDocErr = "页码超出范围"
		res, err := render(context.Background())
		if err != nil || res.Count != 9 {
			t.Fatalf("expected mutool fallback on doc error, res=%+v err=%v", res, err)
		}
		if windowsWinRTDisabled.Load() {
			t.Fatal("per-document WinRT res.Error must not trip unavailability circuit breaker")
		}
		winrtDocErr = ""
		res, err = render(context.Background())
		if err != nil || res.Count != 15 || winrtCalls != 2 {
			t.Fatalf("expected WinRT to remain enabled after doc error, res=%+v err=%v winrtCalls=%d", res, err, winrtCalls)
		}

		// 2. Context cancellation during WinRT must NOT trip the circuit breaker.
		cancelCtx, cancel := context.WithCancel(context.Background())
		_, err = renderWindowsPDFWithFallback(cancelCtx, windowsPDFRenderBackends{
			helperPath:    func() string { return "" },
			winrtDisabled: &windowsWinRTDisabled,
			lookPath: func(name string) (string, error) {
				return "/bin/" + name, nil
			},
			runWinRT: func(context.Context, string) (pdfRenderResult, error) {
				cancel()
				return pdfRenderResult{}, context.Canceled
			},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if windowsWinRTDisabled.Load() {
			t.Fatal("context cancellation must not trip WinRT unavailability circuit breaker")
		}

		// 3. Environment/init failure (non-nil err with live ctx) trips circuit breaker.
		winrtFailInit = true
		res, err = render(context.Background())
		if err != nil || res.Count != 9 {
			t.Fatalf("expected fallback to mutool on WinRT init failure, res=%+v err=%v", res, err)
		}
		if !windowsWinRTDisabled.Load() {
			t.Fatal("expected WinRT init failure to trip unavailability circuit breaker")
		}
		if !slices.Equal(calls, []string{"look:powershell", "winrt", "look:mutool", "mutool"}) {
			t.Fatalf("unexpected calls on initial WinRT failure: %v", calls)
		}

		// 4. Subsequent renders skip PowerShell lookup and execution, going straight to CLI.
		callsBefore := winrtCalls
		for range 3 {
			res, err = render(context.Background())
			if err != nil || res.Count != 9 {
				t.Fatalf("expected direct CLI fallback while tripped, res=%+v err=%v", res, err)
			}
			if !slices.Equal(calls, []string{"look:mutool", "mutool"}) {
				t.Fatalf("expected PowerShell to be skipped while circuit breaker tripped, got %v", calls)
			}
		}
		if winrtCalls != callsBefore {
			t.Fatalf("expected zero additional WinRT calls while tripped, got %d -> %d", callsBefore, winrtCalls)
		}

		// 5. closePDFRendererCachePlatform() resets the circuit breaker and restores WinRT probing.
		winrtFailInit = false
		closePDFRendererCachePlatform()
		if windowsWinRTDisabled.Load() {
			t.Fatal("expected closePDFRendererCachePlatform to reset WinRT circuit breaker")
		}
		res, err = render(context.Background())
		if err != nil || res.Count != 15 {
			t.Fatalf("expected WinRT probing to resume after cache reset, res=%+v err=%v", res, err)
		}
		if !slices.Equal(calls, []string{"look:powershell", "winrt"}) {
			t.Fatalf("unexpected calls after reset: %v", calls)
		}
		if mutoolCalls != 5 {
			t.Fatalf("expected 5 total mutool calls (1 doc-err + 1 trip + 3 bypassed), got %d", mutoolCalls)
		}
	})

	t.Run("winrt PowerShell daemon script configures UTF-8 without BOM", func(t *testing.T) {
		src, err := os.ReadFile("pdf_render_windows.go")
		if err != nil {
			t.Fatal(err)
		}
		text := string(src)
		for _, want := range []string{
			"System.Text.UTF8Encoding($false)",
			"[Console]::InputEncoding = $utf8NoBom",
			"[Console]::OutputEncoding = $utf8NoBom",
			"$OutputEncoding = $utf8NoBom",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("expected winrtPowerShellDaemonScript to contain %q", want)
			}
		}
	})

	t.Run("short-circuits immediately on context cancellation before each branch", func(t *testing.T) {
		// 1. Pre-canceled context never invokes helper or LookPath.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		var called bool
		_, err := renderWindowsPDFWithFallback(canceledCtx, windowsPDFRenderBackends{
			helperPath: func() string { called = true; return "mgnote-pdf.exe" },
			lookPath:   func(string) (string, error) { called = true; return "/bin/ps", nil },
			runHelper:  func(context.Context, string) (pdfRenderResult, error) { called = true; return pdfRenderResult{}, nil },
		})
		if !errors.Is(err, context.Canceled) || called {
			t.Fatalf("expected immediate context.Canceled without calls, err=%v called=%v", err, called)
		}

		// 2. Cancellation during WinRT stops before mutool/pdftoppm.
		ctx, cancelWinRT := context.WithCancel(context.Background())
		var calls []string
		_, err = renderWindowsPDFWithFallback(ctx, windowsPDFRenderBackends{
			helperPath: func() string { return "" },
			lookPath: func(name string) (string, error) {
				calls = append(calls, "look:"+name)
				return "/bin/" + name, nil
			},
			runWinRT: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "winrt")
				cancelWinRT()
				return pdfRenderResult{}, context.Canceled
			},
			runMutool: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "mutool")
				return pdfRenderResult{Count: 1}, nil
			},
			runPdftoppm: func(_ context.Context, _ string) (pdfRenderResult, error) {
				calls = append(calls, "pdftoppm")
				return pdfRenderResult{Count: 1}, nil
			},
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if !slices.Equal(calls, []string{"look:powershell", "winrt"}) {
			t.Fatalf("expected fallback to stop after canceled WinRT, got %v", calls)
		}
	})
}

func TestPDFExecPathCache(t *testing.T) {
	var counts sync.Map
	cache := newPDFExecPathCache(func(name string) (string, error) {
		val, _ := counts.LoadOrStore(name, &atomic.Int32{})
		val.(*atomic.Int32).Add(1)
		if name == "missing" {
			return "", exec.ErrNotFound
		}
		return "/usr/bin/" + name, nil
	})

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				p, err := cache.lookPath("mutool")
				if err != nil || p != "/usr/bin/mutool" {
					t.Errorf("unexpected mutool lookup: p=%q err=%v", p, err)
				}
				if _, err := cache.lookPath("missing"); !errors.Is(err, exec.ErrNotFound) {
					t.Errorf("expected ErrNotFound for missing tool, got %v", err)
				}
			}
		}()
	}
	wg.Wait()

	for _, name := range []string{"mutool", "missing"} {
		val, ok := counts.Load(name)
		if !ok {
			t.Fatalf("expected lookup count for %s", name)
		}
		// Under concurrent cold start, at most a few goroutines may race before the first write,
		// so verify a subsequent warm burst adds zero lookups.
		before := val.(*atomic.Int32).Load()
		for range 20 {
			_, _ = cache.lookPath(name)
		}
		if after := val.(*atomic.Int32).Load(); after != before {
			t.Fatalf("expected warm lookPath(%q) to use cache: before=%d after=%d", name, before, after)
		}
	}

	// Reset forces a fresh lookup.
	beforeReset, _ := counts.Load("mutool")
	nBefore := beforeReset.(*atomic.Int32).Load()
	cache.reset()
	if p, err := cache.lookPath("mutool"); err != nil || p != "/usr/bin/mutool" {
		t.Fatalf("lookup after reset failed: p=%q err=%v", p, err)
	}
	if nAfter := beforeReset.(*atomic.Int32).Load(); nAfter != nBefore+1 {
		t.Fatalf("expected exactly one lookup after reset: before=%d after=%d", nBefore, nAfter)
	}
}

func TestPDFCLIMetaCacheAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "sample.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\ninitial"), 0600); err != nil {
		t.Fatal(err)
	}

	cache := newPDFCLIMetaCache(2)
	var probes int

	// Unsuccessful parse or count <= 0 must not be cached.
	got := cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
		probes++
		return pdfCLIMeta{count: 0, width: 595, height: 842}, true
	})
	if got.count != 0 || probes != 1 {
		t.Fatalf("unexpected zero-count probe: got=%+v probes=%d", got, probes)
	}
	got = cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
		probes++
		return pdfCLIMeta{count: 10, width: 595, height: 842}, false
	})
	if got.count != 10 || probes != 2 {
		t.Fatalf("unexpected failed probe: got=%+v probes=%d", got, probes)
	}

	// Successful parse with count > 0 is cached across repeated calls.
	for range 5 {
		got = cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
			probes++
			return pdfCLIMeta{count: 14, width: 595, height: 842}, true
		})
		if got.count != 14 || got.width != 595 || got.height != 842 {
			t.Fatalf("unexpected cached meta: %+v", got)
		}
	}
	if probes != 3 {
		t.Fatalf("expected exactly 1 cached probe (total 3), got %d", probes)
	}

	// Tool name is part of the cache key.
	got = cache.getOrProbe("pdfinfo", pdfPath, func() (pdfCLIMeta, bool) {
		probes++
		return pdfCLIMeta{count: 14, width: 612, height: 792}, true
	})
	if got.width != 612 || probes != 4 {
		t.Fatalf("expected separate cache entry for pdfinfo, got=%+v probes=%d", got, probes)
	}

	// Changing file size invalidates cached metadata.
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\ninitial-longer-body"), 0600); err != nil {
		t.Fatal(err)
	}
	got = cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
		probes++
		return pdfCLIMeta{count: 20, width: 595, height: 842}, true
	})
	if got.count != 20 || probes != 5 {
		t.Fatalf("expected size change to invalidate cache: got=%+v probes=%d", got, probes)
	}

	// Changing file mtime with identical size invalidates cached metadata.
	fi, err := os.Stat(pdfPath)
	if err != nil {
		t.Fatal(err)
	}
	newTime := fi.ModTime().Add(2 * time.Second)
	if err := os.Chtimes(pdfPath, newTime, newTime); err != nil {
		t.Fatal(err)
	}
	got = cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
		probes++
		return pdfCLIMeta{count: 25, width: 595, height: 842}, true
	})
	if got.count != 25 || probes != 6 {
		t.Fatalf("expected mtime change to invalidate cache: got=%+v probes=%d", got, probes)
	}

	// Bounded capacity (maxSize=2) evicts the oldest entry.
	pdf2 := filepath.Join(dir, "doc2.pdf")
	pdf3 := filepath.Join(dir, "doc3.pdf")
	for _, p := range []string{pdf2, pdf3} {
		if err := os.WriteFile(p, []byte("%PDF-1.4\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cache.reset()
	for i, p := range []string{pdfPath, pdf2, pdf3} {
		n := i + 1
		_ = cache.getOrProbe("mutool", p, func() (pdfCLIMeta, bool) {
			return pdfCLIMeta{count: n, width: 500, height: 700}, true
		})
	}
	if len(cache.entries) != 2 {
		t.Fatalf("expected bounded cache size 2, got %d", len(cache.entries))
	}
	// First entry (pdfPath) should have been evicted.
	evictedProbed := false
	_ = cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
		evictedProbed = true
		return pdfCLIMeta{count: 30, width: 500, height: 700}, true
	})
	if !evictedProbed {
		t.Fatal("expected oldest entry to be evicted when cache exceeded maxSize")
	}

	// Reset clears all entries.
	cache.reset()
	if len(cache.entries) != 0 {
		t.Fatalf("expected empty cache after reset, got %d", len(cache.entries))
	}
}

func TestPDFCLIMultiPageProbeCountRegression(t *testing.T) {
	dir := t.TempDir()
	pdfPath := filepath.Join(dir, "book.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\nbook-v1"), 0600); err != nil {
		t.Fatal(err)
	}

	var lookCount atomic.Int32
	var infoProbes atomic.Int32
	var drawCalls atomic.Int32

	execCache := newPDFExecPathCache(func(name string) (string, error) {
		lookCount.Add(1)
		switch name {
		case "powershell":
			return "", exec.ErrNotFound
		case "mutool":
			return "/usr/bin/mutool", nil
		default:
			return "", exec.ErrNotFound
		}
	})
	metaCache := newPDFCLIMetaCache(pdfCLIMetaCacheMaxEntries)

	renderPage := func(page int) (pdfRenderResult, error) {
		return renderWindowsPDFWithFallback(context.Background(), windowsPDFRenderBackends{
			helperPath: func() string { return "" },
			lookPath:   execCache.lookPath,
			runWinRT: func(context.Context, string) (pdfRenderResult, error) {
				return pdfRenderResult{}, errors.New("winrt unavailable")
			},
			runMutool: func(_ context.Context, _ string) (pdfRenderResult, error) {
				meta := metaCache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
					infoProbes.Add(1)
					count, w, h := parseMutoolInfoOutput("Pages: 18\nMediaBox [ 0 0 612 792 ]\n")
					return pdfCLIMeta{count: count, width: w, height: h}, count > 0
				})
				drawCalls.Add(1)
				return pdfRenderResult{Count: meta.count, Width: meta.width, Height: meta.height}, nil
			},
		})
	}

	const pages = 8
	for p := range pages {
		res, err := renderPage(p)
		if err != nil || res.Count != 18 || res.Width != 612 || res.Height != 792 {
			t.Fatalf("page %d render failed: res=%+v err=%v", p, res, err)
		}
	}
	if got := infoProbes.Load(); got != 1 {
		t.Fatalf("expected 1 metadata probe across %d pages, got %d", pages, got)
	}
	if got := drawCalls.Load(); got != pages {
		t.Fatalf("expected %d draw calls, got %d", pages, got)
	}
	if got := lookCount.Load(); got != 2 {
		t.Fatalf("expected 2 cached LookPath scans (powershell + mutool), got %d", got)
	}

	// Overwriting the PDF on disk invalidates the cached metadata and triggers one fresh probe.
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\nbook-v2-updated"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := renderPage(0); err != nil {
		t.Fatalf("render after overwrite failed: %v", err)
	}
	if got := infoProbes.Load(); got != 2 {
		t.Fatalf("expected 2 metadata probes after file overwrite, got %d", got)
	}
}

func BenchmarkPDFCLIMetaCacheMultiPage(b *testing.B) {
	dir := b.TempDir()
	pdfPath := filepath.Join(dir, "bench.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\nbench"), 0600); err != nil {
		b.Fatal(err)
	}
	cache := newPDFCLIMetaCache(pdfCLIMetaCacheMaxEntries)
	var probes int
	// Warm the single metadata entry as happens on page 0.
	_ = cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
		probes++
		return pdfCLIMeta{count: 120, width: 595, height: 842}, true
	})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		meta := cache.getOrProbe("mutool", pdfPath, func() (pdfCLIMeta, bool) {
			probes++
			return pdfCLIMeta{count: 120, width: 595, height: 842}, true
		})
		if meta.count != 120 {
			b.Fatalf("unexpected count: %d", meta.count)
		}
	}
	if probes != 1 {
		b.Fatalf("expected 1 probe across %d iterations, got %d", b.N, probes)
	}
	b.ReportMetric(float64(probes), fmt.Sprintf("probes/%dops", b.N))
}

func newTestPDFWorkspace(tb testing.TB, docIDs ...string) (*workspace, chan func()) {
	tb.Helper()
	dataDir := tb.TempDir()
	store := notebook.NewStore(dataDir)
	if err := os.MkdirAll(filepath.Join(dataDir, "documents"), 0700); err != nil {
		tb.Fatal(err)
	}
	docs := make([]notebook.Document, 0, len(docIDs))
	for i, id := range docIDs {
		if err := os.WriteFile(filepath.Join(dataDir, "documents", id+".pdf"), []byte("%PDF-1.4\n"), 0600); err != nil {
			tb.Fatal(err)
		}
		docs = append(docs, notebook.Document{
			ID:       id,
			Title:    "doc-" + string(rune('a'+i)) + ".pdf",
			LastPage: 1,
		})
	}
	app := &workspace{store: store}
	book := notebook.Book{
		ID:        "b-fg-cancel",
		Title:     "前台取消测试",
		Documents: docs,
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "笔记"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	posted := make(chan func(), 64)
	app.postUI = func(fn func()) { posted <- fn }
	return app, posted
}

func TestPDFForegroundCancelOnNavigationAndLifecycle(t *testing.T) {
	docA := strings.Repeat("d", 64)
	docB := strings.Repeat("e", 64)
	app, posted := newTestPDFWorkspace(t, docA, docB)

	type renderCall struct {
		ctx  context.Context
		page int
		bg   bool
		done chan struct{}
	}
	calls := make(chan renderCall, 16)
	var staleReturnNil atomic.Bool
	app.renderPDFFn = func(ctx context.Context, _ string, page, side int, background bool) (renderedPDFPage, error) {
		done := make(chan struct{})
		calls <- renderCall{ctx: ctx, page: page, bg: background, done: done}
		<-done
		if ctx.Err() != nil && !staleReturnNil.Load() {
			return renderedPDFPage{count: 999}, ctx.Err()
		}
		return renderedPDFPage{
			light:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 20))),
			count:  20 + page,
			side:   side,
			aspect: 1.25,
		}, nil
	}

	waitCall := func(wantPage int, wantBG bool) renderCall {
		t.Helper()
		select {
		case c := <-calls:
			if c.page != wantPage || c.bg != wantBG {
				t.Fatalf("got render call (page=%d, bg=%v), want (page=%d, bg=%v)", c.page, c.bg, wantPage, wantBG)
			}
			return c
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for render call (page=%d, bg=%v)", wantPage, wantBG)
			return renderCall{}
		}
	}
	drainOne := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for postUI callback")
		}
	}

	// 1. Turning to a new page supersedes the active foreground render via loadPDFPage.
	app.pdf.counts = map[string]int{docA: 25}
	if err := app.loadPDFPage(pageRef{docA, 0}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	c0 := waitCall(0, false)

	// Same-page re-render returns early without cancelling active ctx.
	if err := app.loadPDFPage(pageRef{docA, 0}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	if c0.ctx.Err() != nil {
		t.Fatalf("same-page loadPDFPage cancelled active ctx: %v", c0.ctx.Err())
	}

	// Different page cancels c0 immediately and launches page 1.
	if err := app.loadPDFPage(pageRef{docA, 1}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c0.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("expected page 0 ctx to be cancelled when superseded by page 1")
	}
	c1 := waitCall(1, false)
	if app.pdf.foreground == nil || *app.pdf.foreground != (pageRef{docA, 1}) {
		t.Fatalf("expected foreground to point to page 1, got %v", app.pdf.foreground)
	}

	// Release cancelled page 0 first: it must NOT clear page 1's foreground, cache context.Canceled, or overwrite counts.
	close(c0.done)
	drainOne()
	if app.pdf.foreground == nil || *app.pdf.foreground != (pageRef{docA, 1}) {
		t.Fatalf("cancelled page 0 cleared newer foreground: %v", app.pdf.foreground)
	}
	if _, cached := app.pdf.cache[pageRef{docA, 0}]; cached {
		t.Fatalf("cancelled page 0 must not be written into cache: %+v", app.pdf.cache[pageRef{docA, 0}])
	}
	if got := app.pdf.counts[docA]; got != 25 {
		t.Fatalf("cancelled page 0 overwrote counts: got %d, want 25", got)
	}

	// Complete page 1 normally.
	close(c1.done)
	drainOne()
	if app.pdf.foreground != nil {
		t.Fatalf("expected foreground cleared after page 1 completion, got %v", app.pdf.foreground)
	}
	if pg, ok := app.pdf.cache[pageRef{docA, 1}]; !ok || pg.err != nil || pg.light == nil {
		t.Fatalf("expected page 1 cached cleanly, got ok=%v page=%+v", ok, pg)
	}

	// 2. Late nil-error completion from a cancelled foreground render must also be ignored.
	staleReturnNil.Store(true)
	if err := app.loadPDFPage(pageRef{docA, 2}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	c2 := waitCall(2, false)
	app.setPDFPage(3) // setPDFPage cancels page 2 immediately.
	select {
	case <-c2.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("expected setPDFPage to cancel active foreground render for another page")
	}
	if app.pdf.foreground != nil {
		t.Fatalf("expected setPDFPage to clear stale foreground, got %v", app.pdf.foreground)
	}
	if err := app.loadPDFPage(pageRef{docA, 3}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	c3 := waitCall(3, false)
	close(c2.done)
	drainOne()
	if app.pdf.foreground == nil || *app.pdf.foreground != (pageRef{docA, 3}) {
		t.Fatalf("late nil completion cleared newer foreground: %v", app.pdf.foreground)
	}
	if _, cached := app.pdf.cache[pageRef{docA, 2}]; cached {
		t.Fatal("late nil completion from superseded page 2 must not be cached")
	}
	close(c3.done)
	drainOne()
	staleReturnNil.Store(false)

	// 3. Switching to a page already queued in pdfPrefetch must still cancel stale foreground render.
	if err := app.loadPDFPage(pageRef{docA, 4}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	c4 := waitCall(4, false)
	if err := app.loadPDFPage(pageRef{docA, 5}, pdfPrefetch, false, 1024); err != nil {
		t.Fatal(err)
	}
	c5bg := waitCall(5, true)
	if err := app.loadPDFPage(pageRef{docA, 5}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c4.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("expected switching to a prefetched page to cancel stale foreground render")
	}
	if app.pdf.foreground != nil {
		t.Fatalf("expected foreground cleared when returning early for prefetched page, got %v", app.pdf.foreground)
	}
	close(c4.done)
	close(c5bg.done)
	drainOne()
	drainOne()

	// 4. setPDFDocument cancels active foreground render.
	if err := app.loadPDFPage(pageRef{docA, 6}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	c6 := waitCall(6, false)
	app.setPDFDocument(docB)
	select {
	case <-c6.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("expected setPDFDocument to cancel active foreground render")
	}
	close(c6.done)
	drainOne()

	// 5. resetPDF cancels active foreground render and carries foregroundSeq monotonically.
	if err := app.loadPDFPage(pageRef{docB, 0}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	c7 := waitCall(0, false)
	seqBeforeReset := app.pdf.foregroundSeq
	app.resetPDF(app.tree.book.Documents)
	select {
	case <-c7.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("expected resetPDF to cancel active foreground render")
	}
	if app.pdf.foregroundSeq <= seqBeforeReset {
		t.Fatalf("expected foregroundSeq to increase monotonically across resetPDF: before=%d after=%d", seqBeforeReset, app.pdf.foregroundSeq)
	}
	close(c7.done)
	drainOne()

	// 6. releaseMemoryCaches cancels active foreground render.
	if err := app.loadPDFPage(pageRef{docA, 7}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	c8 := waitCall(7, false)
	app.releaseMemoryCaches()
	select {
	case <-c8.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("expected releaseMemoryCaches to cancel active foreground render")
	}
	close(c8.done)
	drainOne()

	// 7. context.Canceled error for an un-superseded foreground render is never cached.
	app.renderPDFFn = func(_ context.Context, _ string, _, _ int, _ bool) (renderedPDFPage, error) {
		return renderedPDFPage{count: 55}, context.Canceled
	}
	if err := app.loadPDFPage(pageRef{docA, 8}, pdfVisible, false, 1024); err != nil {
		t.Fatal(err)
	}
	drainOne()
	if _, cached := app.pdf.cache[pageRef{docA, 8}]; cached {
		t.Fatalf("context.Canceled error must not be cached in p.cache: %+v", app.pdf.cache[pageRef{docA, 8}])
	}
	if app.pdf.foreground != nil {
		t.Fatalf("expected foreground cleared after context.Canceled, got %v", app.pdf.foreground)
	}
}

func measureRapidTurnLatency(tb testing.TB, slowDur, fastDur time.Duration, cancelSuperseded bool) time.Duration {
	tb.Helper()
	docID := strings.Repeat("f", 64)
	app, posted := newTestPDFWorkspace(tb, docID)

	page0Started := make(chan struct{})
	app.renderPDFFn = func(ctx context.Context, _ string, page, side int, _ bool) (renderedPDFPage, error) {
		dur := fastDur
		if page == 0 {
			dur = slowDur
			close(page0Started)
		}
		if cancelSuperseded {
			select {
			case <-ctx.Done():
				return renderedPDFPage{}, ctx.Err()
			case <-time.After(dur):
			}
		} else {
			time.Sleep(dur)
		}
		return renderedPDFPage{
			light:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 16, 20))),
			count:  10,
			side:   side,
			aspect: 1.25,
		}, nil
	}

	if err := app.loadPDFPage(pageRef{docID, 0}, pdfVisible, false, 1024); err != nil {
		tb.Fatal(err)
	}
	<-page0Started

	turnStart := time.Now()
	if cancelSuperseded {
		app.setPDFPage(1)
		if err := app.loadPDFPage(pageRef{docID, 1}, pdfVisible, false, 1024); err != nil {
			tb.Fatal(err)
		}
		for {
			select {
			case fn := <-posted:
				fn()
				if pg, ok := app.pdf.cache[pageRef{docID, 1}]; ok && pg.err == nil && pg.light != nil {
					return time.Since(turnStart)
				}
			case <-time.After(2 * time.Second):
				tb.Fatal("timed out waiting for target page 1 after cancelling page 0")
			}
		}
	}

	// Simulate pre-fix behavior: page 1 cannot start until page 0 completes.
	fn := <-posted
	fn()
	if err := app.loadPDFPage(pageRef{docID, 1}, pdfVisible, false, 1024); err != nil {
		tb.Fatal(err)
	}
	fn = <-posted
	fn()
	if pg, ok := app.pdf.cache[pageRef{docID, 1}]; !ok || pg.err != nil || pg.light == nil {
		tb.Fatalf("expected target page 1 cached in baseline, got ok=%v page=%+v", ok, pg)
	}
	return time.Since(turnStart)
}

func TestPDFForegroundCancelLatency(t *testing.T) {
	const (
		slowDur = 250 * time.Millisecond
		fastDur = 20 * time.Millisecond
	)
	baseline := measureRapidTurnLatency(t, slowDur, fastDur, false)
	cancelled := measureRapidTurnLatency(t, slowDur, fastDur, true)
	t.Logf("rapid turn latency: baseline=%v cancelled=%v", baseline, cancelled)

	if baseline < slowDur {
		t.Fatalf("expected baseline latency >= %v (abandoned render + target), got %v", slowDur, baseline)
	}
	if cancelled >= slowDur {
		t.Fatalf("expected cancelled latency < %v (target render only), got %v", slowDur, cancelled)
	}
}

func BenchmarkPDFForegroundTurnLatencyBaseline(b *testing.B) {
	const (
		slowDur = 250 * time.Millisecond
		fastDur = 20 * time.Millisecond
	)
	var total time.Duration
	b.ResetTimer()
	for range b.N {
		total += measureRapidTurnLatency(b, slowDur, fastDur, false)
	}
	b.ReportMetric(float64(total.Milliseconds())/float64(b.N), "turn_ms/op")
}

func BenchmarkPDFForegroundTurnLatencyCancelled(b *testing.B) {
	const (
		slowDur = 250 * time.Millisecond
		fastDur = 20 * time.Millisecond
	)
	var total time.Duration
	b.ResetTimer()
	for range b.N {
		total += measureRapidTurnLatency(b, slowDur, fastDur, true)
	}
	b.ReportMetric(float64(total.Milliseconds())/float64(b.N), "turn_ms/op")
}
