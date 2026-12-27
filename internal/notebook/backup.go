package notebook

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const backupManifestFile = "folio-backup-manifest.json"

type backupManifest struct {
	Version    int   `json:"version"`
	ExportedAt int64 `json:"exportedAt"`
	BookCount  int   `json:"bookCount"`
}

// BackupSummary describes metadata pre-inspected from a backup archive before restore confirmation.
type BackupSummary struct {
	ExportedAt  int64
	BookCount   int
	HasSettings bool
}

// PartialRollbackError indicates that a failed restore could not roll back cleanly
// and preserves the directory path holding prior user data for manual recovery.
type PartialRollbackError struct {
	BackupDir string
	Cause     error
}

func (e *PartialRollbackError) Error() string {
	return fmt.Sprintf("恢复备份失败且回滚未完全完成，原数据已保留在 %s：%v", e.BackupDir, e.Cause)
}

func (e *PartialRollbackError) Unwrap() error { return e.Cause }

var backupDirs = []string{"books", "drawings", "media", "documents"}

var (
	backupMaxEntries    = 50000
	backupMaxEntryBytes = int64(2 << 30) // 2 GiB per entry
	backupMaxTotalBytes = int64(8 << 30) // 8 GiB cumulative archive cap
	backupRenameFn      = os.Rename
	backupPostSwapHook  func() error
)

type backupBudget struct {
	entries int
	total   int64
}

func (b *backupBudget) add(size int64, export bool) error {
	if b.entries >= backupMaxEntries {
		if export {
			return errors.New("笔记库文件数量过多，超出备份上限")
		}
		return errors.New("备份包含的文件数量过多，已取消恢复")
	}
	if size < 0 || size > backupMaxEntryBytes {
		if export {
			return errors.New("笔记库存在单个文件过大，超出备份上限")
		}
		return errors.New("备份中存在单个文件过大，已取消恢复")
	}
	if size > backupMaxTotalBytes-b.total {
		if export {
			return errors.New("笔记库总大小超出备份上限")
		}
		return errors.New("备份解压后总大小超出上限，已取消恢复")
	}
	b.entries++
	b.total += size
	return nil
}

type backupDrawingSnapshot struct {
	name    string
	drawing Drawing
}

type backupBlobEntry struct {
	name    string
	size    int64
	modTime time.Time
}

func statCommittedBlobs(names []string, resolve func(string) (diskPath, entryName string, ok bool)) ([]backupBlobEntry, []string, error) {
	slices.Sort(names)
	blobs := make([]backupBlobEntry, 0, len(names))
	keys := make([]string, 0, len(names))
	for _, key := range names {
		diskPath, entryName, ok := resolve(key)
		if !ok || diskPath == "" {
			continue
		}
		info, err := os.Lstat(diskPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		blobs = append(blobs, backupBlobEntry{
			name:    entryName,
			size:    info.Size(),
			modTime: info.ModTime(),
		})
		keys = append(keys, key)
	}
	return blobs, keys, nil
}

// ExportBackupZIP writes a full self-contained archive of the library index,
// book shards, normalized drawings, settings, media attachments, and PDFs.
func (s *Store) ExportBackupZIP(out io.Writer) (retErr error) {
	if s == nil {
		return errors.New("本地存储未初始化")
	}
	if out == nil {
		return errors.New("导出目标为空")
	}

	s.layoutMu.RLock()
	defer s.layoutMu.RUnlock()

	var pinnedMedia []string
	var pinnedDocs []string
	defer func() {
		for _, name := range pinnedMedia {
			s.releaseInFlightMedia(name)
		}
		for _, id := range pinnedDocs {
			s.releaseInFlightDocument(id)
		}
	}()

	var (
		lib           Library
		cleanSettings []byte
		hasSettings   bool
		drawings      []backupDrawingSnapshot
		mediaFiles    []backupBlobEntry
		docFiles      []backupBlobEntry
	)

	// Short locked snapshot phase: capture validated metadata (including reading_state.json
	// sidecar positions via readIndexAndLibraryWithReadingLocked), sanitized settings,
	// normalized drawings, and pin only committed media/PDF blobs referenced by lib.Books
	// before releasing locks.
	if err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()

		if err := func() error {
			s.readingMu.Lock()
			defer s.readingMu.Unlock()
			var readErr error
			_, lib, readErr = s.readIndexAndLibraryWithReadingLocked()
			if readErr != nil {
				return fmt.Errorf("读取笔记本库失败：%w", readErr)
			}
			return nil
		}(); err != nil {
			return err
		}

		// Read and sanitize settings.json, releasing settingsMu immediately after.
		if err := func() error {
			s.settingsMu.Lock()
			defer s.settingsMu.Unlock()
			if settingsData, err := os.ReadFile(filepath.Join(s.dir, "settings.json")); err == nil {
				var st Settings
				if err := json.Unmarshal(settingsData, &st); err != nil {
					return fmt.Errorf("无法解析设置文件，已中止备份：%w", err)
				}
				// Re-marshal through Settings so deprecated legacy keys (e.g. webdavUrl
				// with embedded credentials or tokens) are never propagated into backups.
				cleanSettings, err = json.MarshalIndent(st, "", "  ")
				if err != nil {
					return fmt.Errorf("无法序列化设置文件，已中止备份：%w", err)
				}
				hasSettings = true
			} else if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("读取设置文件失败：%w", err)
			}
			return nil
		}(); err != nil {
			return err
		}

		// Materialize drawings (replaying any uncheckpointed journal patches) into
		// normalized drawing structs, releasing drawingMu immediately after.
		if err := func() error {
			s.drawingMu.Lock()
			defer s.drawingMu.Unlock()
			drawingsDir := filepath.Join(s.dir, "drawings")
			entries, err := os.ReadDir(drawingsDir)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("读取手写目录失败：%w", err)
			}
			if err == nil {
				seenDrawings := map[string]bool{}
				for _, entry := range entries {
					name := entry.Name()
					if strings.HasPrefix(name, ".") {
						continue
					}
					var baseFile string
					if !entry.IsDir() && strings.HasSuffix(name, ".json") {
						baseFile = name
					} else if entry.IsDir() && strings.HasSuffix(name, ".journal") {
						baseFile = strings.TrimSuffix(name, ".journal") + ".json"
					} else {
						continue
					}
					if seenDrawings[baseFile] {
						continue
					}
					seenDrawings[baseFile] = true
					drawing, _, err := s.readDrawing(filepath.Join(drawingsDir, baseFile))
					if err != nil {
						return fmt.Errorf("读取手写数据失败：%w", err)
					}
					drawings = append(drawings, backupDrawingSnapshot{
						name:    baseFile,
						drawing: drawing,
					})
				}
			}
			return nil
		}(); err != nil {
			return err
		}

		// Stat and pin only committed media and PDF blobs referenced by lib.Books
		// before releasing s.mu so uncommitted or orphaned files from concurrent
		// imports are neither pinned nor packed into the archive.
		refMedia := referencedMedia(lib.Books)
		mediaNames := make([]string, 0, len(refMedia))
		for name := range refMedia {
			mediaNames = append(mediaNames, name)
		}
		var mediaKeys []string
		var err error
		mediaFiles, mediaKeys, err = statCommittedBlobs(mediaNames, func(name string) (string, string, bool) {
			p := s.MediaPath(name)
			return p, name, p != ""
		})
		if err != nil {
			return mapDiskSpaceError(err)
		}
		for _, name := range mediaKeys {
			s.addInFlightMedia(name)
			pinnedMedia = append(pinnedMedia, name)
		}

		refDocs := referencedDocuments(lib.Books)
		docIDs := make([]string, 0, len(refDocs))
		for id := range refDocs {
			docIDs = append(docIDs, id)
		}
		var docKeys []string
		docFiles, docKeys, err = statCommittedBlobs(docIDs, func(id string) (string, string, bool) {
			p := s.DocumentPath(id)
			return p, id + ".pdf", p != ""
		})
		if err != nil {
			return mapDiskSpaceError(err)
		}
		for _, id := range docKeys {
			s.addInFlightDocument(id)
			pinnedDocs = append(pinnedDocs, id)
		}
		return nil
	}(); err != nil {
		return err
	}

	// Unlocked ZIP streaming phase (protected by layoutMu.RLock and in-flight blob pins).
	idxData, err := json.Marshal(makeIndex(lib.Books))
	if err != nil {
		return err
	}
	manifestData, err := json.MarshalIndent(backupManifest{
		Version:    1,
		ExportedAt: time.Now().Unix(),
		BookCount:  len(lib.Books),
	}, "", "  ")
	if err != nil {
		return err
	}

	zw := zip.NewWriter(out)
	zwClosed := false
	defer func() {
		if !zwClosed && retErr != nil {
			_ = zw.Close()
		}
	}()

	var budget backupBudget
	writeBytes := func(name string, data []byte, method uint16) error {
		if err := budget.add(int64(len(data)), true); err != nil {
			return err
		}
		return writeZipBytes(zw, name, data, method, time.Now())
	}
	writeJSON := func(name string, v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		return writeBytes(name, data, zip.Deflate)
	}

	if err := writeBytes(backupManifestFile, manifestData, zip.Deflate); err != nil {
		return err
	}
	if err := writeBytes("index.json", idxData, zip.Deflate); err != nil {
		return err
	}
	if hasSettings {
		if err := writeBytes("settings.json", cleanSettings, zip.Deflate); err != nil {
			return err
		}
	}

	for _, book := range lib.Books {
		if err := writeJSON("books/"+bookFileName(book.ID), book); err != nil {
			return err
		}
	}

	for _, d := range drawings {
		if err := writeJSON("drawings/"+d.name, d.drawing); err != nil {
			return mapDiskSpaceError(err)
		}
	}

	if err := copyBlobEntriesToZip(zw, s.mediaDir(), "media", mediaFiles, zip.Store, &budget); err != nil {
		return mapDiskSpaceError(err)
	}
	if err := copyBlobEntriesToZip(zw, filepath.Join(s.dir, "documents"), "documents", docFiles, zip.Store, &budget); err != nil {
		return mapDiskSpaceError(err)
	}

	zwClosed = true
	return mapDiskSpaceError(zw.Close())
}

func writeZipBytes(zw *zip.Writer, name string, data []byte, method uint16, mod time.Time) error {
	w, err := zw.CreateHeader(&zip.FileHeader{
		Name:     name,
		Method:   method,
		Modified: mod,
	})
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func copyBlobEntriesToZip(zw *zip.Writer, diskDir, zipPrefix string, blobs []backupBlobEntry, method uint16, budget *backupBudget) error {
	for _, blob := range blobs {
		if err := budget.add(blob.size, true); err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(diskDir, blob.name))
		if err != nil {
			return err
		}
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     zipPrefix + "/" + blob.name,
			Method:   method,
			Modified: blob.modTime,
		})
		if err != nil {
			_ = f.Close()
			return err
		}
		limit := min(backupMaxEntryBytes, backupMaxTotalBytes-(budget.total-blob.size))
		n, copyErr := io.Copy(w, io.LimitReader(f, limit+1))
		if err := errors.Join(copyErr, f.Close()); err != nil {
			return err
		}
		if n > limit {
			if n > backupMaxEntryBytes {
				return errors.New("笔记库存在单个文件过大，超出备份上限")
			}
			return errors.New("笔记库总大小超出备份上限")
		}
		budget.total += n - blob.size
	}
	return nil
}

func validateBackupEntryName(raw string) (string, bool) {
	if raw == "" || strings.Contains(raw, "\\") || strings.Contains(raw, ":") || strings.HasPrefix(raw, "/") {
		return "", false
	}
	cleaned := path.Clean(raw)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", false
	}
	parts := strings.Split(cleaned, "/")
	switch len(parts) {
	case 1:
		return cleaned, cleaned == backupManifestFile || cleaned == "index.json" || cleaned == "settings.json"
	case 2:
		dir, file := parts[0], parts[1]
		if file == "" || file == "." || file == ".." || strings.HasPrefix(file, ".") {
			return "", false
		}
		switch dir {
		case "books", "drawings":
			return cleaned, strings.HasSuffix(strings.ToLower(file), ".json")
		case "media", "documents":
			return cleaned, true
		default:
			return "", false
		}
	default:
		return "", false
	}
}

const backupInspectJSONLimit int64 = 16 << 20

func readBoundedZipFile(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("备份中存在单个文件过大，已取消恢复")
	}
	return data, nil
}

// InspectBackupZIP validates archive structure and reads summary metadata without extracting to disk.
func InspectBackupZIP(zipPath string) (BackupSummary, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return BackupSummary{}, fmt.Errorf("无法打开备份文件：%w", err)
	}
	defer r.Close()

	if len(r.File) > backupMaxEntries {
		return BackupSummary{}, errors.New("备份包含的文件数量过多，已取消恢复")
	}
	var declaredTotal int64
	seen := make(map[string]bool, len(r.File))
	var indexFile, manifestFile *zip.File
	var hasSettings bool
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			cleanDir := strings.TrimSuffix(f.Name, "/")
			if cleanDir != "" && !slices.Contains(backupDirs, cleanDir) {
				return BackupSummary{}, fmt.Errorf("备份包含非法目录：%s", f.Name)
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return BackupSummary{}, fmt.Errorf("备份包含不允许的符号链接：%s", f.Name)
		}
		rel, ok := validateBackupEntryName(f.Name)
		if !ok {
			return BackupSummary{}, fmt.Errorf("备份包含非法或不受支持的路径：%s", f.Name)
		}
		if seen[rel] {
			return BackupSummary{}, fmt.Errorf("备份包含重复文件：%s", rel)
		}
		seen[rel] = true
		if f.UncompressedSize64 > uint64(backupMaxEntryBytes) {
			return BackupSummary{}, errors.New("备份中存在单个文件过大，已取消恢复")
		}
		if f.UncompressedSize64 > uint64(backupMaxTotalBytes)-uint64(declaredTotal) {
			return BackupSummary{}, errors.New("备份解压后总大小超出上限，已取消恢复")
		}
		declaredTotal += int64(f.UncompressedSize64)
		switch rel {
		case "index.json":
			indexFile = f
		case backupManifestFile:
			manifestFile = f
		case "settings.json":
			hasSettings = true
		}
	}
	if indexFile == nil {
		return BackupSummary{}, errors.New("备份文件缺少 index.json")
	}
	idxData, err := readBoundedZipFile(indexFile, min(backupInspectJSONLimit, backupMaxEntryBytes))
	if err != nil {
		return BackupSummary{}, fmt.Errorf("备份索引损坏：%w", err)
	}
	var idx libraryIndex
	if err := json.Unmarshal(idxData, &idx); err != nil {
		return BackupSummary{}, fmt.Errorf("备份索引损坏：%w", err)
	}
	if err := validateFullLibraryIndex(idx); err != nil {
		return BackupSummary{}, fmt.Errorf("备份索引损坏：%w", err)
	}
	var manifest backupManifest
	if manifestFile != nil {
		manifestData, err := readBoundedZipFile(manifestFile, min(backupInspectJSONLimit, backupMaxEntryBytes))
		if err != nil {
			return BackupSummary{}, errors.New("备份版本不受当前版本支持")
		}
		if err := json.Unmarshal(manifestData, &manifest); err != nil || manifest.Version < 1 || manifest.Version > 1 {
			return BackupSummary{}, errors.New("备份版本不受当前版本支持")
		}
		if manifest.BookCount != len(idx.Books) {
			return BackupSummary{}, fmt.Errorf("备份清单记录 %d 本笔记本，但索引包含 %d 本，已取消恢复", manifest.BookCount, len(idx.Books))
		}
	}
	return BackupSummary{
		ExportedAt:  manifest.ExportedAt,
		BookCount:   len(idx.Books),
		HasSettings: hasSettings,
	}, nil
}

// RestoreBackupZIP validates and atomically replaces the local store from a backup archive.
func (s *Store) RestoreBackupZIP(zipPath string) (Library, Settings, error) {
	if s == nil {
		return Library{}, Settings{}, errors.New("本地存储未初始化")
	}
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return Library{}, Settings{}, fmt.Errorf("无法打开备份文件：%w", err)
	}
	defer r.Close()

	if len(r.File) > backupMaxEntries {
		return Library{}, Settings{}, errors.New("备份包含的文件数量过多，已取消恢复")
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return Library{}, Settings{}, err
	}

	var declaredTotal int64
	seen := make(map[string]bool, len(r.File))
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			cleanDir := strings.TrimSuffix(f.Name, "/")
			if cleanDir != "" && !slices.Contains(backupDirs, cleanDir) {
				return Library{}, Settings{}, fmt.Errorf("备份包含非法目录：%s", f.Name)
			}
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			return Library{}, Settings{}, fmt.Errorf("备份包含不允许的符号链接：%s", f.Name)
		}
		rel, ok := validateBackupEntryName(f.Name)
		if !ok {
			return Library{}, Settings{}, fmt.Errorf("备份包含非法或不受支持的路径：%s", f.Name)
		}
		if seen[rel] {
			return Library{}, Settings{}, fmt.Errorf("备份包含重复文件：%s", rel)
		}
		seen[rel] = true
		if f.UncompressedSize64 > uint64(backupMaxEntryBytes) {
			return Library{}, Settings{}, errors.New("备份中存在单个文件过大，已取消恢复")
		}
		if f.UncompressedSize64 > uint64(backupMaxTotalBytes)-uint64(declaredTotal) {
			return Library{}, Settings{}, errors.New("备份解压后总大小超出上限，已取消恢复")
		}
		declaredTotal += int64(f.UncompressedSize64)
	}
	if err := checkAvailableSpace(s.dir, declaredTotal); err != nil {
		return Library{}, Settings{}, err
	}

	stageDir, err := os.MkdirTemp(s.dir, ".mgnote-restore-*")
	if err != nil {
		return Library{}, Settings{}, mapDiskSpaceError(err)
	}
	defer os.RemoveAll(stageDir)

	for _, sub := range backupDirs {
		if err := os.MkdirAll(filepath.Join(stageDir, sub), 0700); err != nil {
			return Library{}, Settings{}, mapDiskSpaceError(err)
		}
	}

	remainingTotal := backupMaxTotalBytes
	var hasIndex bool
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rel, ok := validateBackupEntryName(f.Name)
		if !ok {
			return Library{}, Settings{}, fmt.Errorf("备份包含非法或不受支持的路径：%s", f.Name)
		}
		dst := filepath.Join(stageDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(dst, stageDir+string(filepath.Separator)) {
			return Library{}, Settings{}, fmt.Errorf("备份路径越界：%s", f.Name)
		}

		if err := extractBackupZipFile(f, dst, &remainingTotal); err != nil {
			return Library{}, Settings{}, err
		}
		if rel == "index.json" {
			hasIndex = true
		}
	}

	if !hasIndex {
		return Library{}, Settings{}, errors.New("备份文件缺少 index.json")
	}
	var manifest backupManifest
	manifestFound := false
	if manifestData, err := os.ReadFile(filepath.Join(stageDir, backupManifestFile)); err == nil {
		manifestFound = true
		if err := json.Unmarshal(manifestData, &manifest); err != nil || manifest.Version < 1 || manifest.Version > 1 {
			return Library{}, Settings{}, errors.New("备份版本不受当前版本支持")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Library{}, Settings{}, err
	}
	idx, stageLib, err := validateStoreDirectory(stageDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Library{}, Settings{}, fmt.Errorf("备份笔记文件损坏：%w", err)
		}
		return Library{}, Settings{}, fmt.Errorf("备份索引损坏：%w", err)
	}
	if manifestFound && manifest.BookCount != len(idx.Books) {
		return Library{}, Settings{}, fmt.Errorf("备份清单记录 %d 本笔记本，但索引包含 %d 本，已取消恢复", manifest.BookCount, len(idx.Books))
	}
	rebuiltIdx := idx.withSummaries(filepath.Join(stageDir, "books"), stageLib.Books)
	rebuiltIdxData, err := json.Marshal(rebuiltIdx)
	if err != nil {
		return Library{}, Settings{}, err
	}
	if err := WriteFile(filepath.Join(stageDir, "index.json"), rebuiltIdxData); err != nil {
		return Library{}, Settings{}, mapDiskSpaceError(err)
	}
	if settingsData, err := os.ReadFile(filepath.Join(stageDir, "settings.json")); err == nil {
		var st Settings
		if err := json.Unmarshal(settingsData, &st); err != nil {
			return Library{}, Settings{}, fmt.Errorf("备份设置文件损坏：%w", err)
		}
		cleanSettings, err := json.MarshalIndent(st, "", "  ")
		if err != nil {
			return Library{}, Settings{}, err
		}
		if err := WriteFile(filepath.Join(stageDir, "settings.json"), cleanSettings); err != nil {
			return Library{}, Settings{}, mapDiskSpaceError(err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Library{}, Settings{}, err
	}
	if entries, err := os.ReadDir(filepath.Join(stageDir, "drawings")); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(stageDir, "drawings", entry.Name()))
			if err != nil {
				return Library{}, Settings{}, err
			}
			var d drawingCheckpoint
			if err := json.Unmarshal(data, &d); err != nil {
				return Library{}, Settings{}, fmt.Errorf("备份手写文件损坏：%w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Library{}, Settings{}, err
	}

	s.layoutMu.Lock()
	defer s.layoutMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.drawingMu.Lock()
	defer s.drawingMu.Unlock()
	s.readingMu.Lock()
	defer s.readingMu.Unlock()

	backupOldDir, err := os.MkdirTemp(s.dir, ".mgnote-old-*")
	if err != nil {
		return Library{}, Settings{}, mapDiskSpaceError(err)
	}

	swapTargets := []string{"index.json", "settings.json", readingStateFileName, "books", "drawings", "media", "documents"}
	prevJournals := s.drawingJournals
	prevReadingState := s.readingState
	prevShardCache := s.shardCache
	var movedToOld []string
	var promoted []string
	rollback := func() error {
		var errs []error
		for _, name := range slices.Backward(promoted) {
			dst := filepath.Join(s.dir, name)
			if err := backupRenameFn(dst, filepath.Join(stageDir, name)); err != nil {
				if rmErr := os.RemoveAll(dst); rmErr != nil {
					errs = append(errs, errors.Join(err, rmErr))
				}
			}
		}
		for _, name := range slices.Backward(movedToOld) {
			if err := backupRenameFn(filepath.Join(backupOldDir, name), filepath.Join(s.dir, name)); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) == 0 {
			s.drawingJournals = prevJournals
			s.readingState = prevReadingState
			s.shardCache = prevShardCache
		}
		return errors.Join(errs...)
	}
	failWithRollback := func(cause error) (Library, Settings, error) {
		if rbErr := rollback(); rbErr != nil {
			// Keep backupOldDir on disk so the user can recover prior data manually.
			return Library{}, Settings{}, &PartialRollbackError{
				BackupDir: backupOldDir,
				Cause:     errors.Join(cause, rbErr),
			}
		}
		_ = os.RemoveAll(backupOldDir)
		return Library{}, Settings{}, cause
	}

	for _, sub := range backupDirs {
		if err := syncDirFn(filepath.Join(stageDir, sub)); err != nil {
			return failWithRollback(mapDiskSpaceError(err))
		}
	}

	for _, name := range swapTargets {
		dst := filepath.Join(s.dir, name)
		oldDst := filepath.Join(backupOldDir, name)
		if _, err := os.Stat(dst); err == nil {
			if err := backupRenameFn(dst, oldDst); err != nil {
				return failWithRollback(err)
			}
			movedToOld = append(movedToOld, name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return failWithRollback(err)
		}
		src := filepath.Join(stageDir, name)
		if _, err := os.Stat(src); err == nil {
			if err := backupRenameFn(src, dst); err != nil {
				return failWithRollback(err)
			}
			promoted = append(promoted, name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return failWithRollback(err)
		}
	}
	s.drawingJournals = nil
	s.readingState = readingStateCache{}
	s.shardCache = nil
	s.indexSummariesDirty = false
	s.readingEpoch.Add(1)

	if backupPostSwapHook != nil {
		if err := backupPostSwapHook(); err != nil {
			return failWithRollback(err)
		}
	}
	_, lib, err := s.readIndexAndLibraryWithReadingLocked()
	if err != nil {
		return failWithRollback(err)
	}
	var settings Settings
	if data, err := os.ReadFile(filepath.Join(s.dir, "settings.json")); err == nil {
		if err := json.Unmarshal(data, &settings); err != nil {
			return failWithRollback(fmt.Errorf("无法读取备份设置：%w", err))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return failWithRollback(fmt.Errorf("无法读取备份设置：%w", err))
	}
	if err := syncDirFn(s.dir); err != nil {
		return failWithRollback(mapDiskSpaceError(err))
	}
	_ = os.Remove(s.legacyPath())
	s.rev++
	_ = os.RemoveAll(backupOldDir)
	return lib, settings, nil
}

func extractBackupZipFile(f *zip.File, dst string, remainingTotal *int64) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		_ = rc.Close()
		return mapDiskSpaceError(err)
	}
	limit := min(backupMaxEntryBytes, *remainingTotal)
	n, copyErr := io.Copy(out, io.LimitReader(rc, limit+1))
	var syncErr error
	if copyErr == nil && n <= limit {
		syncErr = syncFileFn(out)
	}
	closeErr := errors.Join(out.Close(), rc.Close())
	if copyErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		return mapDiskSpaceError(errors.Join(copyErr, syncErr, closeErr))
	}
	if n > limit {
		_ = os.Remove(dst)
		if n > backupMaxEntryBytes {
			return errors.New("备份中存在单个文件过大，已取消恢复")
		}
		return errors.New("备份解压后总大小超出上限，已取消恢复")
	}
	*remainingTotal -= n
	return nil
}
