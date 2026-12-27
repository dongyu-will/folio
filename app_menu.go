package main

import (
	"math"
	"sync"

	"github.com/egoist/mygo"
)

type appMenuRefs struct {
	menu           *mygo.Menu
	checkUpdate    *mygo.MenuItem
	prefs          *mygo.MenuItem
	newNote        *mygo.MenuItem
	importItem     *mygo.MenuItem
	exportMD       *mygo.MenuItem
	exportBackup   *mygo.MenuItem
	restoreBackup  *mygo.MenuItem
	commandPalette *mygo.MenuItem
	modeCanvas     *mygo.MenuItem
	modeSplit      *mygo.MenuItem
	modePDF        *mygo.MenuItem
	sidebar        *mygo.MenuItem
	recite         *mygo.MenuItem
}

type appMenuState struct {
	busy            bool
	editing         bool
	previewOpen     bool
	preferencesOpen bool
	hasBook         bool
	canExportMD     bool
	hasStore        bool
	hasDocs         bool
	sidebarVisible  bool
	reciteMode      bool
	updateBusy      bool
	mode            workspaceMode
}

func (a *workspace) buildMacAppMenu() *appMenuRefs {
	runUI := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) {
			if a.hasUI() {
				a.updateUI(fn)
				return
			}
			fn()
		}
	}

	refs := &appMenuRefs{}
	refs.checkUpdate = &mygo.MenuItem{
		Label:   "检查更新…",
		ToolTip: "检查 GitHub 最新版本并下载安装",
		Icon:    mustMenuIcon("updates", icUpdateRefresh),
		Click: runUI(func() {
			if !a.editing() && a.preview == "" && a.figraPreview == "" {
				a.openPreferencesAtUpdate()
				a.checkForUpdates()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.prefs = &mygo.MenuItem{
		Label:   "设置…",
		ToolTip: "打开外观、快捷键、存储备份与更新设置",
		Icon:    mustMenuIcon("settings", icSettings),
		Click: runUI(func() {
			if !a.editing() && a.preview == "" && a.figraPreview == "" {
				a.openPreferences()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.newNote = &mygo.MenuItem{
		Label:   "新建笔记",
		ToolTip: "在当前笔记本或分组中新建一条笔记",
		Icon:    miChild,
		Click: runUI(func() {
			if !a.editing() && !a.busy && a.bookID != "" && !a.preferencesOpen && a.preview == "" && a.figraPreview == "" {
				a.startAddNote()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.importItem = &mygo.MenuItem{
		Label:   "导入笔记或 PDF…",
		ToolTip: "增量导入 .marginpkg、.marginnotes 或 PDF 文档",
		Icon:    miImport,
		Click: runUI(func() {
			if !a.editing() && !a.busy {
				a.chooseImport()
				a.notify()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.exportMD = &mygo.MenuItem{
		Label:   "导出 Markdown（.zip）…",
		ToolTip: "将当前笔记本与附图打包为 Markdown 压缩包",
		Icon:    miExport,
		Click: runUI(func() {
			if !a.editing() && !a.busy && a.bookID != "" && len(a.tree.book.Notes) > 0 {
				a.exportMarkdown()
				a.notify()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.exportBackup = &mygo.MenuItem{
		Label:   "导出整库备份…",
		ToolTip: "打包全部笔记本、手写批注、PDF 与设置",
		Icon:    mustMenuIcon("backup", icStorage),
		Click: runUI(func() {
			if !a.editing() && !a.busy && a.store != nil {
				a.exportBackup()
				a.notify()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.restoreBackup = &mygo.MenuItem{
		Label:   "从备份恢复…",
		ToolTip: "从 Folio 备份压缩包恢复整个笔记库",
		Icon:    mustMenuIcon("restore", icSettingImport),
		Click: runUI(func() {
			if !a.editing() && !a.busy && a.store != nil {
				a.restoreBackup()
				a.notify()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.commandPalette = &mygo.MenuItem{
		Label:   "命令面板…",
		ToolTip: "打开命令面板快速跳转笔记与操作",
		Icon:    mustMenuIcon("commands", icShortcut),
		Click: runUI(func() {
			if !a.editing() {
				a.openCommandPalette()
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.modeCanvas = &mygo.MenuItem{
		Label:   "画布",
		ToolTip: "切换至画布工作区",
		Icon:    mustMenuIcon("canvas", icCanvas),
		Type:    mygo.MenuItemRadio,
		Click: runUI(func() {
			if !a.editing() && a.bookID != "" {
				prev := a.mode
				a.setMode(canvasMode)
				if prev == canvasMode {
					a.forceSyncAppMenu()
				}
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.modeSplit = &mygo.MenuItem{
		Label:   "分屏",
		ToolTip: "切换至 PDF 与笔记分屏对照模式",
		Icon:    mustMenuIcon("split", icSplitColumns),
		Type:    mygo.MenuItemRadio,
		Click: runUI(func() {
			if !a.editing() && a.bookID != "" && a.pdf.document != "" {
				prev := a.mode
				a.setMode(splitMode)
				if prev == splitMode {
					a.forceSyncAppMenu()
				}
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.modePDF = &mygo.MenuItem{
		Label:   "PDF",
		ToolTip: "切换至 PDF 阅读模式",
		Icon:    miPDF,
		Type:    mygo.MenuItemRadio,
		Click: runUI(func() {
			if !a.editing() && a.bookID != "" && a.pdf.document != "" {
				prev := a.mode
				a.setMode(pdfMode)
				if prev == pdfMode {
					a.forceSyncAppMenu()
				}
			} else {
				a.forceSyncAppMenu()
			}
		}),
	}
	refs.sidebar = &mygo.MenuItem{
		Label:   "显示侧边栏",
		ToolTip: "展开或折叠笔记本与分组侧边栏",
		Icon:    mustMenuIcon("sidebar", icSidebar),
		Type:    mygo.MenuItemCheckbox,
		Click: runUI(func() {
			if !a.editing() && a.bookID != "" {
				a.toggleSidebar()
			}
			a.forceSyncAppMenu()
		}),
	}
	refs.recite = &mygo.MenuItem{
		Label:   "背诵模式",
		ToolTip: "开启或退出背诵遮罩模式",
		Icon:    mustMenuIcon("recite", icBook),
		Type:    mygo.MenuItemCheckbox,
		Click: runUI(func() {
			if !a.editing() && a.bookID != "" {
				a.toggleReciteMode()
			}
			a.forceSyncAppMenu()
		}),
	}

	refs.menu = mygo.NewMenu([]*mygo.MenuItem{
		{
			Label: "Folio",
			Submenu: []*mygo.MenuItem{
				{Role: mygo.RoleAbout},
				mygo.Separator(),
				refs.checkUpdate,
				refs.prefs,
				mygo.Separator(),
				{Role: mygo.RoleServices},
				mygo.Separator(),
				{Role: mygo.RoleHide},
				{Role: mygo.RoleHideOthers},
				{Role: mygo.RoleUnhide},
				mygo.Separator(),
				{Role: mygo.RoleQuit},
			},
		},
		{
			Label: "文件",
			Submenu: []*mygo.MenuItem{
				refs.newNote,
				mygo.Separator(),
				refs.importItem,
				mygo.Separator(),
				refs.exportMD,
				refs.exportBackup,
				refs.restoreBackup,
				mygo.Separator(),
				{Role: mygo.RoleClose},
			},
		},
		{Role: mygo.RoleEditMenu},
		{
			Label: "视图",
			Submenu: []*mygo.MenuItem{
				refs.commandPalette,
				mygo.Separator(),
				refs.modeCanvas,
				refs.modeSplit,
				refs.modePDF,
				mygo.Separator(),
				refs.sidebar,
				refs.recite,
				mygo.Separator(),
				{Role: mygo.RoleToggleFullScreen},
			},
		},
		{Role: mygo.RoleWindowMenu},
	})

	a.appMenu = refs
	a.forceSyncAppMenu()
	return refs
}

func (a *workspace) currentAppMenuState() appMenuState {
	a.updateMu.Lock()
	updateBusy := a.update.phase == updateChecking || a.update.phase == updateDownloading
	a.updateMu.Unlock()

	hasBook := a.bookID != ""
	return appMenuState{
		busy:            a.busy,
		editing:         a.editing(),
		previewOpen:     a.preview != "" || a.figraPreview != "",
		preferencesOpen: a.preferencesOpen,
		hasBook:         hasBook,
		canExportMD:     hasBook && len(a.tree.book.Notes) > 0,
		hasStore:        a.store != nil,
		hasDocs:         hasBook && a.pdf.document != "",
		sidebarVisible:  hasBook && !a.settings.SidebarCollapsed && !a.sidebarHiddenForSplit,
		reciteMode:      hasBook && a.reciteMode,
		updateBusy:      updateBusy,
		mode:            a.mode,
	}
}

func (a *workspace) syncAppMenu() {
	a.syncAppMenuInternal(false)
}

func (a *workspace) forceSyncAppMenu() {
	a.syncAppMenuInternal(true)
}

func (a *workspace) syncAppMenuInternal(force bool) {
	refs := a.appMenu
	if refs == nil {
		return
	}
	next := a.currentAppMenuState()
	if !force && a.appMenuStateInit && a.appMenuState == next {
		return
	}
	a.appMenuState = next
	a.appMenuStateInit = true

	idle := !next.editing && !next.busy
	refs.checkUpdate.SetEnabled(!next.editing && !next.previewOpen && !next.updateBusy)
	refs.prefs.SetEnabled(!next.editing && !next.previewOpen)
	refs.commandPalette.SetEnabled(!next.editing)
	refs.newNote.SetEnabled(idle && next.hasBook && !next.previewOpen && !next.preferencesOpen)
	refs.importItem.SetEnabled(idle && next.hasStore)
	refs.exportMD.SetEnabled(idle && next.canExportMD)
	refs.exportBackup.SetEnabled(idle && next.hasStore)
	refs.restoreBackup.SetEnabled(idle && next.hasStore)

	refs.modeCanvas.SetEnabled(!next.editing && next.hasBook)
	refs.modeSplit.SetEnabled(!next.editing && next.hasDocs)
	refs.modePDF.SetEnabled(!next.editing && next.hasDocs)
	refs.modeCanvas.SetChecked(next.hasBook && next.mode == canvasMode)
	refs.modeSplit.SetChecked(next.hasDocs && next.mode == splitMode)
	refs.modePDF.SetChecked(next.hasDocs && next.mode == pdfMode)

	refs.sidebar.SetEnabled(!next.editing && next.hasBook)
	refs.sidebar.SetChecked(next.sidebarVisible)
	refs.recite.SetEnabled(!next.editing && next.hasBook)
	refs.recite.SetChecked(next.reciteMode)
}

type taskProgressState struct {
	mu           sync.Mutex
	workActive   bool
	workBar      mygo.ProgressBar
	updateActive bool
	updateBar    mygo.ProgressBar
	hasLast      bool
	lastSent     mygo.ProgressBar
	setFn        func(mygo.ProgressBar)
}

func normalizeProgressBar(p mygo.ProgressBar) mygo.ProgressBar {
	v := p.Value
	if math.IsNaN(v) || math.IsInf(v, 0) {
		v = 0
	}
	v = min(max(v, 0), 1)
	state := p.State
	if state == mygo.ProgressNone && v > 0 {
		state = mygo.ProgressNormal
	}
	if state != mygo.ProgressNormal && state != mygo.ProgressPaused && state != mygo.ProgressError {
		v = 0
	}
	return mygo.ProgressBar{State: state, Value: v}
}

func fractionProgressBar(done, total int64) mygo.ProgressBar {
	if total <= 0 {
		return mygo.ProgressBar{State: mygo.ProgressIndeterminate}
	}
	v := min(max(float64(done)/float64(total), 0), 1)
	if v == 0 {
		return mygo.ProgressBar{State: mygo.ProgressIndeterminate}
	}
	return mygo.ProgressBar{State: mygo.ProgressNormal, Value: v}
}

func (a *workspace) setWorkProgress(p mygo.ProgressBar) {
	p = normalizeProgressBar(p)
	tp := &a.taskProgress
	tp.mu.Lock()
	tp.workActive = true
	tp.workBar = p
	eff, fn, send := tp.prepareSendLocked()
	tp.mu.Unlock()
	if send {
		a.dispatchProgressBar(eff, fn)
	}
}

func (a *workspace) clearWorkProgress() {
	tp := &a.taskProgress
	tp.mu.Lock()
	tp.workActive = false
	tp.workBar = mygo.ProgressBar{}
	eff, fn, send := tp.prepareSendLocked()
	tp.mu.Unlock()
	if send {
		a.dispatchProgressBar(eff, fn)
	}
}

func (a *workspace) setUpdateProgress(p mygo.ProgressBar) {
	p = normalizeProgressBar(p)
	tp := &a.taskProgress
	tp.mu.Lock()
	tp.updateActive = true
	tp.updateBar = p
	eff, fn, send := tp.prepareSendLocked()
	tp.mu.Unlock()
	if send {
		a.dispatchProgressBar(eff, fn)
	}
}

func (a *workspace) clearUpdateProgress() {
	tp := &a.taskProgress
	tp.mu.Lock()
	tp.updateActive = false
	tp.updateBar = mygo.ProgressBar{}
	eff, fn, send := tp.prepareSendLocked()
	tp.mu.Unlock()
	if send {
		a.dispatchProgressBar(eff, fn)
	}
}

func (tp *taskProgressState) prepareSendLocked() (mygo.ProgressBar, func(mygo.ProgressBar), bool) {
	var eff mygo.ProgressBar
	switch {
	case tp.workActive:
		eff = tp.workBar
	case tp.updateActive:
		eff = tp.updateBar
	}
	if tp.hasLast && tp.lastSent == eff {
		return mygo.ProgressBar{}, nil, false
	}
	tp.hasLast = true
	tp.lastSent = eff
	return eff, tp.setFn, true
}

func (a *workspace) dispatchProgressBar(p mygo.ProgressBar, fn func(mygo.ProgressBar)) {
	if fn != nil {
		fn(p)
		return
	}
	if isMobilePlatform() {
		return
	}
	if win := a.window(); win != nil && !win.IsDestroyed() {
		win.SetProgressBar(p)
	}
}
