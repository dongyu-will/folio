package notebook

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type InkPoint struct {
	X, Y     float32
	Pressure float32
}

type Stroke struct {
	Points []InkPoint
	Color  string
	Width  float32
	Marker bool `json:",omitempty"`
}

type Drawing struct {
	Ink   []Stroke            `json:"ink,omitempty"`
	Pages map[string][]Stroke `json:"pages,omitempty"`
}

func drawingFileName(bookID string) string {
	return fmt.Sprintf("%x.json", sha256.Sum256([]byte(drawingStorageKey(bookID))))
}

func (s *Store) canvasPath(bookID string) string {
	return filepath.Join(s.dir, "drawings", drawingFileName(bookID))
}

// DrawingRecovery reports whether ReadDrawingWithRecovery salvaged a valid
// prefix after isolating damaged checkpoint or journal files.
// Recovered is true only on the read that performed quarantine; FromSalvage
// remains true until a clean full-snapshot SaveDrawing replaces the drawing.
type DrawingRecovery struct {
	Recovered    bool
	FromSalvage  bool
	DroppedCount int
}

func (s *Store) ReadDrawing(bookID string) (Drawing, error) {
	drawing, _, err := s.ReadDrawingWithRecovery(bookID)
	return drawing, err
}

func (s *Store) ReadDrawingWithRecovery(bookID string) (Drawing, DrawingRecovery, error) {
	s.drawingMu.Lock()
	defer s.drawingMu.Unlock()
	return s.readDrawing(s.canvasPath(bookID))
}

type drawingCheckpoint struct {
	Drawing
	Sequence  uint64 `json:"journalSequence,omitempty"`
	Recovered bool   `json:"recovered,omitempty"`
}

type drawingJournal struct {
	sequence, checkpoint uint64
	bytes                int64
	recovered            bool
}

type sliceChange[T any] struct {
	At     int
	Remove int
	Insert []T `json:",omitempty"`
}

type drawingChange struct {
	Ink   *sliceChange[Stroke]            `json:"ink,omitempty"`
	Pages map[string]*sliceChange[Stroke] `json:"pages,omitempty"`
}

func changeSlice[T any](before, after []T, equal func(T, T) bool) *sliceChange[T] {
	if len(before) == len(after) && (len(before) == 0 || &before[0] == &after[0]) {
		return nil
	}
	first := 0
	for first < min(len(before), len(after)) && equal(before[first], after[first]) {
		first++
	}
	oldEnd, newEnd := len(before), len(after)
	if first == oldEnd && first == newEnd {
		return nil
	}
	for oldEnd > first && newEnd > first && equal(before[oldEnd-1], after[newEnd-1]) {
		oldEnd--
		newEnd--
	}
	return &sliceChange[T]{At: first, Remove: oldEnd - first, Insert: after[first:newEnd]}
}

func (c *sliceChange[T]) validate(targetLen int) error {
	if c == nil {
		return nil
	}
	if c.At < 0 || c.At > targetLen || c.Remove < 0 || c.Remove > targetLen-c.At {
		return errors.New("手写日志位置无效")
	}
	return nil
}

func (c *sliceChange[T]) apply(target []T) ([]T, error) {
	if err := c.validate(len(target)); err != nil {
		return nil, err
	}
	if c == nil {
		return target, nil
	}
	return slices.Replace(target, c.At, c.At+c.Remove, c.Insert...), nil
}

func sameStroke(a, b Stroke) bool {
	if a.Color != b.Color || a.Width != b.Width || a.Marker != b.Marker || len(a.Points) != len(b.Points) {
		return false
	}
	return len(a.Points) == 0 || &a.Points[0] == &b.Points[0] || slices.Equal(a.Points, b.Points)
}

func diffDrawing(before, after Drawing) drawingChange {
	change := drawingChange{
		Ink: changeSlice(before.Ink, after.Ink, sameStroke),
	}
	addPage := func(key string, old, next []Stroke) {
		if patch := changeSlice(old, next, sameStroke); patch != nil {
			if change.Pages == nil {
				change.Pages = make(map[string]*sliceChange[Stroke])
			}
			change.Pages[key] = patch
		}
	}
	for key, strokes := range after.Pages {
		addPage(key, before.Pages[key], strokes)
	}
	for key, strokes := range before.Pages {
		if _, ok := after.Pages[key]; !ok {
			addPage(key, strokes, nil)
		}
	}
	return change
}

func (c drawingChange) validate(d *Drawing) error {
	if err := c.Ink.validate(len(d.Ink)); err != nil {
		return err
	}
	for key, change := range c.Pages {
		if err := change.validate(len(d.Pages[key])); err != nil {
			return err
		}
	}
	return nil
}

func (c drawingChange) apply(d *Drawing) error {
	if err := c.validate(d); err != nil {
		return err
	}
	var err error
	if d.Ink, err = c.Ink.apply(d.Ink); err != nil {
		return err
	}
	for key, change := range c.Pages {
		strokes, err := change.apply(d.Pages[key])
		if err != nil {
			return err
		}
		if len(strokes) == 0 {
			delete(d.Pages, key)
		} else {
			if d.Pages == nil {
				d.Pages = make(map[string][]Stroke)
			}
			d.Pages[key] = strokes
		}
	}
	return nil
}

func journalDir(path string) string { return strings.TrimSuffix(path, ".json") + ".journal" }

func journalSequence(name string) (uint64, bool) {
	raw, ok := strings.CutSuffix(name, ".json")
	if !ok || len(raw) != 20 {
		return 0, false
	}
	seq, err := strconv.ParseUint(raw, 10, 64)
	return seq, err == nil && seq > 0
}

func (s *Store) quarantineDrawingFiles(basePath string, files []string) error {
	if len(files) == 0 {
		return nil
	}
	root := filepath.Join(s.dir, "drawings", ".quarantine")
	if err := s.mkdirAllSynced(root); err != nil {
		return err
	}
	stem := strings.TrimSuffix(filepath.Base(basePath), ".json")
	stamp := time.Now().UTC().Format("20060102-150405.000000000")
	destDir, err := os.MkdirTemp(root, stem+"-"+stamp+"-*")
	if err != nil {
		return err
	}
	var srcDirs []string
	for _, src := range files {
		if err := os.Rename(src, filepath.Join(destDir, filepath.Base(src))); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		srcDir := filepath.Clean(filepath.Dir(src))
		if !slices.Contains(srcDirs, srcDir) {
			srcDirs = append(srcDirs, srcDir)
		}
	}
	if err := syncDirFn(destDir); err != nil {
		return err
	}
	if err := syncDirFn(root); err != nil {
		return err
	}
	for _, srcDir := range srcDirs {
		if err := syncDirFn(srcDir); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) nextDrawingSequenceLocked(path string) uint64 {
	seq := s.drawingJournals[path].sequence
	if data, err := os.ReadFile(path); err == nil {
		var base drawingCheckpoint
		if json.Unmarshal(data, &base) == nil && base.Sequence > seq {
			seq = base.Sequence
		}
	}
	if entries, err := os.ReadDir(journalDir(path)); err == nil {
		for _, entry := range entries {
			if s, ok := journalSequence(entry.Name()); ok && s > seq {
				seq = s
			}
		}
	}
	return seq
}

func (s *Store) readDrawing(path string) (Drawing, DrawingRecovery, error) {
	dir := journalDir(path)
	var base drawingCheckpoint
	baseCorrupt := false
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &base); err != nil {
			baseCorrupt = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Drawing{}, DrawingRecovery{}, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Drawing{}, DrawingRecovery{}, err
	}
	if baseCorrupt {
		seq := s.drawingJournals[path].sequence
		quarantined := []string{path}
		for _, entry := range entries {
			if entrySeq, ok := journalSequence(entry.Name()); ok {
				if entrySeq > seq {
					seq = entrySeq
				}
				quarantined = append(quarantined, filepath.Join(dir, entry.Name()))
			}
		}
		if err := s.quarantineDrawingFiles(path, quarantined); err != nil {
			return Drawing{}, DrawingRecovery{}, err
		}
		if err := s.writeDrawingCheckpointWithFlag(path, Drawing{}, seq, true); err != nil {
			return Drawing{}, DrawingRecovery{}, err
		}
		if s.drawingJournals == nil {
			s.drawingJournals = make(map[string]drawingJournal)
		}
		s.drawingJournals[path] = drawingJournal{sequence: seq, checkpoint: seq, recovered: true}
		return Drawing{}, DrawingRecovery{Recovered: true, FromSalvage: true, DroppedCount: len(quarantined)}, nil
	}

	state := drawingJournal{sequence: base.Sequence, checkpoint: base.Sequence, recovered: base.Recovered}
	corruptAt := -1
	for i, entry := range entries {
		seq, ok := journalSequence(entry.Name())
		if !ok || seq <= base.Sequence {
			continue
		}
		if seq != state.sequence+1 {
			corruptAt = i
			break
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return Drawing{}, DrawingRecovery{}, err
		}
		var change drawingChange
		if err := json.Unmarshal(data, &change); err != nil {
			corruptAt = i
			break
		}
		if err := change.apply(&base.Drawing); err != nil {
			corruptAt = i
			break
		}
		state.sequence, state.bytes = seq, state.bytes+int64(len(data))
	}
	if corruptAt >= 0 {
		var tailFiles []string
		for _, entry := range entries[corruptAt:] {
			if seq, ok := journalSequence(entry.Name()); ok && seq > state.sequence {
				tailFiles = append(tailFiles, filepath.Join(dir, entry.Name()))
			}
		}
		if err := s.quarantineDrawingFiles(path, tailFiles); err != nil {
			return Drawing{}, DrawingRecovery{}, err
		}
		if err := s.writeDrawingCheckpointWithFlag(path, base.Drawing, state.sequence, true); err != nil {
			return Drawing{}, DrawingRecovery{}, err
		}
		state.checkpoint, state.bytes, state.recovered = state.sequence, 0, true
		if s.drawingJournals == nil {
			s.drawingJournals = make(map[string]drawingJournal)
		}
		s.drawingJournals[path] = state
		return base.Drawing, DrawingRecovery{Recovered: true, FromSalvage: true, DroppedCount: len(tailFiles)}, nil
	}
	if s.drawingJournals == nil {
		s.drawingJournals = make(map[string]drawingJournal)
	}
	s.drawingJournals[path] = state
	return base.Drawing, DrawingRecovery{FromSalvage: state.recovered}, nil
}

// SaveDrawingChange persists the transition from the last saved state.
// The caller keeps the before and after snapshots immutable during the call.
func (s *Store) SaveDrawingChange(bookID string, before, after Drawing) error {
	change := diffDrawing(before, after)
	if change.Ink == nil && change.Pages == nil {
		return nil
	}
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	s.drawingMu.Lock()
	defer s.drawingMu.Unlock()
	path := s.canvasPath(bookID)
	state, ok := s.drawingJournals[path]
	if !ok {
		if _, _, err := s.readDrawing(path); err != nil {
			return err
		}
		state = s.drawingJournals[path]
	}
	dir := journalDir(path)
	if err := s.mkdirAllSynced(dir); err != nil {
		return err
	}
	seq := state.sequence + 1
	if err := WriteFile(filepath.Join(dir, fmt.Sprintf("%020d.json", seq)), data); err != nil {
		return err
	}
	state.sequence, state.bytes = seq, state.bytes+int64(len(data))
	// Each patch is already durable. A checkpoint only limits recovery work.
	if (seq-state.checkpoint >= 128 && seq%32 == 0 || state.bytes > 8<<20 && seq%8 == 0) && s.writeDrawingCheckpointWithFlag(path, after, seq, state.recovered) == nil {
		state.checkpoint, state.bytes = seq, 0
	}
	s.drawingJournals[path] = state
	return nil
}

func (s *Store) SaveDrawing(bookID string, drawing Drawing) error {
	s.drawingMu.Lock()
	defer s.drawingMu.Unlock()
	path := s.canvasPath(bookID)
	// Bypass readDrawing so full-snapshot overwrites recover corrupt journals directly.
	seq := s.nextDrawingSequenceLocked(path)
	if err := s.writeDrawingCheckpoint(path, drawing, seq); err != nil {
		return err
	}
	if s.drawingJournals == nil {
		s.drawingJournals = make(map[string]drawingJournal)
	}
	s.drawingJournals[path] = drawingJournal{sequence: seq, checkpoint: seq}
	return nil
}

func (s *Store) writeDrawingCheckpoint(path string, drawing Drawing, seq uint64) error {
	return s.writeDrawingCheckpointWithFlag(path, drawing, seq, false)
}

func (s *Store) writeDrawingCheckpointWithFlag(path string, drawing Drawing, seq uint64, recovered bool) error {
	data, err := json.Marshal(drawingCheckpoint{Drawing: drawing, Sequence: seq, Recovered: recovered})
	if err != nil {
		return err
	}
	if err := s.mkdirAllSynced(filepath.Dir(path)); err != nil {
		return err
	}
	if err := WriteFile(path, data); err != nil {
		return err
	}
	// Any entries left after a crash are covered by journalSequence.
	_ = os.RemoveAll(journalDir(path))
	return nil
}

func (s *Store) deleteDrawing(bookID string) {
	s.drawingMu.Lock()
	defer s.drawingMu.Unlock()
	path := s.canvasPath(bookID)
	_ = os.Remove(path)
	_ = os.RemoveAll(journalDir(path))
	delete(s.drawingJournals, path)
}
