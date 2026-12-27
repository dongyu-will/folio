package main

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

func (a *workspace) openCommandPalette() {
	if a.editing() || a.preview != "" || a.figraPreview != "" || a.preferencesOpen {
		return
	}
	if !a.lastViewWide && a.page == libraryScreen {
		a.page = browse
	}
	a.commandPaletteOpen = true
	a.notify()
}

func (a *workspace) focusSidebarSearch(wide bool) {
	if a.editing() || a.bookID == "" {
		return
	}
	a.sidebarHiddenForSplit = false
	if !wide {
		a.page = libraryScreen
	} else if a.settings.SidebarCollapsed {
		next := a.settings
		next.SidebarCollapsed = false
		a.saveSettings(next)
	}
	a.focusSearch = true
	a.notify()
}

type commandPaletteCache struct {
	treeID    uint64
	recite    bool
	revealRev uint64
	editing   bool
	groups    []command.Item
	notes     []command.Item
	ready     bool
}

func (a *workspace) mountCommandPalette() *ui.Signal[bool] {
	pal := command.NewState()
	pal.Label = "命令面板"
	pal.Placeholder = "输入命令、切换笔记本或搜索笔记…"
	pal.EmptyText = "没有匹配的命令或笔记"
	pal.Width = 560
	pal.Height = 360

	ui.Watch(func() bool {
		a.trackUI()
		return a.commandPaletteOpen && !a.editing() && a.preview == "" && a.figraPreview == "" && !a.preferencesOpen
	}, func(want, _ bool) {
		if pal.Open.Peek() != want {
			pal.Open.Set(want)
		}
	})
	ui.Watch(pal.Open.Get, func(open, prev bool) {
		if !open && prev && a.commandPaletteOpen {
			a.commandPaletteOpen = false
			a.notify()
		}
	})

	hasQueryMemo := ui.NewMemo(func() bool {
		return strings.TrimSpace(pal.Query.Get()) != ""
	})

	type paletteStateKey struct {
		open             bool
		hasQuery         bool
		editing          bool
		busy             bool
		hasStore         bool
		hasBook          bool
		bookID           string
		bookCount        int
		noteCount        int
		treeID           uint64
		hasDocs          bool
		mode             workspaceMode
		layout           string
		recite           bool
		revealRev        uint64
		sidebarCollapsed bool
		sidebarHidden    bool
		lastWide         bool
		page             screen
		scope            string
		query            string
		hasFilter        bool
		marginOpen       bool
		appearance       string
		shortcutRev      uint64
		updatePhase      updatePhase
	}

	stateKey := ui.NewMemo(func() paletteStateKey {
		if !pal.Open.Get() {
			return paletteStateKey{}
		}
		a.trackUI()
		up := a.updateSnapshot()
		return paletteStateKey{
			open:             true,
			hasQuery:         hasQueryMemo.Get(),
			editing:          a.editing(),
			busy:             a.busy,
			hasStore:         a.store != nil,
			hasBook:          a.bookID != "",
			bookID:           a.bookID,
			bookCount:        len(a.books),
			noteCount:        len(a.tree.book.Notes),
			treeID:           a.tree.id,
			hasDocs:          a.bookID != "" && a.pdf.document != "",
			mode:             a.mode,
			layout:           a.settings.LayoutMode(),
			recite:           a.reciteMode,
			revealRev:        a.revealRev,
			sidebarCollapsed: a.settings.SidebarCollapsed,
			sidebarHidden:    a.sidebarHiddenForSplit,
			lastWide:         a.lastViewWide,
			page:             a.page,
			scope:            a.scope,
			query:            a.query,
			hasFilter:        a.hasActiveFilter(),
			marginOpen:       a.pdf.marginOpen,
			appearance:       a.settings.Appearance,
			shortcutRev:      a.shortcutRev,
			updatePhase:      up.phase,
		}
	})

	var cache commandPaletteCache
	itemsMemo := ui.NewMemoFunc(func() []command.Item {
		k := stateKey.Get()
		if !k.open {
			return nil
		}
		return a.commandPaletteItems(k.hasQuery, &cache)
	}, func(x, y []command.Item) bool {
		return slices.Equal(x, y)
	})

	command.Palette(pal, itemsMemo, func(id string) {
		a.runCommandPaletteItem(id)
	})
	return pal.Open
}

func paletteSnippet(raw string, maxRunes int) string {
	compact := strings.Join(strings.Fields(raw), " ")
	if maxRunes <= 0 || utf8.RuneCountInString(compact) <= maxRunes {
		return compact
	}
	var b strings.Builder
	b.Grow(len(compact))
	n := 0
	for _, r := range compact {
		if n >= maxRunes-1 {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

func (a *workspace) commandPaletteItems(includeNotes bool, cache *commandPaletteCache) []command.Item {
	hasBook := a.bookID != ""
	hasDocs := hasBook && a.pdf.document != ""
	layout := a.settings.LayoutMode()
	editing := a.editing()
	idle := !editing && !a.busy
	updateSt := a.updateSnapshot()
	updateBusy := updateSt.phase == updateChecking || updateSt.phase == updateDownloading

	modeDetail := func(active bool, docsOnly bool) string {
		if active {
			return "当前工作区模式"
		}
		if docsOnly && !hasDocs {
			return "仅限含 PDF 文档的笔记本"
		}
		return "切换工作区显示模式"
	}
	layoutDetail := func(mode string) string {
		if layout == mode {
			return "当前视图样式"
		}
		return "切换笔记结构视图"
	}
	reciteTitle := "开启背诵模式"
	if a.reciteMode {
		reciteTitle = "退出背诵模式"
	}
	sidebarTitle := "折叠侧边栏"
	sidebarDetail := "切换左侧笔记本与分组目录显示"
	if !a.lastViewWide {
		sidebarTitle = "打开笔记库抽屉"
		sidebarDetail = "打开窄屏笔记库与分组抽屉"
	} else if a.settings.SidebarCollapsed || a.sidebarHiddenForSplit {
		sidebarTitle = "展开侧边栏"
	}

	var items []command.Item
	if hasBook {
		newNoteDetail := "在当前笔记本顶层新建一条笔记"
		if a.scope != "" {
			newNoteDetail = fmt.Sprintf("在当前分组「%s」下新建笔记", noteTitle(a.tree.notes[a.scope]))
		}
		items = append(items, command.Item{
			ID:       "cmd:new-note",
			Title:    "新建笔记",
			Detail:   newNoteDetail,
			Keywords: "new note create add 新建 创建 添加 笔记",
			Shortcut: a.shortcutFor(scNewNote),
			Disabled: !idle,
		})
		if a.selected != "" && a.selected != a.tree.root {
			items = append(items, command.Item{
				ID:       "cmd:new-child-note",
				Title:    "新建子笔记",
				Detail:   fmt.Sprintf("在「%s」下新建子笔记", noteTitle(a.tree.notes[a.selected])),
				Keywords: "new child note subnote create add 新建 子笔记 子卡片 创建 添加",
				Disabled: !idle,
			})
		}
		items = append(items,
			command.Item{
				ID:       "cmd:search",
				Title:    "搜索与筛选笔记",
				Detail:   "展开侧边栏并聚焦全文与筛选搜索",
				Keywords: "search filter find 搜索 筛选 查找 笔记",
				Shortcut: a.shortcutFor(scSearchNotes),
				Disabled: editing,
			},
			command.Item{
				ID:       "cmd:mode-canvas",
				Title:    "工作区：画布模式",
				Detail:   modeDetail(a.mode == canvasMode, false),
				Keywords: "mode canvas mindmap 画布 脑图 工作区",
				Disabled: editing,
			},
		)
	}
	if hasDocs {
		items = append(items,
			command.Item{
				ID:       "cmd:mode-split",
				Title:    "工作区：分屏模式",
				Detail:   modeDetail(a.mode == splitMode, true),
				Keywords: "mode split pdf mindmap 分屏 对照阅读",
				Disabled: editing,
			},
			command.Item{
				ID:       "cmd:mode-pdf",
				Title:    "工作区：PDF 模式",
				Detail:   modeDetail(a.mode == pdfMode, true),
				Keywords: "mode pdf document 阅读 文档",
				Disabled: editing,
			},
		)
	}
	if hasBook {
		items = append(items,
			command.Item{
				ID:       "cmd:layout-cards",
				Title:    "视图样式：卡片树",
				Detail:   layoutDetail(notebook.LayoutCards),
				Keywords: "layout tree cards 视图 样式 卡片树 脑图",
				Disabled: editing,
			},
			command.Item{
				ID:       "cmd:layout-board",
				Title:    "视图样式：专题框架",
				Detail:   layoutDetail(notebook.LayoutBoard),
				Keywords: "layout board frame 视图 样式 专题 框架 看板",
				Disabled: editing,
			},
			command.Item{
				ID:       "cmd:layout-outline",
				Title:    "视图样式：大纲流",
				Detail:   layoutDetail(notebook.LayoutOutline),
				Keywords: "layout outline stream 视图 样式 大纲 列表",
				Disabled: editing,
			},
		)
		if a.page == browse {
			items = append(items, command.Item{
				ID:       "cmd:recite",
				Title:    reciteTitle,
				Detail:   "遮罩或显示笔记正文与摘录重点",
				Keywords: "recite mask study flashcard 背诵 遮罩 复习",
				Shortcut: a.shortcutFor(scToggleRecite),
				Disabled: editing,
			})
			if a.reciteMode {
				items = append(items, command.Item{
					ID:       "cmd:recite-reset",
					Title:    "全部重新遮盖",
					Detail:   "重新遮盖当前范围内的所有已揭晓笔记与 PDF 遮罩",
					Keywords: "recite reset mask hide all 背诵 重新遮盖 全部 重置 复习",
					Disabled: editing,
				})
			}
		}
		items = append(items, command.Item{
			ID:       "cmd:sidebar",
			Title:    sidebarTitle,
			Detail:   sidebarDetail,
			Keywords: "sidebar drawer toggle 侧边栏 抽屉 折叠 展开",
			Shortcut: a.shortcutFor(scToggleSidebar),
			Disabled: editing,
		})
		if a.scope != "" || a.query != "" || a.hasActiveFilter() {
			items = append(items, command.Item{
				ID:       "cmd:scope-all",
				Title:    "查看全部笔记",
				Detail:   "清空分组聚焦、搜索与筛选条件",
				Keywords: "all notes reset scope clear filter 全部 笔记 清空 筛选",
				Disabled: editing,
			})
		}
	}
	if hasDocs && a.mode != canvasMode {
		items = append(items, command.Item{
			ID:       "cmd:pdf-margin",
			Title:    "切换 PDF 批注留白",
			Detail:   "开启或收起 PDF 页侧手写留白区域",
			Keywords: "pdf margin ink 留白 批注 手写",
			Disabled: editing,
		})
		if a.settings.Appearance != "light" {
			items = append(items, command.Item{
				ID:       "cmd:pdf-night",
				Title:    "切换 PDF 夜间反色",
				Detail:   "在深色模式下智能反转 PDF 页面色彩",
				Keywords: "pdf night invert dark 反色 夜间 原色",
				Disabled: editing,
			})
		}
		items = append(items, command.Item{
			ID:       "cmd:pdf-search",
			Title:    "搜索 PDF 全文",
			Detail:   "开启或关闭当前 PDF 全文关键词检索",
			Keywords: "pdf search find text 搜索 全文 检索 查找",
			Disabled: editing,
		})
		if a.pdfPageCount() > 0 {
			items = append(items, command.Item{
				ID:       "cmd:pdf-thumbs",
				Title:    "切换 PDF 缩略图",
				Detail:   "打开或关闭 PDF 页面缩略图列表",
				Keywords: "pdf thumbs thumbnail pages 缩略图 页码 预览",
				Disabled: editing,
			})
		}
		items = append(items,
			command.Item{
				ID:       "cmd:pdf-zoom-in",
				Title:    "放大 PDF",
				Detail:   "放大当前 PDF 页面显示比例",
				Keywords: "pdf zoom in enlarge scale 放大 缩放",
				Disabled: editing,
			},
			command.Item{
				ID:       "cmd:pdf-zoom-out",
				Title:    "缩小 PDF",
				Detail:   "缩小当前 PDF 页面显示比例",
				Keywords: "pdf zoom out shrink scale 缩小 缩放",
				Disabled: editing,
			},
			command.Item{
				ID:       "cmd:pdf-zoom-fit",
				Title:    "PDF 适应页宽",
				Detail:   "将 PDF 恢复至适应页宽（100%）",
				Keywords: "pdf zoom fit width reset 100 适应 页宽 重置 缩放",
				Disabled: editing,
			},
		)
	}
	if hasBook && a.page == browse && a.zoomShortcutTarget() != zoomTargetNone {
		items = append(items,
			command.Item{
				ID:       "cmd:zoom-fit",
				Title:    "适应视图缩放",
				Detail:   "自动缩放以适应当前画布全图或 PDF 页宽",
				Keywords: "zoom fit reset scale pdf 适应 缩放 全览",
				Shortcut: a.shortcutFor(scZoomFit),
				Disabled: editing,
			},
			command.Item{
				ID:       "cmd:zoom-reset",
				Title:    "重置 100% 视图缩放",
				Detail:   "将当前画布或 PDF 页面恢复至 100% 原始比例",
				Keywords: "zoom 100 reset actual pdf 重置 缩放 比例",
				Shortcut: a.shortcutFor(scZoomReset),
				Disabled: editing,
			},
		)
	}
	if a.settings.Appearance != "light" {
		items = append(items, command.Item{
			ID:       "cmd:theme-light",
			Title:    "外观主题：浅色",
			Detail:   "切换为明亮浅色界面",
			Keywords: "theme appearance light 浅色 主题 外观",
			Disabled: editing,
		})
	}
	if a.settings.Appearance != "dark" {
		items = append(items, command.Item{
			ID:       "cmd:theme-dark",
			Title:    "外观主题：深色",
			Detail:   "切换为暗夜深色界面",
			Keywords: "theme appearance dark night 深色 暗色 主题",
			Disabled: editing,
		})
	}
	if a.settings.Appearance != "" {
		items = append(items, command.Item{
			ID:       "cmd:theme-system",
			Title:    "外观主题：跟随系统",
			Detail:   "自动跟随操作系统浅色/深色设置",
			Keywords: "theme appearance system auto 跟随 系统 主题",
			Disabled: editing,
		})
	}
	items = append(items, command.Item{
		ID:       "cmd:rename-book",
		Title:    "重命名当前笔记本",
		Detail:   "修改当前笔记本名称",
		Keywords: "rename book notebook title 重命名 笔记本 名称",
		Disabled: editing || a.busy || !hasBook,
	})
	items = append(items, command.Item{
		ID:       "cmd:import",
		Title:    "导入笔记或 PDF…",
		Detail:   "增量导入 .marginpkg、.marginnotes 或 PDF 文档",
		Keywords: "import open pdf marginnote 导入 笔记",
		Disabled: !idle || a.store == nil,
	})
	if hasBook && len(a.tree.book.Notes) > 0 {
		items = append(items, command.Item{
			ID:       "cmd:export-md",
			Title:    "导出 Markdown（.zip）…",
			Detail:   "将当前笔记本与附图打包为 Markdown 归档",
			Keywords: "export markdown md zip 导出 笔记",
			Disabled: !idle,
		})
	}
	items = append(items,
		command.Item{
			ID:       "cmd:export-backup",
			Title:    "导出整库备份…",
			Detail:   "打包所有笔记本、手写笔迹、PDF 与设置",
			Keywords: "backup export archive 备份 导出 整库",
			Disabled: !idle || a.store == nil,
		},
		command.Item{
			ID:       "cmd:settings",
			Title:    "打开设置",
			Detail:   "配置外观、快捷键、存储备份与更新",
			Keywords: "settings preferences config 设置 偏好 快捷键",
			Shortcut: a.shortcutFor(scOpenSettings),
			Disabled: editing,
		},
		command.Item{
			ID:       "cmd:check-update",
			Title:    "检查更新",
			Detail:   "检查 GitHub 最新版本并下载安装",
			Keywords: "update upgrade version 更新 检查 版本",
			Disabled: editing || updateBusy,
		},
	)

	seenBooks := map[string]bool{a.bookID: true}
	for _, b := range a.books {
		if b.ID == "" || seenBooks[b.ID] {
			continue
		}
		seenBooks[b.ID] = true
		title := strings.TrimSpace(b.Title)
		if title == "" {
			title = "未命名笔记本"
		}
		detail := "切换笔记本"
		if len(b.Notes) > 0 {
			detail = fmt.Sprintf("切换笔记本 · %d 条笔记", len(b.Notes))
		}
		items = append(items, command.Item{
			ID:       "book:" + b.ID,
			Title:    "切换笔记本 · " + title,
			Detail:   detail,
			Keywords: "book notebook switch 切换 笔记本 " + title,
			Disabled: editing,
		})
	}

	if hasBook {
		if !cache.ready || cache.treeID != a.tree.id || cache.recite != a.reciteMode || cache.revealRev != a.revealRev || cache.editing != editing {
			cache.groups, cache.notes = a.buildPaletteTreeItems(editing)
			cache.treeID = a.tree.id
			cache.recite = a.reciteMode
			cache.revealRev = a.revealRev
			cache.editing = editing
			cache.ready = true
		}
		items = append(items, cache.groups...)
		if includeNotes {
			items = append(items, cache.notes...)
		}
	}

	return items
}

func (a *workspace) buildPaletteTreeItems(editing bool) (groups, notes []command.Item) {
	seenGroups := make(map[string]bool)
	for _, id := range a.tree.kids[a.tree.root] {
		if id == "" || seenGroups[id] {
			continue
		}
		n, ok := a.tree.notes[id]
		if !ok || (n.Title == "" && len(a.tree.kids[id]) == 0 && !hasNoteContent(n)) {
			continue
		}
		seenGroups[id] = true
		masked := a.reciteMode && !a.revealedNotes[id]
		title := strings.TrimSpace(n.Title)
		if title == "" {
			if masked {
				title = "未命名分组"
			} else {
				title = noteTitle(n)
			}
		}
		detail := "聚焦该分组"
		if kids := len(a.tree.kids[id]); kids > 0 {
			detail = fmt.Sprintf("聚焦该分组 · %d 条下级笔记", kids)
		}
		groups = append(groups, command.Item{
			ID:       "group:" + id,
			Title:    "分组 · " + title,
			Detail:   detail,
			Keywords: "group scope focus 分组 聚焦 目录 " + title,
			Disabled: editing,
		})
	}

	seenNotes := make(map[string]bool)
	for _, id := range a.tree.order {
		if id == "" || id == a.tree.root || seenNotes[id] {
			continue
		}
		n, ok := a.tree.notes[id]
		if !ok || (n.Title == "" && len(a.tree.kids[id]) == 0 && !hasNoteContent(n)) {
			continue
		}
		seenNotes[id] = true
		masked := a.reciteMode && !a.revealedNotes[id] && (noteText(n) != "" || noteHasImage(n))
		var title, detail, keywords string
		if masked {
			title = strings.TrimSpace(n.Title)
			isUntitled := title == ""
			if isUntitled {
				title = a.untitledReciteCue(id, nil, n) + "（背诵遮罩中）"
			}
			if n.Page != nil && *n.Page > 0 {
				detail = fmt.Sprintf("第 %d 页 · 背诵遮罩中", *n.Page)
			} else {
				detail = "背诵遮罩中 · 打开后可揭晓"
			}
			var kw strings.Builder
			kw.WriteString("note 笔记 ")
			kw.WriteString(strings.ToLower(title))
			if isUntitled {
				kw.WriteString(" 未命名 未命名笔记")
			}
			for _, tag := range n.Tags {
				if t := strings.TrimSpace(tag); t != "" {
					kw.WriteByte(' ')
					kw.WriteString(strings.ToLower(t))
				}
			}
			keywords = kw.String()
		} else {
			title = noteTitle(n)
			snippet := paletteSnippet(noteText(n), 64)
			if snippet == title {
				snippet = ""
			}
			switch {
			case n.Page != nil && *n.Page > 0 && snippet != "":
				detail = fmt.Sprintf("第 %d 页 · %s", *n.Page, snippet)
			case n.Page != nil && *n.Page > 0:
				detail = fmt.Sprintf("第 %d 页 · 打开笔记详情", *n.Page)
			case snippet != "":
				detail = snippet
			default:
				detail = "打开笔记详情"
			}
			keywords = strings.TrimSpace("note 笔记 " + a.tree.search[id])
		}
		notes = append(notes, command.Item{
			ID:       "note:" + id,
			Title:    title,
			Detail:   detail,
			Keywords: keywords,
			Disabled: editing,
		})
	}
	return groups, notes
}

func (a *workspace) runCommandPaletteItem(id string) {
	a.commandPaletteOpen = false
	if a.editing() {
		a.notify()
		return
	}
	switch id {
	case "cmd:new-note":
		if a.bookID != "" && !a.busy {
			a.startAddNote()
		}
	case "cmd:new-child-note":
		if a.bookID != "" && !a.busy && a.selected != "" && a.selected != a.tree.root {
			a.startAddChild()
		}
	case "cmd:search":
		a.focusSidebarSearch(a.lastViewWide)
	case "cmd:mode-canvas":
		if a.bookID != "" {
			a.setMode(canvasMode)
		}
	case "cmd:mode-split":
		if a.bookID != "" && a.pdf.document != "" {
			a.setMode(splitMode)
		}
	case "cmd:mode-pdf":
		if a.bookID != "" && a.pdf.document != "" {
			a.setMode(pdfMode)
		}
	case "cmd:layout-cards":
		a.setLayoutMode(notebook.LayoutCards)
	case "cmd:layout-board":
		a.setLayoutMode(notebook.LayoutBoard)
	case "cmd:layout-outline":
		a.setLayoutMode(notebook.LayoutOutline)
	case "cmd:recite":
		if a.bookID != "" {
			a.toggleReciteMode()
		}
	case "cmd:recite-reset":
		if a.bookID != "" && a.reciteMode {
			a.resetReciteProgress()
		}
	case "cmd:sidebar":
		if a.bookID != "" {
			if !a.lastViewWide {
				a.page = libraryScreen
			} else {
				a.toggleSidebar()
			}
		}
	case "cmd:scope-all":
		if a.bookID != "" {
			a.clearFilters()
			a.selectScope("")
		}
	case "cmd:pdf-margin":
		a.togglePDFMargin()
	case "cmd:pdf-night":
		a.togglePDFNight()
	case "cmd:pdf-search":
		if a.mode != canvasMode && a.pdf.document != "" {
			a.togglePDFSearch()
		}
	case "cmd:pdf-thumbs":
		a.togglePDFThumbs()
	case "cmd:pdf-zoom-in":
		if a.mode != canvasMode && a.pdf.document != "" {
			a.zoomPDF(1.18)
		}
	case "cmd:pdf-zoom-out":
		if a.mode != canvasMode && a.pdf.document != "" {
			a.zoomPDF(1 / 1.18)
		}
	case "cmd:pdf-zoom-fit":
		if a.mode != canvasMode && a.pdf.document != "" {
			a.zoomPDF(0)
		}
	case "cmd:zoom-fit":
		if a.bookID != "" {
			switch a.zoomShortcutTarget() {
			case zoomTargetPDF:
				a.zoomPDF(0)
			case zoomTargetCanvas:
				a.zoom(0)
			}
		}
	case "cmd:zoom-reset":
		if a.bookID != "" {
			switch a.zoomShortcutTarget() {
			case zoomTargetPDF:
				a.zoomPDF(-1)
			case zoomTargetCanvas:
				a.zoomAt(1, a.canvasWidth/2, a.canvasHeight/2)
			}
		}
	case "cmd:theme-light", "cmd:theme-dark", "cmd:theme-system":
		next := a.settings
		switch id {
		case "cmd:theme-light":
			next.Appearance = "light"
		case "cmd:theme-dark":
			next.Appearance = "dark"
		default:
			next.Appearance = ""
		}
		a.saveSettings(next)
	case "cmd:rename-book":
		if !a.busy && a.bookID != "" {
			a.openPreferencesAtBook()
		}
	case "cmd:import":
		if !a.busy && a.store != nil {
			a.chooseImport()
		}
	case "cmd:export-md":
		if !a.busy && a.bookID != "" && len(a.tree.book.Notes) > 0 {
			a.exportMarkdown()
		}
	case "cmd:export-backup":
		if !a.busy && a.store != nil {
			a.exportBackup()
		}
	case "cmd:settings":
		a.openPreferences()
	case "cmd:check-update":
		a.openPreferencesAtUpdate()
		a.checkForUpdates()
	default:
		switch {
		case strings.HasPrefix(id, "book:"):
			bookID := strings.TrimPrefix(id, "book:")
			if bookID != "" && bookID != a.bookID {
				a.setLibrary(notebook.Library{Books: a.books}, bookID)
			}
		case strings.HasPrefix(id, "group:"):
			groupID := strings.TrimPrefix(id, "group:")
			if _, ok := a.tree.notes[groupID]; ok {
				a.selectScope(groupID)
			}
		case strings.HasPrefix(id, "note:"):
			noteID := strings.TrimPrefix(id, "note:")
			if _, ok := a.tree.notes[noteID]; ok {
				a.openNote(noteID)
			}
		}
	}
	// Always publish commandPaletteOpen=false via the UI channel so scKey re-enables workspace shortcuts.
	a.notify()
}
