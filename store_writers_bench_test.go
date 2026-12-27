package main

import (
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/dongyu-will/folio/internal/notebook"
)

func seedBookWith128DrawingJournals(b *testing.B, store *notebook.Store, bookID string) {
	b.Helper()
	// Start with an initial checkpoint at seq 1, then append 128 uncheckpointed journals (seq 2..129).
	// Checkpoint runs when (seq-checkpoint >= 128 && seq%32 == 0), so seq 129 stays uncheckpointed.
	cur := notebook.Drawing{Ink: []inkStroke{{Color: "#0a66ff", Width: 2, Points: []inkPoint{{X: 0, Y: 0}}}}}
	if err := store.SaveDrawing(bookID, cur); err != nil {
		b.Fatal(err)
	}
	for i := 1; i <= 128; i++ {
		next := notebook.Drawing{
			Ink: append(slices.Clone(cur.Ink), inkStroke{
				Color:  "#0a66ff",
				Width:  2,
				Points: []inkPoint{{X: float32(i), Y: float32(i)}},
			}),
		}
		if err := store.SaveDrawingChange(bookID, cur, next); err != nil {
			b.Fatal(err)
		}
		cur = next
	}
}

func BenchmarkStoreIO_SetLibrary_128Journals(b *testing.B) {
	for _, async := range []bool{false, true} {
		name := "sync"
		if async {
			name = "async"
		}
		b.Run(name, func(b *testing.B) {
			store := notebook.NewStore(b.TempDir())
			bookA := notebook.Book{ID: "bench-book-a", Title: "Book A", Roots: []string{"na"}, Notes: []notebook.Note{{ID: "na", Title: "A"}}}
			bookB := notebook.Book{ID: "bench-book-b", Title: "Book B", Roots: []string{"nb"}, Notes: []notebook.Note{{ID: "nb", Title: "B"}}}
			bookBG := notebook.Book{ID: "bench-book-bg", Title: "Book BG", Roots: []string{"nc"}, Notes: []notebook.Note{{ID: "nc", Title: "BG"}}}
			seedBookWith128DrawingJournals(b, store, bookA.ID)
			seedBookWith128DrawingJournals(b, store, bookB.ID)

			lib := notebook.Library{Books: []notebook.Book{bookA, bookB, bookBG}}
			app := &workspace{store: store}
			if async {
				app.postUI = func(func()) {}
			}

			// Keep a background SaveDrawingChange loop active to simulate contention on s.drawingMu.
			var stop atomic.Bool
			done := make(chan struct{})
			go func() {
				defer close(done)
				cur := notebook.Drawing{}
				for i := 0; !stop.Load(); i++ {
					next := notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: float32(i)}}}}}
					_ = store.SaveDrawingChange(bookBG.ID, cur, next)
					cur = next
				}
			}()
			b.Cleanup(func() {
				stop.Store(true)
				<-done
				_ = app.flushPendingWrites()
			})

			targets := []string{bookA.ID, bookB.ID}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				app.setLibrary(lib, targets[i%2])
			}
			b.StopTimer()
		})
	}
}

func BenchmarkStoreIO_SaveSettings(b *testing.B) {
	for _, async := range []bool{false, true} {
		name := "sync"
		if async {
			name = "async"
		}
		b.Run(name, func(b *testing.B) {
			store := notebook.NewStore(b.TempDir())
			app := &workspace{store: store}
			if async {
				app.postUI = func(func()) {}
			}
			b.Cleanup(func() { _ = app.flushPendingWrites() })

			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				next := app.settings
				next.SidebarCollapsed = i%2 == 0
				app.saveSettings(next)
			}
			b.StopTimer()
		})
	}
}

func BenchmarkStoreIO_SetPDFDocument(b *testing.B) {
	for _, async := range []bool{false, true} {
		name := "sync"
		if async {
			name = "async"
		}
		b.Run(name, func(b *testing.B) {
			store := notebook.NewStore(b.TempDir())
			tmpA := filepath.Join(b.TempDir(), "a.pdf")
			tmpB := filepath.Join(b.TempDir(), "b.pdf")
			if err := os.WriteFile(tmpA, []byte("%PDF-1.7\n% a\n%%EOF\n"), 0600); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(tmpB, []byte("%PDF-1.7\n% b\n%%EOF\n"), 0600); err != nil {
				b.Fatal(err)
			}
			resA, err := store.Import(tmpA)
			if err != nil {
				b.Fatal(err)
			}
			resB, err := store.Import(tmpB)
			if err != nil {
				b.Fatal(err)
			}
			book := resA.Library.Books[0]
			docA := book.Documents[0].ID
			docB := resB.Library.Books[len(resB.Library.Books)-1].Documents[0].ID
			book.Documents = append(book.Documents, notebook.Document{ID: docB, Title: "B", LastPage: 1})

			app := &workspace{store: store}
			if async {
				app.postUI = func(func()) {}
			}
			app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
			b.Cleanup(func() { _ = app.flushPendingWrites() })

			docs := []string{docA, docB}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				app.setPDFPage((i % 10) + 1)
				app.setPDFDocument(docs[i%2])
			}
			b.StopTimer()
		})
	}
}
