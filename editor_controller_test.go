package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

// newParentBenchWorkspace constructs a synthetic workspace with total notes
// split into two top-level branches of size total/2 (one subtree of size S = N/2
// under "b0-0", and the remaining notes under "b1-0").
func newParentBenchWorkspace(tb testing.TB, total int) (*workspace, string) {
	tb.Helper()
	if total < 2 {
		total = 2
	}
	subSize := total / 2
	notes := make([]notebook.Note, 0, total)

	buildBranch := func(prefix string, count int) string {
		rootID := prefix + "-0"
		kidsByIdx := make([][]string, count)
		for i := 1; i < count; i++ {
			parentIdx := (i - 1) / 4
			cid := fmt.Sprintf("%s-%d", prefix, i)
			kidsByIdx[parentIdx] = append(kidsByIdx[parentIdx], cid)
		}
		for i := range count {
			id := fmt.Sprintf("%s-%d", prefix, i)
			notes = append(notes, notebook.Note{
				ID:       id,
				Title:    fmt.Sprintf("节点 %s", id),
				Children: kidsByIdx[i],
			})
		}
		return rootID
	}

	b0 := buildBranch("b0", subSize)
	b1 := buildBranch("b1", total-subSize)
	book := notebook.Book{
		ID:    "bench-parent",
		Title: "父节点候选基准",
		Roots: []string{b0, b1},
		Notes: notes,
	}
	app := &workspace{}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	return app, b0
}

func TestDescendantsMatchesIsDescendantAndEdgeCases(t *testing.T) {
	t.Run("empty rootID", func(t *testing.T) {
		got := notebook.Descendants("", func(id string) []string {
			return []string{"a", "b"}
		})
		if len(got) != 0 {
			t.Fatalf("expected empty map for empty rootID, got %v", got)
		}
	})

	t.Run("nil childrenOf", func(t *testing.T) {
		got := notebook.Descendants("a", nil)
		if !got["a"] || len(got) != 1 {
			t.Fatalf("expected only rootID when childrenOf is nil, got %v", got)
		}
		if !notebook.IsDescendant("a", "a", nil) || notebook.IsDescendant("a", "b", nil) {
			t.Fatal("IsDescendant contract changed for nil childrenOf")
		}
	})

	t.Run("tree disconnected and cyclic child graph", func(t *testing.T) {
		kids := map[string][]string{
			"a":    {"b", "c", ""},
			"b":    {"d", "a"}, // cycle back to root
			"c":    {"e"},
			"d":    {"d"}, // self-loop
			"e":    {"b"}, // cross-branch cycle
			"iso1": {"iso2"},
			"iso2": {"iso1"},
		}
		childrenOf := func(id string) []string { return kids[id] }
		allIDs := []string{"a", "b", "c", "d", "e", "iso1", "iso2", "missing"}

		for _, root := range allIDs {
			got := notebook.Descendants(root, childrenOf)
			for _, cand := range allIDs {
				want := notebook.IsDescendant(root, cand, childrenOf)
				if got[cand] != want {
					t.Fatalf("Descendants(%q)[%q] = %v, want %v (IsDescendant)", root, cand, got[cand], want)
				}
			}
			if got[""] {
				t.Fatalf("Descendants(%q) should not contain empty ID", root)
			}
		}
	})
}

func TestValidParentCandidatesParityAndOrder(t *testing.T) {
	book := notebook.Book{
		ID:    "parent-parity",
		Title: "层级测试",
		Roots: []string{"r1", "r2"},
		Notes: []notebook.Note{
			{ID: "r1", Title: "分支一", Children: []string{"n1", "n2"}},
			{ID: "n1", Title: "节点1", Children: []string{"n1a", "n1b"}},
			{ID: "n1a", Title: "节点1a"},
			{ID: "n1b", Title: "节点1b", Children: []string{"n1b1"}},
			{ID: "n1b1", Title: "节点1b1"},
			{ID: "n2", Title: "节点2"},
			{ID: "r2", Title: "分支二", Children: []string{"n3"}},
			{ID: "n3", Title: "节点3"},
		},
	}
	app := &workspace{}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	for _, target := range app.tree.order {
		got := app.validParentCandidates(target)
		var want []string
		for _, id := range app.tree.order {
			if id == "" || id == app.tree.root || app.isDescendantOf(target, id) {
				continue
			}
			want = append(want, id)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("validParentCandidates(%q) = %v, want %v", target, got, want)
		}
	}

	// Single-root collapsed tree (tree.root != "").
	collapsed := notebook.Book{
		ID:    "collapsed-root",
		Title: "单根测试",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "单根测试", Children: []string{"a", "b"}},
			{ID: "a", Title: "A", Children: []string{"a1"}},
			{ID: "a1", Title: "A1"},
			{ID: "b", Title: "B"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{collapsed}}, collapsed.ID)
	if app.tree.root != "root" {
		t.Fatalf("expected collapsed tree.root=root, got %q", app.tree.root)
	}
	got := app.validParentCandidates("a")
	want := []string{"b"}
	if !slices.Equal(got, want) {
		t.Fatalf("collapsed validParentCandidates(a) = %v, want %v", got, want)
	}
}

func TestNoteDepthsParityAndCycleSafety(t *testing.T) {
	t.Run("standard multi-level tree", func(t *testing.T) {
		app, _ := newParentBenchWorkspace(t, 200)
		depths := app.noteDepths()
		for _, id := range app.tree.order {
			want := app.noteDepth(id)
			if depths[id] != want {
				t.Fatalf("noteDepths()[%q] = %d, want %d", id, depths[id], want)
			}
		}
	})

	t.Run("out-of-order disconnected and cyclic parent graphs", func(t *testing.T) {
		app := &workspace{}
		app.tree = noteTree{
			root: "root",
			// Intentionally reverse / mixed order with disconnected nodes and cycles.
			order: []string{
				"leaf", "mid", "top",
				"tail2", "tail1", "cycA", "cycB", "cycC",
				"self",
				"pair1", "pair2",
				"orphanChild",
			},
			parent: map[string]string{
				"top":         "root",
				"mid":         "top",
				"leaf":        "mid",
				"tail2":       "tail1",
				"tail1":       "cycA",
				"cycA":        "cycB",
				"cycB":        "cycC",
				"cycC":        "cycA",
				"self":        "self",
				"pair1":       "pair2",
				"pair2":       "pair1",
				"orphanChild": "missingParent",
			},
		}
		depths := app.noteDepths()
		for _, id := range app.tree.order {
			want := app.noteDepth(id)
			if depths[id] != want {
				t.Fatalf("noteDepths()[%q] = %d, want %d", id, depths[id], want)
			}
		}
	})
}

func TestValidParentCandidatesLinearAllocations(t *testing.T) {
	appSmall, targetSmall := newParentBenchWorkspace(t, 500)
	appLarge, targetLarge := newParentBenchWorkspace(t, 2000)

	allocsSmall := testing.AllocsPerRun(5, func() {
		cands := appSmall.validParentCandidates(targetSmall)
		if len(cands) != 250 {
			t.Fatalf("unexpected small candidates len=%d", len(cands))
		}
	})
	allocsLarge := testing.AllocsPerRun(5, func() {
		cands := appLarge.validParentCandidates(targetLarge)
		if len(cands) != 1000 {
			t.Fatalf("unexpected large candidates len=%d", len(cands))
		}
	})

	// O(N * S) produced ~7,576 allocs at N=500 and ~41,700 allocs at N=2,000.
	// Linear Descendants + preallocated result stays O(log N) map/stack growth (~30-80 allocs).
	if allocsLarge > 250 {
		t.Fatalf("validParentCandidates allocated too many objects at N=2000: %.1f allocs/op (small=%.1f)", allocsLarge, allocsSmall)
	}
	if allocsSmall > 0 && allocsLarge > allocsSmall*6 {
		t.Fatalf("validParentCandidates allocations scaled super-linearly: small(N=500)=%.1f large(N=2000)=%.1f", allocsSmall, allocsLarge)
	}
}

func TestEditorParentPickerLazyLoading(t *testing.T) {
	app, targetID := newParentBenchWorkspace(t, 500)
	app.store = notebook.NewStore(t.TempDir())

	candidateCalls := 0
	app.onParentCandidates = func(string) {
		candidateCalls++
	}

	app.selected = targetID
	app.page = detail
	app.startEditNote()

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()
	tester.Frame()

	// Opening the editor while parentOpenSig is false must NOT compute candidates.
	if candidateCalls != 0 {
		t.Fatalf("expected 0 validParentCandidates calls on editor open, got %d", candidateCalls)
	}

	// Verify initial button label shows top-level fallback without building candidates.
	if _, ok := tester.AccessNamed("选择上级笔记"); !ok {
		t.Fatal("expected parent picker button 选择上级笔记 to be rendered")
	}

	// Scroll to parent picker and click to open it; candidates should load once.
	tester.Scroll(ui.Point{X: 640, Y: 360}, 0, 1200)
	tester.Frame()
	if err := tester.Click("选择上级笔记"); err != nil {
		t.Fatalf("open parent picker: %v", err)
	}
	tester.Frame()
	if candidateCalls != 1 {
		t.Fatalf("expected exactly 1 validParentCandidates call after opening picker, got %d", candidateCalls)
	}

	// Typing in the search field should reuse cached candidates without recomputing.
	if err := tester.Click("搜索上级笔记"); err != nil {
		t.Fatalf("focus parent search input: %v", err)
	}
	tester.Type("b1-249")
	tester.Frame()
	if candidateCalls != 1 {
		t.Fatalf("expected search filter to reuse cached candidates, got %d calls", candidateCalls)
	}

	// Selecting a candidate updates draftParent and closes the popover.
	if err := tester.Click("节点 b1-249"); err != nil {
		t.Fatalf("select parent candidate: %v", err)
	}
	tester.Frame()
	if app.draftParent != "b1-249" {
		t.Fatalf("expected draftParent=b1-249, got %q", app.draftParent)
	}

	// Switching to a different note in editNote mode starts fresh without eager scan.
	app.editMode = editNone
	app.selected = "b1-0"
	app.startEditNote()
	tester.Frame()
	if candidateCalls != 1 {
		t.Fatalf("expected no eager candidate scan when switching edited note, got %d calls", candidateCalls)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("editor lazy parent picker untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("editor lazy parent picker owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("editor lazy parent picker static effects: %v", se)
	}
}

func BenchmarkValidParentCandidates(b *testing.B) {
	for _, n := range []int{500, 2000, 5000} {
		b.Run(fmt.Sprintf("N=%d", n), func(b *testing.B) {
			app, targetID := newParentBenchWorkspace(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				cands := app.validParentCandidates(targetID)
				if len(cands) == 0 {
					b.Fatal("expected non-empty parent candidates")
				}
			}
		})
	}
}
