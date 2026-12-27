package notebook

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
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

func TestMismatchedShardRejectedWithoutDiskMutation(t *testing.T) {
	store := NewStore(t.TempDir())

	bookA := Book{
		ID:    "hash-a/topic-a",
		Title: "笔记本 A",
		Roots: []string{"shared-note"},
		Notes: []Note{
			{ID: "shared-note", Title: "A 的笔记", Body: "A 的正文"},
		},
		Documents: []Document{
			{ID: "doc-1", Title: "文档 A", LastPage: 1},
		},
	}
	bookB := Book{
		ID:    "hash-b/topic-b",
		Title: "笔记本 B",
		Roots: []string{"shared-note"},
		Notes: []Note{
			{ID: "shared-note", Title: "B 的笔记", Body: "B 的正文"},
		},
		Documents: []Document{
			{ID: "doc-1", Title: "文档 B", LastPage: 2},
		},
	}
	if err := store.writeAllShards(Library{Books: []Book{bookA, bookB}}, nil); err != nil {
		t.Fatal(err)
	}

	// Point A's index entry at B's valid shard on disk.
	idx, _, err := store.readIndex()
	if err != nil {
		t.Fatal(err)
	}
	posA := slices.IndexFunc(idx.Books, func(e bookEntry) bool { return e.ID == bookA.ID })
	if posA < 0 {
		t.Fatalf("missing index entry for %q", bookA.ID)
	}
	idx.Books[posA].File = bookFileName(bookB.ID)
	if err := store.writeIndex(idx); err != nil {
		t.Fatal(err)
	}

	indexPath := store.indexPath()
	shardAPath := filepath.Join(store.booksDir(), bookFileName(bookA.ID))
	shardBPath := filepath.Join(store.booksDir(), bookFileName(bookB.ID))

	readBytes := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return b
	}
	origIndex := readBytes(indexPath)
	origShardA := readBytes(shardAPath)
	origShardB := readBytes(shardBPath)

	assertMismatchErr := func(op string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s unexpectedly succeeded on mismatched shard", op)
		}
		if !strings.Contains(err.Error(), bookA.ID) || !strings.Contains(err.Error(), bookB.ID) {
			t.Fatalf("%s error should include both requested and decoded IDs, got: %v", op, err)
		}
	}

	// 1. Read
	_, err = store.Book(bookA.ID)
	assertMismatchErr("Book", err)

	// 2. Export
	var zipBuf bytes.Buffer
	_, err = store.ExportMarkdownZIPWithStats(bookA.ID, &zipBuf)
	assertMismatchErr("ExportMarkdownZIPWithStats", err)

	// 3. Rename
	_, err = store.RenameBook(bookA.ID, "篡改后的标题")
	assertMismatchErr("RenameBook", err)

	// 4. DeleteNote
	_, err = store.DeleteNote(bookA.ID, "shared-note")
	assertMismatchErr("DeleteNote", err)

	// 5. SaveNote
	_, err = store.SaveNote(bookA.ID, "shared-note", "篡改标题", "篡改正文")
	assertMismatchErr("SaveNote", err)

	// 6. AddNote
	_, _, err = store.AddNote(bookA.ID, "shared-note", "新增笔记", "正文")
	assertMismatchErr("AddNote", err)

	// 7. SaveDocumentPage
	err = store.SaveDocumentPage(bookA.ID, "doc-1", 9)
	assertMismatchErr("SaveDocumentPage", err)

	// Verify neither index.json nor either shard file changed on disk.
	if got := readBytes(indexPath); !bytes.Equal(got, origIndex) {
		t.Fatalf("index.json was modified on mismatch:\nwant: %s\ngot:  %s", origIndex, got)
	}
	if got := readBytes(shardAPath); !bytes.Equal(got, origShardA) {
		t.Fatalf("shard A was modified on mismatch:\nwant: %s\ngot:  %s", origShardA, got)
	}
	if got := readBytes(shardBPath); !bytes.Equal(got, origShardB) {
		t.Fatalf("shard B was modified on mismatch:\nwant: %s\ngot:  %s", origShardB, got)
	}

	// Verify B itself remains valid and readable.
	gotB, err := store.Book(bookB.ID)
	if err != nil {
		t.Fatalf("Book(B) failed: %v", err)
	}
	if gotB.ID != bookB.ID || gotB.Title != bookB.Title || len(gotB.Notes) != 1 || gotB.Notes[0].Title != "B 的笔记" {
		t.Fatalf("Book(B) unexpectedly altered: %+v", gotB)
	}
}

func TestMissingBookStatesDistinct(t *testing.T) {
	store := NewStore(t.TempDir())

	keptBook := Book{
		ID:        "hash-kept/topic-kept",
		Title:     "保留的笔记本",
		Roots:     []string{"k1"},
		Notes:     []Note{{ID: "k1", Title: "保留笔记", Body: "正文"}},
		Documents: []Document{{ID: "doc-kept", Title: "保留文档", LastPage: 1}},
	}
	removedBook := Book{
		ID:        "hash-removed/topic-removed",
		Title:     "已删除的笔记本",
		Roots:     []string{"r1"},
		Notes:     []Note{{ID: "r1", Title: "已删笔记", Body: "正文"}},
		Documents: []Document{{ID: "doc-removed", Title: "已删文档", LastPage: 1}},
	}
	brokenBook := Book{
		ID:        "hash-broken/topic-broken",
		Title:     "分片缺失的笔记本",
		Roots:     []string{"b1"},
		Notes:     []Note{{ID: "b1", Title: "缺失笔记", Body: "正文"}},
		Documents: []Document{{ID: "doc-broken", Title: "缺失文档", LastPage: 1}},
	}
	if err := store.writeAllShards(Library{Books: []Book{keptBook, removedBook, brokenBook}}, nil); err != nil {
		t.Fatal(err)
	}

	// State 1: Legitimately removed book (absent from index.json).
	if _, err := store.DeleteBook(removedBook.ID); err != nil {
		t.Fatalf("DeleteBook failed: %v", err)
	}

	// State 2: Indexed-but-missing shard file on disk.
	if err := os.Remove(filepath.Join(store.booksDir(), bookFileName(brokenBook.ID))); err != nil {
		t.Fatalf("remove brokenBook shard: %v", err)
	}

	// Absent index entry: SaveDocumentPage is a benign no-op; other ops return not-found (not os.ErrNotExist).
	if err := store.SaveDocumentPage(removedBook.ID, "doc-removed", 4); err != nil {
		t.Fatalf("SaveDocumentPage on legitimately removed book should succeed, got: %v", err)
	}
	if _, err := store.Book(removedBook.ID); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Book on absent index entry: expected not-found error without os.ErrNotExist, got: %v", err)
	}
	if _, err := store.RenameBook(removedBook.ID, "新标题"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RenameBook on absent index entry: expected not-found error without os.ErrNotExist, got: %v", err)
	}
	if _, err := store.DeleteNote(removedBook.ID, "r1"); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DeleteNote on absent index entry: expected not-found error without os.ErrNotExist, got: %v", err)
	}
	var absentZip bytes.Buffer
	if _, err := store.ExportMarkdownZIPWithStats(removedBook.ID, &absentZip); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ExportMarkdownZIPWithStats on absent index entry: expected not-found error without os.ErrNotExist, got: %v", err)
	}

	// Indexed-but-missing shard file: all ops (including SaveDocumentPage) must fail and preserve os.ErrNotExist.
	if err := store.SaveDocumentPage(brokenBook.ID, "doc-broken", 4); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("SaveDocumentPage on missing indexed shard: expected os.ErrNotExist, got: %v", err)
	}
	if _, err := store.Book(brokenBook.ID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Book on missing indexed shard: expected os.ErrNotExist, got: %v", err)
	}
	if _, err := store.RenameBook(brokenBook.ID, "新标题"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("RenameBook on missing indexed shard: expected os.ErrNotExist, got: %v", err)
	}
	if _, err := store.DeleteNote(brokenBook.ID, "b1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DeleteNote on missing indexed shard: expected os.ErrNotExist, got: %v", err)
	}
	var brokenZip bytes.Buffer
	if _, err := store.ExportMarkdownZIPWithStats(brokenBook.ID, &brokenZip); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ExportMarkdownZIPWithStats on missing indexed shard: expected os.ErrNotExist, got: %v", err)
	}

	// Unrelated valid book remains unaffected.
	if err := store.SaveDocumentPage(keptBook.ID, "doc-kept", 7); err != nil {
		t.Fatalf("SaveDocumentPage on keptBook failed: %v", err)
	}
	gotKept, err := store.Book(keptBook.ID)
	if err != nil {
		t.Fatalf("Book(keptBook) failed: %v", err)
	}
	if len(gotKept.Documents) != 1 || gotKept.Documents[0].LastPage != 7 {
		t.Fatalf("keptBook LastPage not persisted: %+v", gotKept.Documents)
	}
}

func TestSaveDocumentPageSidecarPersistenceAndNoShardRewrite(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	book := Book{
		ID:        "hash-sidecar/topic-sidecar",
		Title:     "侧车测试本",
		Roots:     []string{"n1"},
		Notes:     []Note{{ID: "n1", Title: "笔记 1", Body: "正文内容"}},
		Documents: []Document{{ID: "doc-1", Title: "讲义.pdf", LastPage: 1, LastPageUpdatedAt: 100}},
	}
	if err := store.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
		t.Fatal(err)
	}

	shardPath := filepath.Join(store.booksDir(), bookFileName(book.ID))
	fixedTime := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(shardPath, fixedTime, fixedTime); err != nil {
		t.Fatal(err)
	}
	origShardBytes, err := os.ReadFile(shardPath)
	if err != nil {
		t.Fatal(err)
	}
	origInfo, err := os.Stat(shardPath)
	if err != nil {
		t.Fatal(err)
	}

	// Cold call validates shard and writes reading_state.json; warm calls reuse cached binding.
	for _, page := range []int{5, 8, 12, 12} {
		if err := store.SaveDocumentPage(book.ID, "doc-1", page); err != nil {
			t.Fatalf("SaveDocumentPage(%d) failed: %v", page, err)
		}
	}

	// Verify books/<hash>.json was NOT rewritten (unchanged mtime and exact bytes).
	afterInfo, err := os.Stat(shardPath)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(origInfo.ModTime()) {
		t.Fatalf("book shard mtime changed: want %v, got %v", origInfo.ModTime(), afterInfo.ModTime())
	}
	afterShardBytes, err := os.ReadFile(shardPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(origShardBytes, afterShardBytes) {
		t.Fatal("book shard bytes were modified by SaveDocumentPage")
	}

	// Verify reading_state.json exists and has versioned compact content.
	sidecarData, err := os.ReadFile(store.readingStatePath())
	if err != nil {
		t.Fatalf("expected reading_state.json on disk: %v", err)
	}
	var state readingStateFile
	if err := json.Unmarshal(sidecarData, &state); err != nil {
		t.Fatalf("invalid reading_state.json: %v", err)
	}
	if state.Version != readingStateVersion || state.Books[book.ID]["doc-1"].LastPage != 12 {
		t.Fatalf("unexpected reading_state.json content: %+v", state)
	}

	// Verify both Store.Book and Store.Read overlay the sidecar position on current and fresh Store instances.
	for _, st := range []*Store{store, NewStore(dir)} {
		gotBook, err := st.Book(book.ID)
		if err != nil {
			t.Fatalf("Store.Book failed: %v", err)
		}
		if len(gotBook.Documents) != 1 || gotBook.Documents[0].LastPage != 12 {
			t.Fatalf("Store.Book LastPage = %+v, want 12", gotBook.Documents)
		}
		gotLib, err := st.Read()
		if err != nil {
			t.Fatalf("Store.Read failed: %v", err)
		}
		if len(gotLib.Books) != 1 || len(gotLib.Books[0].Documents) != 1 || gotLib.Books[0].Documents[0].LastPage != 12 {
			t.Fatalf("Store.Read LastPage = %+v, want 12", gotLib.Books)
		}
	}

	// Subsequent writeBook via SaveNote naturally coalesces the latest LastPage into the shard.
	if _, err := store.SaveNote(book.ID, "n1", "笔记 1-已改", "新正文"); err != nil {
		t.Fatalf("SaveNote failed: %v", err)
	}
	if err := os.Remove(store.readingStatePath()); err != nil {
		t.Fatalf("remove reading_state.json: %v", err)
	}
	coalesced, err := NewStore(dir).Book(book.ID)
	if err != nil {
		t.Fatalf("Book after coalescing failed: %v", err)
	}
	if len(coalesced.Documents) != 1 || coalesced.Documents[0].LastPage != 12 {
		t.Fatalf("expected coalesced LastPage=12 in shard, got %+v", coalesced.Documents)
	}
}

func TestReadingStateFallbackAndCorruptSidecar(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)

	book := Book{
		ID:        "hash-legacy/topic-legacy",
		Title:     "旧分片测试本",
		Roots:     []string{"n1"},
		Notes:     []Note{{ID: "n1", Title: "笔记", Body: "正文"}},
		Documents: []Document{{ID: "doc-legacy", Title: "讲义.pdf", LastPage: 6, LastPageUpdatedAt: 500}},
	}
	if err := store.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
		t.Fatal(err)
	}

	// 1. Missing reading_state.json falls back to shard LastPage.
	got, err := store.Book(book.ID)
	if err != nil || got.Documents[0].LastPage != 6 {
		t.Fatalf("missing sidecar fallback failed: got=%+v err=%v", got.Documents, err)
	}

	// 2. Older sidecar timestamp does not overwrite newer shard LastPage.
	older, err := json.Marshal(readingStateFile{
		Version: readingStateVersion,
		Books: map[string]map[string]documentReadingPos{
			book.ID: {"doc-legacy": {LastPage: 2, LastPageUpdatedAt: 400}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.readingStatePath(), older, 0600); err != nil {
		t.Fatal(err)
	}
	got, err = store.Book(book.ID)
	if err != nil || got.Documents[0].LastPage != 6 {
		t.Fatalf("older sidecar should not override shard: got=%+v err=%v", got.Documents, err)
	}
	lib, err := store.Read()
	if err != nil || lib.Books[0].Documents[0].LastPage != 6 {
		t.Fatalf("Read with older sidecar should keep shard page 6: got=%+v err=%v", lib.Books, err)
	}

	// 3. Corrupt reading_state.json falls back cleanly to shard values without losing book data.
	if err := os.WriteFile(store.readingStatePath(), []byte("{corrupt-json"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err = store.Book(book.ID)
	if err != nil || got.Documents[0].LastPage != 6 || got.Notes[0].Title != "笔记" {
		t.Fatalf("corrupt sidecar should fall back cleanly on Book(): got=%+v err=%v", got, err)
	}
	lib, err = store.Read()
	if err != nil || len(lib.Books) != 1 || lib.Books[0].Documents[0].LastPage != 6 {
		t.Fatalf("corrupt sidecar should fall back cleanly on Read(): got=%+v err=%v", lib.Books, err)
	}

	// 4. Subsequent SaveDocumentPage recovers by atomically replacing corrupt reading_state.json.
	if err := store.SaveDocumentPage(book.ID, "doc-legacy", 9); err != nil {
		t.Fatalf("SaveDocumentPage recovery failed: %v", err)
	}
	got, err = NewStore(dir).Book(book.ID)
	if err != nil || got.Documents[0].LastPage != 9 {
		t.Fatalf("expected recovered LastPage=9, got=%+v err=%v", got.Documents, err)
	}
}

func TestDeleteBookPrunesReadingStateAndConcurrentSave(t *testing.T) {
	store := NewStore(t.TempDir())
	bookA := Book{
		ID:        "hash-a/topic-a",
		Title:     "本 A",
		Documents: []Document{{ID: "doc-a", Title: "A.pdf", LastPage: 1}},
	}
	bookB := Book{
		ID:        "hash-b/topic-b",
		Title:     "本 B",
		Documents: []Document{{ID: "doc-b", Title: "B.pdf", LastPage: 1}},
	}
	if err := store.writeAllShards(Library{Books: []Book{bookA, bookB}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDocumentPage(bookA.ID, "doc-a", 10); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveDocumentPage(bookB.ID, "doc-b", 20); err != nil {
		t.Fatal(err)
	}

	// Delete A: A is pruned from reading_state.json while B remains intact.
	if _, err := store.DeleteBook(bookA.ID); err != nil {
		t.Fatalf("DeleteBook(A) failed: %v", err)
	}
	data, err := os.ReadFile(store.readingStatePath())
	if err != nil {
		t.Fatalf("expected reading_state.json to remain for book B: %v", err)
	}
	var state readingStateFile
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if _, exists := state.Books[bookA.ID]; exists {
		t.Fatalf("deleted book A still present in reading_state.json: %+v", state.Books)
	}
	if state.Books[bookB.ID]["doc-b"].LastPage != 20 {
		t.Fatalf("book B reading state damaged after DeleteBook(A): %+v", state.Books)
	}

	// Concurrent SaveDocumentPage and DeleteBook on B must not race or leave B in reading_state.json.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for p := 21; ; p++ {
			select {
			case <-stop:
				return
			default:
				_ = store.SaveDocumentPage(bookB.ID, "doc-b", (p%100)+1)
			}
		}
	}()
	if _, err := store.DeleteBook(bookB.ID); err != nil {
		close(stop)
		wg.Wait()
		t.Fatalf("DeleteBook(B) failed: %v", err)
	}
	close(stop)
	wg.Wait()

	if _, err := os.Stat(store.readingStatePath()); !errors.Is(err, os.ErrNotExist) {
		raw, _ := os.ReadFile(store.readingStatePath())
		t.Fatalf("expected reading_state.json removed after deleting all books, stat err=%v content=%s", err, raw)
	}
}
