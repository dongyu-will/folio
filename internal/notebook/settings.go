package notebook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrSettingsCorrupt marks an unreadable JSON settings.json file.
var ErrSettingsCorrupt = errors.New("设置文件损坏")

const (
	LayoutCards   = "cards"
	LayoutBoard   = "board"
	LayoutOutline = "outline"

	WorkspaceCanvas = "canvas"
	WorkspaceSplit  = "split"
	WorkspacePDF    = "pdf"
)

type Settings struct {
	SidebarCollapsed       bool              `json:"sidebarCollapsed"`
	Appearance             string            `json:"appearance,omitempty"`
	GraphLayout            string            `json:"graphLayout,omitempty"`
	WorkspaceMode          string            `json:"workspaceMode,omitempty"`
	PDFNight               bool              `json:"pdfNight"`
	PenTapToSelect         bool              `json:"penTapToSelect,omitempty"`
	LastUpdateCheckUnix    int64             `json:"lastUpdateCheckUnix,omitempty"`
	DismissedUpdateVersion string            `json:"dismissedUpdateVersion,omitempty"`
	LastBookID             string            `json:"lastBookId,omitempty"`
	SplitRatioH            float32           `json:"splitRatioH,omitempty"`
	SplitRatioV            float32           `json:"splitRatioV,omitempty"`
	PDFMarginOpen          bool              `json:"pdfMarginOpen,omitempty"`
	PDFMargin              float32           `json:"pdfMargin,omitempty"`
	WheelPanMod            string            `json:"wheelPanMod,omitempty"`
	WheelZoomMod           string            `json:"wheelZoomMod,omitempty"`
	Shortcuts              map[string]string `json:"shortcuts,omitempty"`
}

func (s Settings) LayoutMode() string {
	switch s.GraphLayout {
	case LayoutBoard, LayoutOutline, LayoutCards:
		return s.GraphLayout
	default:
		return LayoutCards
	}
}

func (s *Store) StorageBytes() int64 {
	var size int64
	_ = filepath.WalkDir(s.dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path != s.dir && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if info, err := entry.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	return size
}

func (s *Store) ReadSettings() (Settings, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	var settings Settings
	data, err := os.ReadFile(filepath.Join(s.dir, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal(data, &settings); err != nil {
		return Settings{}, fmt.Errorf("无法读取设置：%w：%w", ErrSettingsCorrupt, err)
	}
	return settings, nil
}

// BackupCorruptSettings writes a timestamped copy of settings.json before defaults are used.
func (s *Store) BackupCorruptSettings() (string, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	data, err := os.ReadFile(filepath.Join(s.dir, "settings.json"))
	if err != nil {
		return "", err
	}
	backupPath := filepath.Join(s.dir, "settings.json.corrupt-"+time.Now().Format("20060102-150405"))
	if err := WriteFile(backupPath, data); err != nil {
		return "", err
	}
	return backupPath, nil
}

func (s *Store) SaveSettings(settings Settings) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	return WriteFile(filepath.Join(s.dir, "settings.json"), data)
}
