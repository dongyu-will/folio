package notebook

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seedBenchmarkLibrary(b *testing.B, numBooks, notesPerBook int) (*Store, Book) {
	b.Helper()
	store := NewStore(b.TempDir())
	books := make([]Book, 0, numBooks)
	for bi := range numBooks {
		bookID := fmt.Sprintf("bench-hash-%02d/topic-%02d", bi, bi)
		notes := make([]Note, 0, notesPerBook)
		roots := make([]string, 0, 1)
		for ni := range notesPerBook {
			id := fmt.Sprintf("n%d", ni)
			n := Note{
				ID:        id,
				Title:     fmt.Sprintf("Book %d Note %d", bi, ni),
				Body:      fmt.Sprintf("Detailed study body for book %d note %d with formulas and commentary.", bi, ni),
				Tags:      []string{"bench", fmt.Sprintf("topic-%d", bi%5)},
				CreatedAt: 1700000000 + int64(ni),
				UpdatedAt: 1700000000 + int64(ni),
			}
			if ni == 0 {
				roots = append(roots, id)
				children := make([]string, 0, notesPerBook-1)
				for ci := 1; ci < notesPerBook; ci++ {
					children = append(children, fmt.Sprintf("n%d", ci))
				}
				n.Children = children
			} else {
				n.ParentID = "n0"
			}
			notes = append(notes, n)
		}
		books = append(books, Book{
			ID:           bookID,
			Title:        fmt.Sprintf("Benchmark Book %02d", bi),
			Source:       fmt.Sprintf("book-%02d.marginpkg", bi),
			MediaVersion: mediaVersion(""),
			PDFsScanned:  true,
			Roots:        roots,
			Notes:        notes,
			UpdatedAt:    1700000000,
		})
	}
	if err := store.writeAllShards(Library{Books: books}, nil); err != nil {
		b.Fatal(err)
	}
	return store, books[0]
}

func BenchmarkSingleBookOps(b *testing.B) {
	const (
		numBooks     = 50
		notesPerBook = 100
	)

	b.Run("SaveNoteWithMeta", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		c := 3
		tags := []string{"bench", "edited"}
		b.ResetTimer()
		for i := range b.N {
			title := fmt.Sprintf("Updated Title %d", i)
			if _, err := store.SaveNoteWithMeta(target.ID, "n1", title, "Updated body content", &c, tags, nil); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("AddNoteWithMeta", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		c := 2
		tags := []string{"new"}
		b.ResetTimer()
		for i := range b.N {
			if _, _, err := store.AddNoteWithMeta(target.ID, "n0", fmt.Sprintf("Child %d", i), "Child body", &c, tags); err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			if err := store.writeBook(target); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})

	b.Run("AddExcerptNote", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		clip := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
		in := ExcerptNoteInput{
			ParentID:  "n0",
			BookMD5:   "doc-bench-md5",
			BookTitle: "Benchmark PDF",
			Page:      5,
			Rect:      HighlightRect{Page: 5, X: 0.1, Y: 0.2, W: 0.3, H: 0.15},
			ClipPNG:   clip,
		}
		b.ResetTimer()
		for range b.N {
			if _, _, err := store.AddExcerptNote(target.ID, in); err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			if err := store.writeBook(target); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})

	b.Run("RenameBook", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		b.ResetTimer()
		for i := range b.N {
			title := "Benchmark Book A"
			if i%2 == 1 {
				title = "Benchmark Book B"
			}
			if _, err := store.RenameBook(target.ID, title); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DeleteNote", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		b.ResetTimer()
		for range b.N {
			if _, err := store.DeleteNote(target.ID, "n1"); err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			if err := store.writeBook(target); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})

	b.Run("Book", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		b.ResetTimer()
		for range b.N {
			if _, err := store.Book(target.ID); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("ExportMarkdownZIPWithStats", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		b.ResetTimer()
		for range b.N {
			if _, err := store.ExportMarkdownZIPWithStats(target.ID, io.Discard); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkStartupAndMediaDelete(b *testing.B) {
	const (
		numBooks     = 50
		notesPerBook = 1000
	)

	b.Run("StoreRead_50x1000", func(b *testing.B) {
		store, _ := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		b.ResetTimer()
		for range b.N {
			if _, err := store.Read(); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("ReadStartup_50x1000", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		b.ResetTimer()
		for range b.N {
			if _, err := store.ReadStartup(target.ID); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DeleteNoteWithMedia_50x1000", func(b *testing.B) {
		store, target := seedBenchmarkLibrary(b, numBooks, notesPerBook)
		if err := os.MkdirAll(store.mediaDir(), 0700); err != nil {
			b.Fatal(err)
		}
		clipName := strings.Repeat("f", 64) + ".png"
		clipBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3, 4}
		target.Notes[1].Clip = clipName
		if err := store.writeBook(target); err != nil {
			b.Fatal(err)
		}
		idx, _, err := store.readIndex()
		if err != nil {
			b.Fatal(err)
		}
		idx.Books[0] = makeBookEntry(target)
		if err := store.writeIndex(idx); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(store.MediaPath(clipName), clipBytes, 0600); err != nil {
			b.Fatal(err)
		}
		b.ResetTimer()
		for range b.N {
			if _, err := store.DeleteNote(target.ID, "n1"); err != nil {
				b.Fatal(err)
			}
			b.StopTimer()
			if err := store.writeBook(target); err != nil {
				b.Fatal(err)
			}
			idx.Books[0] = makeBookEntry(target)
			if err := store.writeIndex(idx); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(store.MediaPath(clipName), clipBytes, 0600); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
	})
}

func BenchmarkSaveDocumentPage(b *testing.B) {
	for _, noteCount := range []int{100, 1000, 5000} {
		b.Run(fmt.Sprintf("%d_notes", noteCount), func(b *testing.B) {
			store := NewStore(b.TempDir())
			const (
				bookID = "bench-pdf-hash/topic-pdf"
				docID  = "bench-doc-1"
			)
			notes := make([]Note, 0, noteCount)
			roots := make([]string, 0, 1)
			for ni := range noteCount {
				id := fmt.Sprintf("n%d", ni)
				n := Note{
					ID:        id,
					Title:     fmt.Sprintf("Study Note %d", ni),
					Body:      fmt.Sprintf("Detailed study body for note %d with formulas, excerpts, and commentary.", ni),
					Excerpt:   fmt.Sprintf("Highlighted passage for note %d from page %d.", ni, (ni%500)+1),
					Tags:      []string{"bench", fmt.Sprintf("chapter-%d", ni%10)},
					CreatedAt: 1700000000 + int64(ni),
					UpdatedAt: 1700000000 + int64(ni),
					HighlightRects: []HighlightRect{
						{Page: (ni % 500) + 1, X: 0.1, Y: 0.2, W: 0.6, H: 0.05},
					},
				}
				if ni == 0 {
					roots = append(roots, id)
					children := make([]string, 0, noteCount-1)
					for ci := 1; ci < noteCount; ci++ {
						children = append(children, fmt.Sprintf("n%d", ci))
					}
					n.Children = children
				} else {
					n.ParentID = "n0"
				}
				notes = append(notes, n)
			}
			book := Book{
				ID:           bookID,
				Title:        "Benchmark PDF Notebook",
				Source:       "bench.marginpkg",
				MediaVersion: mediaVersion(""),
				PDFsScanned:  true,
				Roots:        roots,
				Notes:        notes,
				Documents: []Document{
					{ID: docID, Title: "Textbook.pdf", LastPage: 1},
				},
				UpdatedAt: 1700000000,
			}
			if err := store.writeAllShards(Library{Books: []Book{book}}, nil); err != nil {
				b.Fatal(err)
			}
			// Warm shard validation cache once to measure steady-state PDF page turns.
			if err := store.SaveDocumentPage(bookID, docID, 2); err != nil {
				b.Fatal(err)
			}

			shardInfo, err := os.Stat(filepath.Join(store.booksDir(), bookFileName(bookID)))
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				page := (i % 500) + 3
				if err := store.SaveDocumentPage(bookID, docID, page); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			sidecarInfo, err := os.Stat(store.readingStatePath())
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(sidecarInfo.Size()), "sidecar_B")
			b.ReportMetric(float64(shardInfo.Size()), "shard_B")
		})
	}
}
