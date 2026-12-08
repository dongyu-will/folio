package notebook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestGoldenSettingsAndBookCompatibility(t *testing.T) {
	settingsRaw, err := os.ReadFile(filepath.Join("testdata", "settings_v1.json"))
	if err != nil {
		t.Fatalf("read golden settings: %v", err)
	}
	bookRaw, err := os.ReadFile(filepath.Join("testdata", "book_v1.json"))
	if err != nil {
		t.Fatalf("read golden book: %v", err)
	}

	dir := t.TempDir()
	store := NewStore(dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), settingsRaw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store.booksDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.booksDir(), bookFileName("book-golden-1")), bookRaw, 0600); err != nil {
		t.Fatal(err)
	}
	idx := libraryIndex{
		Version: 1,
		Books: []bookEntry{{
			ID:           "book-golden-1",
			Title:        "物理力学笔记",
			Source:       "MarginNote",
			MediaVersion: 2,
			File:         bookFileName("book-golden-1"),
		}},
	}
	idxBytes, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.indexPath(), idxBytes, 0600); err != nil {
		t.Fatal(err)
	}

	gotSettings, err := store.ReadSettings()
	if err != nil {
		t.Fatalf("ReadSettings: %v", err)
	}
	wantSettings := Settings{
		SidebarCollapsed:    true,
		Appearance:          "dark",
		GraphLayout:         LayoutBoard,
		PDFNight:            true,
		PenTapToSelect:      true,
		LastUpdateCheckUnix: 1735689600,
		LastBookID:          "book-golden-1",
		SplitRatioH:         0.42,
		SplitRatioV:         0.55,
		PDFMarginOpen:       true,
		PDFMargin:           0.34,
		WebDAVURL:           "https://dav.example.com/folio",
		WebDAVUsername:      "alice",
		WebDAVLastSyncUnix:  1735693200,
	}
	if !reflect.DeepEqual(gotSettings, wantSettings) {
		t.Fatalf("golden settings mismatch:\n got: %+v\nwant: %+v", gotSettings, wantSettings)
	}
	if err := store.SaveSettings(gotSettings); err != nil {
		t.Fatalf("SaveSettings round-trip: %v", err)
	}
	reReadSettings, err := store.ReadSettings()
	if err != nil || !reflect.DeepEqual(reReadSettings, wantSettings) {
		t.Fatalf("settings round-trip mismatch: err=%v got=%+v", err, reReadSettings)
	}

	lib, err := store.Read()
	if err != nil {
		t.Fatalf("store.Read: %v", err)
	}
	if len(lib.Books) != 1 {
		t.Fatalf("books len = %d, want 1", len(lib.Books))
	}
	book := lib.Books[0]
	if book.ID != "book-golden-1" || book.Title != "物理力学笔记" || !book.PDFsScanned {
		t.Fatalf("unexpected book header: %+v", book)
	}
	if len(book.Documents) != 1 || book.Documents[0].LastPage != 7 || len(book.Documents[0].TOC) != 1 {
		t.Fatalf("unexpected book documents: %+v", book.Documents)
	}
	if len(book.Notes) != 2 {
		t.Fatalf("notes len = %d, want 2", len(book.Notes))
	}
	root := book.Notes[0]
	if root.Review != "legacy-review-field" || root.Color == nil || *root.Color != 12 || root.LayoutMode == nil || *root.LayoutMode != 2 {
		t.Fatalf("unexpected note metadata: %+v", root)
	}
	if len(root.Blocks) != 1 || len(root.Blocks[0].Spans) != 2 || len(root.HighlightRects) != 1 || len(root.MaskRects) != 1 {
		t.Fatalf("unexpected note rich blocks/rects: %+v", root)
	}
}

func FuzzParsePKDrawing(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("wrd\xf0\x00\x00"))
	f.Add([]byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00})

	f.Fuzz(func(t *testing.T, data []byte) {
		strokes, ok := parsePKDrawing(data)
		if !ok {
			return
		}
		if len(strokes) > maxPKStrokes {
			t.Fatalf("parsePKDrawing exceeded maxPKStrokes: %d", len(strokes))
		}
	})
}
