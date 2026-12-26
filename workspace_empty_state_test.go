package main

import (
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func TestEmptyStateFormatHintsAndSettingsSyncLink(t *testing.T) {
	const (
		formatHint    = "支持格式：.marginpkg · .marginnotes · .pdf"
		settingsLink  = "已有备份或 WebDAV？前往设置恢复与同步"
		desktopCopy   = "导入 MarginNote 笔记包或 PDF 文档，桌面端可直接拖入"
		touchCopy     = "从设备选择 MarginNote 笔记包或 PDF 文档开始阅读"
		primaryButton = "导入笔记或 PDF"
	)

	assertReactiveClean := func(t *testing.T, tester *ui.Tester) {
		t.Helper()
		if u := tester.Untracked(); len(u) > 0 {
			t.Fatalf("unexpected untracked reads: %v", u)
		}
		if ow := tester.OwnedWrites(); len(ow) > 0 {
			t.Fatalf("unexpected owned writes: %v", ow)
		}
		if se := tester.StaticEffects(); len(se) > 0 {
			t.Fatalf("unexpected static effects: %v", se)
		}
	}

	t.Run("desktop", func(t *testing.T) {
		app := &workspace{store: notebook.NewStore(t.TempDir())}
		tester := ui.NewTester(app.view, 1280, 620)
		tester.Frame()

		if !tester.HasText(desktopCopy) {
			t.Fatalf("expected desktop drag-and-drop copy %q; texts=%v", desktopCopy, tester.Texts())
		}
		if tester.HasText(touchCopy) {
			t.Fatalf("desktop empty state must not show touch copy %q", touchCopy)
		}
		for _, want := range []string{formatHint, primaryButton, settingsLink} {
			if !tester.HasText(want) {
				t.Fatalf("expected %q on desktop empty state; texts=%v", want, tester.Texts())
			}
		}

		if err := tester.Click(settingsLink); err != nil {
			t.Fatalf("click settings sync link on desktop: %v", err)
		}
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		tester.Frame()

		if !app.preferencesOpen {
			t.Fatal("expected Settings modal to open after clicking sync link")
		}
		if app.settingsScroll == nil || app.settingsScroll.Y() <= 0 {
			var y float32
			if app.settingsScroll != nil {
				y = app.settingsScroll.Y()
			}
			t.Fatalf("expected Settings scroll Y > 0 after openPreferencesAtStorage, got %.1f", y)
		}
		storageRect, okStorage := tester.Find("存储与数据")
		webdavRect, okWebDAV := tester.Find("云端同步（WebDAV）")
		if !okStorage || !okWebDAV {
			t.Fatalf("expected 存储与数据 and 云端同步（WebDAV） visible (storage=%v webdav=%v)", okStorage, okWebDAV)
		}
		if webdavRect.Y <= storageRect.Y {
			t.Fatalf("expected 云端同步（WebDAV） below 存储与数据, got storage=%+v webdav=%+v", storageRect, webdavRect)
		}
		if storageRect.Y < 0 || storageRect.Y+storageRect.H > 620 || webdavRect.Y < 0 || webdavRect.Y >= 620 {
			t.Fatalf("expected 存储与数据 and 云端同步（WebDAV） inside viewport, got storage=%+v webdav=%+v", storageRect, webdavRect)
		}

		// Close and reopen via normal openPreferences(): should reset to top, not jump to storage.
		app.preferencesOpen = false
		app.notify()
		tester.Frame()
		app.openPreferences()
		tester.Frame()
		tester.Advance(400 * time.Millisecond)
		tester.Frame()
		if app.settingsScroll.Y() != 0 {
			t.Fatalf("expected normal openPreferences to scroll to top (Y=0), got %.1f", app.settingsScroll.Y())
		}

		assertReactiveClean(t, tester)
	})

	runTouchViewport := func(t *testing.T, width, height float32, expectScroll bool) {
		t.Helper()
		app := &workspace{
			store:        notebook.NewStore(t.TempDir()),
			forceTouchUI: true,
		}
		tester := ui.NewTester(app.view, width, height)
		tester.Frame()

		if !tester.HasText(touchCopy) {
			t.Fatalf("expected touch copy %q; texts=%v", touchCopy, tester.Texts())
		}
		if tester.HasText("桌面端") || tester.HasText("拖入") {
			t.Fatalf("touch empty state must not mention desktop drag-and-drop; texts=%v", tester.Texts())
		}
		for _, want := range []string{formatHint, primaryButton, settingsLink} {
			if !tester.HasText(want) {
				t.Fatalf("expected %q on touch empty state; texts=%v", want, tester.Texts())
			}
		}

		linkRect, ok := tester.Find(settingsLink)
		if !ok {
			t.Fatalf("expected to find %q button rect", settingsLink)
		}
		if expectScroll {
			beforeRect := linkRect
			scrolled := false
			scrollPt := ui.Point{X: width / 2, Y: height / 2}
			for i := 0; i < 6 && (linkRect.Y < 55 || linkRect.Y+linkRect.H > height); i++ {
				tester.Scroll(scrollPt, 0, 120)
				tester.Frame()
				scrolled = true
				linkRect, ok = tester.Find(settingsLink)
				if !ok {
					t.Fatalf("lost %q after scrolling", settingsLink)
				}
			}
			if !scrolled {
				t.Fatalf("expected %.0fx%.0f viewport to exercise ScrollView (before=%+v)", width, height, beforeRect)
			}
			if linkRect.Y >= beforeRect.Y {
				t.Fatalf("expected empty-state ScrollView to scroll link upward into view (before=%+v after=%+v height=%.1f)", beforeRect, linkRect, height)
			}
		}

		if linkRect.H < 36 {
			t.Fatalf("expected touch settings link height >= 36px, got %.1f (rect=%+v)", linkRect.H, linkRect)
		}
		if linkRect.X < 0 || linkRect.X+linkRect.W > width {
			t.Fatalf("expected touch settings link horizontally inside %.0fpx viewport, got rect=%+v", width, linkRect)
		}
		if linkRect.Y < 55 || linkRect.Y+linkRect.H > height {
			t.Fatalf("expected touch settings link fully visible inside [55, %.0f] viewport, got rect=%+v", height, linkRect)
		}

		if err := tester.Click(settingsLink); err != nil {
			t.Fatalf("click settings sync link at %.0fx%.0f: %v", width, height, err)
		}
		tester.Frame()
		settleMobileOverlay(tester)
		tester.Frame()

		if !app.preferencesOpen {
			t.Fatalf("expected Settings sheet to open after clicking sync link at %.0fx%.0f", width, height)
		}
		if app.settingsScroll == nil || app.settingsScroll.Y() <= 0 {
			var y float32
			if app.settingsScroll != nil {
				y = app.settingsScroll.Y()
			}
			t.Fatalf("expected mobile Settings sheet scroll Y > 0 after openPreferencesAtStorage, got %.1f", y)
		}
		storageRect, okStorage := tester.Find("存储与数据")
		if !okStorage {
			t.Fatalf("expected 存储与数据 visible on mobile sheet at %.0fx%.0f", width, height)
		}
		if storageRect.Y < 0 || storageRect.Y+storageRect.H > height {
			t.Fatalf("expected 存储与数据 inside %.0fpx mobile viewport, got storage=%+v", height, storageRect)
		}
		webdavRect, okWebDAV := tester.Find("云端同步（WebDAV）")
		if !okWebDAV {
			t.Fatalf("expected 云端同步（WebDAV） present on mobile sheet at %.0fx%.0f", width, height)
		}
		if webdavRect.Y <= storageRect.Y {
			t.Fatalf("expected 云端同步（WebDAV） below 存储与数据 on mobile, got storage=%+v webdav=%+v", storageRect, webdavRect)
		}
		if height >= 600 && (webdavRect.Y < 0 || webdavRect.Y >= height) {
			t.Fatalf("expected 云端同步（WebDAV） inside %.0fpx mobile viewport, got webdav=%+v", height, webdavRect)
		}

		assertReactiveClean(t, tester)
	}

	t.Run("touch_mobile_portrait_390x844", func(t *testing.T) {
		runTouchViewport(t, 390, 844, false)
	})

	t.Run("touch_short_landscape_568x320", func(t *testing.T) {
		runTouchViewport(t, 568, 320, true)
	})

	t.Run("touch_short_landscape_640x360", func(t *testing.T) {
		runTouchViewport(t, 640, 360, false)
	})
}
