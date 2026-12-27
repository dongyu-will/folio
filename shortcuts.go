package main

import (
	"fmt"
	"maps"
	"runtime"
	"strings"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

const (
	scCommandPalette = "commandPalette"
	scNewNote        = "newNote"
	scSearchNotes    = "searchNotes"
	scToggleSidebar  = "toggleSidebar"
	scToggleRecite   = "toggleRecite"
	scOpenSettings   = "openSettings"
	scZoomIn         = "zoomIn"
	scZoomOut        = "zoomOut"
	scZoomFit        = "zoomFit"
	scZoomReset      = "zoomReset"
	scPrevPage       = "prevPage"
	scNextPage       = "nextPage"
	scUndoInk        = "undoInk"
	scRedoInk        = "redoInk"
)

const (
	wheelModCtrl  = "ctrl"
	wheelModShift = "shift"
	wheelModAlt   = "alt"
	wheelModOff   = "off"
)

const (
	pdfPagePresetDefault   = "pagekeys"
	pdfPagePresetAltArrows = "altarrows"
	pdfPagePresetOff       = "off"
)

type shortcutSpec struct {
	ID         string
	Label      string
	Hint       string
	DefaultKey ui.KeyShortcut
}

var shortcutCatalog = []shortcutSpec{
	{
		ID:         scCommandPalette,
		Label:      "命令面板",
		Hint:       "快速执行命令、切换笔记本或跳转笔记",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyK},
	},
	{
		ID:         scNewNote,
		Label:      "新建笔记",
		Hint:       "在当前笔记本或分组中新建一条笔记",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyN},
	},
	{
		ID:         scSearchNotes,
		Label:      "搜索笔记",
		Hint:       "展开侧边栏并聚焦搜索框",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyF},
	},
	{
		ID:         scToggleSidebar,
		Label:      "折叠 / 展开侧边栏",
		Hint:       "快速切换左侧目录栏显示",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash},
	},
	{
		ID:         scToggleRecite,
		Label:      "切换背诵模式",
		Hint:       "遮罩或显示笔记内容与摘录挖空",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyR},
	},
	{
		ID:         scOpenSettings,
		Label:      "打开设置",
		Hint:       "显示外观、快捷键与备份设置",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyComma},
	},
	{
		ID:         scZoomIn,
		Label:      "放大视图",
		Hint:       "放大当前画布或 PDF 页面",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyEqual},
	},
	{
		ID:         scZoomOut,
		Label:      "缩小视图",
		Hint:       "缩小当前画布或 PDF 页面",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyMinus},
	},
	{
		ID:         scZoomFit,
		Label:      "适应视图",
		Hint:       "自适应缩放画布全图或 PDF 页宽",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.Key0},
	},
	{
		ID:         scZoomReset,
		Label:      "重置 100% 缩放",
		Hint:       "将当前画布或 PDF 页面恢复至 100% 原始比例",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.Key1},
	},
	{
		ID:         scPrevPage,
		Label:      "PDF 上一页",
		Hint:       "分屏或 PDF 模式下翻到上一页",
		DefaultKey: ui.KeyShortcut{Key: ui.KeyPageUp},
	},
	{
		ID:         scNextPage,
		Label:      "PDF 下一页",
		Hint:       "分屏或 PDF 模式下翻到下一页",
		DefaultKey: ui.KeyShortcut{Key: ui.KeyPageDown},
	},
	{
		ID:         scUndoInk,
		Label:      "撤销手写",
		Hint:       "撤销上一步画布或 PDF 笔迹操作",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyZ},
	},
	{
		ID:         scRedoInk,
		Label:      "重做手写",
		Hint:       "恢复已撤销的画布或 PDF 笔迹",
		DefaultKey: ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyZ},
	},
}

func shortcutSpecOf(id string) (shortcutSpec, bool) {
	for _, spec := range shortcutCatalog {
		if spec.ID == id {
			return spec, true
		}
	}
	return shortcutSpec{}, false
}

func (a *workspace) shortcutFor(id string) ui.KeyShortcut {
	if raw, ok := a.settings.Shortcuts[id]; ok {
		if raw == "none" {
			return ui.KeyShortcut{}
		}
		if ks, err := ui.ParseKeyShortcut(raw); err == nil && !ks.IsZero() {
			return ks
		}
	}
	if spec, ok := shortcutSpecOf(id); ok {
		if id == scCommandPalette && !spec.DefaultKey.IsZero() && a.hasSavedShortcutKey(scCommandPalette, spec.DefaultKey) {
			for _, candidate := range []ui.KeyShortcut{
				{Mods: ui.Cmd | ui.Shift, Key: ui.KeyP},
				{Mods: ui.Cmd | ui.Alt, Key: ui.KeyK},
				{Mods: ui.Cmd | ui.Shift, Key: ui.KeyK},
			} {
				if !a.hasSavedShortcutKey(scCommandPalette, candidate) && a.defaultShortcutOwner(scCommandPalette, candidate) == "" {
					return candidate
				}
			}
			return ui.KeyShortcut{}
		}
		return spec.DefaultKey
	}
	return ui.KeyShortcut{}
}

func (a *workspace) hasSavedShortcutKey(excludeID string, ks ui.KeyShortcut) bool {
	if ks.IsZero() {
		return false
	}
	for _, spec := range shortcutCatalog {
		if spec.ID == excludeID {
			continue
		}
		if raw, ok := a.settings.Shortcuts[spec.ID]; ok && raw != "none" {
			if parsed, err := ui.ParseKeyShortcut(raw); err == nil && parsed == ks {
				return true
			}
		}
	}
	return false
}

func (a *workspace) defaultShortcutOwner(excludeID string, ks ui.KeyShortcut) string {
	if ks.IsZero() {
		return ""
	}
	for _, spec := range shortcutCatalog {
		if spec.ID == excludeID {
			continue
		}
		if spec.DefaultKey == ks {
			return spec.ID
		}
	}
	return ""
}

func (a *workspace) shortcutConflict(targetID string, ks ui.KeyShortcut) string {
	if ks.IsZero() {
		return ""
	}
	for _, spec := range shortcutCatalog {
		if spec.ID == targetID {
			continue
		}
		if a.shortcutFor(spec.ID) == ks {
			return spec.Label
		}
	}
	return ""
}

func shortcutDisplayText(ks ui.KeyShortcut) string {
	if ks.IsZero() {
		return ""
	}
	if s := ks.String(); s != "" {
		return s
	}
	if ks.Key == ui.KeyBackslash {
		var b strings.Builder
		if runtime.GOOS == "darwin" {
			for _, m := range []struct {
				mod  ui.Modifiers
				name string
			}{{ui.Ctrl, "⌃"}, {ui.Alt, "⌥"}, {ui.Shift, "⇧"}, {ui.Cmd, "⌘"}} {
				if ks.Mods&m.mod != 0 {
					b.WriteString(m.name)
				}
			}
			b.WriteByte('\\')
			return b.String()
		}
		super := "Super"
		if runtime.GOOS == "windows" {
			super = "Win"
		}
		for _, m := range []struct {
			mod  ui.Modifiers
			name string
		}{{ui.Super, super}, {ui.Ctrl, "Ctrl"}, {ui.Alt, "Alt"}, {ui.Shift, "Shift"}} {
			if ks.Mods&m.mod != 0 {
				b.WriteString(m.name)
				b.WriteByte('+')
			}
		}
		b.WriteByte('\\')
		return b.String()
	}
	return ""
}

func (a *workspace) setCustomShortcut(id string, ks ui.KeyShortcut) bool {
	spec, ok := shortcutSpecOf(id)
	if !ok {
		return false
	}
	if conflict := a.shortcutConflict(id, ks); conflict != "" {
		a.showMessage(fmt.Sprintf("快捷键 %s 与「%s」冲突", shortcutDisplayText(ks), conflict), true)
		a.syncSignals()
		a.notify()
		return false
	}
	next := a.settings
	if a.settings.Shortcuts != nil {
		next.Shortcuts = maps.Clone(a.settings.Shortcuts)
	}
	if ks == spec.DefaultKey {
		delete(next.Shortcuts, id)
		if len(next.Shortcuts) == 0 {
			next.Shortcuts = nil
		}
	} else {
		if next.Shortcuts == nil {
			next.Shortcuts = make(map[string]string)
		}
		if ks.IsZero() {
			next.Shortcuts[id] = "none"
		} else {
			next.Shortcuts[id] = ks.Accelerator()
		}
	}
	return a.saveSettings(next)
}

func normalizeWheelMod(raw, def string) string {
	switch raw {
	case wheelModCtrl, wheelModShift, wheelModAlt, wheelModOff:
		return raw
	default:
		return def
	}
}

func wheelModMatches(mod string, mods ui.Modifiers) bool {
	switch mod {
	case wheelModCtrl:
		return mods&(ui.Ctrl|ui.Super) != 0
	case wheelModShift:
		return mods&ui.Shift != 0
	case wheelModAlt:
		return mods&ui.Alt != 0
	default:
		return false
	}
}

func wheelModLabel(mod string) string {
	switch mod {
	case wheelModCtrl:
		if runtime.GOOS == "darwin" {
			return "⌘/Ctrl"
		}
		return "Ctrl"
	case wheelModShift:
		return "Shift"
	case wheelModAlt:
		if runtime.GOOS == "darwin" {
			return "⌥"
		}
		return "Alt"
	default:
		return "关闭"
	}
}

func (a *workspace) wheelPanMod() string {
	return normalizeWheelMod(a.settings.WheelPanMod, wheelModShift)
}

func (a *workspace) wheelZoomMod() string {
	return normalizeWheelMod(a.settings.WheelZoomMod, wheelModCtrl)
}

func (a *workspace) wheelPanModMatches(mods ui.Modifiers) bool {
	return wheelModMatches(a.wheelPanMod(), mods)
}

func (a *workspace) wheelZoomModMatches(mods ui.Modifiers) bool {
	return wheelModMatches(a.wheelZoomMod(), mods)
}

func (a *workspace) setWheelPanMod(mod string) bool {
	mod = normalizeWheelMod(mod, wheelModShift)
	prevPan := a.wheelPanMod()
	next := a.settings
	if mod == wheelModShift {
		next.WheelPanMod = ""
	} else {
		next.WheelPanMod = mod
	}
	if mod != wheelModOff && mod == a.wheelZoomMod() {
		if prevPan == wheelModCtrl {
			next.WheelZoomMod = ""
		} else {
			next.WheelZoomMod = prevPan
		}
		a.showMessage(fmt.Sprintf("已将滚轮缩放修饰键调换为 %s", wheelModLabel(prevPan)), false)
	}
	return a.saveSettings(next)
}

func (a *workspace) setWheelZoomMod(mod string) bool {
	mod = normalizeWheelMod(mod, wheelModCtrl)
	prevZoom := a.wheelZoomMod()
	next := a.settings
	if mod == wheelModCtrl {
		next.WheelZoomMod = ""
	} else {
		next.WheelZoomMod = mod
	}
	if mod != wheelModOff && mod == a.wheelPanMod() {
		if prevZoom == wheelModShift {
			next.WheelPanMod = ""
		} else {
			next.WheelPanMod = prevZoom
		}
		a.showMessage(fmt.Sprintf("已将横向移动滚轮修饰键调换为 %s", wheelModLabel(prevZoom)), false)
	}
	return a.saveSettings(next)
}

func (a *workspace) hasCustomShortcuts() bool {
	return len(a.settings.Shortcuts) > 0 ||
		(a.settings.WheelPanMod != "" && a.settings.WheelPanMod != wheelModShift) ||
		(a.settings.WheelZoomMod != "" && a.settings.WheelZoomMod != wheelModCtrl)
}

func (a *workspace) resetAllShortcuts() bool {
	next := a.settings
	next.WheelPanMod = ""
	next.WheelZoomMod = ""
	next.Shortcuts = nil
	ok := a.saveSettings(next)
	if ok {
		a.showMessage("已恢复默认快捷键", false)
		a.notify()
	}
	return ok
}

func pdfPagePresetLabel(preset string) string {
	switch preset {
	case pdfPagePresetDefault:
		return "PageUp / PageDown"
	case pdfPagePresetAltArrows:
		if runtime.GOOS == "darwin" {
			return "⌥← / ⌥→"
		}
		return "Alt+← / Alt+→"
	default:
		return "关闭"
	}
}

func (a *workspace) pdfPagePreset() string {
	prev := a.shortcutFor(scPrevPage)
	next := a.shortcutFor(scNextPage)
	if prev == (ui.KeyShortcut{Key: ui.KeyPageUp}) && next == (ui.KeyShortcut{Key: ui.KeyPageDown}) {
		return pdfPagePresetDefault
	}
	if prev == (ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyLeft}) && next == (ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyRight}) {
		return pdfPagePresetAltArrows
	}
	if prev.IsZero() && next.IsZero() {
		return pdfPagePresetOff
	}
	return ""
}

func (a *workspace) setPDFPagePreset(preset string) bool {
	var prev, nextKey ui.KeyShortcut
	switch preset {
	case pdfPagePresetDefault:
		prev = ui.KeyShortcut{Key: ui.KeyPageUp}
		nextKey = ui.KeyShortcut{Key: ui.KeyPageDown}
	case pdfPagePresetAltArrows:
		prev = ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyLeft}
		nextKey = ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyRight}
		if c := a.shortcutConflict(scPrevPage, prev); c != "" && c != "PDF 下一页" {
			a.showMessage(fmt.Sprintf("快捷键 %s 与「%s」冲突", shortcutDisplayText(prev), c), true)
			a.notify()
			return false
		}
		if c := a.shortcutConflict(scNextPage, nextKey); c != "" && c != "PDF 上一页" {
			a.showMessage(fmt.Sprintf("快捷键 %s 与「%s」冲突", shortcutDisplayText(nextKey), c), true)
			a.notify()
			return false
		}
	case pdfPagePresetOff:
		// zero shortcuts
	default:
		return false
	}
	next := a.settings
	if a.settings.Shortcuts != nil {
		next.Shortcuts = maps.Clone(a.settings.Shortcuts)
	}
	setEntry := func(id string, ks, def ui.KeyShortcut) {
		if ks == def {
			delete(next.Shortcuts, id)
			return
		}
		if next.Shortcuts == nil {
			next.Shortcuts = make(map[string]string)
		}
		if ks.IsZero() {
			next.Shortcuts[id] = "none"
		} else {
			next.Shortcuts[id] = ks.Accelerator()
		}
	}
	setEntry(scPrevPage, prev, ui.KeyShortcut{Key: ui.KeyPageUp})
	setEntry(scNextPage, nextKey, ui.KeyShortcut{Key: ui.KeyPageDown})
	if len(next.Shortcuts) == 0 {
		next.Shortcuts = nil
	}
	return a.saveSettings(next)
}

func (a *workspace) shortcutSummary() string {
	summary := fmt.Sprintf("滚轮横移 %s · 缩放 %s", wheelModLabel(a.wheelPanMod()), wheelModLabel(a.wheelZoomMod()))
	if a.touchUI() {
		summary = "连接外接键盘时可用快捷键"
	}
	customCount := 0
	for _, spec := range shortcutCatalog {
		if a.shortcutFor(spec.ID) != spec.DefaultKey {
			customCount++
		}
	}
	if customCount > 0 {
		summary += fmt.Sprintf(" · 已自定义 %d 项快捷键", customCount)
	}
	return summary
}

type zoomTarget uint8

const (
	zoomTargetNone zoomTarget = iota
	zoomTargetCanvas
	zoomTargetPDF
)

func zoomShortcutTargetFor(mode workspaceMode, layout string, hasDoc bool) zoomTarget {
	switch mode {
	case pdfMode:
		if hasDoc {
			return zoomTargetPDF
		}
		return zoomTargetNone
	case splitMode:
		if layout == notebook.LayoutOutline {
			if hasDoc {
				return zoomTargetPDF
			}
			return zoomTargetNone
		}
		return zoomTargetCanvas
	default:
		if layout != notebook.LayoutOutline {
			return zoomTargetCanvas
		}
		return zoomTargetNone
	}
}

func (a *workspace) zoomShortcutTarget() zoomTarget {
	return zoomShortcutTargetFor(a.mode, a.settings.LayoutMode(), a.pdf.document != "")
}

func (a *workspace) tooltipFuncWithShortcutID(label, id string) func() string {
	return func() string {
		var ks ui.KeyShortcut
		if sig := a.sigShortcuts[id]; sig != nil {
			ks = sig.Get()
		} else {
			ks = a.shortcutFor(id)
		}
		if sc := shortcutDisplayText(ks); sc != "" {
			return label + " (" + sc + ")"
		}
		return label
	}
}
