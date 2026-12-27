package notebook

import (
	"slices"
	"testing"
)

func seedLinksBook(t *testing.T, dir string) (*Store, Book) {
	t.Helper()
	store := NewStore(dir)
	book := Book{
		ID:    "links-book",
		Title: "高等数学",
		Roots: []string{"a", "b", "c"},
		Notes: []Note{
			{ID: "a", Title: "夹逼准则", Body: "Squeeze Theorem"},
			{ID: "b", Title: "单调有界准则", Body: "Monotone Convergence"},
			{ID: "c", Title: "重要极限", Body: "lim sin(x)/x"},
		},
	}
	if err := store.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
		t.Fatalf("seed book: %v", err)
	}
	return store, book
}

func findNoteByID(t *testing.T, book Book, id string) Note {
	t.Helper()
	for _, n := range book.Notes {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("note %q not found in book %q", id, book.ID)
	return Note{}
}

func TestStoreLinksSaveAddRemoveAndNormalize(t *testing.T) {
	dir := t.TempDir()
	store, book := seedLinksBook(t, dir)

	// 1. SaveNoteEdit normalizes links: trims, deduplicates, strips self-links and nonexistent IDs.
	rawLinks := []string{" b ", "a", "missing-id", "c", "b", ""}
	updated, err := store.SaveNoteEdit(book.ID, "a", NoteEdit{
		Title:       "夹逼准则",
		Body:        "Squeeze Theorem",
		BodyChanged: false,
		Links:       &rawLinks,
	})
	if err != nil {
		t.Fatalf("SaveNoteEdit: %v", err)
	}
	na := findNoteByID(t, updated, "a")
	if !slices.Equal(na.Links, []string{"b", "c"}) || !na.MetaEdited {
		t.Fatalf("unexpected links after SaveNoteEdit: links=%v metaEdited=%v", na.Links, na.MetaEdited)
	}

	// Reload from a fresh Store instance to verify disk persistence.
	reloadedBook, err := NewStore(dir).Book(book.ID)
	if err != nil {
		t.Fatalf("reload book: %v", err)
	}
	if !slices.Equal(findNoteByID(t, reloadedBook, "a").Links, []string{"b", "c"}) {
		t.Fatalf("persisted links mismatch after reload: %v", findNoteByID(t, reloadedBook, "a").Links)
	}

	// 2. AddNoteWithMeta persists normalized links.
	addedBook, newID, err := store.AddNoteWithMeta(book.ID, "a", "洛必达法则", "0/0型未定式", nil, []string{"极限"}, "b", "missing", "b", "c")
	if err != nil {
		t.Fatalf("AddNoteWithMeta: %v", err)
	}
	newNote := findNoteByID(t, addedBook, newID)
	if !slices.Equal(newNote.Links, []string{"b", "c"}) {
		t.Fatalf("unexpected new note links: %v", newNote.Links)
	}

	// 3. AddNoteLink rejects self-link and nonexistent targets.
	if _, err := store.AddNoteLink(book.ID, "b", "b"); err == nil {
		t.Fatal("expected self-link to fail")
	}
	if _, err := store.AddNoteLink(book.ID, "b", "does-not-exist"); err == nil {
		t.Fatal("expected link to nonexistent note to fail")
	}

	// AddNoteLink adds and deduplicates, setting MetaEdited.
	b1, err := store.AddNoteLink(book.ID, "b", "a")
	if err != nil {
		t.Fatalf("AddNoteLink(b->a): %v", err)
	}
	b1, err = store.AddNoteLink(book.ID, "b", "a")
	if err != nil {
		t.Fatalf("duplicate AddNoteLink(b->a): %v", err)
	}
	nb := findNoteByID(t, b1, "b")
	if !slices.Equal(nb.Links, []string{"a"}) || !nb.MetaEdited {
		t.Fatalf("unexpected b links after AddNoteLink: links=%v metaEdited=%v", nb.Links, nb.MetaEdited)
	}

	// 4. RemoveNoteLink removes target and persists.
	b2, err := store.RemoveNoteLink(book.ID, "a", "b")
	if err != nil {
		t.Fatalf("RemoveNoteLink(a->b): %v", err)
	}
	if !slices.Equal(findNoteByID(t, b2, "a").Links, []string{"c"}) {
		t.Fatalf("unexpected a links after RemoveNoteLink: %v", findNoteByID(t, b2, "a").Links)
	}
	reloadedBook, err = NewStore(dir).Book(book.ID)
	if err != nil {
		t.Fatalf("reload after RemoveNoteLink: %v", err)
	}
	if !slices.Equal(findNoteByID(t, reloadedBook, "a").Links, []string{"c"}) {
		t.Fatalf("persisted a links mismatch after RemoveNoteLink: %v", findNoteByID(t, reloadedBook, "a").Links)
	}
}

func TestDeleteNoteCleansUpDanglingLinks(t *testing.T) {
	dir := t.TempDir()
	store, book := seedLinksBook(t, dir)

	if _, err := store.AddNoteLink(book.ID, "a", "b"); err != nil {
		t.Fatalf("AddNoteLink(a->b): %v", err)
	}
	if _, err := store.AddNoteLink(book.ID, "a", "c"); err != nil {
		t.Fatalf("AddNoteLink(a->c): %v", err)
	}
	if _, err := store.AddNoteLink(book.ID, "c", "b"); err != nil {
		t.Fatalf("AddNoteLink(c->b): %v", err)
	}

	afterDelete, err := store.DeleteNote(book.ID, "b")
	if err != nil {
		t.Fatalf("DeleteNote(b): %v", err)
	}
	if got := findNoteByID(t, afterDelete, "a").Links; !slices.Equal(got, []string{"c"}) {
		t.Fatalf("expected a.Links=[c] after deleting b, got %v", got)
	}
	if got := findNoteByID(t, afterDelete, "c").Links; len(got) != 0 {
		t.Fatalf("expected c.Links empty after deleting b, got %v", got)
	}

	// Verify persisted on disk as well.
	reloaded, err := NewStore(dir).Book(book.ID)
	if err != nil {
		t.Fatalf("reload after DeleteNote: %v", err)
	}
	if got := findNoteByID(t, reloaded, "a").Links; !slices.Equal(got, []string{"c"}) {
		t.Fatalf("expected persisted a.Links=[c], got %v", got)
	}
	if got := findNoteByID(t, reloaded, "c").Links; len(got) != 0 {
		t.Fatalf("expected persisted c.Links empty, got %v", got)
	}
}

func TestReimportPreservesMetaEditedLinks(t *testing.T) {
	// 1. mergeMedia preserves links on MetaEdited notes and refreshes unedited notes.
	localBook := Book{
		ID:    "reimport-book",
		Title: "微积分",
		Roots: []string{"edited", "unedited", "target"},
		Notes: []Note{
			{ID: "edited", Title: "已编辑", Links: []string{"target"}, MetaEdited: true},
			{ID: "unedited", Title: "未编辑", Links: nil, MetaEdited: false},
			{ID: "target", Title: "目标"},
		},
	}
	sourceBook := Book{
		ID:    "reimport-book",
		Title: "微积分",
		Roots: []string{"edited", "unedited", "target"},
		Notes: []Note{
			{ID: "edited", Title: "已编辑", Links: []string{"unedited"}},
			{ID: "unedited", Title: "未编辑", Links: []string{"target"}},
			{ID: "target", Title: "目标"},
		},
	}
	mergeMedia(&localBook, sourceBook)
	if got := findNoteByID(t, localBook, "edited").Links; !slices.Equal(got, []string{"target"}) {
		t.Fatalf("mergeMedia overwrote MetaEdited links: got %v, want [target]", got)
	}
	if got := findNoteByID(t, localBook, "unedited").Links; !slices.Equal(got, []string{"target"}) {
		t.Fatalf("mergeMedia failed to update unedited links: got %v, want [target]", got)
	}

	// 2. mergeBook preserves links on MetaEdited notes during incremental archive re-import.
	mergedTarget := Book{
		ID:    "reimport-book",
		Title: "微积分",
		Roots: []string{"edited", "unedited", "target"},
		Notes: []Note{
			{ID: "edited", Title: "已编辑", Links: []string{"target"}, MetaEdited: true},
			{ID: "unedited", Title: "未编辑", Links: nil, MetaEdited: false},
			{ID: "target", Title: "目标"},
		},
	}
	mergeBookUpdate(&mergedTarget, sourceBook)
	if got := findNoteByID(t, mergedTarget, "edited").Links; !slices.Equal(got, []string{"target"}) {
		t.Fatalf("mergeBook overwrote MetaEdited links: got %v, want [target]", got)
	}
	if got := findNoteByID(t, mergedTarget, "unedited").Links; !slices.Equal(got, []string{"target"}) {
		t.Fatalf("mergeBook failed to adopt incoming links on unedited note: got %v, want [target]", got)
	}
}
