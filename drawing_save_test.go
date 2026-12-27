package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
)

func TestDrawingWriterRecoversFailedSaveAndPreservesOrder(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	writer := &drawingWriter{}
	drawingsDir := filepath.Join(dir, "drawings")
	if err := os.WriteFile(drawingsDir, []byte("blocked directory"), 0600); err != nil {
		t.Fatal(err)
	}
	const id = "source/topic"
	errs := make(chan error, 1)
	start := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}}}
	writer.enqueue(store, drawingSave{bookID: id, after: start}, func(err error) { errs <- err })
	writer.wait()
	select {
	case <-errs:
	default:
		t.Fatal("expected the worker to report the disk error")
	}
	if latest, ok := writer.latest(id); !ok || len(latest.Ink) != 1 {
		t.Fatal("work still waiting for disk should be visible when switching notebooks")
	}
	if err := os.Remove(drawingsDir); err != nil {
		t.Fatal(err)
	}
	before := start
	for i := 2; i <= 32; i++ {
		next := notebook.Drawing{Ink: append(slices.Clone(before.Ink), inkStroke{Points: []inkPoint{{X: float32(i)}}})}
		writer.enqueue(store, drawingSave{bookID: "updated/topic", before: before, after: next}, func(err error) {
			t.Error(err)
		})
		before = next
	}
	if err := writer.flush(store); err != nil {
		t.Fatal(err)
	}
	got, err := notebook.NewStore(dir).ReadDrawing(id)
	if err != nil || len(got.Ink) != 32 {
		t.Fatalf("reopened notebook contains %d strokes, %v", len(got.Ink), err)
	}
	for i, stroke := range got.Ink {
		if stroke.Points[0].X != float32(i+1) {
			t.Fatalf("stroke %d was replayed out of order", i)
		}
	}
}

func TestDrawingWriterResetClearsFailedJobs(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	drawingsDir := filepath.Join(dir, "drawings")
	if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	writer := &drawingWriter{}
	const id = "book-a"
	stale := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 42}}}}}
	writer.enqueue(store, drawingSave{bookID: id, after: stale}, func(error) {})
	writer.wait()
	if _, ok := writer.latest(id); !ok {
		t.Fatal("expected failed job visible before reset")
	}
	writer.reset()
	if _, ok := writer.latest(id); ok {
		t.Fatal("expected latest() empty after reset")
	}
	if err := os.Remove(drawingsDir); err != nil {
		t.Fatal(err)
	}
	if err := writer.flush(store); err != nil {
		t.Fatalf("flush after reset failed: %v", err)
	}
	got, err := store.ReadDrawing(id)
	if err != nil || len(got.Ink) != 0 {
		t.Fatalf("expected no stale strokes replayed after reset, got=%+v err=%v", got, err)
	}
}

func TestDrawingWriterFlushRetainsFailedJobsAndMergesNewEdits(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	drawingsDir := filepath.Join(dir, "drawings")
	if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	writer := &drawingWriter{}
	const id = "retry-book"
	s1 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}}}
	s2 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}, {Points: []inkPoint{{X: 2}}}}}
	writer.enqueue(store, drawingSave{bookID: id, after: s1}, func(error) {})
	writer.wait()

	// First flush fails and must retain the failed job in w.failed instead of dropping it.
	if err := writer.flush(store); err == nil {
		t.Fatal("expected flush to return disk error")
	}
	if latest, ok := writer.latest(id); !ok || len(latest.Ink) != 1 {
		t.Fatalf("expected failed job retained after failed flush, got ok=%v len=%d", ok, len(latest.Ink))
	}

	// Simulate a second edit arriving while the earlier stroke is still in failed.
	writer.enqueue(store, drawingSave{bookID: id, before: s1, after: s2}, func(error) {})
	writer.wait()

	if err := os.Remove(drawingsDir); err != nil {
		t.Fatal(err)
	}
	if err := writer.flush(store); err != nil {
		t.Fatalf("second flush after disk recovery failed: %v", err)
	}
	got, err := notebook.NewStore(dir).ReadDrawing(id)
	if err != nil || len(got.Ink) != 2 {
		t.Fatalf("expected both strokes saved after recovery, got=%+v err=%v", got, err)
	}
}

func TestDrawingWriterFlushSerializesWithConcurrentEnqueue(t *testing.T) {
	t.Run("flush succeeds while newer edit enqueues", func(t *testing.T) {
		dir := t.TempDir()
		store := notebook.NewStore(dir)
		const id = "book-overlap-ok"
		s1 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}}}
		s2 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}, {Points: []inkPoint{{X: 2}}}}}

		flushStarted := make(chan struct{})
		releaseFlush := make(chan struct{})
		var inFlight atomic.Int32
		var maxConcurrent atomic.Int32
		var calls atomic.Int32

		writer := &drawingWriter{
			saveFn: func(s *notebook.Store, bookID string, before, after notebook.Drawing) error {
				cur := inFlight.Add(1)
				for {
					prev := maxConcurrent.Load()
					if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
						break
					}
				}
				defer inFlight.Add(-1)

				call := calls.Add(1)
				if call == 1 {
					return errors.New("initial disk failure")
				}
				if call == 2 {
					close(flushStarted)
					<-releaseFlush
				}
				return s.SaveDrawingChange(bookID, before, after)
			},
		}

		var reportCount atomic.Int32
		writer.enqueue(store, drawingSave{bookID: id, after: s1}, func(error) {
			reportCount.Add(1)
		})
		writer.wait()
		if reportCount.Load() != 1 {
			t.Fatalf("expected initial failure reported once, got %d", reportCount.Load())
		}

		flushDone := make(chan error, 1)
		go func() {
			flushDone <- writer.flush(store)
		}()

		<-flushStarted

		// Enqueue must not stall on disk I/O while flush retry is active.
		enqueueDone := make(chan struct{})
		go func() {
			writer.enqueue(store, drawingSave{bookID: id, before: s1, after: s2}, func(err error) {
				t.Errorf("unexpected error on second edit: %v", err)
			})
			close(enqueueDone)
		}()
		select {
		case <-enqueueDone:
		case <-time.After(time.Second):
			t.Fatal("enqueue stalled while flush retry was executing disk I/O")
		}

		if latest, ok := writer.latest(id); !ok || len(latest.Ink) != 2 {
			t.Fatalf("expected latest() to expose newer edit while flush retry is active, got ok=%v len=%d", ok, len(latest.Ink))
		}

		close(releaseFlush)
		if err := <-flushDone; err != nil {
			t.Fatalf("expected flush to succeed, got %v", err)
		}
		writer.wait()

		if maxConcurrent.Load() != 1 {
			t.Fatalf("expected serialized SaveDrawingChange calls, max concurrent=%d", maxConcurrent.Load())
		}
		got, rec, err := notebook.NewStore(dir).ReadDrawingWithRecovery(id)
		if err != nil || rec.Recovered || len(got.Ink) != 2 {
			t.Fatalf("expected 2 intact strokes without recovery quarantine, got=%+v rec=%+v err=%v", got, rec, err)
		}
		if got.Ink[0].Points[0].X != 1 || got.Ink[1].Points[0].X != 2 {
			t.Fatalf("strokes replayed out of order: %+v", got.Ink)
		}
	})

	t.Run("flush fails while newer edit enqueues and preserves earliest base snapshot", func(t *testing.T) {
		dir := t.TempDir()
		store := notebook.NewStore(dir)
		const id = "book-overlap-fail"
		s1 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}}}
		s2 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}, {Points: []inkPoint{{X: 2}}}}}

		flushStarted := make(chan struct{})
		releaseFlush := make(chan struct{})
		var calls atomic.Int32
		errTransient := errors.New("transient flush error")

		writer := &drawingWriter{
			saveFn: func(s *notebook.Store, bookID string, before, after notebook.Drawing) error {
				switch calls.Add(1) {
				case 1:
					return errors.New("initial disk error")
				case 2:
					close(flushStarted)
					<-releaseFlush
					return errTransient
				default:
					return s.SaveDrawingChange(bookID, before, after)
				}
			},
		}

		var firstReports atomic.Int32
		writer.enqueue(store, drawingSave{bookID: id, after: s1}, func(error) {
			firstReports.Add(1)
		})
		writer.wait()

		flushDone := make(chan error, 1)
		go func() {
			flushDone <- writer.flush(store)
		}()
		<-flushStarted

		// Enqueue stroke 2 while stroke 1's flush retry is active.
		writer.enqueue(store, drawingSave{bookID: id, before: s1, after: s2}, func(err error) {
			t.Errorf("unexpected error on superseding edit: %v", err)
		})
		close(releaseFlush)

		if err := <-flushDone; !errors.Is(err, errTransient) {
			t.Fatalf("expected flush to return %v, got %v", errTransient, err)
		}
		writer.wait()

		if firstReports.Load() != 1 {
			t.Fatalf("expected flush retry not to invoke initial UI error callback again, got %d", firstReports.Load())
		}
		got, rec, err := notebook.NewStore(dir).ReadDrawingWithRecovery(id)
		if err != nil || rec.Recovered || len(got.Ink) != 2 {
			t.Fatalf("expected both strokes persisted from earliest base without recovery, got=%+v rec=%+v err=%v", got, rec, err)
		}
	})
}

func TestDrawingWriterLatestAndWaitObserveInFlightFlush(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	const id = "book-in-flight-flush"
	s1 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 9}}}}}

	flushStarted := make(chan struct{})
	releaseFlush := make(chan struct{})
	var writeDone atomic.Bool

	writer := &drawingWriter{
		saveFn: func(s *notebook.Store, bookID string, before, after notebook.Drawing) error {
			close(flushStarted)
			<-releaseFlush
			err := s.SaveDrawingChange(bookID, before, after)
			writeDone.Store(true)
			return err
		},
	}
	writer.mu.Lock()
	writer.failed = map[string]drawingSave{drawingKey(id): {bookID: id, after: s1}}
	writer.mu.Unlock()

	flushDone := make(chan error, 1)
	go func() {
		flushDone <- writer.flush(store)
	}()
	<-flushStarted

	// Canvas reload lookup via latest() must see the active flush retry.
	if latest, ok := writer.latest(id); !ok || len(latest.Ink) != 1 || latest.Ink[0].Points[0].X != 9 {
		t.Fatalf("expected latest() to observe in-flight flush retry, got ok=%v drawing=%+v", ok, latest)
	}

	// Backup export barrier via wait() must block until the flush retry finishes.
	waitDone := make(chan struct{})
	go func() {
		writer.wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("wait() returned while flush retry was still in progress")
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseFlush)
	select {
	case <-waitDone:
	case <-time.After(time.Second):
		t.Fatal("wait() did not unblock after flush retry finished")
	}
	if !writeDone.Load() {
		t.Fatal("wait() returned before SaveDrawingChange finished")
	}
	if err := <-flushDone; err != nil {
		t.Fatalf("flush failed: %v", err)
	}
	got, err := store.ReadDrawing(id)
	if err != nil || len(got.Ink) != 1 || got.Ink[0].Points[0].X != 9 {
		t.Fatalf("expected stroke persisted on disk, got=%+v err=%v", got, err)
	}
}

func TestDrawingWriterForgetDuringActiveFlush(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(
		filepath.Join(dir, "library.json"),
		[]byte(`{"books":[{"id":"book-a","title":"Book A"},{"id":"book-b","title":"Book B"}]}`),
		0600,
	); err != nil {
		t.Fatal(err)
	}
	store := notebook.NewStore(dir)
	const bookA = "book-a"
	const bookB = "book-b"

	sA := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 1}}}}}
	sB := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 2}}}}}

	firstStarted := make(chan string, 1)
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	savedBooks := make(map[string]int)

	writer := &drawingWriter{
		saveFn: func(s *notebook.Store, bookID string, before, after notebook.Drawing) error {
			mu.Lock()
			first := len(savedBooks) == 0
			savedBooks[bookID]++
			mu.Unlock()
			if first {
				firstStarted <- bookID
				<-releaseFirst
			}
			return s.SaveDrawingChange(bookID, before, after)
		},
	}

	writer.mu.Lock()
	writer.failed = map[string]drawingSave{
		drawingKey(bookA): {bookID: bookA, after: sA},
		drawingKey(bookB): {bookID: bookB, after: sB},
	}
	writer.mu.Unlock()

	flushDone := make(chan error, 1)
	go func() {
		flushDone <- writer.flush(store)
	}()

	activeBookID := <-firstStarted
	waitingBookID := bookB
	if activeBookID == bookB {
		waitingBookID = bookA
	}

	// Forgetting the still-waiting book must drop it before it writes and must not deadlock flush.
	writer.forget(waitingBookID)
	if _, ok := writer.latest(waitingBookID); ok {
		t.Fatal("expected forgotten waiting book absent from latest()")
	}

	// Forgetting the active book and waiting before DeleteBook().
	writer.forget(activeBookID)
	waitDone := make(chan struct{})
	go func() {
		writer.wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		t.Fatal("wait() returned before active flush write completed")
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseFirst)
	<-waitDone
	if err := <-flushDone; err != nil {
		t.Fatalf("flush failed: %v", err)
	}

	if _, err := store.DeleteBook(activeBookID); err != nil {
		t.Fatalf("DeleteBook failed: %v", err)
	}

	// Verify waiting book was never written and deleted active book left no ghost drawing.
	mu.Lock()
	waitingSaves := savedBooks[waitingBookID]
	mu.Unlock()
	if waitingSaves != 0 {
		t.Fatalf("expected forgotten waiting book never written, got %d saves", waitingSaves)
	}
	gotDeleted, err := store.ReadDrawing(activeBookID)
	if err != nil || len(gotDeleted.Ink) != 0 {
		t.Fatalf("expected no ghost drawing after DeleteBook, got=%+v err=%v", gotDeleted, err)
	}
}

func TestDrawingWriterFlushNoDoubleReportAndSuspendFlush(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	const id = "book-suspend"
	s1 := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 5}}}}}

	flushStarted := make(chan struct{})
	releaseFlush := make(chan struct{})
	var calls atomic.Int32
	var pausedCalls atomic.Int32
	var paused atomic.Bool
	errDisk := errors.New("disk full")

	writer := &drawingWriter{
		saveFn: func(s *notebook.Store, bookID string, before, after notebook.Drawing) error {
			if paused.Load() {
				pausedCalls.Add(1)
			}
			switch calls.Add(1) {
			case 1:
				return errDisk
			case 2:
				close(flushStarted)
				<-releaseFlush
				return errDisk
			default:
				return s.SaveDrawingChange(bookID, before, after)
			}
		},
	}

	var uiReports atomic.Int32
	writer.enqueue(store, drawingSave{bookID: id, after: s1}, func(error) {
		uiReports.Add(1)
	})
	writer.wait()
	if uiReports.Load() != 1 {
		t.Fatalf("expected initial save to report once, got %d", uiReports.Load())
	}

	flushDone := make(chan error, 1)
	go func() {
		flushDone <- writer.flush(store)
	}()
	<-flushStarted

	// suspendFlush must wait for the active flush retry to finish before returning.
	suspendDone := make(chan struct{})
	go func() {
		writer.suspendFlush()
		close(suspendDone)
	}()
	select {
	case <-suspendDone:
		t.Fatal("suspendFlush returned while active flush retry was still running")
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseFlush)
	if err := <-flushDone; !errors.Is(err, errDisk) {
		t.Fatalf("expected flush to return %v, got %v", errDisk, err)
	}
	<-suspendDone

	if uiReports.Load() != 1 {
		t.Fatalf("expected flush retry not to double-report UI error, got %d", uiReports.Load())
	}
	if _, ok := writer.latest(id); !ok {
		t.Fatal("expected failed job retained in w.failed after failed flush")
	}

	// While suspended, flush must return nil immediately without starting worker writes.
	paused.Store(true)
	if err := writer.flush(store); err != nil {
		t.Fatalf("expected suspended flush to return nil, got %v", err)
	}
	if pausedCalls.Load() != 0 {
		t.Fatalf("expected no worker writes while flush is suspended, got %d", pausedCalls.Load())
	}

	writer.resumeFlush(false)
	paused.Store(false)
	if err := writer.flush(store); err != nil {
		t.Fatalf("expected resumed flush to succeed, got %v", err)
	}
	got, err := store.ReadDrawing(id)
	if err != nil || len(got.Ink) != 1 || got.Ink[0].Points[0].X != 5 {
		t.Fatalf("expected stroke persisted after resumeFlush, got=%+v err=%v", got, err)
	}
}

func TestDrawingWriterConcurrentRaceStress(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	var inFlight atomic.Int32
	var calls atomic.Int32

	writer := &drawingWriter{
		saveFn: func(s *notebook.Store, bookID string, before, after notebook.Drawing) error {
			if n := inFlight.Add(1); n != 1 {
				t.Errorf("concurrent SaveDrawingChange detected: %d", n)
			}
			defer inFlight.Add(-1)
			// Inject periodic transient failures so flush exercises retries concurrently.
			if calls.Add(1)%4 == 1 {
				return errors.New("injected transient error")
			}
			return s.SaveDrawingChange(bookID, before, after)
		},
	}

	const bookMain = "stress-main"
	const bookTemp = "stress-temp"
	var wg sync.WaitGroup

	// Enqueue sequential strokes on bookMain.
	wg.Go(func() {
		var prev notebook.Drawing
		for i := 1; i <= 20; i++ {
			next := notebook.Drawing{Ink: append(slices.Clone(prev.Ink), inkStroke{Points: []inkPoint{{X: float32(i)}}})}
			writer.enqueue(store, drawingSave{bookID: bookMain, before: prev, after: next}, func(error) {})
			prev = next
		}
	})

	// Concurrently call flush, latest, wait, and forget on bookTemp.
	wg.Go(func() {
		for range 15 {
			_ = writer.flush(store)
		}
	})
	wg.Go(func() {
		for range 40 {
			_, _ = writer.latest(bookMain)
			_, _ = writer.latest(bookTemp)
		}
	})
	wg.Go(func() {
		for range 15 {
			writer.wait()
		}
	})
	wg.Go(func() {
		for i := 1; i <= 10; i++ {
			d := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: float32(i)}}}}}
			writer.enqueue(store, drawingSave{bookID: bookTemp, after: d}, func(error) {})
			writer.forget(bookTemp)
		}
	})

	wg.Wait()

	// Disable injected failures and do a final flush so bookMain settles completely.
	writer.mu.Lock()
	writer.saveFn = nil
	writer.mu.Unlock()
	if err := writer.flush(store); err != nil {
		t.Fatalf("final flush failed: %v", err)
	}
	writer.wait()

	got, rec, err := notebook.NewStore(dir).ReadDrawingWithRecovery(bookMain)
	if err != nil || rec.Recovered || len(got.Ink) != 20 {
		t.Fatalf("expected 20 intact strokes on %s without recovery, got=%d rec=%+v err=%v", bookMain, len(got.Ink), rec, err)
	}
	for i, stroke := range got.Ink {
		if stroke.Points[0].X != float32(i+1) {
			t.Fatalf("stroke %d out of order: got X=%v", i, stroke.Points[0].X)
		}
	}
}

func TestWorkspaceDeleteBookDrawingRetentionAndForget(t *testing.T) {
	seedBooks := func(t *testing.T, dir string) *notebook.Store {
		t.Helper()
		if err := os.WriteFile(
			filepath.Join(dir, "library.json"),
			[]byte(`{"books":[{"id":"book-a","title":"Book A"},{"id":"book-b","title":"Book B"}]}`),
			0600,
		); err != nil {
			t.Fatal(err)
		}
		store := notebook.NewStore(dir)
		if _, err := store.Read(); err != nil {
			t.Fatal(err)
		}
		return store
	}

	t.Run("DeleteBook error preserves failed drawing for subsequent flush", func(t *testing.T) {
		dir := t.TempDir()
		store := seedBooks(t, dir)
		const bookA = "book-a"
		app := &workspace{store: store}

		// Block drawings directory so the stroke fails into drawingWriter.failed.
		drawingsDir := filepath.Join(dir, "drawings")
		if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
			t.Fatal(err)
		}
		strokeA := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 11}}}}}
		app.drawingWrites.enqueue(store, drawingSave{bookID: bookA, after: strokeA}, func(error) {})
		app.drawingWrites.wait()
		if latest, ok := app.drawingWrites.latest(bookA); !ok || len(latest.Ink) != 1 {
			t.Fatalf("expected failed stroke visible before DeleteBook, got ok=%v len=%d", ok, len(latest.Ink))
		}

		// Corrupt index.json so store.DeleteBook fails closed with an error.
		indexPath := filepath.Join(dir, "index.json")
		origIndex, err := os.ReadFile(indexPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(indexPath, []byte("{corrupt"), 0600); err != nil {
			t.Fatal(err)
		}

		if _, err := app.deleteBook(bookA); err == nil {
			t.Fatal("expected deleteBook to fail when index.json is corrupt")
		}

		// Unsaved/failed stroke must NOT be forgotten on DeleteBook failure.
		if latest, ok := app.drawingWrites.latest(bookA); !ok || len(latest.Ink) != 1 || latest.Ink[0].Points[0].X != 11 {
			t.Fatalf("expected failed stroke preserved after DeleteBook error, got ok=%v drawing=%+v", ok, latest)
		}

		// Restore index.json and unblock drawings dir; subsequent flush must persist the stroke.
		if err := os.WriteFile(indexPath, origIndex, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(drawingsDir); err != nil {
			t.Fatal(err)
		}
		if err := app.drawingWrites.flush(store); err != nil {
			t.Fatalf("subsequent flush after failed DeleteBook returned error: %v", err)
		}
		got, err := notebook.NewStore(dir).ReadDrawing(bookA)
		if err != nil || len(got.Ink) != 1 || got.Ink[0].Points[0].X != 11 {
			t.Fatalf("expected stroke persisted on disk after flush, got=%+v err=%v", got, err)
		}
	})

	t.Run("DeleteBook success forgets deleted book drawing and prevents ghost file", func(t *testing.T) {
		dir := t.TempDir()
		store := seedBooks(t, dir)
		const bookA = "book-a"
		const bookB = "book-b"
		app := &workspace{store: store}

		// Block drawings directory so both books have pending failed strokes.
		drawingsDir := filepath.Join(dir, "drawings")
		if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
			t.Fatal(err)
		}
		strokeA := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 21}}}}}
		strokeB := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 22}}}}}
		app.drawingWrites.enqueue(store, drawingSave{bookID: bookA, after: strokeA}, func(error) {})
		app.drawingWrites.enqueue(store, drawingSave{bookID: bookB, after: strokeB}, func(error) {})
		app.drawingWrites.wait()

		if _, err := app.deleteBook(bookA); err != nil {
			t.Fatalf("expected deleteBook(%s) to succeed, got %v", bookA, err)
		}
		if _, ok := app.drawingWrites.latest(bookA); ok {
			t.Fatal("expected deleted book drawing forgotten after successful DeleteBook")
		}
		if latestB, ok := app.drawingWrites.latest(bookB); !ok || len(latestB.Ink) != 1 || latestB.Ink[0].Points[0].X != 22 {
			t.Fatalf("expected sibling book failed drawing preserved, got ok=%v drawing=%+v", ok, latestB)
		}

		// Unblock drawings dir and flush: bookA must not write a ghost file, while bookB persists.
		if err := os.Remove(drawingsDir); err != nil {
			t.Fatal(err)
		}
		if err := app.drawingWrites.flush(store); err != nil {
			t.Fatalf("flush after DeleteBook failed: %v", err)
		}
		gotA, err := notebook.NewStore(dir).ReadDrawing(bookA)
		if err != nil || len(gotA.Ink) != 0 {
			t.Fatalf("expected no ghost drawing for deleted book, got=%+v err=%v", gotA, err)
		}
		gotB, err := notebook.NewStore(dir).ReadDrawing(bookB)
		if err != nil || len(gotB.Ink) != 1 || gotB.Ink[0].Points[0].X != 22 {
			t.Fatalf("expected sibling book drawing persisted on disk, got=%+v err=%v", gotB, err)
		}
	})
}
