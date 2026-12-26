package notebook

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSingleBookOpsDoNotReadUnrelatedShards(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	targetBook := Book{
		ID:           "hash-target/topic-target",
		Title:        "目标笔记本",
		Source:       "target.marginpkg",
		MediaVersion: mediaVersion(""),
		PDFsScanned:  true,
		Roots:        []string{"n1"},
		Notes: []Note{
			{ID: "n1", Title: "父节点", Body: "父正文", Children: []string{"n2"}},
			{ID: "n2", Title: "子节点", Body: "子正文", ParentID: "n1"},
		},
	}
	unrelatedBook := Book{
		ID:           "hash-other/topic-other",
		Title:        "无关笔记本",
		Source:       "other.marginpkg",
		MediaVersion: mediaVersion(""),
		PDFsScanned:  true,
		Roots:        []string{"o1"},
		Notes:        []Note{{ID: "o1", Title: "其他笔记", Body: "其他正文"}},
	}
	if err := store.writeAllShards(Library{Books: []Book{targetBook, unrelatedBook}}, nil); err != nil {
		t.Fatal(err)
	}

	// Corrupt the unrelated book shard on disk. Any operation that calls s.read()
	// or opens unrelated shards will fail with a JSON unmarshal error.
	corruptPath := filepath.Join(store.booksDir(), bookFileName(unrelatedBook.ID))
	if err := os.WriteFile(corruptPath, []byte("{corrupt-json"), 0600); err != nil {
		t.Fatal(err)
	}

	// Sanity check: full library Read() must fail on the corrupt shard.
	if _, err := store.Read(); err == nil {
		t.Fatal("expected full store.Read() to fail on corrupt unrelated shard")
	}

	// 1. Store.Book reads only the target shard.
	gotBook, err := store.Book(targetBook.ID)
	if err != nil {
		t.Fatalf("Store.Book failed with corrupt unrelated shard: %v", err)
	}
	if gotBook.ID != targetBook.ID || gotBook.Title != targetBook.Title {
		t.Fatalf("unexpected book from Store.Book: %+v", gotBook)
	}

	// 2. SaveNoteWithMeta reads/writes only the target shard and returns updated Book.
	color := 4
	savedBook, err := store.SaveNoteWithMeta(targetBook.ID, "n2", "子节点-已改", "子正文-已改", &color, []string{"#重点", "重点"}, nil)
	if err != nil {
		t.Fatalf("SaveNoteWithMeta failed with corrupt unrelated shard: %v", err)
	}
	if n2 := savedBook.Notes[indexNote(&savedBook, "n2")]; n2.Title != "子节点-已改" || n2.Color == nil || *n2.Color != 4 || !slices.Equal(n2.Tags, []string{"重点"}) {
		t.Fatalf("unexpected note after SaveNoteWithMeta: %+v", n2)
	}

	// 3. AddNoteWithMeta reads/writes only the target shard and returns updated Book.
	addedBook, newNoteID, err := store.AddNoteWithMeta(targetBook.ID, "n1", "新增子笔记", "新增正文", &color, []string{"标签"})
	if err != nil {
		t.Fatalf("AddNoteWithMeta failed with corrupt unrelated shard: %v", err)
	}
	if indexNote(&addedBook, newNoteID) < 0 {
		t.Fatalf("new note %q missing from returned book", newNoteID)
	}

	// 4. AddExcerptNote reads/writes only the target shard and returns updated Book.
	clipPNG := makePNG(t, 12, 12, 5)
	excerptBook, excerptID, err := store.AddExcerptNote(targetBook.ID, ExcerptNoteInput{
		ParentID:  "n1",
		BookMD5:   "doc-1",
		BookTitle: "讲义",
		Page:      2,
		Rect:      HighlightRect{Page: 2, X: 0.1, Y: 0.2, W: 0.3, H: 0.2},
		ClipPNG:   clipPNG,
	})
	if err != nil {
		t.Fatalf("AddExcerptNote failed with corrupt unrelated shard: %v", err)
	}
	if indexNote(&excerptBook, excerptID) < 0 {
		t.Fatalf("excerpt note %q missing from returned book", excerptID)
	}

	// 5. RenameBook reads/writes only index.json and the target shard, syncing index title.
	renamedBook, err := store.RenameBook(targetBook.ID, "重命名后的目标本")
	if err != nil {
		t.Fatalf("RenameBook failed with corrupt unrelated shard: %v", err)
	}
	if renamedBook.Title != "重命名后的目标本" || renamedBook.SourceTitle != "目标笔记本" {
		t.Fatalf("unexpected renamed book: %+v", renamedBook)
	}
	idx, _, err := store.readIndex()
	if err != nil {
		t.Fatalf("readIndex failed: %v", err)
	}
	pos := slices.IndexFunc(idx.Books, func(e bookEntry) bool { return e.ID == targetBook.ID })
	if pos < 0 || idx.Books[pos].Title != "重命名后的目标本" {
		t.Fatalf("index.json title not synced after RenameBook: %+v", idx.Books)
	}

	// 6. ExportMarkdownZIPWithStats reads only the target shard.
	var zipBuf bytes.Buffer
	missing, err := store.ExportMarkdownZIPWithStats(targetBook.ID, &zipBuf)
	if err != nil {
		t.Fatalf("ExportMarkdownZIPWithStats failed with corrupt unrelated shard: %v", err)
	}
	if missing != 0 {
		t.Fatalf("expected 0 missing images, got %d", missing)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("invalid exported zip: %v", err)
	}
	if len(zr.File) != 2 || !strings.HasPrefix(zr.File[0].Name, "重命名后的目标本/") {
		t.Fatalf("unexpected zip entries: %+v", zr.File)
	}

	// 7. Media-free DeleteNote reads/writes only the target shard and skips full-library GC.
	afterDelete, err := store.DeleteNote(targetBook.ID, newNoteID)
	if err != nil {
		t.Fatalf("media-free DeleteNote failed with corrupt unrelated shard: %v", err)
	}
	if indexNote(&afterDelete, newNoteID) >= 0 {
		t.Fatalf("deleted note %q still present in returned book", newNoteID)
	}

	// 8. RecoverMedia with already-upgraded startup books does zero store reads.
	changed, err := store.RecoverMedia(t.TempDir(), []Book{renamedBook, unrelatedBook})
	if err != nil {
		t.Fatalf("RecoverMedia failed with corrupt unrelated shard: %v", err)
	}
	if changed {
		t.Fatal("expected RecoverMedia to return changed=false when no books need upgrade")
	}
}

func TestDeleteNoteWithMediaPreservesSharedMediaAndRemovesOrphaned(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := os.MkdirAll(store.mediaDir(), 0700); err != nil {
		t.Fatal(err)
	}
	sharedClip := strings.Repeat("1", 64) + ".png"
	orphanBlockImg := strings.Repeat("2", 64) + ".png"
	if err := os.WriteFile(store.MediaPath(sharedClip), makePNG(t, 8, 8, 1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.MediaPath(orphanBlockImg), makePNG(t, 8, 8, 2), 0600); err != nil {
		t.Fatal(err)
	}

	book1 := Book{
		ID:    "b1/t1",
		Title: "Book 1",
		Roots: []string{"n-shared", "n-orphan"},
		Notes: []Note{
			{ID: "n-shared", Title: "Shared Clip", Clip: sharedClip},
			{ID: "n-orphan", Title: "Orphan Block Image", Blocks: []ContentBlock{{Image: orphanBlockImg}}},
		},
	}
	book2 := Book{
		ID:    "b2/t2",
		Title: "Book 2",
		Roots: []string{"o1"},
		Notes: []Note{
			{ID: "o1", Title: "Also Uses Shared Clip", Clip: sharedClip},
		},
	}
	if err := store.writeAllShards(Library{Books: []Book{book1, book2}}, nil); err != nil {
		t.Fatal(err)
	}

	// Deleting n-shared must NOT delete sharedClip because book2 still references it.
	if _, err := store.DeleteNote(book1.ID, "n-shared"); err != nil {
		t.Fatalf("DeleteNote(n-shared) failed: %v", err)
	}
	if _, err := os.Stat(store.MediaPath(sharedClip)); err != nil {
		t.Fatalf("shared media %s should have been preserved, stat err=%v", sharedClip, err)
	}

	// Deleting n-orphan MUST delete orphanBlockImg because no book references it.
	if _, err := store.DeleteNote(book1.ID, "n-orphan"); err != nil {
		t.Fatalf("DeleteNote(n-orphan) failed: %v", err)
	}
	if _, err := os.Stat(store.MediaPath(orphanBlockImg)); !os.IsNotExist(err) {
		t.Fatalf("orphaned block image %s should have been GC'd, stat err=%v", orphanBlockImg, err)
	}
	// Shared clip must still be intact.
	if _, err := os.Stat(store.MediaPath(sharedClip)); err != nil {
		t.Fatalf("shared media %s should still exist after second delete, stat err=%v", sharedClip, err)
	}
}
