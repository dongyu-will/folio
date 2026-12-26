package notebook

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	userNotePrefix  = "user-"
	topicBookPrefix = "topic:"
)

// ErrStoreIntegrity marks missing, corrupted, or mismatched local store metadata/shards.
var ErrStoreIntegrity = errors.New("本地笔记库数据不完整或已损坏")

type Library struct {
	Books []Book `json:"books"`
}

type libraryIndex struct {
	Version int         `json:"version"`
	Books   []bookEntry `json:"books"`
}

type bookEntry struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Source       string `json:"source"`
	MediaVersion int    `json:"mediaVersion,omitempty"`
	File         string `json:"file"`
}

type Store struct {
	dir               string
	mu                sync.Mutex
	rev               uint64
	settingsMu        sync.Mutex
	drawingMu         sync.Mutex
	drawingJournals   map[string]drawingJournal
	inkRenderer       string
	inFlightMu        sync.Mutex
	inFlightMedia     map[string]int
	inFlightDocuments map[string]int
}

// PartialReadError is returned by Store.Read and Store.ReconcileStartup when
// one or more book shards failed to load while the remaining healthy notebooks
// were returned.
type PartialReadError struct {
	Failed int
	Files  []string
	Errs   []error
}

func (e *PartialReadError) Error() string {
	if e == nil || e.Failed <= 0 {
		return ""
	}
	return fmt.Sprintf("有 %d 个笔记本数据损坏无法读取，已加载其余正常笔记本", e.Failed)
}

func (e *PartialReadError) Unwrap() []error {
	if e == nil {
		return nil
	}
	return e.Errs
}

func isPartialReadError(err error) bool {
	var partial *PartialReadError
	return errors.As(err, &partial)
}

var bookShardFile = regexp.MustCompile(`^[a-f0-9]{64}\.json$`)

type ImportResult struct {
	Library Library `json:"library"`
	BookID  string  `json:"bookId"`
	Added   int     `json:"added"`
	Updated int     `json:"updated"`
}

func NewStore(dir string) *Store {
	return &Store{dir: dir}
}

func (s *Store) SetInkRenderer(path string) { s.inkRenderer = path }

func (s *Store) indexPath() string  { return filepath.Join(s.dir, "index.json") }
func (s *Store) legacyPath() string { return filepath.Join(s.dir, "library.json") }
func (s *Store) booksDir() string   { return filepath.Join(s.dir, "books") }
func (s *Store) mediaDir() string   { return filepath.Join(s.dir, "media") }

func bookFileName(bookID string) string {
	return fmt.Sprintf("%x.json", sha256.Sum256([]byte(bookID)))
}

func (s *Store) MediaPath(name string) string {
	if !mediaName.MatchString(name) {
		return ""
	}
	return filepath.Join(s.mediaDir(), name)
}

func (s *Store) Read() (Library, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.read()
}

// ReconcileStartup loads the library under s.mu, rebuilding index.json from
// intact books/*.json shards if index.json is missing or corrupt, and removes
// unreferenced orphan books/<sha256>.json shards only when index.json loaded
// cleanly with zero shard read errors (without rebuilding or migrating).
func (s *Store) ReconcileStartup() (Library, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, err := s.readWithState(true)
	if err != nil {
		return Library{}, err
	}
	if state.indexPresent && !state.rebuiltIndex && !state.migrated && len(state.failedEntries) == 0 {
		s.gcBooks(state.index)
	}
	return state.library, state.partialError()
}

type indexReadResult struct {
	index         libraryIndex
	migrated      *Library
	rebuiltBooks  []Book
	failedEntries []bookEntry
	failedErrs    []error
	indexPresent  bool
	rebuiltIndex  bool
}

type readState struct {
	library       Library
	index         libraryIndex
	failedEntries []bookEntry
	failedErrs    []error
	indexPresent  bool
	rebuiltIndex  bool
	migrated      bool
}

func (r readState) partialError() error {
	if len(r.failedEntries) == 0 {
		return nil
	}
	files := make([]string, 0, len(r.failedEntries))
	for _, e := range r.failedEntries {
		files = append(files, e.File)
	}
	return &PartialReadError{
		Failed: len(r.failedEntries),
		Files:  files,
		Errs:   r.failedErrs,
	}
}

func (s *Store) read() (Library, error) {
	state, err := s.readWithState(false)
	if err != nil {
		return Library{}, err
	}
	return state.library, state.partialError()
}

func validateBookEntryFile(file string) error {
	if file == "" || file != filepath.Base(file) || strings.HasPrefix(file, ".") || !strings.HasSuffix(strings.ToLower(file), ".json") {
		return errors.New("无效的笔记本索引路径")
	}
	return nil
}

func validateFullLibraryIndex(idx libraryIndex) error {
	if idx.Version < 0 || idx.Version > 1 {
		return fmt.Errorf("%w：不受支持的索引版本 %d", ErrStoreIntegrity, idx.Version)
	}
	seenID := make(map[string]bool, len(idx.Books))
	seenFile := make(map[string]bool, len(idx.Books))
	for _, entry := range idx.Books {
		if entry.ID == "" {
			return fmt.Errorf("%w：索引中存在空笔记本 ID", ErrStoreIntegrity)
		}
		if err := validateBookEntryFile(entry.File); err != nil {
			return fmt.Errorf("%w：%w", ErrStoreIntegrity, err)
		}
		if seenID[entry.ID] {
			return fmt.Errorf("%w：索引中存在重复的笔记本 ID %q", ErrStoreIntegrity, entry.ID)
		}
		if seenFile[entry.File] {
			return fmt.Errorf("%w：索引中存在重复的笔记本分片文件 %q", ErrStoreIntegrity, entry.File)
		}
		seenID[entry.ID] = true
		seenFile[entry.File] = true
	}
	return nil
}

func readValidatedBookShardFromDir(booksDir string, entry bookEntry) (Book, error) {
	if err := validateBookEntryFile(entry.File); err != nil {
		return Book{}, fmt.Errorf("%w：%w", ErrStoreIntegrity, err)
	}
	data, err := os.ReadFile(filepath.Join(booksDir, entry.File))
	if err != nil {
		return Book{}, fmt.Errorf("%w：无法读取笔记本 %q 的分片文件 %q：%w", ErrStoreIntegrity, entry.ID, entry.File, err)
	}
	var book Book
	if err := json.Unmarshal(data, &book); err != nil {
		return Book{}, fmt.Errorf("%w：无法读取笔记本 %q 的数据：%w", ErrStoreIntegrity, entry.ID, err)
	}
	if book.ID != entry.ID {
		return Book{}, fmt.Errorf("%w：笔记本索引与分片不匹配（索引 %q，文件 %q），分片内 ID 为 %q", ErrStoreIntegrity, entry.ID, entry.File, book.ID)
	}
	return book, nil
}

func validateStoreDirectory(dir string) (libraryIndex, Library, error) {
	data, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		return libraryIndex{}, Library{}, fmt.Errorf("%w：读取索引失败：%w", ErrStoreIntegrity, err)
	}
	var idx libraryIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return libraryIndex{}, Library{}, fmt.Errorf("%w：索引损坏：%w", ErrStoreIntegrity, err)
	}
	if err := validateFullLibraryIndex(idx); err != nil {
		return libraryIndex{}, Library{}, err
	}
	booksDir := filepath.Join(dir, "books")
	books := make([]Book, 0, len(idx.Books))
	for _, entry := range idx.Books {
		book, err := readValidatedBookShardFromDir(booksDir, entry)
		if err != nil {
			return libraryIndex{}, Library{}, err
		}
		books = append(books, book)
	}
	return idx, Library{Books: books}, nil
}

func (s *Store) readIndexAndLibraryLocked() (libraryIndex, Library, error) {
	idx, migrated, err := s.readIndex()
	if err != nil {
		return libraryIndex{}, Library{}, err
	}
	if migrated != nil {
		return idx, *migrated, nil
	}
	if err := validateFullLibraryIndex(idx); err != nil {
		return libraryIndex{}, Library{}, err
	}
	books := make([]Book, 0, len(idx.Books))
	for _, entry := range idx.Books {
		book, err := readValidatedBookShardFromDir(s.booksDir(), entry)
		if err != nil {
			return libraryIndex{}, Library{}, err
		}
		books = append(books, book)
	}
	return idx, Library{Books: books}, nil
}

func (s *Store) readWithState(allowRebuild bool) (readState, error) {
	res, err := s.readIndexWithState(allowRebuild)
	if err != nil {
		return readState{}, err
	}
	if res.migrated != nil {
		return readState{
			library:      *res.migrated,
			index:        res.index,
			indexPresent: true,
			migrated:     true,
		}, nil
	}
	if res.rebuiltIndex {
		return readState{
			library:       Library{Books: res.rebuiltBooks},
			index:         res.index,
			failedEntries: res.failedEntries,
			failedErrs:    res.failedErrs,
			indexPresent:  res.indexPresent,
			rebuiltIndex:  true,
		}, nil
	}
	books := make([]Book, 0, len(res.index.Books))
	var failedEntries []bookEntry
	var failedErrs []error
	for _, entry := range res.index.Books {
		book, err := readValidatedBookShardFromDir(s.booksDir(), entry)
		if err != nil {
			failedEntries = append(failedEntries, entry)
			failedErrs = append(failedErrs, err)
			continue
		}
		books = append(books, book)
	}
	return readState{
		library:       Library{Books: books},
		index:         res.index,
		failedEntries: failedEntries,
		failedErrs:    failedErrs,
		indexPresent:  res.indexPresent,
	}, nil
}

// readIndex loads index.json, transparently migrating a legacy single-file
// library.json into sharded books/<hash>.json files on first access.
func (s *Store) readIndex() (libraryIndex, *Library, error) {
	res, err := s.readIndexWithState(false)
	if err != nil {
		return libraryIndex{}, nil, err
	}
	return res.index, res.migrated, nil
}

func (s *Store) readIndexWithState(allowRebuild bool) (indexReadResult, error) {
	data, err := os.ReadFile(s.indexPath())
	if errors.Is(err, os.ErrNotExist) {
		legacyData, legacyErr := os.ReadFile(s.legacyPath())
		if errors.Is(legacyErr, os.ErrNotExist) {
			if allowRebuild {
				return s.rebuildIndexFromShards(nil)
			}
			entries, dirErr := os.ReadDir(s.booksDir())
			if dirErr != nil && !errors.Is(dirErr, os.ErrNotExist) {
				return indexReadResult{}, dirErr
			}
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".json") {
					continue
				}
				if info, infoErr := entry.Info(); infoErr == nil && info.Mode().IsRegular() {
					return indexReadResult{}, fmt.Errorf("%w：缺少 index.json，但本地仍存在笔记本分片文件", ErrStoreIntegrity)
				}
			}
			return indexReadResult{index: libraryIndex{Version: 1, Books: []bookEntry{}}}, nil
		}
		if legacyErr != nil {
			return indexReadResult{}, legacyErr
		}
		var legacy Library
		if err := json.Unmarshal(legacyData, &legacy); err != nil {
			return indexReadResult{}, fmt.Errorf("无法读取本地笔记库：%w", err)
		}
		if legacy.Books == nil {
			legacy.Books = []Book{}
		}
		if err := s.writeAllShards(legacy, nil); err != nil {
			return indexReadResult{}, err
		}
		_ = os.Remove(s.legacyPath())
		return indexReadResult{
			index:        makeIndex(legacy.Books),
			migrated:     &legacy,
			indexPresent: true,
		}, nil
	}
	if err != nil {
		return indexReadResult{}, err
	}
	var idx libraryIndex
	if parseErr := json.Unmarshal(data, &idx); parseErr != nil {
		indexErr := fmt.Errorf("%w：无法读取本地笔记索引：%w", ErrStoreIntegrity, parseErr)
		if allowRebuild {
			return s.rebuildIndexFromShards(indexErr)
		}
		return indexReadResult{}, indexErr
	}
	if idx.Version < 0 || idx.Version > 1 {
		return indexReadResult{}, fmt.Errorf("%w：不受支持的索引版本 %d", ErrStoreIntegrity, idx.Version)
	}
	return indexReadResult{index: idx, indexPresent: true}, nil
}

// rebuildIndexFromShards scans intact books/*.json shards (ignoring hidden temp
// files), rebuilds libraryIndex via makeIndexWithPreserved, and writes
// index.json atomically. It never deletes any file under books/.
func (s *Store) rebuildIndexFromShards(corruptIndexErr error) (indexReadResult, error) {
	entries, err := os.ReadDir(s.booksDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if corruptIndexErr != nil {
				return indexReadResult{}, corruptIndexErr
			}
			return indexReadResult{index: libraryIndex{Version: 1, Books: []bookEntry{}}}, nil
		}
		return indexReadResult{}, err
	}

	var books []Book
	seenIDs := make(map[string]int)
	var failedEntries []bookEntry
	var failedErrs []error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(s.booksDir(), name))
		if readErr != nil {
			failedEntries = append(failedEntries, bookEntry{File: name})
			failedErrs = append(failedErrs, fmt.Errorf("%w：无法读取笔记本分片文件 %q：%w", ErrStoreIntegrity, name, readErr))
			continue
		}
		var book Book
		if parseErr := json.Unmarshal(data, &book); parseErr != nil {
			failedEntries = append(failedEntries, bookEntry{File: name})
			failedErrs = append(failedErrs, fmt.Errorf("%w：无法读取笔记本数据：%w", ErrStoreIntegrity, parseErr))
			continue
		}
		if book.ID == "" {
			failedEntries = append(failedEntries, bookEntry{File: name})
			failedErrs = append(failedErrs, fmt.Errorf("%w：无法读取笔记本数据：缺少笔记本标识", ErrStoreIntegrity))
			continue
		}
		if prevIdx, exists := seenIDs[book.ID]; exists {
			if name == bookFileName(book.ID) {
				books[prevIdx] = book
			}
			continue
		}
		seenIDs[book.ID] = len(books)
		books = append(books, book)
	}

	if len(books) == 0 && len(failedEntries) == 0 {
		if corruptIndexErr != nil {
			return indexReadResult{}, corruptIndexErr
		}
		return indexReadResult{index: libraryIndex{Version: 1, Books: []bookEntry{}}}, nil
	}

	if books == nil {
		books = []Book{}
	}
	idx := makeIndexWithPreserved(books, failedEntries)
	if len(books) > 0 {
		if err := s.writeIndex(idx); err != nil {
			return indexReadResult{}, err
		}
	}
	return indexReadResult{
		index:         idx,
		rebuiltBooks:  books,
		failedEntries: failedEntries,
		failedErrs:    failedErrs,
		indexPresent:  len(books) > 0,
		rebuiltIndex:  true,
	}, nil
}

func (s *Store) gcBooks(idx libraryIndex) {
	referenced := make(map[string]bool, len(idx.Books))
	for _, entry := range idx.Books {
		if entry.File != "" {
			referenced[entry.File] = true
		}
		if entry.ID != "" {
			referenced[bookFileName(entry.ID)] = true
		}
	}
	entries, err := os.ReadDir(s.booksDir())
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !bookShardFile.MatchString(name) {
			continue
		}
		if !referenced[name] {
			_ = os.Remove(filepath.Join(s.booksDir(), name))
		}
	}
}

func makeIndex(books []Book) libraryIndex {
	return makeIndexWithPreserved(books, nil)
}

func makeIndexWithPreserved(books []Book, preserved []bookEntry) libraryIndex {
	entries := make([]bookEntry, 0, len(books)+len(preserved))
	present := make(map[string]bool, len(books))
	presentFiles := make(map[string]bool, len(books))
	for _, b := range books {
		file := bookFileName(b.ID)
		present[b.ID] = true
		presentFiles[file] = true
		entries = append(entries, bookEntry{
			ID:           b.ID,
			Title:        b.Title,
			Source:       b.Source,
			MediaVersion: b.MediaVersion,
			File:         file,
		})
	}
	for _, entry := range preserved {
		if entry.ID != "" {
			if present[entry.ID] {
				continue
			}
			present[entry.ID] = true
		}
		if entry.File != "" && presentFiles[entry.File] {
			continue
		}
		if entry.File != "" {
			presentFiles[entry.File] = true
		}
		entries = append(entries, entry)
	}
	return libraryIndex{Version: 1, Books: entries}
}

func (s *Store) writeIndex(idx libraryIndex) error {
	data, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	if err := WriteFile(s.indexPath(), data); err != nil {
		return err
	}
	s.rev++
	return nil
}

func (s *Store) writeBook(book Book) error {
	data, err := json.Marshal(book)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.booksDir(), 0700); err != nil {
		return err
	}
	if err := WriteFile(filepath.Join(s.booksDir(), bookFileName(book.ID)), data); err != nil {
		return err
	}
	s.rev++
	return nil
}

func (s *Store) writeAllShards(library Library, dirty map[string]bool) error {
	return s.writeAllShardsPreserving(library, dirty, nil)
}

func (s *Store) writeAllShardsPreserving(library Library, dirty map[string]bool, preserved []bookEntry) error {
	// Ensure a brand-new store has a valid empty index before writing the first
	// shard so an interrupted initial import remains readable and retryable.
	if _, err := os.Stat(s.indexPath()); errors.Is(err, os.ErrNotExist) {
		if err := s.writeIndex(makeIndex(nil)); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	for i := range library.Books {
		book := &library.Books[i]
		if dirty != nil && !dirty[book.ID] {
			continue
		}
		if err := s.writeBook(*book); err != nil {
			return err
		}
	}
	return s.writeIndex(makeIndexWithPreserved(library.Books, preserved))
}

func (s *Store) Import(path string) (ImportResult, error) {
	return s.ImportWithOptions(path, ImportOptions{})
}

// ImportWithPreview publishes a read-only library snapshot for a new notebook
// before loading its attachments. Only the completed import is saved.
func (s *Store) ImportWithPreview(path string, preview func(ImportResult)) (ImportResult, error) {
	return s.ImportWithOptions(path, ImportOptions{Preview: preview})
}

func (s *Store) ImportWithOptions(path string, opts ImportOptions) (ImportResult, error) {
	if detectImportFormat(path) == ".pdf" {
		return s.importPDF(path, opts)
	}
	return s.importFile(path, false, opts)
}

func (s *Store) importFile(path string, existingOnly bool, opts ImportOptions) (ImportResult, error) {
	format := detectImportFormat(path)
	sink := s.newMediaSink()
	defer sink.cleanup()

	var showText func([]Book)
	if opts.Preview != nil {
		showText = func(books []Book) {
			if len(books) == 0 {
				return
			}
			library, err := s.Read()
			if err != nil && !isPartialReadError(err) {
				return
			}
			isNew := func(book Book) bool {
				return indexBook(&library, book.ID) < 0 && indexBookByTopic(&library, book.ID) < 0
			}
			if !isNew(books[0]) {
				return
			}
			for _, book := range books {
				if isNew(book) {
					library.Books = append(library.Books, book)
				}
			}
			opts.Preview(ImportResult{Library: library, BookID: books[0].ID})
		}
	}
	books, files, configs, err := readMarginNoteWithCtx(opts.Ctx, path, s.inkRenderer, sink, showText, opts.OnProgress)
	if err != nil {
		return ImportResult{}, err
	}

	needPDFs := false
	if format == ".marginpkg" {
		if !existingOnly {
			needPDFs = true
		} else if snapshot, snapErr := s.Read(); snapErr == nil || isPartialReadError(snapErr) {
			needPDFs = slices.ContainsFunc(books, func(b Book) bool {
				if indexBook(&snapshot, b.ID) >= 0 {
					return true
				}
				if i := indexBookByTopic(&snapshot, b.ID); i >= 0 {
					return b.SourceDigest != "" && bookSourceDigest(snapshot.Books[i]) == b.SourceDigest
				}
				return false
			})
		}
	}
	var trackedDocs []Document
	releaseDocs := func() {
		for _, d := range trackedDocs {
			s.releaseInFlightDocument(d.ID)
		}
		trackedDocs = nil
	}
	defer releaseDocs()
	if needPDFs {
		documents, err := s.importPackagePDFs(opts.Ctx, path, configs, opts.OnProgress)
		if err != nil {
			s.mu.Lock()
			if state, readErr := s.readWithState(false); readErr == nil && len(state.failedEntries) == 0 {
				s.gcDocuments(state.library.Books)
			}
			s.mu.Unlock()
			return ImportResult{}, err
		}
		trackedDocs = documents
		for i := range books {
			books[i].Documents = documents
			books[i].PDFsScanned = true
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	state, err := s.readWithState(false)
	if err != nil {
		return ImportResult{}, err
	}
	library := state.library
	result := ImportResult{BookID: books[0].ID}
	resultBookID := ""
	dirty := make(map[string]bool)
	var staleBookFiles []string
	changed := false
	mergedUpdate := false

	for bi, book := range books {
		i := indexBook(&library, book.ID)
		if i < 0 {
			i = indexBookByTopic(&library, book.ID)
		}
		if i >= 0 {
			target := &library.Books[i]
			sameSource := (book.SourceDigest != "" && bookSourceDigest(*target) == book.SourceDigest) ||
				(book.SourceDigest == "" && target.ID == book.ID)
			if sameSource {
				updated := false
				if target.MediaVersion < book.MediaVersion {
					mergeMedia(target, book)
					updated = true
				}
				docs, docsChanged := mergeDocuments(target.Documents, book.Documents)
				if docsChanged {
					target.Documents = docs
					updated = true
				}
				if book.PDFsScanned && !target.PDFsScanned {
					target.PDFsScanned = true
					updated = true
				}
				if updated {
					if target.SourceDigest == "" && book.SourceDigest != "" {
						target.SourceDigest = book.SourceDigest
					}
					dirty[target.ID] = true
					result.Updated++
					changed = true
					mergedUpdate = true
				}
				if bi == 0 {
					resultBookID = target.ID
				}
				continue
			}
			if existingOnly {
				if bi == 0 {
					resultBookID = target.ID
				}
				continue
			}
			oldID := target.ID
			oldFile := bookFileName(oldID)
			mergeBookUpdate(target, book)
			target.UpdatedAt = max(time.Now().Unix(), target.UpdatedAt)
			if target.ID != oldID {
				staleBookFiles = append(staleBookFiles, oldFile)
			}
			dirty[target.ID] = true
			result.Updated++
			changed = true
			mergedUpdate = true
			if bi == 0 {
				resultBookID = target.ID
			}
			continue
		}
		if !existingOnly {
			library.Books = append(library.Books, book)
			dirty[book.ID] = true
			result.Added++
			changed = true
			if bi == 0 {
				resultBookID = book.ID
			}
		}
	}
	if resultBookID != "" {
		result.BookID = resultBookID
	}

	if changed {
		if len(files) > 0 {
			if err := os.MkdirAll(s.mediaDir(), 0700); err != nil {
				return ImportResult{}, err
			}
			for name, data := range files {
				if _, err := writeImmutableFile(s.MediaPath(name), data); err != nil {
					return ImportResult{}, err
				}
			}
		}
		if err := s.writeAllShardsPreserving(library, dirty, state.failedEntries); err != nil {
			return ImportResult{}, err
		}
		releaseDocs()
		for _, oldFile := range staleBookFiles {
			_ = os.Remove(filepath.Join(s.booksDir(), oldFile))
		}
		sink.finalize(referencedMedia(library.Books))
		if mergedUpdate && len(state.failedEntries) == 0 {
			s.gcMedia(library.Books)
		}
	} else {
		sink.finalize(nil)
		releaseDocs()
		if needPDFs && len(state.failedEntries) == 0 {
			s.gcDocuments(library.Books)
		}
	}
	result.Library = library
	return result, nil
}

func blocksHaveNoText(blocks []ContentBlock) bool {
	for _, b := range blocks {
		if strings.TrimSpace(b.Text) != "" {
			return false
		}
	}
	return true
}

func mergeMedia(book *Book, source Book) {
	byID := make(map[string]Note, len(source.Notes))
	for _, n := range source.Notes {
		byID[n.ID] = n
	}
	var dummyIDs []string
	for i := range book.Notes {
		n := &book.Notes[i]
		original, ok := byID[n.ID]
		if !ok {
			if !strings.HasPrefix(n.ID, userNotePrefix) && !n.TitleEdited && !n.BodyEdited &&
				strings.TrimSpace(n.Title) == "" && strings.TrimSpace(n.Body) == "" &&
				strings.TrimSpace(n.Excerpt) == "" && n.Clip == "" && blocksHaveNoText(n.Blocks) && len(n.Children) == 0 {
				dummyIDs = append(dummyIDs, n.ID)
			}
			continue
		}
		n.Clip, n.Blocks = original.Clip, original.Blocks
		n.Style, n.Collapsed = original.Style, original.Collapsed
		n.LayoutMode = original.LayoutMode
		n.HighlightRects = original.HighlightRects
		n.MaskRects = original.MaskRects
		n.BookMD5 = original.BookMD5
		n.BookTitle = original.BookTitle
		if original.CreatedAt > 0 && n.CreatedAt == 0 {
			n.CreatedAt = original.CreatedAt
		}
		if !(n.TitleEdited || n.BodyEdited || n.MetaEdited) || original.UpdatedAt > n.UpdatedAt {
			n.UpdatedAt = original.UpdatedAt
		}
		if !n.MetaEdited {
			n.Color = original.Color
			n.Tags = original.Tags
		}
		n.Links = original.Links
		if original.Page != nil {
			p := *original.Page
			n.Page = &p
		}
		n.TitleEdited = n.TitleEdited || n.Title != original.Title
		n.BodyEdited = n.BodyEdited || n.Body != original.Body
	}
	if len(dummyIDs) > 0 {
		removeNotes(book, dummyIDs)
	}
	book.MediaVersion = source.MediaVersion
}

func isLocallyOwnedNote(n Note) bool {
	return strings.HasPrefix(n.ID, userNotePrefix) ||
		n.TitleEdited ||
		n.BodyEdited ||
		n.MetaEdited ||
		n.ParentUpdatedAt > 0
}

func cloneNote(n Note) Note {
	n.Color = cloneColorPtr(n.Color)
	n.Tags = slices.Clone(n.Tags)
	n.Links = slices.Clone(n.Links)
	n.Children = slices.Clone(n.Children)
	n.HighlightRects = slices.Clone(n.HighlightRects)
	n.MaskRects = slices.Clone(n.MaskRects)
	if n.Page != nil {
		p := *n.Page
		n.Page = &p
	}
	if len(n.Blocks) > 0 {
		blocks := make([]ContentBlock, len(n.Blocks))
		for i, blk := range n.Blocks {
			blk.Spans = slices.Clone(blk.Spans)
			blocks[i] = blk
		}
		n.Blocks = blocks
	}
	return n
}

func buildStructuralParentMap(b Book) map[string]string {
	parent := make(map[string]string, len(b.Notes))
	for _, id := range b.Roots {
		if _, exists := parent[id]; !exists {
			parent[id] = ""
		}
	}
	for _, n := range b.Notes {
		for _, cid := range n.Children {
			if _, exists := parent[cid]; !exists {
				parent[cid] = n.ID
			}
		}
	}
	return parent
}

// mergeBookUpdate updates an existing notebook from a newer MarginNote export
// of the same topic while preserving locally edited notes, moves, and user-added notes.
func mergeBookUpdate(target *Book, incoming Book) {
	if target.SourceTitle != "" {
		incoming.SourceTitle = incoming.Title
		incoming.Title = target.Title
	}
	deletedSet := make(map[string]bool, len(target.DeletedNotes))
	var deletedIDs []string
	for _, id := range target.DeletedNotes {
		if id != "" && !deletedSet[id] {
			deletedSet[id] = true
			deletedIDs = append(deletedIDs, id)
		}
	}
	removeNotes(&incoming, deletedIDs)
	oldByID := make(map[string]Note, len(target.Notes))
	for _, n := range target.Notes {
		oldByID[n.ID] = n
	}
	oldParent := buildStructuralParentMap(*target)
	inSet := make(map[string]bool, len(incoming.Notes))
	survivingSet := make(map[string]bool, len(incoming.Notes)+len(target.Notes))
	for _, n := range incoming.Notes {
		inSet[n.ID] = true
		survivingSet[n.ID] = true
	}
	preservedIDs := make(map[string]bool)
	for _, old := range target.Notes {
		if !inSet[old.ID] && !deletedSet[old.ID] && isLocallyOwnedNote(old) {
			preservedIDs[old.ID] = true
			survivingSet[old.ID] = true
		}
	}

	nearestSurvivingAncestorFrom := func(start string) string {
		visited := make(map[string]bool)
		cur := start
		for cur != "" && !visited[cur] {
			if survivingSet[cur] {
				return cur
			}
			visited[cur] = true
			cur = oldParent[cur]
		}
		return ""
	}
	desiredParent := func(old Note) string {
		if old.ParentUpdatedAt > 0 {
			if old.ParentID == "" {
				return ""
			}
			return nearestSurvivingAncestorFrom(old.ParentID)
		}
		return nearestSurvivingAncestorFrom(oldParent[old.ID])
	}

	desiredMoves := make(map[string]string)
	var moveOrder []string
	notes := make([]Note, 0, len(incoming.Notes)+len(preservedIDs))
	for _, n := range incoming.Notes {
		if old, ok := oldByID[n.ID]; ok {
			n.Review = old.Review
			if old.TitleEdited {
				n.Title = old.Title
				n.TitleEdited = true
			}
			if old.BodyEdited {
				n.Body = old.Body
				n.BodyEdited = true
			}
			if old.MetaEdited {
				n.Color = cloneColorPtr(old.Color)
				n.Tags = slices.Clone(old.Tags)
				n.MetaEdited = true
			}
			if old.CreatedAt > 0 && n.CreatedAt == 0 {
				n.CreatedAt = old.CreatedAt
			}
			if (old.TitleEdited || old.BodyEdited || old.MetaEdited) && old.UpdatedAt > n.UpdatedAt {
				n.UpdatedAt = old.UpdatedAt
			}
			if old.ParentUpdatedAt > 0 {
				n.ParentUpdatedAt = old.ParentUpdatedAt
				desiredMoves[n.ID] = desiredParent(old)
				moveOrder = append(moveOrder, n.ID)
			}
		}
		notes = append(notes, n)
	}

	for _, old := range target.Notes {
		if !preservedIDs[old.ID] {
			continue
		}
		kept := cloneNote(old)
		// Children of preserved nodes are re-attached via desiredMoves below so
		// incoming notes are never pulled away from their updated parent.
		var keptChildren []string
		if strings.HasPrefix(old.ID, userNotePrefix) {
			for _, c := range old.Children {
				if _, moved := desiredMoves[c]; inSet[c] && !moved {
					keptChildren = append(keptChildren, c)
				}
			}
		}
		kept.Children = keptChildren
		notes = append(notes, kept)
		desiredMoves[old.ID] = desiredParent(old)
		moveOrder = append(moveOrder, old.ID)
	}

	roots := slices.Clone(incoming.Roots)
	incomingParent := buildStructuralParentMap(incoming)
	noteIdx := make(map[string]int, len(notes))
	for i, n := range notes {
		noteIdx[n.ID] = i
	}
	detachNode := func(id string) {
		roots = slices.DeleteFunc(roots, func(cid string) bool { return cid == id })
		for k := range notes {
			notes[k].Children = slices.DeleteFunc(notes[k].Children, func(cid string) bool { return cid == id })
		}
	}
	isReachable := func(fromID, targetID string) bool {
		if fromID == targetID {
			return true
		}
		seen := map[string]bool{fromID: true}
		stack := []string{fromID}
		for len(stack) > 0 {
			cur := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			ci, ok := noteIdx[cur]
			if !ok {
				continue
			}
			for _, cid := range notes[ci].Children {
				if cid == targetID {
					return true
				}
				if !seen[cid] {
					seen[cid] = true
					stack = append(stack, cid)
				}
			}
		}
		return false
	}

	var repositionOrder []string
	for _, id := range moveOrder {
		if inSet[id] {
			if curParent, ok := incomingParent[id]; ok && curParent == desiredMoves[id] {
				// Already placed under the target parent (e.g. spliced sibling order after DeleteNote).
				if ni, ok := noteIdx[id]; ok {
					notes[ni].ParentID = curParent
				}
				continue
			}
		}
		repositionOrder = append(repositionOrder, id)
	}
	for _, id := range repositionOrder {
		detachNode(id)
	}
	for _, id := range repositionOrder {
		p := desiredMoves[id]
		if p != "" && (!survivingSet[p] || isReachable(id, p)) {
			p = ""
		}
		if p == "" {
			if !slices.Contains(roots, id) {
				roots = append(roots, id)
			}
		} else if pi, ok := noteIdx[p]; ok {
			if !slices.Contains(notes[pi].Children, id) {
				notes[pi].Children = append(notes[pi].Children, id)
			}
		} else if !slices.Contains(roots, id) {
			roots = append(roots, id)
		}
		if ni, ok := noteIdx[id]; ok {
			notes[ni].ParentID = p
		}
	}
	for i := range notes {
		if notes[i].ParentID != "" && !survivingSet[notes[i].ParentID] {
			notes[i].ParentID = ""
		}
	}

	target.ID = incoming.ID
	if incoming.SourceDigest != "" {
		target.SourceDigest = incoming.SourceDigest
	}
	target.Title = incoming.Title
	target.SourceTitle = incoming.SourceTitle
	target.Source = incoming.Source
	target.MediaVersion = incoming.MediaVersion
	target.Notes = notes
	target.Roots = roots
	target.Documents, _ = mergeDocuments(target.Documents, incoming.Documents)
	target.PDFsScanned = target.PDFsScanned || incoming.PDFsScanned
}

func noteHasMediaRefs(n Note) bool {
	if n.Clip != "" {
		return true
	}
	for _, blk := range n.Blocks {
		if blk.Image != "" {
			return true
		}
	}
	return false
}

func (s *Store) RenameBook(bookID, title string) (Book, error) {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 1000 || strings.ContainsAny(title, "\r\n") {
		return Book{}, errors.New("请输入有效的笔记本名称")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	shard, found, err := s.readIndexedBookShard(bookID)
	if err != nil {
		return Book{}, err
	}
	if !found {
		return Book{}, errors.New("找不到此笔记本")
	}
	book := shard.book
	oldTitle := book.Title
	if book.Title != title {
		if book.SourceTitle == "" {
			book.SourceTitle = book.Title
		}
		book.Title = title
	}
	book.UpdatedAt = max(time.Now().Unix(), book.UpdatedAt)
	if err := s.writeBook(book); err != nil {
		return Book{}, err
	}
	if oldTitle != book.Title || shard.idx.Books[shard.pos].Title != book.Title {
		// The shard owns the current title; keep the index's cached title in sync.
		shard.idx.Books[shard.pos].Title = book.Title
		if err := s.writeIndex(shard.idx); err != nil {
			return Book{}, fmt.Errorf("无法更新笔记本索引：%w", err)
		}
	}
	return book, nil
}

func (s *Store) DeleteNote(bookID, noteID string) (Book, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	book, found, err := s.readBookShard(bookID)
	if err != nil {
		return Book{}, err
	}
	if !found {
		return Book{}, errors.New("找不到此笔记本")
	}
	idx := indexNote(&book, noteID)
	if noteID == "" || idx < 0 {
		return Book{}, errors.New("找不到这条笔记")
	}
	hadMedia := noteHasMediaRefs(book.Notes[idx])
	now := time.Now().Unix()
	parentID := ""
	for _, pn := range book.Notes {
		if slices.Contains(pn.Children, noteID) {
			parentID = pn.ID
			break
		}
	}
	splicedChildren := slices.Clone(book.Notes[idx].Children)
	removeNotes(&book, []string{noteID})
	for _, cid := range splicedChildren {
		if ci := indexNote(&book, cid); ci >= 0 {
			book.Notes[ci].ParentID = parentID
			book.Notes[ci].ParentUpdatedAt = max(now, book.Notes[ci].ParentUpdatedAt+1)
		}
	}
	if !strings.HasPrefix(noteID, userNotePrefix) && !slices.Contains(book.DeletedNotes, noteID) {
		book.DeletedNotes = append(book.DeletedNotes, noteID)
	}
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBook(book); err != nil {
		return Book{}, err
	}
	if hadMedia {
		if state, readErr := s.readWithState(false); readErr == nil && len(state.failedEntries) == 0 {
			s.gcMedia(state.library.Books)
		}
	}
	return book, nil
}

// removeNotes splices surviving children into the removed nodes' positions.
func removeNotes(book *Book, ids []string) {
	if len(ids) == 0 {
		return
	}
	removed := make(map[string][]string, len(ids))
	idsSet := make(map[string]bool, len(ids))
	for _, id := range ids {
		idsSet[id] = true
	}
	for _, note := range book.Notes {
		if idsSet[note.ID] {
			removed[note.ID] = note.Children
		}
	}
	splice := func(links []string, parent string) []string {
		var out []string
		seen := map[string]bool{parent: true}
		stack := slices.Clone(links)
		slices.Reverse(stack)
		for len(stack) > 0 {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[id] {
				continue
			}
			seen[id] = true
			if idsSet[id] {
				for _, child := range slices.Backward(removed[id]) {
					stack = append(stack, child)
				}
			} else {
				out = append(out, id)
			}
		}
		return out
	}
	book.Roots = splice(book.Roots, "")
	book.Notes = slices.DeleteFunc(book.Notes, func(n Note) bool { return idsSet[n.ID] })
	for i := range book.Notes {
		n := &book.Notes[i]
		if len(n.Children) > 0 {
			n.Children = splice(n.Children, n.ID)
		}
	}
}

// RecoverMedia upgrades books imported before attachments were supported.
// Only matching archive fingerprints can change an existing notebook.
// It inspects the already-loaded books slice and reports whether any book changed.
func (s *Store) RecoverMedia(downloads string, books []Book) (bool, error) {
	var err error
	changed := false
	seen := make(map[string]bool)
	for _, book := range books {
		source := book.Source
		missingPDFs := !book.PDFsScanned && strings.EqualFold(filepath.Ext(source), ".marginpkg")
		if (!missingPDFs && book.MediaVersion >= mediaVersion(s.inkRenderer)) ||
			source == "" || source != filepath.Base(source) || seen[source] {
			continue
		}
		seen[source] = true
		res, readErr := s.importFile(filepath.Join(downloads, source), true, ImportOptions{})
		if readErr != nil {
			if !errors.Is(readErr, os.ErrNotExist) {
				err = errors.Join(err, readErr)
			}
			continue
		}
		if res.Added > 0 || res.Updated > 0 {
			changed = true
		}
	}
	return changed, err
}

func mergeDocuments(previous, incoming []Document) ([]Document, bool) {
	changed := false
	for _, d := range incoming {
		idx := slices.IndexFunc(previous, func(old Document) bool { return old.ID == d.ID })
		if idx < 0 {
			previous = append(previous, d)
			changed = true
			continue
		}
		old := &previous[idx]
		if d.Title != "" && d.Title != old.Title && strings.HasPrefix(old.Title, "文档 ") {
			old.Title = d.Title
			changed = true
		}
		if d.LastPage > 0 && (old.LastPage == 0 || d.LastPageUpdatedAt > old.LastPageUpdatedAt) {
			old.LastPage = d.LastPage
			old.LastPageUpdatedAt = d.LastPageUpdatedAt
			changed = true
		}
		if len(d.TOC) > 0 && !slices.Equal(old.TOC, d.TOC) {
			old.TOC = slices.Clone(d.TOC)
			changed = true
		}
	}
	return previous, changed
}

func validateNoteInput(title, body string) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" && strings.TrimSpace(body) == "" {
		return "", errors.New("请填写标题或正文")
	}
	if len(title) > 1000 || len(body) > 1<<20 {
		return "", errors.New("标题或正文太长")
	}
	return title, nil
}

type indexedBookShard struct {
	idx  libraryIndex
	pos  int
	book Book
}

func (s *Store) readIndexedBookShard(bookID string) (indexedBookShard, bool, error) {
	idx, _, err := s.readIndex()
	if err != nil {
		return indexedBookShard{}, false, err
	}
	pos := slices.IndexFunc(idx.Books, func(e bookEntry) bool { return e.ID == bookID })
	if pos < 0 {
		return indexedBookShard{}, false, nil
	}
	entry := idx.Books[pos]
	book, err := readValidatedBookShardFromDir(s.booksDir(), entry)
	if err != nil {
		return indexedBookShard{}, false, fmt.Errorf("请求笔记本 %q：%w", bookID, err)
	}
	return indexedBookShard{idx: idx, pos: pos, book: book}, true, nil
}

func (s *Store) readBookShard(bookID string) (Book, bool, error) {
	shard, found, err := s.readIndexedBookShard(bookID)
	if err != nil || !found {
		return Book{}, false, err
	}
	return shard.book, true, nil
}

// SaveDocumentPage persists the last viewed page (1-based) for a single document.
func (s *Store) SaveDocumentPage(bookID, docID string, lastPage int) error {
	if bookID == "" || docID == "" || lastPage < 1 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	book, found, err := s.readBookShard(bookID)
	if err != nil || !found {
		return err
	}
	changed := false
	for i := range book.Documents {
		if book.Documents[i].ID == docID {
			if book.Documents[i].LastPage != lastPage {
				now := time.Now().Unix()
				book.Documents[i].LastPage = lastPage
				book.Documents[i].LastPageUpdatedAt = max(now, book.Documents[i].LastPageUpdatedAt+1)
				book.UpdatedAt = max(now, book.UpdatedAt)
				changed = true
			}
			break
		}
	}
	if !changed {
		return nil
	}
	return s.writeBook(book)
}

// NormalizeTags cleans, strips leading #, deduplicates, and preserves order.
func NormalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tags))
	var out []string
	for _, raw := range tags {
		tag := strings.TrimSpace(raw)
		tag = strings.TrimLeft(tag, "#")
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	return out
}

func cloneColorPtr(c *int) *int {
	if c == nil {
		return nil
	}
	v := *c
	return &v
}

func isDescendantNote(book Book, rootID, candidateID string) bool {
	if rootID == candidateID {
		return true
	}
	byID := make(map[string]int, len(book.Notes))
	for i, n := range book.Notes {
		byID[n.ID] = i
	}
	seen := map[string]bool{rootID: true}
	stack := []string{rootID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		idx, ok := byID[cur]
		if !ok {
			continue
		}
		for _, cid := range book.Notes[idx].Children {
			if cid == candidateID {
				return true
			}
			if !seen[cid] {
				seen[cid] = true
				stack = append(stack, cid)
			}
		}
	}
	return false
}

// SaveNote persists edits by rewriting only the single target book shard.
func (s *Store) SaveNote(bookID, noteID, title, body string) (Book, error) {
	return s.saveNote(bookID, noteID, title, body, false, nil, nil, nil)
}

// SaveNoteWithMeta persists title/body plus optional color, tags, and parent move.
func (s *Store) SaveNoteWithMeta(bookID, noteID, title, body string, color *int, tags []string, newParentID *string) (Book, error) {
	return s.saveNote(bookID, noteID, title, body, true, color, tags, newParentID)
}

func (s *Store) saveNote(bookID, noteID, title, body string, updateMeta bool, color *int, tags []string, newParentID *string) (Book, error) {
	title, err := validateNoteInput(title, body)
	if err != nil {
		return Book{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	book, found, err := s.readBookShard(bookID)
	if err != nil {
		return Book{}, err
	}
	if !found {
		return Book{}, errors.New("找不到这条笔记")
	}
	j := indexNote(&book, noteID)
	if j < 0 {
		return Book{}, errors.New("找不到这条笔记")
	}
	now := time.Now().Unix()
	n := &book.Notes[j]
	if newParentID != nil {
		target := *newParentID
		if target != "" {
			if indexNote(&book, target) < 0 {
				return Book{}, errors.New("找不到目标归属笔记")
			}
			if isDescendantNote(book, noteID, target) {
				return Book{}, errors.New("不能把笔记移动到自己或下级笔记中")
			}
		}
		book.Roots = slices.DeleteFunc(book.Roots, func(id string) bool { return id == noteID })
		for k := range book.Notes {
			book.Notes[k].Children = slices.DeleteFunc(book.Notes[k].Children, func(id string) bool { return id == noteID })
		}
		if target == "" {
			book.Roots = append(book.Roots, noteID)
		} else {
			p := indexNote(&book, target)
			if p >= 0 && !slices.Contains(book.Notes[p].Children, noteID) {
				book.Notes[p].Children = append(book.Notes[p].Children, noteID)
			}
		}
		n = &book.Notes[j]
		n.ParentID = target
		n.ParentUpdatedAt = max(now, n.ParentUpdatedAt+1)
	}
	n.TitleEdited = n.TitleEdited || n.Title != title
	n.BodyEdited = n.BodyEdited || n.Body != body
	n.Title, n.Body = title, body
	if updateMeta {
		n.Color = cloneColorPtr(color)
		n.Tags = NormalizeTags(tags)
		n.MetaEdited = true
	}
	n.UpdatedAt = max(now, n.UpdatedAt)
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBook(book); err != nil {
		return Book{}, err
	}
	return book, nil
}

// AddNote appends a new child note under parentID (or root if empty) and
// rewrites only that book's shard file.
func (s *Store) AddNote(bookID, parentID, title, body string) (Book, string, error) {
	return s.AddNoteWithMeta(bookID, parentID, title, body, nil, nil)
}

// AddNoteWithMeta appends a new child note with optional color and tags.
func (s *Store) AddNoteWithMeta(bookID, parentID, title, body string, color *int, tags []string) (Book, string, error) {
	title, err := validateNoteInput(title, body)
	if err != nil {
		return Book{}, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	book, found, err := s.readBookShard(bookID)
	if err != nil {
		return Book{}, "", err
	}
	if !found {
		return Book{}, "", errors.New("找不到此笔记本")
	}
	now := time.Now().Unix()
	noteID := userNotePrefix + uuid.NewString()
	actualParent := ""
	if parentID != "" {
		if p := indexNote(&book, parentID); p >= 0 {
			actualParent = parentID
			book.Notes[p].Children = append(book.Notes[p].Children, noteID)
		} else {
			book.Roots = append(book.Roots, noteID)
		}
	} else {
		book.Roots = append(book.Roots, noteID)
	}
	book.Notes = append(book.Notes, Note{
		ID:              noteID,
		Title:           title,
		Body:            body,
		Color:           cloneColorPtr(color),
		Tags:            NormalizeTags(tags),
		CreatedAt:       now,
		UpdatedAt:       now,
		TitleEdited:     true,
		BodyEdited:      true,
		MetaEdited:      true,
		ParentID:        actualParent,
		ParentUpdatedAt: now,
	})
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBook(book); err != nil {
		return Book{}, "", err
	}
	return book, noteID, nil
}

type ExcerptNoteInput struct {
	ParentID  string
	Title     string
	BookMD5   string
	BookTitle string
	Page      int64
	Rect      HighlightRect
	ClipPNG   []byte
}

// AddExcerptNote creates a persisted Note for a PDF box excerpt, saving its
// cropped PNG clip into media/ and attaching its normalized highlight region.
func (s *Store) AddExcerptNote(bookID string, in ExcerptNoteInput) (Book, string, error) {
	var (
		clipName    string
		clipPath    string
		clipCreated bool
		clipTracked bool
		persisted   bool
	)
	releaseClip := func() {
		if !clipTracked {
			return
		}
		clipTracked = false
		if !persisted && clipCreated {
			s.releaseInFlightMediaAndRemove(clipName, clipPath)
			return
		}
		s.releaseInFlightMedia(clipName)
	}
	defer releaseClip()

	if len(in.ClipPNG) > 0 {
		if err := os.MkdirAll(s.mediaDir(), 0700); err != nil {
			return Book{}, "", err
		}
		clipName = fmt.Sprintf("%x.png", sha256.Sum256(in.ClipPNG))
		clipPath = filepath.Join(s.mediaDir(), clipName)
		s.addInFlightMedia(clipName)
		clipTracked = true
		var err error
		clipCreated, err = writeImmutableFile(clipPath, in.ClipPNG)
		if err != nil {
			return Book{}, "", err
		}
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		if in.Page > 0 {
			title = fmt.Sprintf("第 %d 页摘录", in.Page)
		} else {
			title = "PDF 摘录"
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	book, found, err := s.readBookShard(bookID)
	if err != nil {
		return Book{}, "", err
	}
	if !found {
		return Book{}, "", errors.New("找不到此笔记本")
	}

	now := time.Now().Unix()
	noteID := userNotePrefix + uuid.NewString()
	actualParent := ""
	if in.ParentID != "" {
		if p := indexNote(&book, in.ParentID); p >= 0 {
			actualParent = in.ParentID
			book.Notes[p].Children = append(book.Notes[p].Children, noteID)
		} else {
			book.Roots = append(book.Roots, noteID)
		}
	} else {
		book.Roots = append(book.Roots, noteID)
	}
	n := Note{
		ID:              noteID,
		Title:           title,
		Clip:            clipName,
		BookMD5:         in.BookMD5,
		BookTitle:       in.BookTitle,
		CreatedAt:       now,
		UpdatedAt:       now,
		TitleEdited:     true,
		BodyEdited:      true,
		MetaEdited:      true,
		ParentID:        actualParent,
		ParentUpdatedAt: now,
	}
	if in.Page > 0 {
		page := in.Page
		n.Page = &page
	}
	if in.Rect.W > 0 && in.Rect.H > 0 && in.Rect.Page > 0 {
		n.HighlightRects = []HighlightRect{in.Rect}
	}
	book.Notes = append(book.Notes, n)
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBook(book); err != nil {
		return Book{}, "", err
	}
	persisted = true
	releaseClip()
	return book, noteID, nil
}

// DeleteBook deletes a notebook shard and garbage-collects orphaned media files.
func (s *Store) DeleteBook(bookID string) (Library, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	state, err := s.readWithState(false)
	if err != nil {
		return Library{}, err
	}
	for _, ferr := range state.failedErrs {
		if errors.Is(ferr, os.ErrNotExist) {
			return Library{}, state.partialError()
		}
	}
	library := state.library
	i := indexBook(&library, bookID)
	if i < 0 {
		return Library{}, errors.New("找不到此笔记本")
	}
	removedBook := library.Books[i]
	removedFile := bookFileName(removedBook.ID)
	removedDrawKey := drawingFileName(removedBook.ID)
	library.Books = slices.Delete(library.Books, i, i+1)
	drawingStillReferenced := slices.ContainsFunc(library.Books, func(b Book) bool {
		return drawingFileName(b.ID) == removedDrawKey
	}) || slices.ContainsFunc(state.failedEntries, func(e bookEntry) bool {
		return e.ID != "" && drawingFileName(e.ID) == removedDrawKey
	})
	if err := s.writeIndex(makeIndexWithPreserved(library.Books, state.failedEntries)); err != nil {
		return Library{}, err
	}
	_ = os.Remove(filepath.Join(s.booksDir(), removedFile))
	if !drawingStillReferenced {
		s.deleteDrawing(removedBook.ID)
	}
	if len(state.failedEntries) == 0 {
		s.gcMedia(library.Books)
		s.gcDocuments(library.Books)
	}
	return library, nil
}

func referencedMedia(books []Book) map[string]bool {
	referenced := make(map[string]bool)
	for _, b := range books {
		for _, n := range b.Notes {
			if n.Clip != "" {
				referenced[n.Clip] = true
			}
			for _, blk := range n.Blocks {
				if blk.Image != "" {
					referenced[blk.Image] = true
				}
			}
		}
	}
	return referenced
}

func (s *Store) addInFlightMedia(name string) {
	s.inFlightMu.Lock()
	if s.inFlightMedia == nil {
		s.inFlightMedia = make(map[string]int)
	}
	s.inFlightMedia[name]++
	s.inFlightMu.Unlock()
}

func (s *Store) releaseInFlightMedia(name string) int {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlightMedia == nil {
		return 0
	}
	n := s.inFlightMedia[name] - 1
	if n <= 0 {
		delete(s.inFlightMedia, name)
		return 0
	}
	s.inFlightMedia[name] = n
	return n
}

func (s *Store) releaseInFlightMediaAndRemove(name, path string) {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlightMedia == nil {
		return
	}
	n := s.inFlightMedia[name] - 1
	if n <= 0 {
		delete(s.inFlightMedia, name)
		if path != "" {
			_ = os.Remove(path)
		}
		return
	}
	s.inFlightMedia[name] = n
}

func (s *Store) isInFlightMedia(name string) bool {
	s.inFlightMu.Lock()
	n := s.inFlightMedia[name]
	s.inFlightMu.Unlock()
	return n > 0
}

type storeMediaSink struct {
	store     *Store
	dirOnce   sync.Once
	dirErr    error
	mu        sync.Mutex
	seen      map[string]bool
	created   map[string]bool
	inFlight  map[string]chan struct{}
	finalized bool
}

func (s *Store) newMediaSink() *storeMediaSink {
	return &storeMediaSink{
		store:    s,
		seen:     make(map[string]bool),
		created:  make(map[string]bool),
		inFlight: make(map[string]chan struct{}),
	}
}

func (w *storeMediaSink) save(name string, data []byte) error {
	path := w.store.MediaPath(name)
	if path == "" {
		return errors.New("无效的媒体文件名")
	}
	var ch chan struct{}
	for {
		w.mu.Lock()
		if w.seen[name] {
			w.mu.Unlock()
			return nil
		}
		if waitCh, busy := w.inFlight[name]; busy {
			w.mu.Unlock()
			<-waitCh
			continue
		}
		ch = make(chan struct{})
		w.inFlight[name] = ch
		w.mu.Unlock()
		break
	}

	w.dirOnce.Do(func() {
		w.dirErr = os.MkdirAll(w.store.mediaDir(), 0700)
	})
	if w.dirErr != nil {
		w.mu.Lock()
		delete(w.inFlight, name)
		close(ch)
		w.mu.Unlock()
		return w.dirErr
	}

	w.store.addInFlightMedia(name)
	created, err := writeImmutableFile(path, data)
	w.mu.Lock()
	delete(w.inFlight, name)
	if err == nil {
		w.seen[name] = true
		if created {
			w.created[name] = true
		}
	} else {
		w.store.releaseInFlightMedia(name)
	}
	close(ch)
	w.mu.Unlock()
	return err
}

func (w *storeMediaSink) finalize(referenced map[string]bool) {
	w.mu.Lock()
	if w.finalized {
		w.mu.Unlock()
		return
	}
	w.finalized = true
	seen := w.seen
	created := w.created
	w.seen = nil
	w.created = nil
	w.mu.Unlock()

	for name := range seen {
		remaining := w.store.releaseInFlightMedia(name)
		if remaining == 0 && created[name] && (referenced == nil || !referenced[name]) {
			_ = os.Remove(w.store.MediaPath(name))
		}
	}
}

func (w *storeMediaSink) cleanup() {
	w.finalize(nil)
}

func (s *Store) gcMedia(books []Book) {
	referenced := referencedMedia(books)
	entries, err := os.ReadDir(s.mediaDir())
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if mediaName.MatchString(name) && !referenced[name] && !s.isInFlightMedia(name) {
			_ = os.Remove(filepath.Join(s.mediaDir(), name))
		}
	}
}

func (s *Store) Book(id string) (Book, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	book, found, err := s.readBookShard(id)
	if err != nil {
		return Book{}, err
	}
	if !found {
		return Book{}, errors.New("找不到此笔记本")
	}
	return book, nil
}

// BookTopicID returns the canonical MarginNote topic ID encoded in either the
// current "topic:<topic>" format or the legacy "<digest>/<topic>" format.
func BookTopicID(bookID string) string {
	if topic, ok := strings.CutPrefix(bookID, topicBookPrefix); ok && topic != "" {
		return topic
	}
	if _, topic, ok := strings.Cut(bookID, "/"); ok && topic != "" {
		return topic
	}
	return ""
}

func bookTopicID(bookID string) string { return BookTopicID(bookID) }

func canonicalBookID(bookID string) string {
	if topic := BookTopicID(bookID); topic != "" {
		return topicBookPrefix + topic
	}
	return bookID
}

func bookSourceDigest(b Book) string {
	if b.SourceDigest != "" {
		return b.SourceDigest
	}
	if prefix, topic, ok := strings.Cut(b.ID, "/"); ok && prefix != "" && topic != "" {
		return prefix
	}
	return ""
}

func drawingStorageKey(bookID string) string {
	if topic := BookTopicID(bookID); topic != "" {
		return topicBookPrefix + topic
	}
	return bookID
}

func indexBook(library *Library, id string) int {
	return slices.IndexFunc(library.Books, func(book Book) bool { return book.ID == id })
}

func indexBookByTopic(library *Library, bookID string) int {
	topic := bookTopicID(bookID)
	if topic == "" {
		return -1
	}
	return slices.IndexFunc(library.Books, func(book Book) bool { return bookTopicID(book.ID) == topic })
}

func indexNote(book *Book, id string) int {
	return slices.IndexFunc(book.Notes, func(note Note) bool { return note.ID == id })
}

// writeImmutableFile atomically writes a content-addressed media blob without
// per-file fsync, skipping the write when the immutable target already exists.
// Returns created=true only when this call newly created the file on disk.
func writeImmutableFile(path string, data []byte) (created bool, err error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := writeAtomicFile(path, ".mgnote-media-*", data, false); err != nil {
		return false, err
	}
	return true, nil
}

func WriteFile(path string, data []byte) error {
	return writeAtomicFile(path, ".mgnote-*", data, true)
}

func writeAtomicFile(path, pattern string, data []byte, sync bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), pattern)
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer os.Remove(tmpName)
	_, writeErr := f.Write(data)
	var syncErr error
	if sync {
		syncErr = f.Sync()
	}
	if err := errors.Join(writeErr, syncErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// CleanupStaleTempFiles removes leftover temporary files created by aborted
// imports or atomic writes older than maxAge.
func (s *Store) CleanupStaleTempFiles(maxAge time.Duration) {
	if s == nil || s.dir == "" {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	drawingsDir := filepath.Join(s.dir, "drawings")
	dirs := []string{
		s.dir,
		s.booksDir(),
		s.mediaDir(),
		filepath.Join(s.dir, "documents"),
		drawingsDir,
	}
	if entries, err := os.ReadDir(drawingsDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".journal") {
				dirs = append(dirs, filepath.Join(drawingsDir, name))
			}
		}
	}
	prefixes := []string{".pdf-", ".mgnote-", ".mgnote-media-"}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
				continue
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if !info.ModTime().After(cutoff) {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}
