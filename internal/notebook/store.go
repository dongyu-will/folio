package notebook

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

const (
	userNotePrefix       = "user-"
	topicBookPrefix      = "topic:"
	currentIndexVersion  = 1
	readingStateFileName = "reading_state.json"
	readingStateVersion  = 1
)

// ErrStoreIntegrity marks missing, corrupted, or mismatched local store metadata/shards.
var ErrStoreIntegrity = errors.New("本地笔记库数据不完整或已损坏")

// ErrIndexAfterCommit means the returned book and note ID are durable. Retrying
// the mutation would duplicate it. Only the cached summary needs repair.
var ErrIndexAfterCommit = errors.New("更改已保存，但笔记本索引未更新，请勿重复提交")

type Library struct {
	Books []Book `json:"books"`
}

// BookSummary holds lightweight catalog metadata stored in index.json so startup,
// UI pickers, and media recovery do not need to deserialize inactive book shards.
type BookSummary struct {
	ID           string
	Title        string
	Source       string
	MediaVersion int
	PDFsScanned  bool
	NoteCount    int
}

// StartupLibrary is returned by Store.ReadStartup with catalog summaries for all
// notebooks and the single loaded active Book (nil when the library is empty).
type StartupLibrary struct {
	Books  []BookSummary
	Active *Book
}

func (b Book) Summary() BookSummary {
	return BookSummary{
		ID:           b.ID,
		Title:        b.Title,
		Source:       b.Source,
		MediaVersion: b.MediaVersion,
		PDFsScanned:  b.PDFsScanned,
		NoteCount:    len(b.Notes),
	}
}

func BookSummaries(books []Book) []BookSummary {
	out := make([]BookSummary, len(books))
	for i, b := range books {
		out[i] = b.Summary()
	}
	return out
}

type libraryIndex struct {
	Version int         `json:"version"`
	Books   []bookEntry `json:"books"`
}

type bookEntry struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Source       string   `json:"source"`
	MediaVersion int      `json:"mediaVersion,omitempty"`
	PDFsScanned  bool     `json:"pdfsScanned,omitempty"`
	NoteCount    int      `json:"noteCount,omitempty"`
	MediaRefs    []string `json:"mediaRefs,omitempty"`
	SummaryReady bool     `json:"summaryReady,omitempty"`
	ShardSize    int64    `json:"shardSize,omitempty"`
	ShardModNano int64    `json:"shardModNano,omitempty"`
	File         string   `json:"file"`
}

func (e bookEntry) summary() BookSummary {
	return BookSummary{
		ID:           e.ID,
		Title:        e.Title,
		Source:       e.Source,
		MediaVersion: e.MediaVersion,
		PDFsScanned:  e.PDFsScanned,
		NoteCount:    e.NoteCount,
	}
}

type documentReadingPos struct {
	LastPage          int   `json:"lastPage"`
	LastPageUpdatedAt int64 `json:"lastPageUpdatedAt"`
}

type readingStateFile struct {
	Version int                                      `json:"version"`
	Books   map[string]map[string]documentReadingPos `json:"books,omitempty"`
}

type readingStateCache struct {
	valid   bool
	exists  bool
	size    int64
	modTime time.Time
	state   readingStateFile
}

type validatedShardBinding struct {
	file    string
	size    int64
	modTime time.Time
	docs    map[string]documentReadingPos
}

type Store struct {
	dir string
	// Lock acquisition order: layoutMu -> mu -> settingsMu -> drawingMu -> readingMu -> inFlightMedia/inFlightDocuments.
	// layoutMu coordinates unlocked export streaming (RLock) with RestoreBackupZIP
	// directory swaps (Lock).
	layoutMu            sync.RWMutex
	mu                  sync.Mutex
	rev                 uint64
	shardCache          map[string]validatedShardBinding
	indexSummariesDirty bool
	writeIndexFn        func(path string, data []byte) error
	settingsMu          sync.Mutex
	drawingMu           sync.Mutex
	drawingJournals     map[string]drawingJournal
	readingMu           sync.Mutex
	readingState        readingStateCache
	readingEpoch        atomic.Uint64
	inkRenderer         string
	inFlightMedia       inFlightRefs
	inFlightDocuments   inFlightRefs
}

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

func (s *Store) indexPath() string        { return filepath.Join(s.dir, "index.json") }
func (s *Store) legacyPath() string       { return filepath.Join(s.dir, "library.json") }
func (s *Store) HasPersistedIndex() bool  { _, err := os.Stat(s.indexPath()); return err == nil }
func (s *Store) readingStatePath() string { return filepath.Join(s.dir, readingStateFileName) }
func (s *Store) booksDir() string         { return filepath.Join(s.dir, "books") }
func (s *Store) mediaDir() string         { return filepath.Join(s.dir, "media") }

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

func (s *Store) read() (Library, error) {
	_, lib, err := s.readIndexAndLibraryLocked()
	return lib, err
}

func bookSummariesFromIndex(idx libraryIndex) []BookSummary {
	out := make([]BookSummary, len(idx.Books))
	for i, e := range idx.Books {
		out[i] = e.summary()
	}
	return out
}

func resolveIndexBookPos(entries []bookEntry, preferredBookID string) int {
	if len(entries) == 0 {
		return -1
	}
	if preferredBookID != "" {
		if pos := slices.IndexFunc(entries, func(e bookEntry) bool { return e.ID == preferredBookID }); pos >= 0 {
			return pos
		}
		if topic := BookTopicID(preferredBookID); topic != "" {
			if pos := slices.IndexFunc(entries, func(e bookEntry) bool { return BookTopicID(e.ID) == topic }); pos >= 0 {
				return pos
			}
		}
	}
	return 0
}

func indexSummariesComplete(idx libraryIndex) bool {
	for _, entry := range idx.Books {
		if !entry.SummaryReady {
			return false
		}
	}
	return true
}

// ReadStartup loads index.json summaries for all notebooks and deserializes only
// the single active book shard (matching preferredBookID by exact ID or topic ID,
// falling back to the first entry). Legacy version 1 indexes lacking summary
// metadata trigger a one-time backfill read and rewrite of index.json (keeping
// version 1 for downgrade compatibility).
func (s *Store) ReadStartup(preferredBookID string) (StartupLibrary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx, migrated, err := s.readIndex()
	if err != nil {
		return StartupLibrary{}, err
	}
	if migrated != nil {
		summaries := bookSummariesFromIndex(idx)
		pos := resolveIndexBookPos(idx.Books, preferredBookID)
		if pos < 0 || pos >= len(migrated.Books) {
			return StartupLibrary{Books: summaries}, nil
		}
		active := migrated.Books[pos]
		s.readingMu.Lock()
		applyReadingStateToBook(&active, s.loadReadingStateLocked())
		s.readingMu.Unlock()
		return StartupLibrary{Books: summaries, Active: &active}, nil
	}
	if err := validateFullLibraryIndex(idx); err != nil {
		return StartupLibrary{}, err
	}
	if len(idx.Books) == 0 {
		return StartupLibrary{Books: []BookSummary{}}, nil
	}
	if !indexSummariesComplete(idx) {
		books := make([]Book, 0, len(idx.Books))
		for _, entry := range idx.Books {
			book, err := readValidatedBookShardFromDir(s.booksDir(), entry)
			if err != nil {
				return StartupLibrary{}, err
			}
			books = append(books, book)
		}
		newIdx := idx.withSummaries(s.booksDir(), books)
		if err := s.writeIndex(newIdx); err != nil {
			return StartupLibrary{}, err
		}
		s.indexSummariesDirty = false
		pos := resolveIndexBookPos(newIdx.Books, preferredBookID)
		active := books[pos]
		s.readingMu.Lock()
		applyReadingStateToBook(&active, s.loadReadingStateLocked())
		s.readingMu.Unlock()
		return StartupLibrary{Books: bookSummariesFromIndex(newIdx), Active: &active}, nil
	}
	pos := resolveIndexBookPos(idx.Books, preferredBookID)
	book, err := readValidatedBookShardFromDir(s.booksDir(), idx.Books[pos])
	if err != nil {
		return StartupLibrary{}, err
	}
	s.readingMu.Lock()
	applyReadingStateToBook(&book, s.loadReadingStateLocked())
	s.readingMu.Unlock()
	summaries := bookSummariesFromIndex(idx)
	summaries[pos] = book.Summary()
	return StartupLibrary{Books: summaries, Active: &book}, nil
}

func validateBookEntryFile(file string) error {
	if file == "" || file != filepath.Base(file) || strings.HasPrefix(file, ".") || !strings.HasSuffix(strings.ToLower(file), ".json") {
		return errors.New("无效的笔记本索引路径")
	}
	return nil
}

func validateFullLibraryIndex(idx libraryIndex) error {
	if idx.Version < 0 || idx.Version > currentIndexVersion {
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
	s.readingMu.Lock()
	defer s.readingMu.Unlock()
	return s.readIndexAndLibraryWithReadingLocked()
}

func (s *Store) readIndexAndLibraryWithReadingLocked() (libraryIndex, Library, error) {
	idx, migrated, err := s.readIndex()
	if err != nil {
		return libraryIndex{}, Library{}, err
	}
	readingState := s.loadReadingStateLocked()
	if migrated != nil {
		for i := range migrated.Books {
			applyReadingStateToBook(&migrated.Books[i], readingState)
		}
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
		applyReadingStateToBook(&book, readingState)
		books = append(books, book)
	}
	return idx, Library{Books: books}, nil
}

// readIndex loads index.json, transparently migrating a legacy single-file
// library.json into sharded books/<hash>.json files on first access.
func (s *Store) readIndex() (libraryIndex, *Library, error) {
	data, err := os.ReadFile(s.indexPath())
	if errors.Is(err, os.ErrNotExist) {
		legacyData, legacyErr := os.ReadFile(s.legacyPath())
		if errors.Is(legacyErr, os.ErrNotExist) {
			entries, dirErr := os.ReadDir(s.booksDir())
			if dirErr != nil && !errors.Is(dirErr, os.ErrNotExist) {
				return libraryIndex{}, nil, dirErr
			}
			for _, entry := range entries {
				name := entry.Name()
				if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".json") {
					continue
				}
				if info, infoErr := entry.Info(); infoErr == nil && info.Mode().IsRegular() {
					return libraryIndex{}, nil, fmt.Errorf("%w：缺少 index.json，但本地仍存在笔记本分片文件", ErrStoreIntegrity)
				}
			}
			return libraryIndex{Version: currentIndexVersion, Books: []bookEntry{}}, nil, nil
		}
		if legacyErr != nil {
			return libraryIndex{}, nil, legacyErr
		}
		var legacy Library
		if err := json.Unmarshal(legacyData, &legacy); err != nil {
			return libraryIndex{}, nil, fmt.Errorf("无法读取本地笔记库：%w", err)
		}
		if legacy.Books == nil {
			legacy.Books = []Book{}
		}
		if err := s.writeAllShards(legacy, nil); err != nil {
			return libraryIndex{}, nil, err
		}
		_ = os.Remove(s.legacyPath())
		return makeIndexForDir(s.booksDir(), legacy.Books), &legacy, nil
	}
	if err != nil {
		return libraryIndex{}, nil, err
	}
	var idx libraryIndex
	if err := json.Unmarshal(data, &idx); err != nil {
		return libraryIndex{}, nil, fmt.Errorf("%w：无法读取本地笔记索引：%w", ErrStoreIntegrity, err)
	}
	if idx.Version < 0 || idx.Version > currentIndexVersion {
		return libraryIndex{}, nil, fmt.Errorf("%w：不受支持的索引版本 %d", ErrStoreIntegrity, idx.Version)
	}
	return idx, nil, nil
}

func noteMediaRefs(n Note) []string {
	var refs []string
	var seen map[string]bool
	add := func(name string) {
		if name == "" {
			return
		}
		if len(refs) == 0 {
			refs = append(refs, name)
			return
		}
		if len(refs) == 1 && refs[0] == name {
			return
		}
		if seen == nil {
			seen = make(map[string]bool, len(n.Blocks)+1)
			for _, r := range refs {
				seen[r] = true
			}
		}
		if seen[name] {
			return
		}
		seen[name] = true
		refs = append(refs, name)
	}
	add(n.Clip)
	for _, blk := range n.Blocks {
		add(blk.Image)
	}
	return refs
}

func bookMediaRefs(b Book) []string {
	var seen map[string]bool
	var refs []string
	add := func(name string) {
		if name == "" {
			return
		}
		if seen == nil {
			seen = make(map[string]bool)
		}
		if seen[name] {
			return
		}
		seen[name] = true
		refs = append(refs, name)
	}
	for _, n := range b.Notes {
		add(n.Clip)
		for _, blk := range n.Blocks {
			add(blk.Image)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	slices.Sort(refs)
	return refs
}

func makeBookEntry(b Book) bookEntry {
	return bookEntry{
		ID:           b.ID,
		Title:        b.Title,
		Source:       b.Source,
		MediaVersion: b.MediaVersion,
		PDFsScanned:  b.PDFsScanned,
		NoteCount:    len(b.Notes),
		MediaRefs:    bookMediaRefs(b),
		SummaryReady: true,
		File:         bookFileName(b.ID),
	}
}

func makeBookEntryForFile(booksDir string, b Book, file string) bookEntry {
	entry := makeBookEntry(b)
	if file != "" {
		entry.File = file
	}
	if booksDir != "" {
		entry.statShard(booksDir)
	}
	return entry
}

func (e *bookEntry) statShard(booksDir string) {
	if info, err := os.Stat(filepath.Join(booksDir, e.File)); err == nil && info.Mode().IsRegular() {
		e.ShardSize = info.Size()
		e.ShardModNano = info.ModTime().UnixNano()
	}
}

func bookEntryEqual(a, b bookEntry) bool {
	return a.ID == b.ID &&
		a.Title == b.Title &&
		a.Source == b.Source &&
		a.MediaVersion == b.MediaVersion &&
		a.PDFsScanned == b.PDFsScanned &&
		a.NoteCount == b.NoteCount &&
		a.SummaryReady == b.SummaryReady &&
		a.ShardSize == b.ShardSize &&
		a.ShardModNano == b.ShardModNano &&
		a.File == b.File &&
		slices.Equal(a.MediaRefs, b.MediaRefs)
}

func makeIndex(books []Book) libraryIndex {
	return makeIndexForDir("", books)
}

func makeIndexForDir(booksDir string, books []Book) libraryIndex {
	return libraryIndex{}.withSummaries(booksDir, books)
}

// The validated v1 index owns the filename. Only new books and freshly
// serialized backup entries default to the hash of the book ID.
func (idx libraryIndex) withSummaries(booksDir string, books []Book) libraryIndex {
	files := make(map[string]string, len(idx.Books))
	for _, e := range idx.Books {
		files[e.ID] = e.File
	}
	entries := make([]bookEntry, 0, len(books))
	for _, b := range books {
		entries = append(entries, makeBookEntryForFile(booksDir, b, files[b.ID]))
	}
	return libraryIndex{Version: currentIndexVersion, Books: entries}
}

func (s *Store) writeIndex(idx libraryIndex) error {
	data, err := json.Marshal(idx)
	if err != nil {
		s.indexSummariesDirty = true
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		s.indexSummariesDirty = true
		return err
	}
	writeFn := WriteFile
	if s.writeIndexFn != nil {
		writeFn = s.writeIndexFn
	}
	if err := writeFn(s.indexPath(), data); err != nil {
		s.indexSummariesDirty = true
		return err
	}
	s.rev++
	return nil
}

func (s *Store) writeBook(book Book) error {
	return s.writeBookFile(book, bookFileName(book.ID))
}

func (s *Store) writeBookFile(book Book, file string) error {
	if err := validateBookEntryFile(file); err != nil {
		return err
	}
	data, err := json.Marshal(book)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.booksDir(), 0700); err != nil {
		return err
	}
	if err := WriteFile(filepath.Join(s.booksDir(), file), data); err != nil {
		return err
	}
	delete(s.shardCache, book.ID)
	s.rev++
	return nil
}

func (s *Store) writeAllShards(library Library, dirty map[string]bool) error {
	_, err := s.writeAllShardsTracked(libraryIndex{}, library, dirty)
	return err
}

func (s *Store) writeAllShardsTracked(prev libraryIndex, library Library, dirty map[string]bool) ([]Book, error) {
	// Ensure a brand-new store has a valid empty index before writing the first
	// shard so an interrupted initial import remains readable and retryable.
	if _, err := os.Stat(s.indexPath()); errors.Is(err, os.ErrNotExist) {
		if err := s.writeIndex(makeIndex(nil)); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	next := prev.withSummaries("", library.Books)
	if err := validateFullLibraryIndex(next); err != nil {
		return nil, err
	}
	owners := make(map[string]string, len(prev.Books))
	for _, e := range prev.Books {
		owners[e.File] = e.ID
	}
	for _, e := range next.Books {
		if owner, ok := owners[e.File]; ok && owner != e.ID {
			return nil, fmt.Errorf("%w：目标分片文件已属于其他笔记本", ErrStoreIntegrity)
		}
	}
	var written []Book
	for i := range library.Books {
		book := &library.Books[i]
		entry := &next.Books[i]
		if dirty == nil || dirty[book.ID] {
			if err := s.writeBookFile(*book, entry.File); err != nil {
				return written, err
			}
			written = append(written, *book)
		}
		entry.statShard(s.booksDir())
	}
	if err := s.writeIndex(next); err != nil {
		return written, err
	}
	s.indexSummariesDirty = false
	return written, nil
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
	defer func() {
		if !sink.hasCreated() {
			sink.release()
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, lib, readErr := s.readIndexAndLibraryLocked(); readErr == nil {
			sink.finalize(referencedMedia(lib.Books))
		} else {
			// Fail-closed: preserve written media when live shards cannot be read.
			sink.release()
		}
	}()

	var showText func([]Book)
	if opts.Preview != nil {
		showText = func(books []Book) {
			if len(books) == 0 {
				return
			}
			library, err := s.Read()
			if err != nil {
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
	books, files, configs, err := readMarginNoteWithCtx(opts.Ctx, path, s.dir, s.inkRenderer, sink, showText, opts.OnProgress)
	if err != nil {
		return ImportResult{}, err
	}

	needPDFs := false
	if format == ".marginpkg" {
		if !existingOnly {
			needPDFs = true
		} else if snapshot, snapErr := s.Read(); snapErr == nil {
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
	var createdDocIDs []string
	var trackedDocs []Document
	releaseDocs := func() {
		for _, d := range trackedDocs {
			s.releaseInFlightDocument(d.ID)
		}
		trackedDocs = nil
	}
	defer releaseDocs()
	if needPDFs {
		var documents []Document
		documents, createdDocIDs, err = s.importPackagePDFs(opts.Ctx, path, configs, opts.OnProgress)
		if err != nil {
			if len(createdDocIDs) > 0 {
				s.mu.Lock()
				var liveBooks []Book
				if lib, readErr := s.read(); readErr == nil {
					liveBooks = lib.Books
				}
				s.cleanupCreatedDocuments(createdDocIDs, liveBooks)
				s.mu.Unlock()
			}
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

	if opts.Ctx != nil {
		if err := opts.Ctx.Err(); err != nil {
			releaseDocs()
			if len(createdDocIDs) > 0 || sink.hasCreated() {
				if _, lib, readErr := s.readIndexAndLibraryLocked(); readErr == nil {
					s.cleanupCreatedDocuments(createdDocIDs, lib.Books)
					sink.finalize(referencedMedia(lib.Books))
				} else {
					// Fail-closed: preserve written media when live shards cannot be read.
					sink.release()
				}
			} else {
				sink.release()
			}
			return ImportResult{}, err
		}
	}

	prevIndex, library, err := s.readIndexAndLibraryLocked()
	if err != nil {
		releaseDocs()
		s.cleanupCreatedDocuments(createdDocIDs, nil)
		return ImportResult{}, err
	}
	persistedBooks := slices.Clone(library.Books)
	result := ImportResult{BookID: books[0].ID}
	resultBookID := ""
	dirty := make(map[string]bool)
	var staleBookFiles []string
	var staleBookIDs []string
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
			if i < len(prevIndex.Books) && prevIndex.Books[i].ID == oldID {
				oldFile = prevIndex.Books[i].File
			}
			mergeBookUpdate(target, book)
			target.UpdatedAt = max(time.Now().Unix(), target.UpdatedAt)
			if target.ID != oldID {
				staleBookFiles = append(staleBookFiles, oldFile)
				staleBookIDs = append(staleBookIDs, oldID)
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
		if opts.Ctx != nil {
			if err := opts.Ctx.Err(); err != nil {
				releaseDocs()
				s.cleanupCreatedDocuments(createdDocIDs, persistedBooks)
				sink.finalize(referencedMedia(persistedBooks))
				return ImportResult{}, err
			}
		}
		wroteMedia := sink.hasCreated()
		if len(files) > 0 {
			if err := os.MkdirAll(s.mediaDir(), 0700); err != nil {
				releaseDocs()
				s.cleanupCreatedDocuments(createdDocIDs, persistedBooks)
				return ImportResult{}, err
			}
			for name, data := range files {
				created, err := writeImmutableFile(s.MediaPath(name), data)
				if err != nil {
					releaseDocs()
					s.cleanupCreatedDocuments(createdDocIDs, persistedBooks)
					return ImportResult{}, err
				}
				if created {
					wroteMedia = true
				}
			}
		}
		if wroteMedia {
			if err := syncDirFn(s.mediaDir()); err != nil {
				releaseDocs()
				s.cleanupCreatedDocuments(createdDocIDs, persistedBooks)
				return ImportResult{}, err
			}
		}
		if writtenBooks, err := s.writeAllShardsTracked(prevIndex, library, dirty); err != nil {
			liveBooks := persistedBooks
			if onDisk, readErr := s.read(); readErr == nil {
				liveBooks = onDisk.Books
			} else if len(writtenBooks) > 0 {
				liveBooks = append(slices.Clone(persistedBooks), writtenBooks...)
			}
			sink.finalize(referencedMedia(liveBooks))
			releaseDocs()
			s.cleanupCreatedDocuments(createdDocIDs, liveBooks)
			return ImportResult{}, err
		}
		releaseDocs()
		for _, oldFile := range staleBookFiles {
			_ = os.Remove(filepath.Join(s.booksDir(), oldFile))
		}
		if len(staleBookIDs) > 0 {
			for _, oldID := range staleBookIDs {
				delete(s.shardCache, oldID)
			}
			s.pruneReadingState(staleBookIDs...)
		}
		sink.finalize(referencedMedia(library.Books))
		if mergedUpdate {
			s.gcMedia(library.Books)
		}
	} else {
		referenced := referencedMedia(library.Books)
		if sink.hasCreatedReferenced(referenced) {
			if err := syncDirFn(s.mediaDir()); err != nil {
				sink.finalize(referenced)
				releaseDocs()
				s.cleanupCreatedDocuments(createdDocIDs, library.Books)
				return ImportResult{}, err
			}
		}
		sink.finalize(referenced)
		releaseDocs()
		s.cleanupCreatedDocuments(createdDocIDs, library.Books)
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
			if !strings.HasPrefix(n.ID, userNotePrefix) && !n.TitleEdited && !n.BodyEdited && !n.MetaEdited && !n.LinksEdited &&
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
		if !(n.TitleEdited || n.BodyEdited || n.MetaEdited || n.LinksEdited) || original.UpdatedAt > n.UpdatedAt {
			n.UpdatedAt = original.UpdatedAt
		}
		if !n.MetaEdited {
			n.Color = original.Color
			n.Tags = original.Tags
		}
		if !n.LinksEdited {
			n.Links = original.Links
		}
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
		n.LinksEdited ||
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
			if old.LinksEdited {
				n.Links = slices.Clone(old.Links)
				n.LinksEdited = true
			}
			if old.CreatedAt > 0 && n.CreatedAt == 0 {
				n.CreatedAt = old.CreatedAt
			}
			if (old.TitleEdited || old.BodyEdited || old.MetaEdited || old.LinksEdited) && old.UpdatedAt > n.UpdatedAt {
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
	if book.Title != title {
		if book.SourceTitle == "" {
			book.SourceTitle = book.Title
		}
		book.Title = title
	}
	book.UpdatedAt = max(time.Now().Unix(), book.UpdatedAt)
	if err := s.writeBookFile(book, shard.file()); err != nil {
		return Book{}, err
	}
	return book, s.updateCommittedSummary(shard, book)
}

func (s *Store) DeleteNote(bookID, noteID string) (Book, error) {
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
	idx := indexNote(&book, noteID)
	if noteID == "" || idx < 0 {
		return Book{}, errors.New("找不到这条笔记")
	}
	deletedMedia := noteMediaRefs(book.Notes[idx])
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
	if err := s.writeBookFile(book, shard.file()); err != nil {
		return Book{}, err
	}
	if err := s.updateCommittedSummary(shard, book); err != nil {
		return book, err
	}
	if len(deletedMedia) > 0 {
		if s.indexSummariesDirty || !indexSummariesComplete(shard.idx) {
			if library, readErr := s.read(); readErr == nil {
				s.gcMedia(library.Books)
			}
		} else {
			s.gcRemovedMediaFromIndex(deletedMedia, shard.idx, shard.pos)
		}
	}
	return book, nil
}

func (s *Store) gcRemovedMediaFromIndex(candidates []string, idx libraryIndex, updatedPos int) {
	remaining := make(map[string]struct{}, len(candidates))
	for _, name := range candidates {
		if mediaName.MatchString(name) {
			remaining[name] = struct{}{}
		}
	}
	if len(remaining) == 0 {
		return
	}
	for _, ref := range idx.Books[updatedPos].MediaRefs {
		delete(remaining, ref)
	}
	if len(remaining) == 0 {
		return
	}
	booksDir := s.booksDir()
	for i, entry := range idx.Books {
		if i == updatedPos {
			continue
		}
		var refs []string
		trusted := false
		if entry.SummaryReady && entry.ShardSize > 0 && entry.ShardModNano != 0 {
			if info, statErr := os.Stat(filepath.Join(booksDir, entry.File)); statErr == nil &&
				info.Mode().IsRegular() &&
				info.Size() == entry.ShardSize &&
				info.ModTime().UnixNano() == entry.ShardModNano {
				refs = entry.MediaRefs
				trusted = true
			}
		}
		if !trusted {
			// Fail-closed: if a shard may have drifted from index.json (e.g. a prior
			// writeIndex failed or an external edit occurred), read the actual shard
			// from disk. If reading fails, abort GC rather than risk deleting live media.
			otherBook, readErr := readValidatedBookShardFromDir(booksDir, entry)
			if readErr != nil {
				return
			}
			refs = bookMediaRefs(otherBook)
		}
		for _, ref := range refs {
			delete(remaining, ref)
			if len(remaining) == 0 {
				return
			}
		}
	}
	for name := range remaining {
		if !s.isInFlightMedia(name) {
			_ = os.Remove(filepath.Join(s.mediaDir(), name))
		}
	}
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
		if len(n.Links) > 0 {
			n.Links = slices.DeleteFunc(n.Links, func(id string) bool { return idsSet[id] })
			if len(n.Links) == 0 {
				n.Links = nil
			}
		}
	}
}

// RecoverMedia upgrades books imported before attachments were supported.
// Only matching archive fingerprints can change an existing notebook.
// It inspects lightweight index summaries and reports whether any book changed.
func (s *Store) RecoverMedia(downloads string, books []BookSummary) (bool, error) {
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

// NoteEdit carries fields for partial or metadata-only updates to an existing note.
type NoteEdit struct {
	Title       string
	Body        string
	BodyChanged bool
	Color       *int
	Tags        []string
	Links       *[]string
	NewParentID *string
}

func existingNoteHasImage(n Note) bool {
	if n.Clip != "" {
		return true
	}
	return slices.ContainsFunc(n.Blocks, func(b ContentBlock) bool { return b.Image != "" })
}

func validateNoteLengths(title, body string) (string, error) {
	title = strings.TrimSpace(title)
	if len(title) > 1000 || len(body) > 1<<20 {
		return "", errors.New("标题或正文太长")
	}
	return title, nil
}

func validateNoteInput(title, body string) (string, error) {
	title, err := validateNoteLengths(title, body)
	if err != nil {
		return "", err
	}
	if title == "" && strings.TrimSpace(body) == "" {
		return "", errors.New("请填写标题或正文")
	}
	return title, nil
}

type indexedBookShard struct {
	idx  libraryIndex
	pos  int
	book Book
}

func (shard indexedBookShard) file() string {
	return shard.idx.Books[shard.pos].File
}

func (s *Store) updateCommittedSummary(shard indexedBookShard, book Book) error {
	entry := makeBookEntryForFile(s.booksDir(), book, shard.file())
	if bookEntryEqual(shard.idx.Books[shard.pos], entry) {
		return nil
	}
	shard.idx.Books[shard.pos] = entry
	if err := s.writeIndex(shard.idx); err != nil {
		return fmt.Errorf("%w：%w", ErrIndexAfterCommit, err)
	}
	return nil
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
	s.readingMu.Lock()
	applyReadingStateToBook(&book, s.loadReadingStateLocked())
	s.readingMu.Unlock()
	return indexedBookShard{idx: idx, pos: pos, book: book}, true, nil
}

func (s *Store) readBookShard(bookID string) (Book, bool, error) {
	shard, found, err := s.readIndexedBookShard(bookID)
	if err != nil || !found {
		return Book{}, false, err
	}
	return shard.book, true, nil
}

func emptyReadingState() readingStateFile {
	return readingStateFile{Version: readingStateVersion}
}

func (s *Store) loadReadingStateLocked() readingStateFile {
	path := s.readingStatePath()
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		if !s.readingState.valid || s.readingState.exists {
			s.readingState = readingStateCache{
				valid:  true,
				exists: false,
				state:  emptyReadingState(),
			}
		}
		return s.readingState.state
	}
	if err != nil {
		return emptyReadingState()
	}
	if s.readingState.valid && s.readingState.exists &&
		s.readingState.size == info.Size() && s.readingState.modTime.Equal(info.ModTime()) {
		return s.readingState.state
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return emptyReadingState()
	}
	var state readingStateFile
	if err := json.Unmarshal(data, &state); err != nil || state.Version != readingStateVersion {
		// Fall back cleanly to shard values if the sidecar is corrupt or unsupported.
		s.readingState = readingStateCache{
			valid:   true,
			exists:  true,
			size:    info.Size(),
			modTime: info.ModTime(),
			state:   emptyReadingState(),
		}
		return s.readingState.state
	}
	s.readingState = readingStateCache{
		valid:   true,
		exists:  true,
		size:    info.Size(),
		modTime: info.ModTime(),
		state:   state,
	}
	return s.readingState.state
}

func (s *Store) writeReadingStateLocked(state readingStateFile) error {
	state.Version = readingStateVersion
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	path := s.readingStatePath()
	if err := WriteFile(path, data); err != nil {
		s.readingState.valid = false
		return err
	}
	if info, err := os.Stat(path); err == nil {
		s.readingState = readingStateCache{
			valid:   true,
			exists:  true,
			size:    info.Size(),
			modTime: info.ModTime(),
			state:   state,
		}
	} else {
		s.readingState = readingStateCache{state: state}
	}
	return nil
}

func applyReadingStateToBook(book *Book, state readingStateFile) {
	if book == nil || len(book.Documents) == 0 || len(state.Books) == 0 {
		return
	}
	docs := state.Books[book.ID]
	if len(docs) == 0 {
		return
	}
	for i := range book.Documents {
		pos, ok := docs[book.Documents[i].ID]
		if !ok || pos.LastPage <= 0 {
			continue
		}
		if book.Documents[i].LastPage == 0 || pos.LastPageUpdatedAt > book.Documents[i].LastPageUpdatedAt {
			book.Documents[i].LastPage = pos.LastPage
			book.Documents[i].LastPageUpdatedAt = pos.LastPageUpdatedAt
			if pos.LastPageUpdatedAt > book.UpdatedAt {
				book.UpdatedAt = pos.LastPageUpdatedAt
			}
		}
	}
}

func (s *Store) pruneReadingState(bookIDs ...string) {
	s.readingMu.Lock()
	defer s.readingMu.Unlock()
	s.readingEpoch.Add(1)
	if len(bookIDs) == 0 {
		return
	}
	state := s.loadReadingStateLocked()
	if len(state.Books) == 0 {
		return
	}
	changed := false
	for _, id := range bookIDs {
		if _, ok := state.Books[id]; ok {
			delete(state.Books, id)
			changed = true
		}
	}
	if !changed {
		return
	}
	if len(state.Books) == 0 {
		if err := os.Remove(s.readingStatePath()); err == nil || errors.Is(err, os.ErrNotExist) {
			s.readingState = readingStateCache{
				valid:  true,
				exists: false,
				state:  emptyReadingState(),
			}
			return
		}
	}
	_ = s.writeReadingStateLocked(state)
}

func (s *Store) resolveValidatedShardLocked(bookID string) (validatedShardBinding, bool, error) {
	idx, _, err := s.readIndex()
	if err != nil {
		return validatedShardBinding{}, false, err
	}
	pos := slices.IndexFunc(idx.Books, func(e bookEntry) bool { return e.ID == bookID })
	if pos < 0 {
		delete(s.shardCache, bookID)
		return validatedShardBinding{}, false, nil
	}
	entry := idx.Books[pos]
	if err := validateBookEntryFile(entry.File); err != nil {
		delete(s.shardCache, bookID)
		return validatedShardBinding{}, false, fmt.Errorf("请求笔记本 %q：%w：%w", bookID, ErrStoreIntegrity, err)
	}
	info, err := os.Stat(filepath.Join(s.booksDir(), entry.File))
	if err != nil {
		delete(s.shardCache, bookID)
		return validatedShardBinding{}, false, fmt.Errorf("请求笔记本 %q：%w：无法读取笔记本 %q 的分片文件 %q：%w", bookID, ErrStoreIntegrity, entry.ID, entry.File, err)
	}
	if cached, ok := s.shardCache[bookID]; ok &&
		cached.file == entry.File && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
		return cached, true, nil
	}
	book, err := readValidatedBookShardFromDir(s.booksDir(), entry)
	if err != nil {
		delete(s.shardCache, bookID)
		return validatedShardBinding{}, false, fmt.Errorf("请求笔记本 %q：%w", bookID, err)
	}
	docs := make(map[string]documentReadingPos, len(book.Documents))
	for _, d := range book.Documents {
		docs[d.ID] = documentReadingPos{
			LastPage:          d.LastPage,
			LastPageUpdatedAt: d.LastPageUpdatedAt,
		}
	}
	binding := validatedShardBinding{
		file:    entry.File,
		size:    info.Size(),
		modTime: info.ModTime(),
		docs:    docs,
	}
	if s.shardCache == nil {
		s.shardCache = make(map[string]validatedShardBinding)
	}
	s.shardCache[bookID] = binding
	return binding, true, nil
}

// SaveDocumentPage persists the last viewed page (1-based) for a single document
// in the lightweight reading_state.json sidecar without rewriting the full book shard.
func (s *Store) SaveDocumentPage(bookID, docID string, lastPage int) error {
	if bookID == "" || docID == "" || lastPage < 1 {
		return nil
	}
	for range 4 {
		s.mu.Lock()
		binding, found, err := s.resolveValidatedShardLocked(bookID)
		epoch := s.readingEpoch.Load()
		s.mu.Unlock()
		if err != nil || !found {
			return err
		}
		shardPos, ok := binding.docs[docID]
		if !ok {
			return nil
		}

		s.readingMu.Lock()
		if s.readingEpoch.Load() != epoch {
			s.readingMu.Unlock()
			continue
		}
		state := s.loadReadingStateLocked()
		curPage := shardPos.LastPage
		curUpdatedAt := shardPos.LastPageUpdatedAt
		var prevPos documentReadingPos
		var hadBook, hadDoc bool
		if bookDocs := state.Books[bookID]; bookDocs != nil {
			hadBook = true
			if pos, exists := bookDocs[docID]; exists {
				hadDoc = true
				prevPos = pos
				if pos.LastPage > 0 && (curPage == 0 || pos.LastPageUpdatedAt > curUpdatedAt) {
					curPage = pos.LastPage
					curUpdatedAt = pos.LastPageUpdatedAt
				}
			}
		}
		if curPage == lastPage {
			s.readingMu.Unlock()
			return nil
		}
		now := time.Now().Unix()
		nextPos := documentReadingPos{
			LastPage:          lastPage,
			LastPageUpdatedAt: max(now, curUpdatedAt+1),
		}
		if state.Books == nil {
			state.Books = make(map[string]map[string]documentReadingPos)
		}
		if state.Books[bookID] == nil {
			state.Books[bookID] = make(map[string]documentReadingPos)
		}
		state.Books[bookID][docID] = nextPos
		writeErr := s.writeReadingStateLocked(state)
		if writeErr != nil {
			if hadDoc {
				state.Books[bookID][docID] = prevPos
			} else if hadBook {
				delete(state.Books[bookID], docID)
			} else {
				delete(state.Books, bookID)
			}
		}
		s.readingMu.Unlock()
		return writeErr
	}
	return nil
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

func normalizeNoteLinks(book *Book, selfID string, links []string) []string {
	if len(links) == 0 {
		return nil
	}
	existing := make(map[string]bool, len(book.Notes))
	for _, n := range book.Notes {
		if n.ID != "" {
			existing[n.ID] = true
		}
	}
	seen := make(map[string]bool, len(links))
	var out []string
	for _, raw := range links {
		id := strings.TrimSpace(raw)
		if id == "" || id == selfID || seen[id] || !existing[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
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

// Descendants returns the set containing rootID and all IDs reachable from
// rootID via childrenOf using a single iterative DFS pass.
func Descendants(rootID string, childrenOf func(string) []string) map[string]bool {
	if rootID == "" {
		return nil
	}
	seen := map[string]bool{rootID: true}
	if childrenOf == nil {
		return seen
	}
	stack := []string{rootID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, cid := range childrenOf(cur) {
			if cid == "" || seen[cid] {
				continue
			}
			seen[cid] = true
			stack = append(stack, cid)
		}
	}
	return seen
}

// IsDescendant reports whether candidateID is rootID or reachable from rootID
// via childrenOf using iterative DFS.
func IsDescendant(rootID, candidateID string, childrenOf func(string) []string) bool {
	if rootID == candidateID {
		return true
	}
	if childrenOf == nil {
		return false
	}
	seen := map[string]bool{rootID: true}
	stack := []string{rootID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, cid := range childrenOf(cur) {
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

func isDescendantNote(book Book, rootID, candidateID string) bool {
	if rootID == candidateID {
		return true
	}
	byID := make(map[string]int, len(book.Notes))
	for i, n := range book.Notes {
		byID[n.ID] = i
	}
	return IsDescendant(rootID, candidateID, func(id string) []string {
		idx, ok := byID[id]
		if !ok {
			return nil
		}
		return book.Notes[idx].Children
	})
}

// SaveNote persists edits by rewriting only the single target book shard.
func (s *Store) SaveNote(bookID, noteID, title, body string) (Book, error) {
	return s.saveNote(bookID, noteID, title, body, false, true, nil, nil, nil, nil)
}

// SaveNoteWithMeta persists title/body plus optional color, tags, and parent move.
func (s *Store) SaveNoteWithMeta(bookID, noteID, title, body string, color *int, tags []string, newParentID *string) (Book, error) {
	return s.saveNote(bookID, noteID, title, body, true, true, color, tags, nil, newParentID)
}

// SaveNoteEdit persists title, metadata, parent moves, and body updates only when BodyChanged is true.
func (s *Store) SaveNoteEdit(bookID, noteID string, edit NoteEdit) (Book, error) {
	return s.saveNote(bookID, noteID, edit.Title, edit.Body, true, edit.BodyChanged, edit.Color, edit.Tags, edit.Links, edit.NewParentID)
}

func (s *Store) saveNote(bookID, noteID, title, body string, updateMeta, bodyChanged bool, color *int, tags []string, links *[]string, newParentID *string) (Book, error) {
	title, err := validateNoteLengths(title, body)
	if err != nil {
		return Book{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	shard, found, err := s.readIndexedBookShard(bookID)
	book := shard.book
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
	n := &book.Notes[j]
	effectiveBody := n.Body
	if bodyChanged {
		effectiveBody = body
	}
	if title == "" && strings.TrimSpace(effectiveBody) == "" && !existingNoteHasImage(*n) {
		if bodyChanged || strings.TrimSpace(n.Excerpt) == "" {
			return Book{}, errors.New("请填写标题或正文")
		}
	}
	now := time.Now().Unix()
	if newParentID != nil {
		target := *newParentID
		if target != "" {
			if indexNote(&book, target) < 0 {
				return Book{}, errors.New("找不到目标上级笔记")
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
	n.Title = title
	if bodyChanged {
		n.BodyEdited = n.BodyEdited || n.Body != body
		n.Body = body
	}
	if updateMeta {
		n.Color = cloneColorPtr(color)
		n.Tags = NormalizeTags(tags)
		n.MetaEdited = true
	}
	if links != nil {
		nextLinks := normalizeNoteLinks(&book, noteID, *links)
		if !slices.Equal(n.Links, nextLinks) {
			n.Links = nextLinks
			n.LinksEdited = true
		}
	}
	n.UpdatedAt = max(now, n.UpdatedAt)
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBookFile(book, shard.file()); err != nil {
		return Book{}, err
	}
	return book, nil
}

// AddNoteLink adds a single outgoing link from sourceID to targetID and persists the target book shard.
func (s *Store) AddNoteLink(bookID, sourceID, targetID string) (Book, error) {
	targetID = strings.TrimSpace(targetID)
	if sourceID == "" || targetID == "" {
		return Book{}, errors.New("找不到这条笔记")
	}
	if sourceID == targetID {
		return Book{}, errors.New("不能将笔记关联到自身")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	shard, found, err := s.readIndexedBookShard(bookID)
	book := shard.book
	if err != nil {
		return Book{}, err
	}
	if !found {
		return Book{}, errors.New("找不到此笔记本")
	}
	srcIdx := indexNote(&book, sourceID)
	if srcIdx < 0 {
		return Book{}, errors.New("找不到这条笔记")
	}
	if indexNote(&book, targetID) < 0 {
		return Book{}, errors.New("找不到目标关联笔记")
	}
	n := &book.Notes[srcIdx]
	nextLinks := normalizeNoteLinks(&book, sourceID, append(slices.Clone(n.Links), targetID))
	now := time.Now().Unix()
	n.Links = nextLinks
	n.LinksEdited = true
	n.UpdatedAt = max(now, n.UpdatedAt)
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBookFile(book, shard.file()); err != nil {
		return Book{}, err
	}
	return book, nil
}

// RemoveNoteLink removes a single outgoing link from sourceID to targetID and persists the target book shard.
func (s *Store) RemoveNoteLink(bookID, sourceID, targetID string) (Book, error) {
	targetID = strings.TrimSpace(targetID)
	if sourceID == "" {
		return Book{}, errors.New("找不到这条笔记")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	shard, found, err := s.readIndexedBookShard(bookID)
	book := shard.book
	if err != nil {
		return Book{}, err
	}
	if !found {
		return Book{}, errors.New("找不到此笔记本")
	}
	srcIdx := indexNote(&book, sourceID)
	if srcIdx < 0 {
		return Book{}, errors.New("找不到这条笔记")
	}
	n := &book.Notes[srcIdx]
	filtered := slices.DeleteFunc(slices.Clone(n.Links), func(id string) bool { return id == targetID })
	now := time.Now().Unix()
	n.Links = normalizeNoteLinks(&book, sourceID, filtered)
	n.LinksEdited = true
	n.UpdatedAt = max(now, n.UpdatedAt)
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBookFile(book, shard.file()); err != nil {
		return Book{}, err
	}
	return book, nil
}

// AddNote appends a new child note under parentID (or root if empty) and
// rewrites only that book's shard file.
func (s *Store) AddNote(bookID, parentID, title, body string) (Book, string, error) {
	return s.AddNoteWithMeta(bookID, parentID, title, body, nil, nil)
}

// AddNoteWithMeta appends a new child note with optional color, tags, and outgoing links.
func (s *Store) AddNoteWithMeta(bookID, parentID, title, body string, color *int, tags []string, links ...string) (Book, string, error) {
	title, err := validateNoteInput(title, body)
	if err != nil {
		return Book{}, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	shard, found, err := s.readIndexedBookShard(bookID)
	if err != nil {
		return Book{}, "", err
	}
	if !found {
		return Book{}, "", errors.New("找不到此笔记本")
	}
	book := shard.book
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
	normLinks := normalizeNoteLinks(&book, noteID, links)
	book.Notes = append(book.Notes, Note{
		ID:              noteID,
		Title:           title,
		Body:            body,
		Color:           cloneColorPtr(color),
		Tags:            NormalizeTags(tags),
		Links:           normLinks,
		CreatedAt:       now,
		UpdatedAt:       now,
		TitleEdited:     true,
		BodyEdited:      true,
		MetaEdited:      true,
		LinksEdited:     true,
		ParentID:        actualParent,
		ParentUpdatedAt: now,
	})
	book.UpdatedAt = max(now, book.UpdatedAt)
	if err := s.writeBookFile(book, shard.file()); err != nil {
		return Book{}, "", err
	}
	return book, noteID, s.updateCommittedSummary(shard, book)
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
		clipCreated, err = writeSyncedImmutableFile(clipPath, in.ClipPNG)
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

	shard, found, err := s.readIndexedBookShard(bookID)
	if err != nil {
		return Book{}, "", err
	}
	if !found {
		return Book{}, "", errors.New("找不到此笔记本")
	}
	book := shard.book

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
	if err := s.writeBookFile(book, shard.file()); err != nil {
		return Book{}, "", err
	}
	persisted = true
	releaseClip()
	return book, noteID, s.updateCommittedSummary(shard, book)
}

// DeleteBook deletes a notebook shard and garbage-collects orphaned media files.
func (s *Store) DeleteBook(bookID string) (Library, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	prevIndex, library, err := s.readIndexAndLibraryLocked()
	if err != nil {
		return Library{}, err
	}
	i := indexBook(&library, bookID)
	if i < 0 {
		return Library{}, errors.New("找不到此笔记本")
	}
	removedBook := library.Books[i]
	removedFile := prevIndex.Books[i].File
	removedDrawKey := drawingFileName(removedBook.ID)
	library.Books = slices.Delete(library.Books, i, i+1)
	drawingStillReferenced := slices.ContainsFunc(library.Books, func(b Book) bool {
		return drawingFileName(b.ID) == removedDrawKey
	})
	if err := s.writeIndex(prevIndex.withSummaries(s.booksDir(), library.Books)); err != nil {
		return Library{}, err
	}
	s.indexSummariesDirty = false
	delete(s.shardCache, removedBook.ID)
	s.pruneReadingState(removedBook.ID)
	_ = os.Remove(filepath.Join(s.booksDir(), removedFile))
	if !drawingStillReferenced {
		s.deleteDrawing(removedBook.ID)
	}
	s.gcMedia(library.Books)
	s.gcDocuments(library.Books)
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

type inFlightRefs struct {
	mu     sync.Mutex
	counts map[string]int
}

func (r *inFlightRefs) add(key string) {
	if key == "" {
		return
	}
	r.mu.Lock()
	if r.counts == nil {
		r.counts = make(map[string]int)
	}
	r.counts[key]++
	r.mu.Unlock()
}

func (r *inFlightRefs) release(key string) int {
	return r.releaseWithCleanup(key, nil)
}

func (r *inFlightRefs) releaseWithCleanup(key string, onZero func()) int {
	if key == "" {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.counts[key]
	if !ok {
		return 0
	}
	n := cur - 1
	if n <= 0 {
		delete(r.counts, key)
		if onZero != nil {
			onZero()
		}
		return 0
	}
	r.counts[key] = n
	return n
}

func (r *inFlightRefs) has(key string) bool {
	if key == "" {
		return false
	}
	r.mu.Lock()
	n := r.counts[key]
	r.mu.Unlock()
	return n > 0
}

func (s *Store) addInFlightMedia(name string) {
	s.inFlightMedia.add(name)
}

func (s *Store) releaseInFlightMedia(name string) int {
	return s.inFlightMedia.release(name)
}

func (s *Store) releaseInFlightMediaAndRemove(name, path string) {
	s.inFlightMedia.releaseWithCleanup(name, func() {
		if path != "" {
			_ = os.Remove(path)
		}
	})
}

func (s *Store) isInFlightMedia(name string) bool {
	return s.inFlightMedia.has(name)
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

func (w *storeMediaSink) hasCreated() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.created) > 0
}

func (w *storeMediaSink) hasCreatedReferenced(referenced map[string]bool) bool {
	if len(referenced) == 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for name := range w.created {
		if referenced[name] {
			return true
		}
	}
	return false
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

// release marks the sink finalized and releases all in-flight media pins
// without removing any files (fail-closed when live shard references cannot
// be determined).
func (w *storeMediaSink) release() {
	w.mu.Lock()
	if w.finalized {
		w.mu.Unlock()
		return
	}
	w.finalized = true
	seen := w.seen
	w.seen = nil
	w.created = nil
	w.mu.Unlock()

	for name := range seen {
		w.store.releaseInFlightMedia(name)
	}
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
	topic := BookTopicID(bookID)
	if topic == "" {
		return -1
	}
	return slices.IndexFunc(library.Books, func(book Book) bool { return BookTopicID(book.ID) == topic })
}

func indexNote(book *Book, id string) int {
	return slices.IndexFunc(book.Notes, func(note Note) bool { return note.ID == id })
}

var (
	syncDirFn  = syncDir
	syncFileFn = func(f *os.File) error { return f.Sync() }
)

// mkdirAllSynced creates dir and any missing parent directories, calling
// syncDirFn on each newly created directory's parent up to s.dir.
// Existing directories return immediately without syncing.
func (s *Store) mkdirAllSynced(dir string) error {
	cleanDir := filepath.Clean(dir)
	if info, err := os.Stat(cleanDir); err == nil {
		if info.IsDir() {
			return nil
		}
		return os.MkdirAll(cleanDir, 0700)
	}
	if s == nil || s.dir == "" {
		return os.MkdirAll(cleanDir, 0700)
	}
	root := filepath.Clean(s.dir)
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	rel, err := filepath.Rel(root, cleanDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return os.MkdirAll(cleanDir, 0700)
	}
	if rel == "." {
		return nil
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		parent := cur
		cur = filepath.Join(cur, part)
		if err := os.Mkdir(cur, 0700); err == nil {
			if err := syncDirFn(parent); err != nil {
				_ = os.Remove(cur)
				return err
			}
		} else if errors.Is(err, os.ErrExist) {
			info, statErr := os.Stat(cur)
			if statErr != nil || !info.IsDir() {
				return err
			}
		} else {
			return err
		}
	}
	return nil
}

// writeImmutableFile atomically writes a content-addressed media blob without
// per-file fsync so batch imports can flush media/ once before committing
// shards and index.json. Returns created=true only when newly created on disk.
func writeImmutableFile(path string, data []byte) (created bool, err error) {
	return writeImmutableFileWithSync(path, data, false)
}

// writeSyncedImmutableFile atomically writes and syncs a single content-addressed
// media blob and its parent directory, skipping both when the target exists.
func writeSyncedImmutableFile(path string, data []byte) (created bool, err error) {
	return writeImmutableFileWithSync(path, data, true)
}

func writeImmutableFileWithSync(path string, data []byte, sync bool) (created bool, err error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := writeAtomicFile(path, ".mgnote-media-*", data, sync); err != nil {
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
		syncErr = syncFileFn(f)
	}
	if err := errors.Join(writeErr, syncErr, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	if sync {
		return syncDirFn(filepath.Dir(path))
	}
	return nil
}

var osTempDirFn = os.TempDir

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
			if entry.Type()&os.ModeSymlink == 0 && entry.IsDir() && !strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".journal") {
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
			if entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			if entry.IsDir() {
				if dir == s.dir && strings.HasPrefix(name, ".mgnote-restore-") {
					info, err := entry.Info()
					if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 && !info.ModTime().After(cutoff) {
						_ = os.RemoveAll(filepath.Join(dir, name))
					}
				}
				continue
			}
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
	// Sweep stale import/backup/export temp files created in os.TempDir().
	if tmpDir := osTempDirFn(); tmpDir != "" {
		if entries, err := os.ReadDir(tmpDir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				name := entry.Name()
				isStaleTmp := (strings.HasPrefix(name, "mgnote-import-") && strings.HasSuffix(name, ".sqlite")) ||
					(strings.HasPrefix(name, "folio-backup-") && strings.HasSuffix(name, ".zip")) ||
					(strings.HasPrefix(name, "mgnote-export-") && strings.HasSuffix(name, ".zip"))
				if !isStaleTmp {
					continue
				}
				info, err := entry.Info()
				if err != nil || !info.Mode().IsRegular() {
					continue
				}
				if !info.ModTime().After(cutoff) {
					_ = os.Remove(filepath.Join(tmpDir, name))
				}
			}
		}
	}
}
