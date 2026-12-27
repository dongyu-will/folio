package notebook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestDrawingJournalReplayAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	id := "digest/topic"
	original := Stroke{Color: "#1e2530", Points: []InkPoint{{X: 2, Y: 1, Pressure: .3}}}
	legacy := Drawing{Ink: []Stroke{original}, Pages: map[string][]Stroke{"pdf:1": {original}}}
	path := store.canvasPath(id)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	oldJSON, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, oldJSON, 0600); err != nil {
		t.Fatal(err)
	}

	current, err := store.ReadDrawing(id)
	if err != nil || !reflect.DeepEqual(current, legacy) {
		t.Fatalf("legacy drawing: %+v, %v", current, err)
	}
	pageStroke := Stroke{Color: "#0a66ff", Points: []InkPoint{{X: 5, Y: 7, Pressure: .6}}}
	next := Drawing{
		Pages: map[string][]Stroke{
			"pdf:1": current.Pages["pdf:1"],
			"pdf:2": {pageStroke},
		},
	}
	if err := store.SaveDrawingChange(id, current, next); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(journalDir(path), ".mgnote-interrupted"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	reopen := NewStore(dir)
	read, err := reopen.ReadDrawing(id)
	if err != nil || len(read.Ink) != 0 || len(read.Pages["pdf:1"]) != 1 || len(read.Pages["pdf:2"]) != 1 || !reflect.DeepEqual(read.Pages["pdf:2"][0], pageStroke) {
		t.Fatalf("replay across a legacy snapshot: %+v, %v", read, err)
	}
	if rewrite, err := os.ReadFile(path); err != nil || string(rewrite) != string(oldJSON) {
		t.Fatal("one edit rewrote the legacy snapshot", err)
	}
	firstPatch := filepath.Join(journalDir(path), "00000000000000000001.json")
	first, err := os.ReadFile(firstPatch)
	if err != nil {
		t.Fatal(err)
	}

	current = next
	for i := 1; i < 130; i++ {
		next = current
		next.Ink = append(slices.Clone(current.Ink), Stroke{Points: []InkPoint{{X: float32(i)}}})
		if err := reopen.SaveDrawingChange(id, current, next); err != nil {
			t.Fatal(err)
		}
		current = next
	}
	var checkpoint drawingCheckpoint
	checkpointJSON, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(checkpointJSON, &checkpoint); err != nil || checkpoint.Sequence != 128 {
		t.Fatalf("checkpoint sequence = %d, %v", checkpoint.Sequence, err)
	}
	// Emulate a process that wrote the checkpoint and stopped before cleanup.
	if err := os.WriteFile(firstPatch, first, 0600); err != nil {
		t.Fatal(err)
	}
	recovered, err := NewStore(dir).ReadDrawing("new-digest/topic")
	if err != nil || !reflect.DeepEqual(recovered, current) {
		t.Fatalf("checkpoint contents or remaining records did not recover, %v", err)
	}
}

func TestReadDrawingAutoSalvageAndQuarantine(t *testing.T) {
	stroke := func(x float32) Stroke {
		return Stroke{Color: "#1e2530", Width: 2, Points: []InkPoint{{X: x, Y: x, Pressure: .5}}}
	}

	writePatch := func(t *testing.T, dir string, seq int, patch drawingChange) {
		t.Helper()
		data, err := json.Marshal(patch)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, "0000000000000000000"+string(rune('0'+seq))+".json")
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("sequence-gap", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const id = "gap-book"
		d0 := Drawing{}
		d1 := Drawing{Ink: []Stroke{stroke(1)}}
		if err := store.SaveDrawingChange(id, d0, d1); err != nil {
			t.Fatal(err)
		}
		jDir := journalDir(store.canvasPath(id))
		// Skip seq 2 and write seq 3.
		writePatch(t, jDir, 3, drawingChange{Ink: &sliceChange[Stroke]{At: 1, Insert: []Stroke{stroke(3)}}})

		reopen := NewStore(dir)
		got, rec, err := reopen.ReadDrawingWithRecovery(id)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if !rec.Recovered || rec.DroppedCount != 1 {
			t.Fatalf("expected recovery drop=1, got %+v", rec)
		}
		if !reflect.DeepEqual(got, d1) {
			t.Fatalf("salvaged drawing mismatch: got=%+v want=%+v", got, d1)
		}
		// Quarantined file must exist under drawings/.quarantine.
		qEntries, err := os.ReadDir(filepath.Join(dir, "drawings", ".quarantine"))
		if err != nil || len(qEntries) != 1 {
			t.Fatalf("expected 1 quarantine folder, got=%v err=%v", qEntries, err)
		}
		// Subsequent edits append cleanly on top of the salvaged checkpoint.
		d2 := Drawing{Ink: []Stroke{stroke(1), stroke(2)}}
		if err := reopen.SaveDrawingChange(id, got, d2); err != nil {
			t.Fatalf("SaveDrawingChange after salvage failed: %v", err)
		}
		final, err := NewStore(dir).ReadDrawing(id)
		if err != nil || !reflect.DeepEqual(final, d2) {
			t.Fatalf("post-salvage drawing mismatch: got=%+v err=%v", final, err)
		}
	})

	t.Run("corrupt-json-patch", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const id = "bad-json-book"
		d1 := Drawing{Ink: []Stroke{stroke(1)}}
		if err := store.SaveDrawingChange(id, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}
		jDir := journalDir(store.canvasPath(id))
		if err := os.WriteFile(filepath.Join(jDir, "00000000000000000002.json"), []byte("{truncated"), 0600); err != nil {
			t.Fatal(err)
		}
		got, rec, err := NewStore(dir).ReadDrawingWithRecovery(id)
		if err != nil || !rec.Recovered || rec.DroppedCount != 1 || !reflect.DeepEqual(got, d1) {
			t.Fatalf("got=%+v rec=%+v err=%v", got, rec, err)
		}
	})

	t.Run("out-of-bounds-multipatch-atomic", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const id = "oob-book"
		d1 := Drawing{Ink: []Stroke{stroke(1)}, Pages: map[string][]Stroke{"pdf:1": {stroke(10)}}}
		if err := store.SaveDrawingChange(id, Drawing{}, d1); err != nil {
			t.Fatal(err)
		}
		jDir := journalDir(store.canvasPath(id))
		// Valid ink mutation paired with out-of-bounds page mutation must not partially mutate d1.
		writePatch(t, jDir, 2, drawingChange{
			Ink:   &sliceChange[Stroke]{At: 1, Insert: []Stroke{stroke(2)}},
			Pages: map[string]*sliceChange[Stroke]{"pdf:1": {At: 5, Remove: 1}},
		})
		got, rec, err := NewStore(dir).ReadDrawingWithRecovery(id)
		if err != nil || !rec.Recovered || rec.DroppedCount != 1 || !reflect.DeepEqual(got, d1) {
			t.Fatalf("expected atomic reject keeping d1, got=%+v rec=%+v err=%v", got, rec, err)
		}
	})

	t.Run("corrupt-base-checkpoint-and-save-drawing-overwrite", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const id = "corrupt-base"
		path := store.canvasPath(id)
		if err := os.MkdirAll(journalDir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{corrupt"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(journalDir(path), "00000000000000000005.json"), []byte("{bad"), 0600); err != nil {
			t.Fatal(err)
		}

		// Cold SaveDrawing bypasses readDrawing and overwrites directly (full-snapshot repair path).
		repaired := Drawing{Ink: []Stroke{stroke(9)}}
		if err := NewStore(dir).SaveDrawing(id, repaired); err != nil {
			t.Fatalf("SaveDrawing overwrite on corrupt store failed: %v", err)
		}
		got, rec, err := NewStore(dir).ReadDrawingWithRecovery(id)
		if err != nil || rec.Recovered || !reflect.DeepEqual(got, repaired) {
			t.Fatalf("after SaveDrawing repair: got=%+v rec=%+v err=%v", got, rec, err)
		}

		// Now corrupt checkpoint again and verify ReadDrawingWithRecovery quarantines both checkpoint and journal.
		if err := os.WriteFile(path, []byte("{corrupt2"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(journalDir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(journalDir(path), "00000000000000000007.json"), []byte("{bad2"), 0600); err != nil {
			t.Fatal(err)
		}
		got2, rec2, err := NewStore(dir).ReadDrawingWithRecovery(id)
		if err != nil || !rec2.Recovered || rec2.DroppedCount != 2 || len(got2.Ink) != 0 {
			t.Fatalf("corrupt checkpoint recovery failed: got=%+v rec=%+v err=%v", got2, rec2, err)
		}
	})

	t.Run("os-io-error-not-swallowed", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const id = "io-err-book"
		path := store.canvasPath(id)
		// Create a directory where the checkpoint JSON file is expected so os.ReadFile fails with an I/O error.
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.ReadDrawingWithRecovery(id); err == nil {
			t.Fatal("expected OS I/O error to propagate instead of being quarantined")
		}
	})

	t.Run("legacy-recovered-checkpoint-compatibility", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		const id = "legacy-recovered-book"
		path := store.canvasPath(id)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		want := Drawing{Ink: []Stroke{stroke(4)}}
		legacyJSON, err := json.Marshal(struct {
			Drawing
			Sequence  uint64 `json:"journalSequence,omitempty"`
			Recovered bool   `json:"recovered,omitempty"`
		}{
			Drawing:   want,
			Sequence:  3,
			Recovered: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, legacyJSON, 0600); err != nil {
			t.Fatal(err)
		}

		got, rec, err := store.ReadDrawingWithRecovery(id)
		if err != nil {
			t.Fatalf("ReadDrawingWithRecovery failed on legacy checkpoint: %v", err)
		}
		if rec != (DrawingRecovery{}) {
			t.Fatalf("expected zero recovery on valid legacy checkpoint, got %+v", rec)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("legacy checkpoint drawing mismatch: got=%+v want=%+v", got, want)
		}

		// Trigger a quarantine rewrite and verify the new checkpoint omits "recovered".
		jDir := journalDir(path)
		if err := os.MkdirAll(jDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(jDir, "00000000000000000004.json"), []byte("{corrupt"), 0600); err != nil {
			t.Fatal(err)
		}
		got2, rec2, err := NewStore(dir).ReadDrawingWithRecovery(id)
		if err != nil || !rec2.Recovered || rec2.DroppedCount != 1 || !reflect.DeepEqual(got2, want) {
			t.Fatalf("quarantine recovery failed: got=%+v rec=%+v err=%v", got2, rec2, err)
		}
		assertNoRecoveredKey := func(t *testing.T, label string) {
			t.Helper()
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatalf("%s: unmarshal checkpoint: %v", label, err)
			}
			if _, exists := fields["recovered"]; exists {
				t.Fatalf("%s: unexpected \"recovered\" key in checkpoint JSON: %s", label, string(raw))
			}
		}
		assertNoRecoveredKey(t, "after quarantine rewrite")

		// Also verify SaveDrawing omits "recovered".
		updated := Drawing{Ink: []Stroke{stroke(4), stroke(5)}}
		if err := store.SaveDrawing(id, updated); err != nil {
			t.Fatalf("SaveDrawing failed: %v", err)
		}
		assertNoRecoveredKey(t, "after SaveDrawing")
	})
}
