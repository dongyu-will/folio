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

// corruptShardPreservingStat overwrites a book shard with invalid JSON of the
// exact same byte size and modification time so tests can prove O(1) operations
// do not read unrelated shards when index.json shard fingerprints still match.
func corruptShardPreservingStat(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("{"), max(1, int(info.Size())))
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
}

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

	// Corrupt the unrelated book shard on disk while preserving its size/mtime
	// so index.json fingerprints remain in sync. Any operation that calls s.read()
	// or opens unrelated shards will fail with a JSON unmarshal error.
	corruptPath := filepath.Join(store.booksDir(), bookFileName(unrelatedBook.ID))
	corruptShardPreservingStat(t, corruptPath)

	// Sanity check: full library Read() must fail on the corrupt shard.
	if _, err := store.Read(); err == nil {
		t.Fatal("expected full store.Read() to fail on corrupt unrelated shard")
	}

	// 1. ReadStartup reads index summaries and only the active shard.
	startup, err := store.ReadStartup(targetBook.ID)
	if err != nil {
		t.Fatalf("Store.ReadStartup failed with corrupt unrelated shard: %v", err)
	}
	if startup.Active == nil || startup.Active.ID != targetBook.ID || len(startup.Books) != 2 {
		t.Fatalf("unexpected ReadStartup result: %+v", startup)
	}
	if startup.Books[0].NoteCount != 2 || !startup.Books[0].PDFsScanned || startup.Books[1].NoteCount != 1 || !startup.Books[1].PDFsScanned {
		t.Fatalf("unexpected ReadStartup summaries: %+v", startup.Books)
	}
	// Topic-ID matching and fallback to first entry both avoid reading unrelated shards.
	startupTopic, err := store.ReadStartup("topic:topic-target")
	if err != nil || startupTopic.Active == nil || startupTopic.Active.ID != targetBook.ID {
		t.Fatalf("ReadStartup topic match failed: %+v, err=%v", startupTopic, err)
	}
	startupFallback, err := store.ReadStartup("nonexistent-book")
	if err != nil || startupFallback.Active == nil || startupFallback.Active.ID != targetBook.ID {
		t.Fatalf("ReadStartup fallback failed: %+v, err=%v", startupFallback, err)
	}

	// 2. Store.Book reads only the target shard.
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

	// 7. Media-free DeleteNote reads/writes only the target shard and keeps index NoteCount synced.
	afterDelete, err := store.DeleteNote(targetBook.ID, newNoteID)
	if err != nil {
		t.Fatalf("media-free DeleteNote failed with corrupt unrelated shard: %v", err)
	}
	if indexNote(&afterDelete, newNoteID) >= 0 {
		t.Fatalf("deleted note %q still present in returned book", newNoteID)
	}

	// 8. Media-note DeleteNote reads/writes only index.json and the target shard, removing unreferenced clip.
	excerptClip := excerptBook.Notes[indexNote(&excerptBook, excerptID)].Clip
	if excerptClip == "" {
		t.Fatal("expected excerpt note to have a persisted clip filename")
	}
	if _, err := os.Stat(store.MediaPath(excerptClip)); err != nil {
		t.Fatalf("expected excerpt clip on disk before delete: %v", err)
	}
	afterMediaDelete, err := store.DeleteNote(targetBook.ID, excerptID)
	if err != nil {
		t.Fatalf("media-note DeleteNote failed with corrupt unrelated shard: %v", err)
	}
	if indexNote(&afterMediaDelete, excerptID) >= 0 {
		t.Fatalf("deleted excerpt note %q still present", excerptID)
	}
	if _, err := os.Stat(store.MediaPath(excerptClip)); !os.IsNotExist(err) {
		t.Fatalf("expected unreferenced excerpt clip %s to be deleted, stat err=%v", excerptClip, err)
	}
	idxAfter, _, err := store.readIndex()
	if err != nil {
		t.Fatalf("readIndex after deletes failed: %v", err)
	}
	posAfter := slices.IndexFunc(idxAfter.Books, func(e bookEntry) bool { return e.ID == targetBook.ID })
	if posAfter < 0 || idxAfter.Books[posAfter].NoteCount != 2 || len(idxAfter.Books[posAfter].MediaRefs) != 0 {
		t.Fatalf("index.json summary out of sync after deletes: %+v", idxAfter.Books[posAfter])
	}

	// 9. RecoverMedia with already-upgraded startup summaries does zero store reads.
	changed, err := store.RecoverMedia(t.TempDir(), startup.Books)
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

func TestDeleteNoteMediaPreservesSameBookCrossBookAndInFlight(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := os.MkdirAll(store.mediaDir(), 0700); err != nil {
		t.Fatal(err)
	}
	sameBookClip := strings.Repeat("a", 64) + ".png"
	crossBookClip := strings.Repeat("b", 64) + ".png"
	inFlightClip := strings.Repeat("c", 64) + ".png"
	uniqueClip := strings.Repeat("d", 64) + ".png"
	for i, name := range []string{sameBookClip, crossBookClip, inFlightClip, uniqueClip} {
		if err := os.WriteFile(store.MediaPath(name), makePNG(t, 8, 8, uint8(i+1)), 0600); err != nil {
			t.Fatal(err)
		}
	}

	book1 := Book{
		ID:    "b1/t1",
		Title: "Book 1",
		Roots: []string{"n-same-1", "n-same-2", "n-cross", "n-inflight", "n-unique"},
		Notes: []Note{
			{ID: "n-same-1", Title: "Same 1", Clip: sameBookClip},
			{ID: "n-same-2", Title: "Same 2", Blocks: []ContentBlock{{Image: sameBookClip}}},
			{ID: "n-cross", Title: "Cross", Clip: crossBookClip},
			{ID: "n-inflight", Title: "InFlight", Clip: inFlightClip},
			{ID: "n-unique", Title: "Unique", Clip: uniqueClip},
		},
	}
	book2 := Book{
		ID:    "b2/t2",
		Title: "Book 2",
		Roots: []string{"o1"},
		Notes: []Note{
			{ID: "o1", Title: "Other Cross", Clip: crossBookClip},
		},
	}
	if err := store.writeAllShards(Library{Books: []Book{book1, book2}}, nil); err != nil {
		t.Fatal(err)
	}

	// Corrupt book2's shard on disk (preserving stat) to prove media-note DeleteNote relies on index.json MediaRefs.
	corruptShardPreservingStat(t, filepath.Join(store.booksDir(), bookFileName(book2.ID)))

	// 1. Same-book shared media is preserved.
	if _, err := store.DeleteNote(book1.ID, "n-same-1"); err != nil {
		t.Fatalf("DeleteNote(n-same-1) failed: %v", err)
	}
	if _, err := os.Stat(store.MediaPath(sameBookClip)); err != nil {
		t.Fatalf("same-book shared media should remain on disk: %v", err)
	}

	// 2. Cross-book shared media is preserved without reading book2's shard.
	if _, err := store.DeleteNote(book1.ID, "n-cross"); err != nil {
		t.Fatalf("DeleteNote(n-cross) failed: %v", err)
	}
	if _, err := os.Stat(store.MediaPath(crossBookClip)); err != nil {
		t.Fatalf("cross-book shared media should remain on disk: %v", err)
	}

	// 3. In-flight media is preserved even when no remaining note references it.
	store.addInFlightMedia(inFlightClip)
	defer store.releaseInFlightMedia(inFlightClip)
	if _, err := store.DeleteNote(book1.ID, "n-inflight"); err != nil {
		t.Fatalf("DeleteNote(n-inflight) failed: %v", err)
	}
	if _, err := os.Stat(store.MediaPath(inFlightClip)); err != nil {
		t.Fatalf("in-flight media should remain on disk: %v", err)
	}

	// 4. Unique unreferenced media is deleted.
	if _, err := store.DeleteNote(book1.ID, "n-unique"); err != nil {
		t.Fatalf("DeleteNote(n-unique) failed: %v", err)
	}
	if _, err := os.Stat(store.MediaPath(uniqueClip)); !os.IsNotExist(err) {
		t.Fatalf("unique media should be deleted, stat err=%v", err)
	}
}

func TestLegacyV1IndexBackfillAndBackupRestore(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := os.MkdirAll(store.mediaDir(), 0700); err != nil {
		t.Fatal(err)
	}
	clipA := strings.Repeat("e", 64) + ".png"
	if err := os.WriteFile(store.MediaPath(clipA), makePNG(t, 8, 8, 9), 0600); err != nil {
		t.Fatal(err)
	}
	bookA := Book{
		ID:           "hash-a/topic-a",
		Title:        "Book A",
		Source:       "a.marginpkg",
		MediaVersion: mediaVersion(""),
		PDFsScanned:  true,
		Roots:        []string{"n1"},
		Notes: []Note{
			{ID: "n1", Title: "A1", Clip: clipA},
			{ID: "n2", Title: "A2", Blocks: []ContentBlock{{Image: clipA}}},
		},
	}
	bookB := Book{
		ID:           "hash-b/topic-b",
		Title:        "Book B",
		Source:       "b.marginpkg",
		MediaVersion: mediaVersion(""),
		PDFsScanned:  false,
		Roots:        []string{"m1"},
		Notes:        []Note{{ID: "m1", Title: "B1"}},
	}
	if err := store.writeAllShards(Library{Books: []Book{bookA, bookB}}, nil); err != nil {
		t.Fatal(err)
	}

	// Downgrade index.json to legacy version 1 (no noteCount, pdfsScanned, or mediaRefs).
	v1Raw := []byte(`{"version":1,"books":[` +
		`{"id":"hash-a/topic-a","title":"Book A","source":"a.marginpkg","mediaVersion":5,"file":"` + bookFileName(bookA.ID) + `"},` +
		`{"id":"hash-b/topic-b","title":"Book B","source":"b.marginpkg","mediaVersion":5,"file":"` + bookFileName(bookB.ID) + `"}` +
		`]}`)
	if err := WriteFile(store.indexPath(), v1Raw); err != nil {
		t.Fatal(err)
	}

	// First ReadStartup triggers one-time summary backfill while keeping version 1.
	startup, err := store.ReadStartup(bookB.ID)
	if err != nil {
		t.Fatalf("ReadStartup on v1 index failed: %v", err)
	}
	if startup.Active == nil || startup.Active.ID != bookB.ID {
		t.Fatalf("expected active bookB, got %+v", startup.Active)
	}
	if len(startup.Books) != 2 || startup.Books[0].NoteCount != 2 || !startup.Books[0].PDFsScanned || startup.Books[1].NoteCount != 1 || startup.Books[1].PDFsScanned {
		t.Fatalf("unexpected backfilled summaries: %+v", startup.Books)
	}
	idxData, err := os.ReadFile(store.indexPath())
	if err != nil {
		t.Fatal(err)
	}
	var idx libraryIndex
	if err := json.Unmarshal(idxData, &idx); err != nil {
		t.Fatal(err)
	}
	if idx.Version != 1 || !indexSummariesComplete(idx) || !slices.Equal(idx.Books[0].MediaRefs, []string{clipA}) {
		t.Fatalf("index.json not backfilled cleanly at version 1: %+v", idx)
	}

	// Subsequent ReadStartup uses the summary fast path even if bookB's shard is corrupted.
	if err := os.WriteFile(filepath.Join(store.booksDir(), bookFileName(bookB.ID)), []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	startupFast, err := store.ReadStartup(bookA.ID)
	if err != nil || startupFast.Active == nil || startupFast.Active.ID != bookA.ID {
		t.Fatalf("ReadStartup summary fast path failed: %+v, err=%v", startupFast, err)
	}

	// Restore bookB shard so we can test round-trip ExportBackupZIP + RestoreBackupZIP.
	if err := store.writeBook(bookB); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "backup.zip")
	f, err := os.Create(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ExportBackupZIP(f); err != nil {
		f.Close()
		t.Fatalf("ExportBackupZIP failed: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	restoredStore := NewStore(t.TempDir())
	restoredLib, _, err := restoredStore.RestoreBackupZIP(backupPath)
	if err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	if len(restoredLib.Books) != 2 {
		t.Fatalf("expected 2 restored books, got %d", len(restoredLib.Books))
	}
	restoredIdxData, err := os.ReadFile(restoredStore.indexPath())
	if err != nil {
		t.Fatal(err)
	}
	var restoredIdx libraryIndex
	if err := json.Unmarshal(restoredIdxData, &restoredIdx); err != nil {
		t.Fatal(err)
	}
	if restoredIdx.Version != 1 || !indexSummariesComplete(restoredIdx) {
		t.Fatalf("restored index.json should remain version 1 with complete summaries: %+v", restoredIdx)
	}
	restoredStartup, err := restoredStore.ReadStartup(bookA.ID)
	if err != nil || restoredStartup.Active == nil || restoredStartup.Active.ID != bookA.ID || restoredStartup.Books[0].NoteCount != 2 {
		t.Fatalf("ReadStartup after RestoreBackupZIP failed: %+v, err=%v", restoredStartup, err)
	}
}

func TestDeleteNoteFailClosedOnWriteIndexFailureAndStaleMediaRefs(t *testing.T) {
	t.Run("writeIndex failure in-process and across fresh Store preserves live media", func(t *testing.T) {
		dir := t.TempDir()
		store := NewStore(dir)
		clipPNG := makePNG(t, 10, 10, 7)

		bookA := Book{ID: "a/t1", Title: "Book A", Roots: []string{"a1"}, Notes: []Note{{ID: "a1", Title: "A1"}}}
		bookB := Book{ID: "b/t2", Title: "Book B", Roots: []string{"b1"}, Notes: []Note{{ID: "b1", Title: "B1"}}}
		if err := store.writeAllShards(Library{Books: []Book{bookA, bookB}}, nil); err != nil {
			t.Fatal(err)
		}

		// Add excerpt with clipPNG to Book A (succeeds cleanly).
		updatedA, noteA1, err := store.AddExcerptNote(bookA.ID, ExcerptNoteInput{Title: "A Clip 1", ClipPNG: clipPNG})
		if err != nil {
			t.Fatalf("AddExcerptNote(A1) failed: %v", err)
		}
		_, noteA2, err := store.AddExcerptNote(bookA.ID, ExcerptNoteInput{Title: "A Clip 2", ClipPNG: clipPNG})
		if err != nil {
			t.Fatalf("AddExcerptNote(A2) failed: %v", err)
		}
		sharedClip := updatedA.Notes[indexNote(&updatedA, noteA1)].Clip
		if sharedClip == "" {
			t.Fatal("expected persisted clip filename")
		}

		// Add excerpt with the SAME clipPNG to Book B, but fail writeIndex after writeBook succeeds!
		// Now Book B's shard on disk references sharedClip, while index.json's MediaRefs for Book B is stale/empty.
		store.writeIndexFn = func(string, []byte) error { return errors.New("simulated writeIndex disk full") }
		if _, _, err := store.AddExcerptNote(bookB.ID, ExcerptNoteInput{Title: "B Clip", ClipPNG: clipPNG}); err == nil {
			t.Fatal("expected AddExcerptNote(B) to fail when writeIndex fails")
		}
		store.writeIndexFn = nil

		// 1. Delete noteA1 in the same Store (indexSummariesDirty == true): sharedClip must survive.
		if _, err := store.DeleteNote(bookA.ID, noteA1); err != nil {
			t.Fatalf("DeleteNote(noteA1) failed: %v", err)
		}
		if _, err := os.Stat(store.MediaPath(sharedClip)); err != nil {
			t.Fatalf("live media %s deleted after writeIndex failure (in-process): %v", sharedClip, err)
		}

		// 2. Open a fresh Store (simulating process restart without in-memory dirty flag) and delete noteA2.
		// Book B's shard stat drifted from index.json, so DeleteNote must read Book B's real shard and keep sharedClip!
		freshStore := NewStore(dir)
		if _, err := freshStore.DeleteNote(bookA.ID, noteA2); err != nil {
			t.Fatalf("DeleteNote(noteA2) on fresh Store failed: %v", err)
		}
		if _, err := os.Stat(freshStore.MediaPath(sharedClip)); err != nil {
			t.Fatalf("live media %s deleted across restart when Book B index MediaRefs was stale: %v", sharedClip, err)
		}
	})

	t.Run("drifted corrupt unrelated shard fails closed without deleting media", func(t *testing.T) {
		store := NewStore(t.TempDir())
		if err := os.MkdirAll(store.mediaDir(), 0700); err != nil {
			t.Fatal(err)
		}
		clip := strings.Repeat("f", 64) + ".png"
		if err := os.WriteFile(store.MediaPath(clip), makePNG(t, 8, 8, 3), 0600); err != nil {
			t.Fatal(err)
		}
		bookA := Book{ID: "a/t1", Title: "Book A", Roots: []string{"n1"}, Notes: []Note{{ID: "n1", Title: "N1", Clip: clip}}}
		bookB := Book{ID: "b/t2", Title: "Book B", Roots: []string{"m1"}, Notes: []Note{{ID: "m1", Title: "M1"}}}
		if err := store.writeAllShards(Library{Books: []Book{bookA, bookB}}, nil); err != nil {
			t.Fatal(err)
		}
		// Overwrite bookB with corrupt JSON of a different size (simulating out-of-band drift + corruption).
		if err := os.WriteFile(filepath.Join(store.booksDir(), bookFileName(bookB.ID)), []byte("{corrupt"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.DeleteNote(bookA.ID, "n1"); err != nil {
			t.Fatalf("DeleteNote should still succeed when unrelated shard is corrupt: %v", err)
		}
		// Fail-closed: since bookB drifted and could not be read, clip must NOT be deleted.
		if _, err := os.Stat(store.MediaPath(clip)); err != nil {
			t.Fatalf("expected fail-closed GC to preserve media %s when drifted shard is unreadable, err=%v", clip, err)
		}
	})

	t.Run("RestoreBackupZIP rebuilds stale MediaRefs before DeleteNote", func(t *testing.T) {
		srcDir := t.TempDir()
		srcStore := NewStore(srcDir)
		if err := os.MkdirAll(srcStore.mediaDir(), 0700); err != nil {
			t.Fatal(err)
		}
		sharedClip := strings.Repeat("9", 64) + ".png"
		if err := os.WriteFile(srcStore.MediaPath(sharedClip), makePNG(t, 8, 8, 4), 0600); err != nil {
			t.Fatal(err)
		}
		bookA := Book{ID: "a/t1", Title: "Book A", Roots: []string{"a1"}, Notes: []Note{{ID: "a1", Title: "A1", Clip: sharedClip}}}
		bookB := Book{ID: "b/t2", Title: "Book B", Roots: []string{"b1"}, Notes: []Note{{ID: "b1", Title: "B1", Clip: sharedClip}}}
		if err := srcStore.writeAllShards(Library{Books: []Book{bookA, bookB}}, nil); err != nil {
			t.Fatal(err)
		}

		// Craft a backup ZIP whose index.json claims version 1 + summaryReady:true but omits Book B's MediaRefs.
		backupPath := filepath.Join(t.TempDir(), "stale-refs-backup.zip")
		f, err := os.Create(backupPath)
		if err != nil {
			t.Fatal(err)
		}
		zw := zip.NewWriter(f)
		staleIdx := makeIndex([]Book{bookA, bookB})
		staleIdx.Books[1].MediaRefs = nil
		idxBytes, err := json.Marshal(staleIdx)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeZipBytes(zw, "index.json", idxBytes, zip.Deflate, time.Now()); err != nil {
			t.Fatal(err)
		}
		for _, b := range []Book{bookA, bookB} {
			bBytes, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeZipBytes(zw, "books/"+bookFileName(b.ID), bBytes, zip.Deflate, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		mediaBytes, err := os.ReadFile(srcStore.MediaPath(sharedClip))
		if err != nil {
			t.Fatal(err)
		}
		if err := writeZipBytes(zw, "media/"+sharedClip, mediaBytes, zip.Store, time.Now()); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}

		dstStore := NewStore(t.TempDir())
		if _, _, err := dstStore.RestoreBackupZIP(backupPath); err != nil {
			t.Fatalf("RestoreBackupZIP failed: %v", err)
		}
		// Delete Book A's note: Book B's live reference must have been rebuilt and preserved.
		if _, err := dstStore.DeleteNote(bookA.ID, "a1"); err != nil {
			t.Fatalf("DeleteNote after restore failed: %v", err)
		}
		if _, err := os.Stat(dstStore.MediaPath(sharedClip)); err != nil {
			t.Fatalf("live media %s deleted after restoring backup with stale MediaRefs: %v", sharedClip, err)
		}
	})
}

func TestReadStartupPreservesIntegrityErrors(t *testing.T) {
	// 1. Corrupt index.json -> ErrStoreIntegrity.
	store1 := NewStore(t.TempDir())
	if err := os.WriteFile(store1.indexPath(), []byte("{broken-index"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store1.ReadStartup(""); !errors.Is(err, ErrStoreIntegrity) {
		t.Fatalf("expected ErrStoreIntegrity for corrupt index.json, got %v", err)
	}

	// 2. Corrupt active book shard -> ErrStoreIntegrity.
	store2 := NewStore(t.TempDir())
	bookA := Book{ID: "a/t1", Title: "A", Roots: []string{"n1"}, Notes: []Note{{ID: "n1", Title: "N1"}}}
	bookB := Book{ID: "b/t2", Title: "B", Roots: []string{"m1"}, Notes: []Note{{ID: "m1", Title: "M1"}}}
	if err := store2.writeAllShards(Library{Books: []Book{bookA, bookB}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store2.booksDir(), bookFileName(bookA.ID)), []byte("{broken-shard"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store2.ReadStartup(bookA.ID); !errors.Is(err, ErrStoreIntegrity) {
		t.Fatalf("expected ErrStoreIntegrity for corrupt active shard, got %v", err)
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

	// Verify Store.Book, Store.Read, and Store.ReadStartup overlay the sidecar position on current and fresh Store instances.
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
		gotStartup, err := st.ReadStartup(book.ID)
		if err != nil {
			t.Fatalf("Store.ReadStartup failed: %v", err)
		}
		if gotStartup.Active == nil || len(gotStartup.Active.Documents) != 1 || gotStartup.Active.Documents[0].LastPage != 12 {
			t.Fatalf("Store.ReadStartup LastPage = %+v, want 12", gotStartup.Active)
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

func TestIndexFailureReportsCommittedNote(t *testing.T) {
	s := NewStore(t.TempDir())
	if err := s.writeAllShards(Library{Books: []Book{{ID: "a", Title: "A"}}}, nil); err != nil {
		t.Fatal(err)
	}
	diskErr := errors.New("index write failed")
	s.writeIndexFn = func(string, []byte) error { return diskErr }
	checkWarning := func(err error) {
		t.Helper()
		if !errors.Is(err, ErrIndexAfterCommit) || !errors.Is(err, diskErr) || !s.indexSummariesDirty {
			t.Fatalf("expected committed write with stale summary, got %v", err)
		}
	}
	book, id, err := s.AddNote("a", "", "one", "test")
	checkWarning(err)
	if id == "" || indexNote(&book, id) < 0 {
		t.Fatal("missing committed note ID")
	}
	startup, err := NewStore(s.dir).ReadStartup("a")
	if err != nil || startup.Active == nil || startup.Books[0].NoteCount != 1 || indexNote(startup.Active, id) < 0 {
		t.Fatalf("reopened note or count missing: %+v %v", startup, err)
	}
	book, excerpt, err := s.AddExcerptNote("a", ExcerptNoteInput{ClipPNG: makePNG(t, 12, 12, 1)})
	checkWarning(err)
	pos := indexNote(&book, excerpt)
	if excerpt == "" || pos < 0 {
		t.Fatal("missing committed excerpt")
	}
	if _, err := os.Stat(s.MediaPath(book.Notes[pos].Clip)); err != nil {
		t.Fatal(err)
	}
	book, err = s.DeleteNote("a", id)
	checkWarning(err)
	if indexNote(&book, id) >= 0 {
		t.Fatal("deleted note still present in returned book")
	}
	s.writeIndexFn = nil
	if _, err := s.RenameBook("a", "updated"); err != nil {
		t.Fatal(err)
	}
	idx, _, err := s.readIndex()
	if err != nil || idx.Books[0].NoteCount != 1 || len(idx.Books[0].MediaRefs) != 1 {
		t.Fatalf("summary not repaired on next write: %+v %v", idx, err)
	}
	if _, _, err := s.AddNote("missing", "", "test", ""); err == nil || errors.Is(err, ErrIndexAfterCommit) {
		t.Fatalf("uncommitted write misreported: %v", err)
	}
}

func TestLegacyShardFilenameSurvivesSummaryRebuild(t *testing.T) {
	files := map[string][]byte{
		"index.json":        []byte(`{"version":1,"books":[{"id":"a","file":"legacy.json"}]}`),
		"books/legacy.json": []byte(`{"id":"a","title":"Legacy"}`),
	}
	for _, source := range []string{"startup", "restore"} {
		t.Run(source, func(t *testing.T) {
			s := NewStore(t.TempDir())
			if source == "restore" {
				if _, _, err := s.RestoreBackupZIP(makeBackupZip(t, files)); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.MkdirAll(s.booksDir(), 0700); err != nil {
					t.Fatal(err)
				}
				for name, data := range files {
					if err := WriteFile(filepath.Join(s.dir, name), data); err != nil {
						t.Fatal(err)
					}
				}
			}
			for range 2 {
				if _, err := NewStore(s.dir).ReadStartup("a"); err != nil {
					t.Fatal(err)
				}
			}
			_, id, err := s.AddNote("a", "", "one", "text")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.SaveNote("a", id, "edited", "text"); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(t.TempDir(), "other.pdf")
			if err := os.WriteFile(other, []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
				t.Fatal(err)
			}
			result, err := s.Import(other)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.DeleteBook(result.BookID); err != nil {
				t.Fatal(err)
			}
			idx, lib, err := validateStoreDirectory(s.dir)
			if err != nil || len(idx.Books) != 1 || idx.Books[0].File != "legacy.json" ||
				idx.Books[0].ShardSize == 0 || idx.Books[0].NoteCount != 1 ||
				len(lib.Books[0].Notes) != 1 || lib.Books[0].Notes[0].Title != "edited" {
				t.Fatalf("lost validated shard binding or edits: %+v %v", idx, err)
			}
		})
	}
}
