package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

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
