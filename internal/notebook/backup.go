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

// ExportBackupZIP writes a full self-contained archive of the library index,
// book shards, normalized drawings, settings, media attachments, and PDFs.
func (s *Store) ExportBackupZIP(out io.Writer) (retErr error) {
	if s == nil {
		return errors.New("本地存储未初始化")
	}
	if out == nil {
		return errors.New("导出目标为空")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.drawingMu.Lock()
	defer s.drawingMu.Unlock()

	lib, err := s.read()
	if err != nil {
		return fmt.Errorf("读取笔记本库失败：%w", err)
	}
	idxData, err := json.Marshal(makeIndexWithDeleted(lib.Books, s.readDeletedBooksLocked()))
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
	if settingsData, err := os.ReadFile(filepath.Join(s.dir, "settings.json")); err == nil {
		var st Settings
		if err := json.Unmarshal(settingsData, &st); err != nil {
			return fmt.Errorf("无法解析设置文件，已中止备份：%w", err)
		}
		if cleaned, stripped := SanitizeWebDAVURL(st.WebDAVURL); stripped {
			st.WebDAVURL = cleaned
			scrubbed, err := json.MarshalIndent(st, "", "  ")
			if err != nil {
				return fmt.Errorf("无法序列化脱敏设置，已中止备份：%w", err)
			}
			settingsData = scrubbed
		}
		if err := writeBytes("settings.json", settingsData, zip.Deflate); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读取设置文件失败：%w", err)
	}

	for _, book := range lib.Books {
		if err := writeJSON("books/"+bookFileName(book.ID), book); err != nil {
			return err
		}
	}

	// Materialize drawings (replaying any uncheckpointed journal patches) into
	// normalized drawing files so restored backups do not depend on journals.
	drawingsDir := filepath.Join(s.dir, "drawings")
	if entries, err := os.ReadDir(drawingsDir); err == nil {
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
			if err := writeJSON("drawings/"+baseFile, drawing); err != nil {
				return mapDiskSpaceError(err)
			}
		}
	}

	if err := copyDirToZip(zw, s.mediaDir(), "media", zip.Store, &budget); err != nil {
		return mapDiskSpaceError(err)
	}
	if err := copyDirToZip(zw, filepath.Join(s.dir, "documents"), "documents", zip.Store, &budget); err != nil {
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

func copyDirToZip(zw *zip.Writer, diskDir, zipPrefix string, method uint16, budget *backupBudget) error {
	entries, err := os.ReadDir(diskDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := budget.add(info.Size(), true); err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(diskDir, entry.Name()))
		if err != nil {
			return err
		}
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     zipPrefix + "/" + entry.Name(),
			Method:   method,
			Modified: info.ModTime(),
		})
		if err != nil {
			_ = f.Close()
			return err
		}
		limit := min(backupMaxEntryBytes, backupMaxTotalBytes-(budget.total-info.Size()))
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
		budget.total += n - info.Size()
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
	if manifestData, err := os.ReadFile(filepath.Join(stageDir, backupManifestFile)); err == nil {
		var m backupManifest
		if err := json.Unmarshal(manifestData, &m); err != nil || m.Version > 1 {
			return Library{}, Settings{}, errors.New("备份版本不受当前版本支持")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Library{}, Settings{}, err
	}
	idxData, err := os.ReadFile(filepath.Join(stageDir, "index.json"))
	if err != nil {
		return Library{}, Settings{}, fmt.Errorf("读取备份索引失败：%w", err)
	}
	var idx libraryIndex
	if err := json.Unmarshal(idxData, &idx); err != nil {
		return Library{}, Settings{}, fmt.Errorf("备份索引损坏：%w", err)
	}
	for _, entry := range idx.Books {
		if entry.File == "" || entry.File != filepath.Base(entry.File) {
			return Library{}, Settings{}, errors.New("无效的笔记本索引路径")
		}
		bookPath := filepath.Join(stageDir, "books", entry.File)
		data, err := os.ReadFile(bookPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Library{}, Settings{}, err
		}
		var b Book
		if err := json.Unmarshal(data, &b); err != nil {
			return Library{}, Settings{}, fmt.Errorf("备份笔记文件损坏：%w", err)
		}
	}
	if settingsData, err := os.ReadFile(filepath.Join(stageDir, "settings.json")); err == nil {
		var st Settings
		if err := json.Unmarshal(settingsData, &st); err != nil {
			return Library{}, Settings{}, fmt.Errorf("备份设置文件损坏：%w", err)
		}
		if cleaned, stripped := SanitizeWebDAVURL(st.WebDAVURL); stripped {
			st.WebDAVURL = cleaned
			scrubbed, err := json.MarshalIndent(st, "", "  ")
			if err != nil {
				return Library{}, Settings{}, err
			}
			if err := WriteFile(filepath.Join(stageDir, "settings.json"), scrubbed); err != nil {
				return Library{}, Settings{}, mapDiskSpaceError(err)
			}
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

	s.mu.Lock()
	defer s.mu.Unlock()
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.drawingMu.Lock()
	defer s.drawingMu.Unlock()

	backupOldDir, err := os.MkdirTemp(s.dir, ".mgnote-old-*")
	if err != nil {
		return Library{}, Settings{}, mapDiskSpaceError(err)
	}

	swapTargets := []string{"index.json", "settings.json", "books", "drawings", "media", "documents"}
	prevJournals := s.drawingJournals
	var movedToOld []string
	var promoted []string
	rollback := func() error {
		var errs []error
		for i := len(promoted) - 1; i >= 0; i-- {
			name := promoted[i]
			dst := filepath.Join(s.dir, name)
			if err := backupRenameFn(dst, filepath.Join(stageDir, name)); err != nil {
				if rmErr := os.RemoveAll(dst); rmErr != nil {
					errs = append(errs, errors.Join(err, rmErr))
				}
			}
		}
		for i := len(movedToOld) - 1; i >= 0; i-- {
			name := movedToOld[i]
			if err := backupRenameFn(filepath.Join(backupOldDir, name), filepath.Join(s.dir, name)); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) == 0 {
			s.drawingJournals = prevJournals
		}
		return errors.Join(errs...)
	}
	failWithRollback := func(cause error) (Library, Settings, error) {
		if rbErr := rollback(); rbErr != nil {
			// Keep backupOldDir on disk so the user can recover prior data manually.
			return Library{}, Settings{}, fmt.Errorf("恢复备份失败且回滚未完全完成，原数据已保留在 %s：%w", backupOldDir, errors.Join(cause, rbErr))
		}
		_ = os.RemoveAll(backupOldDir)
		return Library{}, Settings{}, cause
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

	if backupPostSwapHook != nil {
		if err := backupPostSwapHook(); err != nil {
			return failWithRollback(err)
		}
	}
	lib, err := s.read()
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
	_ = os.Remove(s.legacyPath())
	_ = os.Remove(filepath.Join(s.dir, webdavSyncStateFile))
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
	closeErr := errors.Join(out.Close(), rc.Close())
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		return mapDiskSpaceError(errors.Join(copyErr, closeErr))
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
