package notebook

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

type TOCEntry struct {
	Title string `json:"title"`
	Page  int    `json:"page"`
	Level int    `json:"level,omitempty"`
}

type Document struct {
	ID                string     `json:"id"`
	Title             string     `json:"title"`
	TOC               []TOCEntry `json:"toc,omitempty"`
	LastPage          int        `json:"lastPage,omitempty"`
	LastPageUpdatedAt int64      `json:"lastPageUpdatedAt,omitempty"`
}

const copyBufferSize = 1 << 20

var pdfID = regexp.MustCompile(`^[a-f0-9]{64}$`)

type progressReader struct {
	r          io.Reader
	done       int64
	total      int64
	lastBytes  int64
	lastReport time.Time
	onProgress func(done, total int64)
}

func newProgressReader(r io.Reader, total int64, onProgress func(done, total int64)) io.Reader {
	if onProgress == nil {
		return r
	}
	return &progressReader{r: r, total: total, onProgress: onProgress}
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		now := time.Now()
		if p.lastReport.IsZero() || p.done-p.lastBytes >= 4<<20 || now.Sub(p.lastReport) >= 150*time.Millisecond || (p.total > 0 && p.done >= p.total) {
			p.lastBytes = p.done
			p.lastReport = now
			p.onProgress(p.done, p.total)
		}
	}
	return n, err
}

func (s *Store) DocumentPath(id string) string {
	if !pdfID.MatchString(id) {
		return ""
	}
	return filepath.Join(s.dir, "documents", id+".pdf")
}

func openPDFReader(ctx context.Context, r io.Reader) (*bufio.Reader, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	input := bufio.NewReaderSize(withContextReader(ctx, r), 64<<10)
	header, peekErr := input.Peek(1024)
	if peekErr != nil && !errors.Is(peekErr, io.EOF) {
		if errors.Is(peekErr, context.Canceled) || errors.Is(peekErr, context.DeadlineExceeded) ||
			errors.Is(peekErr, errNoDiskSpace) || errors.Is(peekErr, errArchiveEntryTooLarge) ||
			errors.Is(peekErr, errArchiveTotalTooLarge) || errors.Is(peekErr, errArchiveSizeMismatch) ||
			errors.Is(peekErr, zip.ErrFormat) {
			return nil, peekErr
		}
	}
	if !bytes.Contains(header, []byte("%PDF-")) {
		return nil, errors.New("文件不包含可读取的 PDF")
	}
	return input, nil
}

func copyAndHashPDF(dst io.Writer, input io.Reader, expectedSize int64, onProgress func(done, total int64)) (docID, docMD5 string, err error) {
	hash := sha256.New()
	md5Hash := md5.New()
	mw := io.MultiWriter(hash, md5Hash)
	if dst != nil {
		mw = io.MultiWriter(dst, hash, md5Hash)
	}
	buf := make([]byte, copyBufferSize)
	if _, err := io.CopyBuffer(mw, newProgressReader(input, expectedSize, onProgress), buf); err != nil {
		return "", "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), fmt.Sprintf("%x", md5Hash.Sum(nil)), nil
}

func syncFilePath(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		f, err = os.Open(path)
		if err != nil {
			return err
		}
	}
	syncErr := syncFileFn(f)
	closeErr := f.Close()
	return errors.Join(syncErr, closeErr)
}

func (s *Store) addInFlightDocument(id string) {
	if id == "" {
		return
	}
	s.inFlightMu.Lock()
	if s.inFlightDocuments == nil {
		s.inFlightDocuments = make(map[string]int)
	}
	s.inFlightDocuments[id]++
	s.inFlightMu.Unlock()
}

func (s *Store) releaseInFlightDocument(id string) int {
	if id == "" {
		return 0
	}
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlightDocuments == nil {
		return 0
	}
	n := s.inFlightDocuments[id] - 1
	if n <= 0 {
		delete(s.inFlightDocuments, id)
		return 0
	}
	s.inFlightDocuments[id] = n
	return n
}

func (s *Store) isInFlightDocument(id string) bool {
	if id == "" {
		return false
	}
	s.inFlightMu.Lock()
	n := s.inFlightDocuments[id]
	s.inFlightMu.Unlock()
	return n > 0
}

func (s *Store) saveDocument(ctx context.Context, source io.Reader, title string, expectedSize int64, onProgress func(done, total int64)) (Document, string, bool, error) {
	input, err := openPDFReader(ctx, source)
	if err != nil {
		return Document{}, "", false, err
	}
	dir := filepath.Join(s.dir, "documents")
	if err := checkAvailableSpace(dir, expectedSize); err != nil {
		return Document{}, "", false, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Document{}, "", false, err
	}
	temp, err := os.CreateTemp(dir, ".pdf-*")
	if err != nil {
		return Document{}, "", false, mapDiskSpaceError(err)
	}
	defer os.Remove(temp.Name())
	docID, docMD5, copyErr := copyAndHashPDF(temp, input, expectedSize, onProgress)
	if err := mapDiskSpaceError(errors.Join(copyErr, syncFileFn(temp), temp.Close())); err != nil {
		return Document{}, "", false, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Document{}, "", false, err
		}
	}
	doc := Document{ID: docID, Title: title}
	dst := s.DocumentPath(doc.ID)
	s.addInFlightDocument(doc.ID)
	if _, err := os.Stat(dst); err == nil {
		return doc, docMD5, false, nil
	}
	if err := os.Rename(temp.Name(), dst); err != nil {
		s.releaseInFlightDocument(doc.ID)
		return Document{}, "", false, mapDiskSpaceError(err)
	}
	if err := syncDirFn(dir); err != nil {
		s.releaseInFlightDocument(doc.ID)
		return Document{}, "", false, mapDiskSpaceError(err)
	}
	return doc, docMD5, true, nil
}

func (s *Store) saveDocumentFromPath(ctx context.Context, path, title string, canMove bool, onProgress func(done, total int64)) (Document, string, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Document{}, "", false, err
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return Document{}, "", false, err
	}
	var expectedSize int64 = -1
	if info, statErr := f.Stat(); statErr == nil && info.Size() >= 0 {
		expectedSize = info.Size()
	}
	if !canMove {
		defer f.Close()
		return s.saveDocument(ctx, f, title, expectedSize, onProgress)
	}

	input, err := openPDFReader(ctx, f)
	if err != nil {
		_ = f.Close()
		return Document{}, "", false, err
	}
	docID, docMD5, copyErr := copyAndHashPDF(nil, input, expectedSize, onProgress)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return Document{}, "", false, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Document{}, "", false, err
		}
	}
	doc := Document{ID: docID, Title: title}
	dst := s.DocumentPath(doc.ID)
	s.addInFlightDocument(doc.ID)
	if _, err := os.Stat(dst); err == nil {
		return doc, docMD5, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		s.releaseInFlightDocument(doc.ID)
		return Document{}, "", false, err
	}
	if err := syncFilePath(path); err != nil {
		s.releaseInFlightDocument(doc.ID)
		return Document{}, "", false, mapDiskSpaceError(err)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			s.releaseInFlightDocument(doc.ID)
			return Document{}, "", false, err
		}
	}
	if err := os.Rename(path, dst); err == nil {
		if err := syncDirFn(filepath.Dir(dst)); err != nil {
			s.releaseInFlightDocument(doc.ID)
			return Document{}, "", false, mapDiskSpaceError(err)
		}
		return doc, docMD5, true, nil
	}
	s.releaseInFlightDocument(doc.ID)

	// Cross-device rename failed; fall back to streaming copy.
	f2, err := os.Open(path)
	if err != nil {
		return Document{}, "", false, err
	}
	defer f2.Close()
	return s.saveDocument(ctx, f2, title, expectedSize, onProgress)
}

func (s *Store) importPDF(path string, opts ImportOptions) (ImportResult, error) {
	source := filepath.Base(path)
	title := strings.TrimSpace(strings.TrimSuffix(source, filepath.Ext(source)))
	if title == "" {
		title = "未命名 PDF"
	}
	progressFn := stageProgressFn(opts.OnProgress, ImportStageImportPDF, 1, 1)
	doc, _, created, err := s.saveDocumentFromPath(opts.Ctx, path, title, opts.CanMoveSource, progressFn)
	if err != nil {
		return ImportResult{}, err
	}
	docReleased := false
	releaseDoc := func() {
		if !docReleased {
			docReleased = true
			s.releaseInFlightDocument(doc.ID)
		}
	}
	defer releaseDoc()

	s.mu.Lock()
	defer s.mu.Unlock()
	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			releaseDoc()
			if created {
				var liveBooks []Book
				if _, lib, readErr := s.readIndexAndLibraryLocked(); readErr == nil {
					liveBooks = lib.Books
				}
				s.cleanupCreatedDocuments([]string{doc.ID}, liveBooks)
			}
			return ImportResult{}, err
		}
	}
	_, library, err := s.readIndexAndLibraryLocked()
	if err != nil {
		releaseDoc()
		if created {
			s.cleanupCreatedDocuments([]string{doc.ID}, nil)
		}
		return ImportResult{}, err
	}
	book := Book{ID: "pdf-" + doc.ID, Title: doc.Title, Source: source, Documents: []Document{doc}}
	if indexBook(&library, book.ID) >= 0 {
		releaseDoc()
		return ImportResult{Library: library, BookID: book.ID}, nil
	}
	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			releaseDoc()
			if created {
				s.cleanupCreatedDocuments([]string{doc.ID}, library.Books)
			}
			return ImportResult{}, err
		}
	}
	library.Books = append(library.Books, book)
	if err := s.writeAllShards(library, map[string]bool{book.ID: true}); err != nil {
		releaseDoc()
		if created {
			s.cleanupCreatedDocuments([]string{doc.ID}, library.Books[:len(library.Books)-1])
		}
		return ImportResult{}, mapDiskSpaceError(err)
	}
	releaseDoc()
	return ImportResult{Library: library, BookID: book.ID, Added: 1}, nil
}

func (s *Store) importPackagePDFs(ctx context.Context, path string, configs *bookConfigIndex, onProgress func(ImportProgress)) ([]Document, []string, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, nil, err
	}
	defer archive.Close()
	var pdfEntries []*zip.File
	var totalExpected uint64
	for _, entry := range archive.File {
		name := filepath.Base(entry.Name)
		if !entry.Mode().IsRegular() || !strings.EqualFold(filepath.Ext(name), ".pdf") ||
			strings.HasPrefix(entry.Name, "__MACOSX/") || strings.HasPrefix(name, "._") {
			continue
		}
		if entry.UncompressedSize64 > uint64(importMaxEntryBytes) {
			return nil, nil, errArchiveEntryTooLarge
		}
		if entry.UncompressedSize64 > uint64(importMaxArchiveBytes)-totalExpected {
			return nil, nil, errArchiveTotalTooLarge
		}
		pdfEntries = append(pdfEntries, entry)
		totalExpected += entry.UncompressedSize64
	}
	if len(pdfEntries) == 0 {
		return nil, nil, nil
	}
	docsDir := filepath.Join(s.dir, "documents")
	neededBytes := clampInt64Size(totalExpected)
	if err := checkAvailableSpace(docsDir, neededBytes); err != nil {
		return nil, nil, err
	}

	remainingArchive := importMaxArchiveBytes
	var documents []Document
	var createdDocIDs []string
	seen := make(map[string]bool)
	createdSeen := make(map[string]bool)
	releaseAll := func() {
		for _, d := range documents {
			s.releaseInFlightDocument(d.ID)
		}
	}
	for i, entry := range pdfEntries {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				releaseAll()
				return nil, createdDocIDs, err
			}
		}
		name := filepath.Base(entry.Name)
		entrySize := entryUncompressedSize(entry)
		file, err := entry.Open()
		if err != nil {
			releaseAll()
			return nil, createdDocIDs, err
		}
		bounded, err := newBoundedZipEntryReader(ctx, entry, file, docsDir, &remainingArchive)
		if err != nil {
			_ = file.Close()
			releaseAll()
			return nil, createdDocIDs, fmt.Errorf("无法导入 PDF %s：%w", name, err)
		}
		stem := strings.TrimSuffix(name, filepath.Ext(name))
		title := stem
		hashNamed := pdfID.MatchString(title)
		if hashNamed {
			title = fmt.Sprintf("文档 %d", len(documents)+1)
		}
		progressFn := stageProgressFn(onProgress, ImportStageImportPDF, i+1, len(pdfEntries))
		doc, docMD5, created, saveErr := s.saveDocument(ctx, bounded, title, entrySize, progressFn)
		if saveErr == nil && created && !createdSeen[doc.ID] {
			createdSeen[doc.ID] = true
			createdDocIDs = append(createdDocIDs, doc.ID)
		}
		closeErr := file.Close()
		if saveErr != nil {
			releaseAll()
			return nil, createdDocIDs, fmt.Errorf("无法导入 PDF %s：%w", name, errors.Join(saveErr, closeErr))
		}
		if closeErr != nil {
			s.releaseInFlightDocument(doc.ID)
			releaseAll()
			return nil, createdDocIDs, fmt.Errorf("无法导入 PDF %s：%w", name, closeErr)
		}
		remainingArchive -= bounded.bytesRead()
		if cfg, ok := configs.matchDocument(stem, docMD5, doc.ID, len(pdfEntries) == 1); ok {
			if cfg.title != "" && (hashNamed || doc.Title == "") {
				doc.Title = cfg.title
			}
			if cfg.currPage > 0 {
				doc.LastPage = cfg.currPage
			}
			if len(cfg.toc) > 0 {
				doc.TOC = slices.Clone(cfg.toc)
			}
		}
		if !seen[doc.ID] {
			seen[doc.ID] = true
			documents = append(documents, doc)
		} else {
			s.releaseInFlightDocument(doc.ID)
		}
	}
	return documents, createdDocIDs, nil
}

func referencedDocuments(books []Book) map[string]bool {
	if len(books) == 0 {
		return nil
	}
	referenced := make(map[string]bool)
	for _, b := range books {
		for _, doc := range b.Documents {
			referenced[doc.ID] = true
		}
	}
	return referenced
}

func (s *Store) cleanupCreatedDocuments(createdDocIDs []string, books []Book) {
	if len(createdDocIDs) == 0 {
		return
	}
	referenced := referencedDocuments(books)
	for _, id := range createdDocIDs {
		if referenced[id] || s.isInFlightDocument(id) {
			continue
		}
		if path := s.DocumentPath(id); path != "" {
			_ = os.Remove(path)
		}
	}
}

func (s *Store) gcDocuments(books []Book) {
	referenced := referencedDocuments(books)
	dir := filepath.Join(s.dir, "documents")
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".pdf")
		if ok && !entry.IsDir() && pdfID.MatchString(id) && !referenced[id] && !s.isInFlightDocument(id) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}
