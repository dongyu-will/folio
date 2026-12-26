package main

import (
	"errors"
	"image"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func assertReactiveClean(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reactive reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("owned reactive writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("static effects: %v", se)
	}
}

func countWarmHighlightPixels(img *image.RGBA, r ui.Rect) int {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	x0 := max(b.Min.X, int(r.X))
	y0 := max(b.Min.Y, int(r.Y))
	x1 := min(b.Max.X, int(r.X+r.W+0.5))
	y1 := min(b.Max.Y, int(r.Y+r.H+0.5))
	count := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			c := img.RGBAAt(x, y)
			if int(c.R) > int(c.B)+20 && int(c.G) > int(c.B)+15 {
				count++
			}
		}
	}
	return count
}

func settleFrames(tester *ui.Tester, d time.Duration) {
	tester.Frame()
	if d > 0 {
		tester.Advance(d)
	}
	tester.Frame()
}

func TestSearchHighlightAcrossViews(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "hl-book",
		Title: "高亮测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:    "n1",
			Title: "量子纠缠实验记录",
			Body:  "实验观察涵盖量子叠加与相干性变化",
		}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.settings.GraphLayout = notebook.LayoutCards
	app.settings.SidebarCollapsed = true

	tester := ui.NewTester(app.view, 1280, 800)
	settleFrames(tester, 400*time.Millisecond)

	checkView := func(name string, targetLabel string, setup func()) {
		t.Helper()
		setup()
		settleFrames(tester, 400*time.Millisecond)

		rect, ok := tester.Find(targetLabel)
		if !ok {
			t.Fatalf("%s: element %q not found (texts=%v)", name, targetLabel, tester.Texts())
		}
		if got := countWarmHighlightPixels(tester.Image(), rect); got != 0 {
			t.Fatalf("%s: expected 0 warm highlight pixels before query, got %d in %+v", name, got, rect)
		}

		app.sigQuery.Set("量子")
		settleFrames(tester, 400*time.Millisecond)
		rect, ok = tester.Find(targetLabel)
		if !ok {
			t.Fatalf("%s: element %q not found during query (texts=%v)", name, targetLabel, tester.Texts())
		}
		if got := countWarmHighlightPixels(tester.Image(), rect); got <= 0 {
			t.Fatalf("%s: expected >0 warm highlight pixels for query 量子 in %+v", name, rect)
		}

		app.sigQuery.Set("")
		settleFrames(tester, 400*time.Millisecond)
		rect, ok = tester.Find(targetLabel)
		if !ok {
			t.Fatalf("%s: element %q not found after clearing query", name, targetLabel)
		}
		if got := countWarmHighlightPixels(tester.Image(), rect); got != 0 {
			t.Fatalf("%s: expected 0 warm highlight pixels after clearing query, got %d in %+v", name, got, rect)
		}
	}

	checkView("mindmap card", "量子纠缠实验记录", func() {
		app.page = browse
		app.settings.GraphLayout = notebook.LayoutCards
		app.settings.SidebarCollapsed = true
		app.notify()
	})
	checkView("outline stream", "实验观察涵盖量子叠加与相干性变化", func() {
		app.page = browse
		app.settings.GraphLayout = notebook.LayoutOutline
		app.settings.SidebarCollapsed = true
		app.notify()
	})
	checkView("outline title", "量子纠缠实验记录", func() {
		app.page = browse
		app.settings.GraphLayout = notebook.LayoutOutline
		app.settings.SidebarCollapsed = true
		app.notify()
	})
	checkView("note reader", "实验观察涵盖量子叠加与相干性变化", func() {
		app.page = detail
		app.settings.SidebarCollapsed = true
		app.notify()
	})

	// Sidebar search result row highlights when sidebar is visible and query is active.
	app.page = browse
	app.settings.SidebarCollapsed = false
	app.sigQuery.Set("量子")
	app.notify()
	settleFrames(tester, 400*time.Millisecond)
	sbRect, ok := tester.Find("sidebar-scroll")
	if !ok {
		// Fall back to the matching sidebar row label inside the left 240px column.
		sbRect, ok = tester.Find("量子纠缠实验记录")
		if !ok {
			t.Fatalf("sidebar search result row not found (texts=%v)", tester.Texts())
		}
	}
	if sbRect.W > 260 {
		sbRect.W = 240
	}
	if got := countWarmHighlightPixels(tester.Image(), sbRect); got <= 0 {
		t.Fatalf("sidebar search result: expected >0 warm highlight pixels in %+v (query=%q hits=%v)", sbRect, app.query, app.searchNotes())
	}
	app.sigQuery.Set("")
	settleFrames(tester, 400*time.Millisecond)
	if got := countWarmHighlightPixels(tester.Image(), sbRect); got != 0 {
		t.Fatalf("sidebar search result: expected 0 warm highlight pixels after clearing query, got %d in %+v", got, sbRect)
	}
	app.sigQuery.Set("")
	settleFrames(tester, 400*time.Millisecond)
	assertReactiveClean(t, tester)
}

func TestTouchHitSlopAndMobileEditBackButton(t *testing.T) {
	app := &workspace{
		store:        notebook.NewStore(t.TempDir()),
		forceTouchUI: true,
	}
	book := notebook.Book{
		ID:    "touch-book",
		Title: "触控测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:    "n1",
			Title: "触控笔记",
			Body:  "初始正文",
		}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 400, 800)
	settleFrames(tester, 400*time.Millisecond)

	// 1. Mobile Back button exits clean edit immediately.
	app.startEditNote()
	app.notify()
	settleFrames(tester, 400*time.Millisecond)
	if !app.editing() {
		t.Fatal("expected editing mode active")
	}
	if err := tester.Click("返回"); err != nil {
		t.Fatalf("click mobile 返回 on clean edit: %v", err)
	}
	settleFrames(tester, 400*time.Millisecond)
	if app.editing() {
		t.Fatal("expected mobile 返回 to exit clean edit")
	}

	// 2. Mobile Back button raises discard guard on dirty edit.
	app.page = detail
	app.startEditNote()
	app.notify()
	settleFrames(tester, 400*time.Millisecond)
	app.sigDraftTitle.Set("未保存标题")
	settleFrames(tester, 200*time.Millisecond)
	if err := tester.Click("返回"); err != nil {
		t.Fatalf("click mobile 返回 on dirty edit: %v", err)
	}
	settleFrames(tester, 200*time.Millisecond)
	if !app.editing() || !tester.HasText("放弃修改") {
		t.Fatalf("expected discard guard on dirty mobile 返回, editing=%v texts=%v", app.editing(), tester.Texts())
	}
	app.confirmDiscardEdit()
	app.page = browse
	app.notify()
	settleFrames(tester, 500*time.Millisecond)

	// 3. HitSlop on mobileSettingsButton (34x34): clicking 4px below bottom edge hits.
	settingsRect, ok := tester.Find("设置")
	if !ok {
		t.Fatalf("mobile 设置 button not found, texts=%v", tester.Texts())
	}
	tester.ClickAt(ui.Point{X: settingsRect.X + settingsRect.W/2, Y: settingsRect.Y + settingsRect.H + 4})
	settleFrames(tester, 500*time.Millisecond)
	if !app.preferencesOpen {
		t.Fatalf("expected HitSlop click 4px below mobile 设置 (%+v) to open settings", settingsRect)
	}

	// 4. HitSlop on 关闭设置 (30x30): clicking 5px below bottom edge hits.
	closeSettings, ok := tester.Find("关闭设置")
	if !ok {
		t.Fatalf("关闭设置 button not found, texts=%v", tester.Texts())
	}
	tester.ClickAt(ui.Point{X: closeSettings.X + closeSettings.W/2, Y: closeSettings.Y + closeSettings.H + 5})
	settleFrames(tester, 500*time.Millisecond)
	if app.preferencesOpen {
		t.Fatalf("expected HitSlop click 5px below 关闭设置 (%+v) to close settings", closeSettings)
	}

	// 5. HitSlop on 关闭提示 (24x24): clicking 8px below bottom edge hits.
	app.showError(errors.New("测试错误"))
	app.notify()
	settleFrames(tester, 400*time.Millisecond)
	closeToast, ok := tester.Find("关闭提示")
	if !ok {
		t.Fatalf("关闭提示 button not found, texts=%v", tester.Texts())
	}
	tester.ClickAt(ui.Point{X: closeToast.X + closeToast.W/2, Y: closeToast.Y + closeToast.H + 8})
	settleFrames(tester, 400*time.Millisecond)
	if app.message != "" {
		t.Fatalf("expected HitSlop click 8px below 关闭提示 (%+v) to dismiss toast, got %q", closeToast, app.message)
	}
	assertReactiveClean(t, tester)
}

func TestDesktopFileDragHoverOverlay(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "drag-book",
		Title: "拖放测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "首页卡片"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	settleFrames(tester, 200*time.Millisecond)
	if tester.HasText("松开即可导入") {
		t.Fatal("expected drop overlay hidden initially")
	}

	tester.DragFiles(ui.Point{X: 400, Y: 400})
	settleFrames(tester, 250*time.Millisecond)
	if !tester.HasText("松开即可导入") {
		t.Fatalf("expected drop overlay visible on DragFiles, texts=%v", tester.Texts())
	}

	// Moving across the window must keep the overlay visible without flickering out.
	tester.DragFiles(ui.Point{X: 640, Y: 400})
	tester.Frame()
	if !tester.HasText("松开即可导入") {
		t.Fatal("expected drop overlay to stay visible while moving dragged files")
	}

	tester.DragFilesOut()
	settleFrames(tester, 400*time.Millisecond)
	if tester.HasText("松开即可导入") {
		t.Fatal("expected drop overlay hidden after DragFilesOut")
	}
	assertReactiveClean(t, tester)
}

func TestASCIIInputsDisableInputMethod(t *testing.T) {
	dir := t.TempDir()
	app := &workspace{store: notebook.NewStore(dir)}
	book := notebook.Book{
		ID:        "ime-book",
		Title:     "输入法测试",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "笔记一"}},
		Documents: []notebook.Document{{ID: "d1", Title: "sample.pdf"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.preferencesOpen = true

	tester := ui.NewTester(app.view, 1280, 800)
	settleFrames(tester, 400*time.Millisecond)

	// Scroll settings modal to reveal WebDAV inputs.
	for i := 0; i < 6; i++ {
		if _, ok := tester.Find("WebDAV 服务器地址"); ok {
			break
		}
		tester.Scroll(ui.Point{X: 640, Y: 400}, 0, 500)
		tester.Frame()
	}
	if err := tester.Click("WebDAV 服务器地址"); err != nil {
		t.Fatalf("click WebDAV 服务器地址: %v", err)
	}
	if active, noIME := tester.TextInputActive(); !active || !noIME {
		t.Fatalf("WebDAV URL input: active=%v noIME=%v, want true, true", active, noIME)
	}
	if err := tester.Click("WebDAV 用户名"); err != nil {
		t.Fatalf("click WebDAV 用户名: %v", err)
	}
	if active, noIME := tester.TextInputActive(); !active || !noIME {
		t.Fatalf("WebDAV User input: active=%v noIME=%v, want true, true", active, noIME)
	}

	// Sidebar search input must keep IME enabled for Chinese queries.
	app.preferencesOpen = false
	app.notify()
	settleFrames(tester, 400*time.Millisecond)
	if err := tester.Click("搜索笔记"); err != nil {
		t.Fatalf("click 搜索笔记: %v", err)
	}
	if active, noIME := tester.TextInputActive(); !active || noIME {
		t.Fatalf("搜索笔记 input: active=%v noIME=%v, want true, false", active, noIME)
	}

	// PDF page jump input disables IME.
	app.mode = pdfMode
	app.notify()
	settleFrames(tester, 400*time.Millisecond)
	if err := tester.Click("页码"); err != nil {
		t.Fatalf("click 页码: %v", err)
	}
	if active, noIME := tester.TextInputActive(); !active || !noIME {
		t.Fatalf("页码 input: active=%v noIME=%v, want true, true", active, noIME)
	}
	assertReactiveClean(t, tester)
}

func TestShellCommandPaletteTriggers(t *testing.T) {
	newTestBook := func() notebook.Book {
		return notebook.Book{
			ID:    "cmd-book",
			Title: "命令面板测试",
			Roots: []string{"n1"},
			Notes: []notebook.Note{{
				ID:    "n1",
				Title: "测试卡片",
				Body:  "测试内容",
			}},
		}
	}

	t.Run("desktop sidebar badge, live remap, click, editing guard, and collapsed toolbar", func(t *testing.T) {
		app := &workspace{store: notebook.NewStore(t.TempDir())}
		book := newTestBook()
		app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
		app.selected = "n1"

		tester := ui.NewTester(app.view, 1280, 800)
		settleFrames(tester, 400*time.Millisecond)

		defaultBadge := shortcutDisplayText(app.shortcutFor(scCommandPalette))
		if defaultBadge == "" || !tester.HasText(defaultBadge) {
			t.Fatalf("expected desktop sidebar to show shortcut badge %q, texts=%v", defaultBadge, tester.Texts())
		}
		if _, ok := tester.Find("命令面板"); !ok {
			t.Fatalf("expected sidebar 命令面板 trigger, texts=%v", tester.Texts())
		}

		// Remap scCommandPalette and verify the sidebar badge updates live.
		remapped := ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyP}
		if !app.setCustomShortcut(scCommandPalette, remapped) {
			t.Fatal("expected setCustomShortcut to succeed")
		}
		settleFrames(tester, 200*time.Millisecond)
		remappedBadge := shortcutDisplayText(remapped)
		if !tester.HasText(remappedBadge) {
			t.Fatalf("expected remapped shortcut badge %q in sidebar, texts=%v", remappedBadge, tester.Texts())
		}

		// Clicking the sidebar trigger opens the command palette.
		if err := tester.Click("命令面板"); err != nil {
			t.Fatalf("click sidebar 命令面板: %v", err)
		}
		settleFrames(tester, 300*time.Millisecond)
		if !app.commandPaletteOpen {
			t.Fatal("expected commandPaletteOpen after clicking sidebar 命令面板")
		}
		app.commandPaletteOpen = false
		app.notify()
		settleFrames(tester, 300*time.Millisecond)

		// While editing, the sidebar trigger is disabled and does not open the palette.
		app.page = detail
		app.startEditNote()
		app.notify()
		settleFrames(tester, 300*time.Millisecond)
		_ = tester.Click("命令面板")
		settleFrames(tester, 200*time.Millisecond)
		if app.commandPaletteOpen {
			t.Fatal("expected sidebar 命令面板 trigger to be disabled while editing")
		}
		app.confirmDiscardEdit()
		app.page = browse
		app.notify()
		settleFrames(tester, 400*time.Millisecond)

		// Collapse sidebar and verify workspaceToolbar renders the compact 命令面板 button beside 设置.
		next := app.settings
		next.SidebarCollapsed = true
		app.saveSettings(next)
		app.notify()
		settleFrames(tester, 400*time.Millisecond)

		cmdRect, ok := tester.Find("命令面板")
		if !ok {
			t.Fatalf("expected collapsed-sidebar toolbar 命令面板 button, texts=%v", tester.Texts())
		}
		settingsRect, ok := tester.Find("设置")
		if !ok {
			t.Fatalf("expected collapsed-sidebar toolbar 设置 button, texts=%v", tester.Texts())
		}
		if cmdRect.X >= settingsRect.X {
			t.Fatalf("expected toolbar 命令面板 (%+v) beside 设置 (%+v)", cmdRect, settingsRect)
		}
		if err := tester.Click("命令面板"); err != nil {
			t.Fatalf("click toolbar 命令面板: %v", err)
		}
		settleFrames(tester, 300*time.Millisecond)
		if !app.commandPaletteOpen {
			t.Fatal("expected commandPaletteOpen after clicking toolbar 命令面板")
		}
		app.commandPaletteOpen = false
		app.notify()
		settleFrames(tester, 300*time.Millisecond)

		// While editing with collapsed sidebar, toolbar trigger is disabled.
		app.page = detail
		app.startEditNote()
		app.notify()
		settleFrames(tester, 300*time.Millisecond)
		_ = tester.Click("命令面板")
		settleFrames(tester, 200*time.Millisecond)
		if app.commandPaletteOpen {
			t.Fatal("expected toolbar 命令面板 trigger to be disabled while editing")
		}
		app.confirmDiscardEdit()
		app.page = browse
		app.notify()
		settleFrames(tester, 400*time.Millisecond)

		assertReactiveClean(t, tester)
	})

	t.Run("touch wide sidebar omits shortcut badge and opens palette", func(t *testing.T) {
		app := &workspace{
			store:        notebook.NewStore(t.TempDir()),
			forceTouchUI: true,
		}
		book := newTestBook()
		app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
		app.selected = "n1"

		tester := ui.NewTester(app.view, 1280, 800)
		settleFrames(tester, 400*time.Millisecond)

		defaultBadge := shortcutDisplayText(app.shortcutFor(scCommandPalette))
		if defaultBadge != "" && tester.HasText(defaultBadge) {
			t.Fatalf("expected touchUI sidebar to hide shortcut badge %q, texts=%v", defaultBadge, tester.Texts())
		}
		if err := tester.Click("命令面板"); err != nil {
			t.Fatalf("click touch sidebar 命令面板: %v", err)
		}
		settleFrames(tester, 300*time.Millisecond)
		if !app.commandPaletteOpen {
			t.Fatal("expected commandPaletteOpen after tapping touch sidebar 命令面板")
		}
		assertReactiveClean(t, tester)
	})

	t.Run("narrow mobileHeader button and editing guard", func(t *testing.T) {
		app := &workspace{
			store:        notebook.NewStore(t.TempDir()),
			forceTouchUI: true,
		}
		book := newTestBook()
		app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
		app.selected = "n1"

		tester := ui.NewTester(app.view, 400, 800)
		settleFrames(tester, 400*time.Millisecond)

		cmdRect, ok := tester.Find("命令面板")
		if !ok {
			t.Fatalf("expected mobileHeader 命令面板 button, texts=%v", tester.Texts())
		}
		if cmdRect.W < 34 || cmdRect.H < 34 {
			t.Fatalf("expected mobileHeader 命令面板 at least 34x34, got %+v", cmdRect)
		}
		if err := tester.Click("命令面板"); err != nil {
			t.Fatalf("click mobileHeader 命令面板: %v", err)
		}
		settleFrames(tester, 300*time.Millisecond)
		if !app.commandPaletteOpen {
			t.Fatal("expected commandPaletteOpen after tapping mobileHeader 命令面板")
		}
		app.commandPaletteOpen = false
		app.notify()
		settleFrames(tester, 300*time.Millisecond)

		// Disabled while editing on narrow screen.
		app.page = detail
		app.startEditNote()
		app.notify()
		settleFrames(tester, 300*time.Millisecond)
		_ = tester.Click("命令面板")
		settleFrames(tester, 200*time.Millisecond)
		if app.commandPaletteOpen {
			t.Fatal("expected mobileHeader 命令面板 trigger to be disabled while editing")
		}
		app.confirmDiscardEdit()
		app.page = browse
		app.notify()
		settleFrames(tester, 400*time.Millisecond)
		assertReactiveClean(t, tester)
	})

	t.Run("empty library state mobileHeader opens palette", func(t *testing.T) {
		app := &workspace{store: notebook.NewStore(t.TempDir())}
		app.setLibrary(notebook.Library{}, "")

		tester := ui.NewTester(app.view, 400, 800)
		settleFrames(tester, 400*time.Millisecond)

		if err := tester.Click("命令面板"); err != nil {
			t.Fatalf("click empty-state mobileHeader 命令面板: %v", err)
		}
		settleFrames(tester, 300*time.Millisecond)
		if !app.commandPaletteOpen {
			t.Fatal("expected commandPaletteOpen on empty library state")
		}
		assertReactiveClean(t, tester)
	})
}

func TestTouchSettingsExposesCollapsedShortcuts(t *testing.T) {
	app := &workspace{
		store:        notebook.NewStore(t.TempDir()),
		forceTouchUI: true,
	}
	book := notebook.Book{
		ID:    "touch-settings-book",
		Title: "平板设置测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "卡片一"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.preferencesOpen = true

	tester := ui.NewTester(app.view, 1024, 800)
	settleFrames(tester, 400*time.Millisecond)

	if !tester.HasText("触控笔与平板") {
		t.Fatalf("expected 触控笔与平板 group in touch Settings, texts=%v", tester.Texts())
	}
	if !tester.HasText("滚轮手势与键盘快捷键") {
		t.Fatalf("expected 滚轮手势与键盘快捷键 group in touch Settings, texts=%v", tester.Texts())
	}
	// Collapsed by default: inner rows are not visible yet.
	if tester.HasText("横向移动画布 / 窗口") {
		t.Fatalf("expected shortcutSettings to be collapsed by default on touchUI, texts=%v", tester.Texts())
	}

	// Expanding reveals shortcut rows and reset controls.
	if err := tester.Click("展开或折叠快捷键设置"); err != nil {
		t.Fatalf("click shortcuts toggle: %v", err)
	}
	settleFrames(tester, 400*time.Millisecond)
	if !tester.HasText("横向移动画布 / 窗口") || !tester.HasText("恢复默认") {
		t.Fatalf("expected expanded shortcut rows and reset control, texts=%v", tester.Texts())
	}
	assertReactiveClean(t, tester)
}
