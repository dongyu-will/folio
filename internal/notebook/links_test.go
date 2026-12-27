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
	if !slices.Equal(na.Links, []string{"b", "c"}) || !na.LinksEdited || !na.MetaEdited {
		t.Fatalf("unexpected links after SaveNoteEdit: links=%v linksEdited=%v metaEdited=%v", na.Links, na.LinksEdited, na.MetaEdited)
	}

	// Saving color/tags via SaveNoteEdit with unchanged Links must NOT set LinksEdited.
	cColor := 2
	unchangedLinks := []string(nil)
	updatedC, err := store.SaveNoteEdit(book.ID, "c", NoteEdit{
		Title: "重要极限",
		Body:  "lim sin(x)/x",
		Color: &cColor,
		Tags:  []string{"重点"},
		Links: &unchangedLinks,
	})
	if err != nil {
		t.Fatalf("SaveNoteEdit(c meta only): %v", err)
	}
	nc := findNoteByID(t, updatedC, "c")
	if !nc.MetaEdited || nc.LinksEdited {
		t.Fatalf("expected SaveNoteEdit with unchanged links to set MetaEdited only: metaEdited=%v linksEdited=%v", nc.MetaEdited, nc.LinksEdited)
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

	// AddNoteLink adds and deduplicates, setting LinksEdited without polluting MetaEdited.
	b1, err := store.AddNoteLink(book.ID, "b", "a")
	if err != nil {
		t.Fatalf("AddNoteLink(b->a): %v", err)
	}
	b1, err = store.AddNoteLink(book.ID, "b", "a")
	if err != nil {
		t.Fatalf("duplicate AddNoteLink(b->a): %v", err)
	}
	nb := findNoteByID(t, b1, "b")
	if !slices.Equal(nb.Links, []string{"a"}) || !nb.LinksEdited || nb.MetaEdited {
		t.Fatalf("unexpected b links after AddNoteLink: links=%v linksEdited=%v metaEdited=%v", nb.Links, nb.LinksEdited, nb.MetaEdited)
	}

	// 4. RemoveNoteLink removes target, persists, and keeps MetaEdited untouched.
	b2, err := store.RemoveNoteLink(book.ID, "b", "a")
	if err != nil {
		t.Fatalf("RemoveNoteLink(b->a): %v", err)
	}
	nbAfterRemove := findNoteByID(t, b2, "b")
	if len(nbAfterRemove.Links) != 0 || !nbAfterRemove.LinksEdited || nbAfterRemove.MetaEdited {
		t.Fatalf("unexpected b after RemoveNoteLink: links=%v linksEdited=%v metaEdited=%v", nbAfterRemove.Links, nbAfterRemove.LinksEdited, nbAfterRemove.MetaEdited)
	}
	b2, err = store.RemoveNoteLink(book.ID, "a", "b")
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

func TestReimportLinksEditedAndMetaEditedIndependence(t *testing.T) {
	localColor := 1
	remoteColor := 4

	makeLocal := func() Book {
		return Book{
			ID:    "reimport-book",
			Title: "微积分",
			Roots: []string{"meta-only", "links-only", "unedited", "target"},
			Notes: []Note{
				{
					ID:          "meta-only",
					Title:       "仅改颜色标签",
					Color:       &localColor,
					Tags:        []string{"本地标签"},
					Links:       []string{"unedited"},
					MetaEdited:  true,
					LinksEdited: false,
					UpdatedAt:   2000,
				},
				{
					ID:          "links-only",
					Title:       "仅改关联",
					Color:       &localColor,
					Tags:        []string{"旧标签"},
					Links:       []string{"target"},
					MetaEdited:  false,
					LinksEdited: true,
					UpdatedAt:   2000,
				},
				{
					ID:        "unedited",
					Title:     "未编辑",
					UpdatedAt: 1000,
				},
				{ID: "target", Title: "目标"},
			},
		}
	}
	sourceBook := Book{
		ID:    "reimport-book",
		Title: "微积分",
		Roots: []string{"meta-only", "links-only", "unedited", "target"},
		Notes: []Note{
			{
				ID:        "meta-only",
				Title:     "仅改颜色标签",
				Color:     &remoteColor,
				Tags:      []string{"远端标签"},
				Links:     []string{"target"},
				UpdatedAt: 1500,
			},
			{
				ID:        "links-only",
				Title:     "仅改关联",
				Color:     &remoteColor,
				Tags:      []string{"远端新标签"},
				Links:     []string{"unedited"},
				UpdatedAt: 1500,
			},
			{
				ID:        "unedited",
				Title:     "未编辑",
				Color:     &remoteColor,
				Tags:      []string{"远端标签"},
				Links:     []string{"target"},
				UpdatedAt: 1500,
			},
			{ID: "target", Title: "目标"},
		},
	}

	checkMerged := func(t *testing.T, label string, book Book) {
		t.Helper()
		// 1. MetaEdited-only note keeps local Color/Tags while adopting remote Links.
		mo := findNoteByID(t, book, "meta-only")
		if mo.Color == nil || *mo.Color != localColor || !slices.Equal(mo.Tags, []string{"本地标签"}) {
			t.Fatalf("%s meta-only lost local color/tags: color=%v tags=%v", label, mo.Color, mo.Tags)
		}
		if !slices.Equal(mo.Links, []string{"target"}) || mo.LinksEdited {
			t.Fatalf("%s meta-only failed to adopt remote links: links=%v linksEdited=%v", label, mo.Links, mo.LinksEdited)
		}
		if mo.UpdatedAt != 2000 {
			t.Fatalf("%s meta-only UpdatedAt=%d, want 2000", label, mo.UpdatedAt)
		}

		// 2. LinksEdited-only note keeps local Links while adopting remote Color/Tags and keeping UpdatedAt.
		lo := findNoteByID(t, book, "links-only")
		if !slices.Equal(lo.Links, []string{"target"}) || !lo.LinksEdited {
			t.Fatalf("%s links-only lost local links: links=%v linksEdited=%v", label, lo.Links, lo.LinksEdited)
		}
		if lo.Color == nil || *lo.Color != remoteColor || !slices.Equal(lo.Tags, []string{"远端新标签"}) || lo.MetaEdited {
			t.Fatalf("%s links-only failed to adopt remote color/tags: color=%v tags=%v metaEdited=%v", label, lo.Color, lo.Tags, lo.MetaEdited)
		}
		if lo.UpdatedAt != 2000 {
			t.Fatalf("%s links-only UpdatedAt=%d, want 2000", label, lo.UpdatedAt)
		}

		// 3. Unedited note adopts remote Color/Tags/Links/UpdatedAt.
		un := findNoteByID(t, book, "unedited")
		if un.Color == nil || *un.Color != remoteColor || !slices.Equal(un.Links, []string{"target"}) || un.UpdatedAt != 1500 {
			t.Fatalf("%s unedited note did not refresh: color=%v links=%v updatedAt=%d", label, un.Color, un.Links, un.UpdatedAt)
		}
	}

	localMedia := makeLocal()
	mergeMedia(&localMedia, sourceBook)
	checkMerged(t, "mergeMedia", localMedia)

	localUpdate := makeLocal()
	mergeBookUpdate(&localUpdate, sourceBook)
	checkMerged(t, "mergeBookUpdate", localUpdate)
}
