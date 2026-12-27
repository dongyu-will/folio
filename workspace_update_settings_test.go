package main

import (
	"context"
	"errors"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSettingsAboutGitHubAndUpdateFlows(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "about-book",
		Title: "关于测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "节点一", Body: "内容"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	scrollSettingsToBottom := func() {
		// Settings card is centered inside the wide document pane (right of 240px sidebar).
		// Scroll down generously so the bottom "关于 Folio" group is always inside the viewport.
		tester.Scroll(ui.Point{X: 760, Y: 400}, 0, 1200)
		tester.Frame()
	}

	waitUpdate := func(want updatePhase) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if app.updateSnapshot().phase == want {
				tester.Frame()
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for update phase %d (got %+v)", want, app.updateSnapshot())
	}

	// 1. Open Settings and verify "关于 Folio" group, current version, and buttons.
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("open settings: %v", err)
	}
	scrollSettingsToBottom()
	wantVer := "v" + currentAppVersion()
	for _, want := range []string{"关于 Folio", "版本与更新", wantVer, "检查更新", "开源仓库", "github.com/dongyu-will/folio", "打开 GitHub"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in Settings About section; texts=%v", want, tester.Texts())
		}
	}

	// 2. Click "打开 GitHub" and verify OpenURL("https://github.com/dongyu-will/folio").
	if err := tester.Click("打开 GitHub"); err != nil {
		t.Fatalf("click 打开 GitHub: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), folioRepoURL) {
		t.Fatalf("expected OpenURL(%q), got %v", folioRepoURL, tester.OpenedURLs())
	}

	// Verify OpenURL failure sets a friendly Chinese error status message.
	tester.FailOpenURL(errors.New("no browser"))
	if err := tester.Click("打开 GitHub"); err != nil {
		t.Fatalf("click 打开 GitHub (fail case): %v", err)
	}
	tester.Frame()
	if !app.messageError || !strings.Contains(app.message, "无法打开外部链接") {
		t.Fatalf("expected friendly URL open failure status, got err=%v msg=%q", app.messageError, app.message)
	}
	tester.FailOpenURL(nil)

	// 3. Up-to-date check (also verifying in-flight "正在检查更新…" state & duplicate click guard).
	releaseCheck := make(chan struct{})
	checkCalls := 0
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		<-releaseCheck
		return nil, nil
	}
	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 (up-to-date): %v", err)
	}
	if !tester.HasText("正在检查更新…") {
		t.Fatalf("expected in-flight checking state, texts=%v", tester.Texts())
	}
	// Disabled button should not re-trigger another concurrent check.
	app.checkForUpdates()
	close(releaseCheck)
	waitUpdate(updateUpToDate)
	if checkCalls != 1 {
		t.Fatalf("expected exactly 1 check invocation while in flight, got %d", checkCalls)
	}
	if !tester.HasText("已是最新版本") {
		t.Fatalf("expected 已是最新版本, texts=%v", tester.Texts())
	}

	// 4. No published release yet (errNoPublishedRelease).
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return nil, errNoPublishedRelease
	}
	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 (no release): %v", err)
	}
	waitUpdate(updateNoRelease)
	if !tester.HasText("暂未发现可用更新") {
		t.Fatalf("expected 暂未发现可用更新, texts=%v", tester.Texts())
	}

	// 5. Update available with release URL only (showing version, sanitized notes, 前往发布页 + 重新检查).
	relURL := "https://github.com/dongyu-will/folio/releases/tag/v0.3.0"
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return &updateInfo{
			Version:    "0.3.0",
			Notes:      "## 更新亮点\n- **新增**应用内[更新检查](https://github.com/dongyu-will/folio)\n- 优化手写流畅度",
			ReleaseURL: relURL,
		}, nil
	}
	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 (available release-only): %v", err)
	}
	waitUpdate(updateAvailable)
	scrollSettingsToBottom()
	for _, want := range []string{"发现新版本 v0.3.0", "• 新增应用内更新检查", "前往发布页", "重新检查"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in release-only update UI; texts=%v", want, tester.Texts())
		}
	}
	if err := tester.Click("前往发布页"); err != nil {
		t.Fatalf("click 前往发布页: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), relURL) {
		t.Fatalf("expected OpenURL(%q), got %v", relURL, tester.OpenedURLs())
	}

	// 6. Direct macOS mygo.Updater flow: available -> downloading progress -> relaunch required -> 立即重启.
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return &updateInfo{
			Version:    "0.4.0",
			Notes:      "支持增量签名更新",
			ReleaseURL: folioReleasesURL,
			UsingMyGo:  true,
		}, nil
	}
	if err := tester.Click("重新检查"); err != nil {
		t.Fatalf("click 重新检查 (UsingMyGo): %v", err)
	}
	waitUpdate(updateAvailable)
	scrollSettingsToBottom()
	if !tester.HasText("发现新版本 v0.4.0") || !tester.HasText("下载更新") {
		t.Fatalf("expected macOS direct install UI, texts=%v", tester.Texts())
	}

	progressGate := make(chan struct{})
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		progress(50, 100)
		<-progressGate
		return updateInstallResult{RelaunchRequired: true}, nil
	}
	relaunchCount := 0
	app.relaunchFn = func() { relaunchCount++ }
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := app.updateSnapshot(); st.phase == updateDownloading && st.downloaded == 50 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	tester.Frame()
	if !tester.HasText("正在下载更新… 50%") || !tester.HasText("下载中…") {
		t.Fatalf("expected 50%% download progress UI, texts=%v", tester.Texts())
	}
	close(progressGate)
	waitUpdate(updateRelaunchRequired)
	scrollSettingsToBottom()
	if !tester.HasText("更新已就绪，重启后生效") || !tester.HasText("立即重启") {
		t.Fatalf("expected relaunch UI, texts=%v", tester.Texts())
	}
	if err := tester.Click("立即重启"); err != nil {
		t.Fatalf("click 立即重启: %v", err)
	}
	if relaunchCount != 1 {
		t.Fatalf("expected relaunchFn called once, got %d", relaunchCount)
	}

	// 7. Android permission-required & installer-launched UI states.
	app.updateMu.Lock()
	app.update = updateUIState{
		phase: updateAvailable,
		info:  &updateInfo{Version: "0.4.0", ReleaseURL: folioReleasesURL, UsingMyGo: true},
	}
	app.updateMu.Unlock()
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{PermissionRequired: true}, nil
	}
	app.notify()
	tester.Frame()
	scrollSettingsToBottom()
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新 (permission flow): %v", err)
	}
	waitUpdate(updatePermissionRequired)
	scrollSettingsToBottom()
	if !tester.HasText("请在系统设置中允许 Folio 安装未知来源应用，授权后返回将自动继续安装（也可手动点击「立即安装」）") || !tester.HasText("立即安装") {
		t.Fatalf("expected Android permission guidance UI, texts=%v", tester.Texts())
	}
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{}, nil
	}
	if err := tester.Click("立即安装"); err != nil {
		t.Fatalf("click 立即安装: %v", err)
	}
	waitUpdate(updateInstallerLaunched)
	scrollSettingsToBottom()
	if !tester.HasText("已打开系统安装器，请按提示完成更新") {
		t.Fatalf("expected installer launched text, texts=%v", tester.Texts())
	}

	// 8. Error state during update check.
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return nil, errors.New("检查更新失败：网络连接中断")
	}
	if err := tester.Click("重新检查"); err != nil {
		t.Fatalf("click 重新检查 (error state): %v", err)
	}
	waitUpdate(updateError)
	scrollSettingsToBottom()
	if !tester.HasText("检查更新失败：网络连接中断") || !tester.HasText("检查更新") {
		t.Fatalf("expected error state and 检查更新 retry button, texts=%v", tester.Texts())
	}
}

func TestSettingsAboutCompactAndHelpers(t *testing.T) {
	if got := formatUpdateProgress(0, 0); got != "正在下载更新…" {
		t.Fatalf("unexpected zero progress: %q", got)
	}
	if got := formatUpdateProgress(512, 0); got != "正在下载更新… 512 B" {
		t.Fatalf("unexpected byte progress: %q", got)
	}
	if got := formatUpdateProgress(128<<10, 0); got != "正在下载更新… 128 KB" {
		t.Fatalf("unexpected KB progress: %q", got)
	}
	if got := formatUpdateProgress(3*(1<<20)+512*(1<<10), 0); got != "正在下载更新… 3.5 MB" {
		t.Fatalf("unexpected MB progress: %q", got)
	}
	if got := formatUpdateProgress(120, 100); got != "正在下载更新… 100% · 100 B / 100 B" {
		t.Fatalf("unexpected clamped percent progress: %q", got)
	}
	if got := formatUpdateProgress(12<<20, 24<<20); got != "正在下载更新… 50% · 12.0 MB / 24.0 MB" {
		t.Fatalf("unexpected MB percent progress: %q", got)
	}

	notes := formatReleaseNotesPreview("## v0.3.0\n---\n- **第一项** `说明`\n- [第二项](https://example.com)\n- 第三项\n- 第四项\n- 第五项不应出现")
	if !strings.Contains(notes, "• 第一项 说明") || !strings.Contains(notes, "• 第二项") || strings.Contains(notes, "第五项") || !strings.HasSuffix(notes, "…") {
		t.Fatalf("unexpected formatted release notes: %q", notes)
	}
	tableNotes := formatReleaseNotesPreview("### 下载安装\n\n| 平台 | 下载 | 说明 |\n| --- | --- | --- |\n| **macOS** | [folio-0.3.1-arm64.dmg](https://example.com/folio.dmg) | 拖拽到 Applications |\n\n- 修复若干已知问题\n- 优化性能")
	if strings.Contains(tableNotes, "|") || !strings.Contains(tableNotes, "下载安装") || !strings.Contains(tableNotes, "• 修复若干已知问题") || !strings.Contains(tableNotes, "• 优化性能") {
		t.Fatalf("unexpected formatted release notes with table: %q", tableNotes)
	}

	// Verify compact Settings modal layout (< 540px card width) renders and handles clicks cleanly.
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.openPreferences()
	tester := ui.NewTester(app.view, 480, 800)
	tester.Frame()
	settleMobileOverlay(tester)
	tester.Scroll(ui.Point{X: 240, Y: 400}, 0, 2000)
	tester.Frame()
	if !tester.HasText("关于 Folio") || !tester.HasText("打开 GitHub") {
		t.Fatalf("compact settings missing About section; texts=%v", tester.Texts())
	}
	if err := tester.Click("打开 GitHub"); err != nil {
		t.Fatalf("compact settings click 打开 GitHub: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), folioRepoURL) {
		t.Fatalf("compact settings did not open repo URL: %v", tester.OpenedURLs())
	}
}

func TestAppearanceThemeAndRootBackgroundMatchesShell(t *testing.T) {
	if got := windowBackgroundForAppearance("light"); got != "#f5f5f7" {
		t.Fatalf("light background = %q, want #f5f5f7", got)
	}
	if got := windowBackgroundForAppearance("dark"); got != "#0e0f12" {
		t.Fatalf("dark background = %q, want #0e0f12", got)
	}
	if got := windowBackgroundForAppearance(""); got != "light-dark(#f5f5f7, #0e0f12)" {
		t.Fatalf("system background = %q, want light-dark(#f5f5f7, #0e0f12)", got)
	}
	if got := themeSourceForAppearance("light"); got != mygo.ThemeLight {
		t.Fatalf("light source = %q, want %q", got, mygo.ThemeLight)
	}
	if got := themeSourceForAppearance("dark"); got != mygo.ThemeDark {
		t.Fatalf("dark source = %q, want %q", got, mygo.ThemeDark)
	}
	if got := themeSourceForAppearance(""); got != mygo.ThemeSystem {
		t.Fatalf("system source = %q, want %q", got, mygo.ThemeSystem)
	}

	app := &workspace{store: notebook.NewStore(t.TempDir())}
	tester := ui.NewTester(app.view, 400, 800)
	// Safe-area insets expose the root element's background along top and bottom bars.
	tester.SetInsets(40, 0, 28, 0)

	wantRGBA := func(c style.Color) color.RGBA {
		return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A}
	}

	// System appearance (light in default tester) must still match light.shell, not #ffffff.
	app.settings.Appearance = ""
	app.notify()
	tester.Frame()
	if got := tester.Image().RGBAAt(16, 12); got != wantRGBA(light.shell) {
		t.Fatalf("system top safe-area pixel = %v, want light.shell %v", got, wantRGBA(light.shell))
	}

	// Explicit light mode.
	app.settings.Appearance = "light"
	app.notify()
	tester.Frame()
	img := tester.Image()
	if got := img.RGBAAt(16, 12); got != wantRGBA(light.shell) {
		t.Fatalf("light top safe-area pixel = %v, want %v", got, wantRGBA(light.shell))
	}
	if got := img.RGBAAt(16, 788); got != wantRGBA(light.shell) {
		t.Fatalf("light bottom safe-area pixel = %v, want %v", got, wantRGBA(light.shell))
	}

	// Explicit dark mode.
	app.settings.Appearance = "dark"
	app.notify()
	tester.Frame()
	img = tester.Image()
	if got := img.RGBAAt(16, 12); got != wantRGBA(dark.shell) {
		t.Fatalf("dark top safe-area pixel = %v, want %v", got, wantRGBA(dark.shell))
	}
	if got := img.RGBAAt(16, 788); got != wantRGBA(dark.shell) {
		t.Fatalf("dark bottom safe-area pixel = %v, want %v", got, wantRGBA(dark.shell))
	}
}

func TestAndroidFrameReadySignaledOncePerLaunchAndResume(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	readyCount := 0
	app.androidFrameReadyFn = func() { readyCount++ }
	app.androidFramePending.Store(true)

	tester := ui.NewTester(app.view, 400, 800)
	tester.Frame()
	tester.Frame()
	tester.Frame()
	if readyCount != 1 {
		t.Fatalf("cold-start frameReady count = %d, want 1", readyCount)
	}

	app.onAndroidSurfaceResumed(nil)
	tester.Frame()
	tester.Frame()
	if readyCount != 2 {
		t.Fatalf("post-resume frameReady count = %d, want 2", readyCount)
	}
}

func TestAutoCheckUpdatesThrottleSilentAndBanner(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "auto-update-book",
		Title: "自动更新测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "节点一", Body: "内容"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	// Verify sidebar displays dynamic currentAppVersion() and has no update dot/banner initially.
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	wantSidebarVer := "v" + currentAppVersion()
	if !tester.HasText(wantSidebarVer) {
		t.Fatalf("expected sidebar version %q, texts=%v", wantSidebarVer, tester.Texts())
	}
	if _, ok := tester.Find("有可用更新"); ok {
		t.Fatal("did not expect update badge dot before any update is found")
	}

	// 1. Offline skips network check without touching LastUpdateCheckUnix.
	checkCalls := 0
	app.isOnlineFn = func() bool { return false }
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, nil
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 0 || app.settings.LastUpdateCheckUnix != 0 {
		t.Fatalf("offline check should skip cleanly: calls=%d lastCheck=%d", checkCalls, app.settings.LastUpdateCheckUnix)
	}

	// 2. Network error stays completely silent (no updateError phase, no banner, no timestamp bump).
	app.isOnlineFn = func() bool { return true }
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, errors.New("dial tcp: network unreachable")
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 1 {
		t.Fatalf("expected 1 check attempt, got %d", checkCalls)
	}
	if st := app.updateSnapshot(); st.phase != updateIdle || st.errText != "" {
		t.Fatalf("startup network error must stay silent, got %+v", st)
	}
	if app.settings.LastUpdateCheckUnix != 0 {
		t.Fatalf("failed startup check must not advance LastUpdateCheckUnix, got %d", app.settings.LastUpdateCheckUnix)
	}
	tester.Frame()
	if tester.HasText("network unreachable") || tester.HasText("检查更新失败") {
		t.Fatalf("startup network error leaked into UI: texts=%v", tester.Texts())
	}

	// 3. Up-to-date check persists LastUpdateCheckUnix and activates 12h throttle.
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, nil
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 2 {
		t.Fatalf("expected 2 total check calls, got %d", checkCalls)
	}
	if app.settings.LastUpdateCheckUnix <= 0 {
		t.Fatal("expected LastUpdateCheckUnix persisted in workspace settings")
	}
	if saved, err := app.store.ReadSettings(); err != nil || saved.LastUpdateCheckUnix != app.settings.LastUpdateCheckUnix {
		t.Fatalf("expected LastUpdateCheckUnix persisted to disk: saved=%+v err=%v", saved, err)
	}

	// Within 12h throttle -> skip!
	app.maybeAutoCheckUpdates()
	app.settings.LastUpdateCheckUnix = time.Now().Add(-11 * time.Hour).Unix()
	app.maybeAutoCheckUpdates()
	if checkCalls != 2 {
		t.Fatalf("expected checks within 12h throttle to be skipped, got %d calls", checkCalls)
	}

	// 4. Stale (>12h) check with errNoPublishedRelease persists timestamp & stays silent.
	app.settings.LastUpdateCheckUnix = time.Now().Add(-13 * time.Hour).Unix()
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, errNoPublishedRelease
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 3 {
		t.Fatalf("expected stale check to run (calls=%d)", checkCalls)
	}
	if time.Since(time.Unix(app.settings.LastUpdateCheckUnix, 0)) > time.Minute {
		t.Fatalf("expected errNoPublishedRelease to refresh LastUpdateCheckUnix, got %d", app.settings.LastUpdateCheckUnix)
	}
	if st := app.updateSnapshot(); st.phase != updateIdle {
		t.Fatalf("expected silent idle state for errNoPublishedRelease on startup, got %+v", st)
	}

	// 5. Stale check finds a newer version -> surfaces banner + badge dot (resetting dismissal).
	app.settings.LastUpdateCheckUnix = time.Now().Add(-13 * time.Hour).Unix()
	app.updateBannerDismissed = true
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return &updateInfo{
			Version:    "0.9.0",
			Notes:      "新增自动更新提示",
			ReleaseURL: folioReleasesURL,
			UsingMyGo:  true,
		}, nil
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 4 {
		t.Fatalf("expected stale check to run (calls=%d)", checkCalls)
	}
	if st := app.updateSnapshot(); st.phase != updateAvailable || st.info == nil || st.info.Version != "0.9.0" {
		t.Fatalf("expected updateAvailable v0.9.0, got %+v", st)
	}
	if app.updateBannerDismissed {
		t.Fatal("expected newly discovered update to clear updateBannerDismissed")
	}

	// Desktop UI shows banner + sidebar badge dot.
	tester.Frame()
	for _, want := range []string{"发现新版本 v0.9.0", "查看更新", "稍后"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in desktop update banner; texts=%v", want, tester.Texts())
		}
	}
	if _, ok := tester.Find("有可用更新"); !ok {
		t.Fatal("expected Settings badge dot in desktop sidebar when updateAvailable")
	}

	// Clicking "查看更新" opens Settings and hides the top banner while Settings is open.
	if err := tester.Click("查看更新"); err != nil {
		t.Fatalf("click 查看更新: %v", err)
	}
	if !app.preferencesOpen {
		t.Fatal("expected 查看更新 to open Settings")
	}
	if tester.HasText("稍后") {
		t.Fatal("expected update banner hidden while Settings is open")
	}
	tester.Key(0, ui.KeyEscape)
	if app.preferencesOpen || !tester.HasText("发现新版本 v0.9.0") {
		t.Fatalf("expected banner visible again after closing Settings: prefs=%v", app.preferencesOpen)
	}

	// Clicking "稍后" dismisses banner cleanly while keeping the Settings badge dot.
	if err := tester.Click("稍后"); err != nil {
		t.Fatalf("click 稍后: %v", err)
	}
	if !app.updateBannerDismissed {
		t.Fatal("expected 稍后 to set updateBannerDismissed=true")
	}
	if tester.HasText("发现新版本 v0.9.0") {
		t.Fatal("expected banner hidden after clicking 稍后")
	}
	if _, ok := tester.Find("有可用更新"); !ok {
		t.Fatal("expected Settings badge dot to remain visible after dismissing banner")
	}

	// Narrow mobile layout also renders mobile header badge dot and compact banner cleanly.
	app.updateMu.Lock()
	app.updateBannerDismissed = false
	app.updateMu.Unlock()
	app.forceTouchUI = true
	mobile := ui.NewTester(app.view, 400, 800)
	mobile.Frame()
	if !mobile.HasText("发现新版本 v0.9.0") || !mobile.HasText("查看更新") || !mobile.HasText("稍后") {
		t.Fatalf("expected compact update banner on mobile; texts=%v", mobile.Texts())
	}
	if _, ok := mobile.Find("有可用更新"); !ok {
		t.Fatal("expected Settings badge dot in mobile header")
	}
}

func TestAutoCheckUpdatesPendingAndroidAPKOneTapInstall(t *testing.T) {
	// Even when offline and checked seconds ago, a verified pending Android APK surfaces immediately.
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.settings.LastUpdateCheckUnix = time.Now().Unix()
	app.isOnlineFn = func() bool { return false }
	remoteChecks := 0
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		remoteChecks++
		return nil, nil
	}
	app.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
		return &updateInfo{
			Version:     "0.9.1",
			PendingPath: "/cache/updates/folio-0.9.1-arm64.apk",
			ReleaseURL:  folioReleasesURL,
		}, true
	}

	app.maybeAutoCheckUpdates()
	if remoteChecks != 0 {
		t.Fatalf("pending Android APK should bypass network check, got %d remote calls", remoteChecks)
	}
	if st := app.updateSnapshot(); st.phase != updateAvailable || st.info == nil || st.info.PendingPath == "" {
		t.Fatalf("expected ready pending APK state, got %+v", st)
	}

	installCalled := make(chan string, 1)
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		installCalled <- info.PendingPath
		return updateInstallResult{}, nil
	}
	tester := ui.NewTester(app.view, 400, 800)
	tester.Frame()
	if !tester.HasText("新版本 v0.9.1 安装包已就绪") || !tester.HasText("立即安装") {
		t.Fatalf("expected 1-tap pending APK banner; texts=%v", tester.Texts())
	}
	if err := tester.Click("立即安装"); err != nil {
		t.Fatalf("click 立即安装: %v", err)
	}
	select {
	case gotPath := <-installCalled:
		if gotPath != "/cache/updates/folio-0.9.1-arm64.apk" {
			t.Fatalf("installUpdateFn received path %q, want pending APK path", gotPath)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 1-tap pending APK install invocation")
	}

	// When Unknown Sources permission is still missing, pending APK surfaces permission guidance.
	permApp := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	permApp.isOnlineFn = func() bool { return false }
	permApp.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
		return &updateInfo{
			Version:     "0.9.1",
			PendingPath: "/cache/updates/folio-0.9.1-arm64.apk",
			ReleaseURL:  folioReleasesURL,
		}, false
	}
	permApp.maybeAutoCheckUpdates()
	if st := permApp.updateSnapshot(); st.phase != updatePermissionRequired {
		t.Fatalf("expected updatePermissionRequired when canInstallNow=false, got %+v", st)
	}
	if !permApp.hasUpdateBadge() {
		t.Fatal("expected badge dot when pending APK awaits install permission")
	}

	// Online and unthrottled: remote check continues past a pending APK.
	for _, tc := range []struct {
		name           string
		canInstallNow  bool
		remoteInfo     *updateInfo
		remoteErr      error
		wantReplaced   bool
		wantVersion    string
		wantPhase      updatePhase
		wantRecordTime bool
	}{
		{
			name:          "newer-release-replaces-ready-pending-apk",
			canInstallNow: true,
			remoteInfo: &updateInfo{
				Version:    "0.9.2",
				ReleaseURL: folioReleasesURL,
			},
			wantReplaced:   true,
			wantVersion:    "0.9.2",
			wantPhase:      updateAvailable,
			wantRecordTime: true,
		},
		{
			name:          "newer-release-replaces-permission-pending-apk",
			canInstallNow: false,
			remoteInfo: &updateInfo{
				Version:    "0.9.2",
				ReleaseURL: folioReleasesURL,
			},
			wantReplaced:   true,
			wantVersion:    "0.9.2",
			wantPhase:      updateAvailable,
			wantRecordTime: true,
		},
		{
			name:          "same-version-preserves-pending-apk",
			canInstallNow: true,
			remoteInfo: &updateInfo{
				Version:    "0.9.1",
				ReleaseURL: folioReleasesURL,
			},
			wantReplaced:   false,
			wantVersion:    "0.9.1",
			wantPhase:      updateAvailable,
			wantRecordTime: true,
		},
		{
			name:          "older-version-preserves-pending-apk",
			canInstallNow: true,
			remoteInfo: &updateInfo{
				Version:    "0.9.0",
				ReleaseURL: folioReleasesURL,
			},
			wantReplaced:   false,
			wantVersion:    "0.9.1",
			wantPhase:      updateAvailable,
			wantRecordTime: true,
		},
		{
			name:           "failed-remote-check-preserves-pending-apk",
			canInstallNow:  true,
			remoteErr:      errors.New("network unreachable"),
			wantReplaced:   false,
			wantVersion:    "0.9.1",
			wantPhase:      updateAvailable,
			wantRecordTime: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
			a.isOnlineFn = func() bool { return true }
			calls := 0
			a.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
				return &updateInfo{
					Version:     "0.9.1",
					PendingPath: "/cache/updates/folio-0.9.1-arm64.apk",
					ReleaseURL:  folioReleasesURL,
				}, tc.canInstallNow
			}
			a.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
				calls++
				return tc.remoteInfo, tc.remoteErr
			}

			a.maybeAutoCheckUpdates()
			if calls != 1 {
				t.Fatalf("expected 1 remote check call, got %d", calls)
			}
			if tc.wantRecordTime && a.settings.LastUpdateCheckUnix == 0 {
				t.Fatal("expected LastUpdateCheckUnix to be recorded")
			}
			if !tc.wantRecordTime && a.settings.LastUpdateCheckUnix != 0 {
				t.Fatalf("expected LastUpdateCheckUnix=0 on network error, got %d", a.settings.LastUpdateCheckUnix)
			}
			st := a.updateSnapshot()
			if st.phase != tc.wantPhase || st.info == nil || st.info.Version != tc.wantVersion {
				t.Fatalf("got state %+v (info=%+v), want phase=%d version=%q", st, st.info, tc.wantPhase, tc.wantVersion)
			}
			if tc.wantReplaced && st.info.PendingPath != "" {
				t.Fatalf("expected PendingPath cleared when replaced by newer remote release, got %q", st.info.PendingPath)
			}
			if !tc.wantReplaced && st.info.PendingPath != "/cache/updates/folio-0.9.1-arm64.apk" {
				t.Fatalf("expected PendingPath preserved, got %q", st.info.PendingPath)
			}
		})
	}

	// If user taps Install while background remote check is in flight, remote check must not overwrite updateDownloading.
	t.Run("in-flight-install-not-overwritten", func(t *testing.T) {
		a := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
		a.isOnlineFn = func() bool { return true }
		a.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
			return &updateInfo{
				Version:     "0.9.1",
				PendingPath: "/cache/updates/folio-0.9.1-arm64.apk",
				ReleaseURL:  folioReleasesURL,
			}, true
		}
		remoteStarted := make(chan struct{})
		releaseRemote := make(chan struct{})
		a.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
			close(remoteStarted)
			<-releaseRemote
			return &updateInfo{Version: "0.9.2", ReleaseURL: folioReleasesURL}, nil
		}
		installStarted := make(chan struct{})
		releaseInstall := make(chan struct{})
		a.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
			close(installStarted)
			<-releaseInstall
			return updateInstallResult{}, nil
		}

		done := make(chan struct{})
		go func() {
			defer close(done)
			a.maybeAutoCheckUpdates()
		}()
		<-remoteStarted
		a.installUpdate()
		<-installStarted
		close(releaseRemote)
		<-done

		st := a.updateSnapshot()
		if st.phase != updateDownloading || st.info == nil || st.info.Version != "0.9.1" {
			t.Fatalf("in-flight download must not be overwritten by background check, got %+v (info=%+v)", st, st.info)
		}
		close(releaseInstall)
	})

	// If user starts a manual check while background remote check is in flight, background check must not overwrite updateChecking.
	t.Run("in-flight-manual-check-not-overwritten", func(t *testing.T) {
		a := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
		a.isOnlineFn = func() bool { return true }
		a.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
			return &updateInfo{
				Version:     "0.9.1",
				PendingPath: "/cache/updates/folio-0.9.1-arm64.apk",
				ReleaseURL:  folioReleasesURL,
			}, true
		}
		remoteStarted := make(chan struct{})
		releaseRemote := make(chan struct{})
		a.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
			close(remoteStarted)
			<-releaseRemote
			return &updateInfo{Version: "0.9.2", ReleaseURL: folioReleasesURL}, nil
		}

		done := make(chan struct{})
		go func() {
			defer close(done)
			a.maybeAutoCheckUpdates()
		}()
		<-remoteStarted
		a.setUpdateState(func(st *updateUIState) {
			*st = updateUIState{phase: updateChecking}
		})
		close(releaseRemote)
		<-done

		if st := a.updateSnapshot(); st.phase != updateChecking {
			t.Fatalf("in-flight manual check must not be overwritten by background check, got %+v", st)
		}
	})
}

func TestUpdateDownloadFailureRetryCancelDeferredAndTouchTargets(t *testing.T) {
	relURL := "https://github.com/dongyu-will/folio/releases/tag/v0.9.2"
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.updateMu.Lock()
	app.update = updateUIState{
		phase: updateAvailable,
		info: &updateInfo{
			Version:    "0.9.2",
			Notes:      "修复移动端下载稳定性",
			ReleaseURL: relURL,
			UsingMyGo:  true,
		},
	}
	app.updateMu.Unlock()
	app.openPreferences()

	tester := ui.NewTester(app.view, 480, 800)
	tester.Frame()
	settleMobileOverlay(tester)
	scrollToBottom := func() {
		tester.Frame()
		tester.Scroll(ui.Point{X: 240, Y: 400}, 0, 2000)
		tester.Frame()
	}
	waitPhase := func(want updatePhase) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if app.updateSnapshot().phase == want {
				scrollToBottom()
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for phase %d, got %+v", want, app.updateSnapshot())
	}

	scrollToBottom()
	// 1. Verify touchUI bumps settingPrimaryButton & settingButton height to 36.
	primaryRect, ok := tester.Find("下载更新")
	if !ok || primaryRect.H != 36 {
		t.Fatalf("expected touch settingPrimaryButton height=36, got ok=%v rect=%+v", ok, primaryRect)
	}
	secRect, ok := tester.Find("前往发布页")
	if !ok || secRect.H != 36 {
		t.Fatalf("expected touch settingButton height=36, got ok=%v rect=%+v", ok, secRect)
	}

	// 2. Download failure retains st.info so user keeps "重试下载" + "前往发布页" right beside the error.
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{}, errDownloadStalled
	}
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新: %v", err)
	}
	waitPhase(updateError)
	if st := app.updateSnapshot(); st.info == nil || st.info.Version != "0.9.2" {
		t.Fatalf("download failure must preserve st.info, got %+v", st)
	}
	for _, want := range []string{friendlyError(errDownloadStalled), "重试下载", "前往发布页"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q after download failure; texts=%v", want, tester.Texts())
		}
	}
	if err := tester.Click("前往发布页"); err != nil {
		t.Fatalf("click 前往发布页 after failure: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), relURL) {
		t.Fatalf("expected OpenURL(%q), got %v", relURL, tester.OpenedURLs())
	}

	// 3. Clicking "取消" while downloading cancels the in-flight context and returns cleanly to updateAvailable.
	started := make(chan struct{})
	ctxCanceled := make(chan struct{})
	returned := make(chan struct{})
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		progress(25, 100)
		close(started)
		<-ctx.Done()
		close(ctxCanceled)
		defer close(returned)
		return updateInstallResult{}, ctx.Err()
	}
	if err := tester.Click("重试下载"); err != nil {
		t.Fatalf("click 重试下载: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for retry download to start")
	}
	scrollToBottom()
	if !tester.HasText("下载中…") || !tester.HasText("取消") {
		t.Fatalf("expected 下载中… and 取消 while downloading; texts=%v", tester.Texts())
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	select {
	case <-ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelUpdateDownload did not cancel in-flight download context")
	}
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("download goroutine did not exit after cancel")
	}
	scrollToBottom()
	if st := app.updateSnapshot(); st.phase != updateAvailable || st.info == nil || st.info.Version != "0.9.2" {
		t.Fatalf("expected clean return to updateAvailable with info preserved after cancel, got %+v", st)
	}
	if !tester.HasText("下载更新") {
		t.Fatalf("expected 下载更新 button restored after cancel; texts=%v", tester.Texts())
	}

	// 4. DeferredUntilForeground renders the exact Chinese hint cleanly.
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{DeferredUntilForeground: true}, nil
	}
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新 (deferred): %v", err)
	}
	waitPhase(updateDeferredForeground)
	if !tester.HasText("下载已完成，返回应用将自动打开安装器") || !tester.HasText("立即安装") {
		t.Fatalf("expected deferred foreground guidance and 立即安装 button; texts=%v", tester.Texts())
	}
}

func TestWave2FriendlyErrorsLayoutScopeAndConditionalSettings(t *testing.T) {
	// 1. friendlyError translates low-level technical failures cleanly.
	if got := friendlyError(nil); got != "" {
		t.Fatalf("friendlyError(nil) = %q, want empty", got)
	}
	if got := friendlyError(errors.New("sqlite database is locked")); !strings.Contains(got, "占用") {
		t.Fatalf("expected friendly SQLite message, got %q", got)
	}
	if got := friendlyError(errors.New("unexpected EOF reading zip")); !strings.Contains(got, "不完整") {
		t.Fatalf("expected friendly archive/EOF message, got %q", got)
	}
	if got := friendlyError(errors.New("SHA-256 checksum mismatch")); !strings.Contains(got, "校验") {
		t.Fatalf("expected friendly SHA-256 message, got %q", got)
	}

	// 2. Empty desktop workspace hides book management, stylus settings, and removed low-value rows.
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	tester := ui.NewTester(app.view, 1280, 800)
	app.openPreferences()
	tester.Frame()
	if tester.HasText("触控笔与平板") {
		t.Fatal("desktop workspace should hide 触控笔与平板 settings")
	}
	if tester.HasText("笔记本管理") {
		t.Fatal("empty workspace should hide 笔记本管理 settings")
	}
	for _, removed := range []string{"视图样式", "画布默认缩放", "画布点阵背景", "PDF 夜间智能反色", "清理缓存", "导入与导出", "重命名当前笔记本"} {
		if tester.HasText(removed) {
			t.Fatalf("streamlined settings should not render %q", removed)
		}
	}

	// 3. Toolbar layout switcher + unified scope across all layouts without silent mutation.
	app.preferencesOpen = false
	book := notebook.Book{
		ID:    "scope-book",
		Title: "数学笔记",
		Roots: []string{"ch1", "ch2"},
		Notes: []notebook.Note{
			{ID: "ch1", Title: "第一章", Children: []string{"s1"}},
			{ID: "s1", Title: "极限定义", Children: []string{"leaf1"}},
			{ID: "leaf1", Title: "ε-δ 语言"},
			{ID: "ch2", Title: "第二章"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "高等数学"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = notebook.LayoutCards
	app.mode = canvasMode
	tester.Frame()

	// Selecting a chapter in sidebar scopes all layouts cleanly.
	if err := tester.Click("第一章"); err != nil {
		t.Fatalf("select chapter scope: %v", err)
	}
	if app.scope != "ch1" {
		t.Fatalf("expected scope=ch1, got %q", app.scope)
	}
	if !tester.HasText("返回全部") {
		t.Fatal("expected 返回全部 button in toolbar when scoped")
	}
	// Clicking child node in canvas does not overwrite scope.
	if err := tester.Click("极限定义"); err != nil {
		t.Fatalf("click child node: %v", err)
	}
	if app.scope != "ch1" {
		t.Fatalf("selecting graph node must not overwrite scope, got %q", app.scope)
	}

	// Toolbar layout switcher switches cleanly while preserving scope.
	tester.Frame()
	if err := tester.Click("视图样式：卡片树"); err != nil {
		t.Fatalf("open toolbar layout switcher: %v", err)
	}
	if err := tester.Click("大纲流"); err != nil {
		t.Fatalf("choose 大纲流 from switcher: %v", err)
	}
	if app.settings.LayoutMode() != notebook.LayoutOutline {
		t.Fatalf("expected LayoutOutline after switcher, got %q", app.settings.LayoutMode())
	}
	if err := tester.Click("返回全部"); err != nil {
		t.Fatalf("click 返回全部: %v", err)
	}
	if app.scope != "" {
		t.Fatalf("expected 返回全部 to clear scope, got %q", app.scope)
	}

	// 4. PDF render error displays friendly retry button "重新加载" and clears cached error.
	app.mode = splitMode
	app.pdf.document = "doc1"
	app.pdf.page = 0
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {err: errors.New("render timeout")},
	}
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("重新加载") {
		t.Fatalf("expected 重新加载 button on PDF error, texts=%v", tester.Texts())
	}
	if err := tester.Click("重新加载"); err != nil {
		t.Fatalf("click 重新加载: %v", err)
	}
	if _, stillCachedErr := app.pdf.cache[pageRef{"doc1", 0}]; stillCachedErr {
		t.Fatal("expected 重新加载 to evict failed cache entry")
	}
}

func TestShortcutSettingsDisplayCustomizeAndReset(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	book := notebook.Book{
		ID:    "sc-book",
		Title: "快捷键设置测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "节点一", Body: "节点正文"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Default shortcuts work out of the box: Cmd+\ toggles sidebar, Cmd+Shift+R toggles recite, Cmd+, opens Settings, Cmd+F focuses search.
	tester.Key(ui.Cmd, ui.KeyBackslash)
	if !app.settings.SidebarCollapsed {
		t.Fatal("expected default Cmd+\\ to collapse sidebar")
	}
	tester.Key(ui.Cmd, ui.KeyBackslash)
	if app.settings.SidebarCollapsed {
		t.Fatal("expected second Cmd+\\ to expand sidebar")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyR)
	if !app.reciteMode {
		t.Fatal("expected default Cmd+Shift+R to toggle recite mode")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyR)
	tester.Key(ui.Cmd, ui.KeyF)
	if !tester.HasText("搜索笔记") {
		t.Fatal("expected search field visible after Cmd+F")
	}

	// 2. Open Settings: desktop displays collapsible "快捷键与手势" summary while detailed rows stay collapsed by default.
	tester.Key(ui.Cmd, ui.KeyComma)
	if !app.preferencesOpen {
		t.Fatal("expected default Cmd+, to open Settings")
	}
	for _, wantText := range []string{"快捷键与手势", "滚轮手势与键盘快捷键", "恢复默认"} {
		if !tester.HasText(wantText) {
			t.Fatalf("settings missing collapsed shortcut UI text %q; texts=%v", wantText, tester.Texts())
		}
	}
	for _, hiddenText := range []string{"缩放画布 / PDF", "PDF 上一页 / 下一页"} {
		if tester.HasText(hiddenText) {
			t.Fatalf("expected shortcut details %q to be collapsed by default; texts=%v", hiddenText, tester.Texts())
		}
	}

	// Expand shortcut settings and verify wheel gestures, PDF page preset, and KeyBackslash display text.
	if err := tester.Click("展开或折叠快捷键设置"); err != nil {
		t.Fatalf("expand shortcut settings: %v", err)
	}
	backslashDisp := shortcutDisplayText(ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash})
	if backslashDisp == "" {
		t.Fatal("expected non-empty display text for Cmd+\\")
	}
	for _, wantText := range []string{"横向移动画布 / 窗口", "缩放画布 / PDF", "PDF 上一页 / 下一页", backslashDisp} {
		if !tester.HasText(wantText) {
			t.Fatalf("expanded shortcut settings missing %q; texts=%v", wantText, tester.Texts())
		}
	}

	// 3. Customize wheel pan modifier to Alt via distinct accessible label, and switch PDF page-turn preset.
	if err := tester.Click("横向移动：" + wheelModLabel(wheelModAlt)); err != nil {
		t.Fatalf("click Alt wheel pan modifier: %v", err)
	}
	if app.wheelPanMod() != wheelModAlt {
		t.Fatalf("expected wheelPanMod=alt, got %q", app.wheelPanMod())
	}
	if err := tester.Click("PDF 翻页：" + pdfPagePresetLabel(pdfPagePresetAltArrows)); err != nil {
		t.Fatalf("click Alt+Arrow PDF page preset: %v", err)
	}
	if app.shortcutFor(scPrevPage) != (ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyLeft}) ||
		app.shortcutFor(scNextPage) != (ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyRight}) {
		t.Fatalf("expected Alt+Left/Right PDF page shortcuts, got prev=%+v next=%+v",
			app.shortcutFor(scPrevPage), app.shortcutFor(scNextPage))
	}

	// 4. Customize a keyboard shortcut via ShortcutRecorder (Cmd+Shift+B for toggleSidebar), verify live binding & persistence.
	tester.Scroll(ui.Point{X: 640, Y: 400}, 0, 240)
	if err := tester.Click("折叠 / 展开侧边栏 快捷键"); err != nil {
		t.Fatalf("click shortcut recorder: %v", err)
	}
	// Escape while recording cancels recording without closing Settings modal.
	tester.Key(0, ui.KeyEscape)
	if !app.preferencesOpen {
		t.Fatal("Escape while recording shortcut should not close Settings")
	}
	if err := tester.Click("折叠 / 展开侧边栏 快捷键"); err != nil {
		t.Fatalf("re-click shortcut recorder: %v", err)
	}
	// Duplicate shortcut is rejected and keeps previous binding.
	tester.Key(ui.Cmd, ui.KeyF)
	if got := app.shortcutFor(scToggleSidebar); got != (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash}) {
		t.Fatalf("expected duplicate Cmd+F to be refused, got %+v", got)
	}
	// Valid unused shortcut updates settings and persists.
	tester.Key(ui.Cmd|ui.Shift, ui.KeyB)
	if got := app.shortcutFor(scToggleSidebar); got != (ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyB}) {
		t.Fatalf("expected custom shortcut Cmd+Shift+B, got %+v", got)
	}

	// Reactive tooltip function reflects updated shortcut bindings immediately.
	undoTip := app.tooltipFuncWithShortcutID("撤销手写", scUndoInk)
	beforeUndoTip := undoTip()
	if !app.setCustomShortcut(scUndoInk, ui.KeyShortcut{Mods: ui.Cmd | ui.Alt, Key: ui.KeyZ}) {
		t.Fatal("expected custom undoInk shortcut to save")
	}
	afterUndoTip := undoTip()
	if afterUndoTip == beforeUndoTip || !strings.Contains(afterUndoTip, shortcutDisplayText(ui.KeyShortcut{Mods: ui.Cmd | ui.Alt, Key: ui.KeyZ})) {
		t.Fatalf("expected reactive tooltip to update from %q to contain Cmd/Ctrl+Alt+Z, got %q", beforeUndoTip, afterUndoTip)
	}

	saved, err := store.ReadSettings()
	if err != nil {
		t.Fatalf("read persisted settings: %v", err)
	}
	if saved.WheelPanMod != wheelModAlt || saved.Shortcuts[scToggleSidebar] == "" || saved.Shortcuts[scPrevPage] == "" {
		t.Fatalf("expected persisted custom wheel/key shortcuts, got %+v", saved)
	}

	tester.Key(0, ui.KeyEscape)
	if app.preferencesOpen {
		t.Fatal("expected Escape to close Settings")
	}

	// Verify old Cmd+\ no longer toggles sidebar while new Cmd+Shift+B does.
	tester.Key(ui.Cmd, ui.KeyBackslash)
	if app.settings.SidebarCollapsed {
		t.Fatal("expected old Cmd+\\ to be unbound after customization")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyB)
	if !app.settings.SidebarCollapsed {
		t.Fatal("expected new custom Cmd+Shift+B to collapse sidebar")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyB)

	// Verify Alt + vertical wheel now pans mindmap horizontally.
	vp, ok := tester.Find("无限画布")
	if !ok {
		t.Fatal("mindmap viewport missing")
	}
	vpPt := ui.Point{X: vp.X + vp.W*0.75, Y: vp.Y + vp.H*0.75}
	panX0, panY0 := app.panX, app.panY
	tester.HoldModifiers(ui.Alt)
	tester.Scroll(vpPt, 0, 90)
	tester.HoldModifiers(0)
	if math.Abs(float64(app.panX-(panX0-90))) > 0.5 || app.panY != panY0 {
		t.Fatalf("custom Alt+wheel did not pan horizontally: before=(%g,%g) after=(%g,%g)", panX0, panY0, app.panX, app.panY)
	}

	// Verify zoomed PDF respects wheelPanMod=alt: Alt+wheel scrolls horizontally and Shift+wheel scrolls vertically (does not leak).
	tmpPDF := filepath.Join(t.TempDir(), "custom-wheel.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
		t.Fatalf("write sample pdf: %v", err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatalf("import sample pdf: %v", err)
	}
	app.setLibrary(res.Library, res.BookID)
	docID := app.tree.book.Documents[0].ID
	app.setPDFPage(0)
	pageImg := image.NewRGBA(image.Rect(0, 0, 450, 600))
	draw.Draw(pageImg, pageImg.Bounds(), image.NewUniform(color.RGBA{R: 255, G: 255, B: 255, A: 255}), image.Point{}, draw.Src)
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docID, 0}: {light: bmp, night: bmp, raster: pageImg, count: 1},
	}
	app.setMode(pdfMode)
	app.pdf.zoom = 3.0
	app.notifyPDF()
	tester.Frame()

	sheet, ok := tester.Find("PDF 原页与留白")
	if !ok {
		t.Fatal("PDF page sheet missing")
	}
	sx0, sy0 := app.pdf.scroll.X(), app.pdf.scroll.Y()
	tester.HoldModifiers(ui.Shift)
	tester.Scroll(ui.Point{X: sheet.X + 120, Y: sheet.Y + 120}, 0, 140)
	tester.HoldModifiers(0)
	if app.pdf.scroll.Y() <= sy0 || app.pdf.scroll.X() != sx0 {
		t.Fatalf("with wheelPanMod=alt, Shift+wheel on PDF must scroll vertically without horizontal leak: before=(%g,%g) after=(%g,%g)",
			sx0, sy0, app.pdf.scroll.X(), app.pdf.scroll.Y())
	}
	sx1, sy1 := app.pdf.scroll.X(), app.pdf.scroll.Y()
	tester.HoldModifiers(ui.Alt)
	tester.Scroll(ui.Point{X: sheet.X + 120, Y: sheet.Y + 120}, 0, 140)
	tester.HoldModifiers(0)
	if app.pdf.scroll.X() <= sx1 || app.pdf.scroll.Y() != sy1 {
		t.Fatalf("with wheelPanMod=alt, Alt+wheel on PDF must scroll horizontally: before=(%g,%g) after=(%g,%g)",
			sx1, sy1, app.pdf.scroll.X(), app.pdf.scroll.Y())
	}

	// 5. Verify PDF preset conflict shows toast immediately and legacy individual custom page bindings stay editable.
	app.setPDFPagePreset(pdfPagePresetDefault)
	if !app.setCustomShortcut(scZoomIn, ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyLeft}) {
		t.Fatal("expected Alt+Left assignment on scZoomIn to succeed after preset reset or override")
	}
	tester.Key(ui.Cmd, ui.KeyComma)
	if err := tester.Click("展开或折叠快捷键设置"); err != nil {
		t.Fatalf("re-expand shortcut settings: %v", err)
	}
	if err := tester.Click("PDF 翻页：" + pdfPagePresetLabel(pdfPagePresetAltArrows)); err != nil {
		t.Fatalf("click conflicting PDF preset: %v", err)
	}
	if !tester.HasText("冲突") {
		t.Fatalf("expected conflict toast immediately on refused PDF preset; texts=%v", tester.Texts())
	}

	// Simulate legacy individual custom scPrevPage binding (not matching any preset).
	if !app.setCustomShortcut(scPrevPage, ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyUp}) {
		t.Fatal("expected legacy custom scPrevPage binding to succeed")
	}
	tester.Frame()
	if !tester.HasText("自定义") || !tester.HasText("PDF 上一页") || !tester.HasText("PDF 下一页") {
		t.Fatalf("expected legacy custom PDF page binding to show 自定义 preset and individual recorders; texts=%v", tester.Texts())
	}

	// 6. Click 恢复默认; verify keyboard, PDF preset, and wheel shortcuts reset.
	if err := tester.Click("恢复默认"); err != nil {
		t.Fatalf("click 恢复默认: %v", err)
	}
	if app.wheelPanMod() != wheelModShift ||
		app.shortcutFor(scToggleSidebar) != (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash}) ||
		app.shortcutFor(scPrevPage) != (ui.KeyShortcut{Key: ui.KeyPageUp}) {
		t.Fatalf("expected reset to defaults, wheelPan=%q sidebar=%+v prevPage=%+v",
			app.wheelPanMod(), app.shortcutFor(scToggleSidebar), app.shortcutFor(scPrevPage))
	}
	tester.Key(0, ui.KeyEscape)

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

func TestStylusSwitchRevertsAndRetriesOnSaveFailure(t *testing.T) {
	storeDir := t.TempDir()
	app := &workspace{store: notebook.NewStore(storeDir), forceTouchUI: true}
	app.openPreferences()

	tester := ui.NewTester(app.view, 1000, 760)
	tester.Frame()

	// Block WriteFile atomic rename by placing a non-empty directory at settings.json.
	settingsPath := filepath.Join(storeDir, "settings.json")
	if err := os.MkdirAll(filepath.Join(settingsPath, "lock"), 0o755); err != nil {
		t.Fatalf("mkdir blocking settings.json: %v", err)
	}

	if err := tester.Click("切换触控笔提笔即写"); err != nil {
		t.Fatalf("click stylus switch under write failure: %v", err)
	}
	if app.settings.PenTapToSelect {
		t.Fatal("expected PenTapToSelect to remain false when SaveSettings fails")
	}
	if !app.messageError {
		t.Fatalf("expected error toast when SaveSettings fails, msg=%q err=%v", app.message, app.messageError)
	}

	// Unblock persistence; a single retry click must succeed (switch must have reverted to true).
	if err := os.RemoveAll(settingsPath); err != nil {
		t.Fatalf("remove blocking dir: %v", err)
	}
	if err := tester.Click("切换触控笔提笔即写"); err != nil {
		t.Fatalf("retry click stylus switch: %v", err)
	}
	if !app.settings.PenTapToSelect {
		t.Fatal("expected single retry click to persist PenTapToSelect=true after revert")
	}
	saved, err := app.store.ReadSettings()
	if err != nil || !saved.PenTapToSelect {
		t.Fatalf("expected persisted PenTapToSelect=true, got %+v err=%v", saved, err)
	}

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

func TestFriendlyErrorIntegrityRedactionAndRawGuard(t *testing.T) {
	cases := []struct {
		in   error
		want string
	}{
		{notebook.ErrStoreIntegrity, "不完整"},
		{errors.New("备份清单记录 2 本笔记本，但索引包含 1 本，已取消恢复"), "备份文件不完整"},
		{errors.New("备份索引损坏：unexpected EOF"), "备份文件不完整"},
		{errors.New("备份笔记文件损坏：open missing.json: no such file or directory"), "备份文件不完整"},
		{errors.New("备份文件缺少 index.json"), "备份文件不完整"},
	}
	for _, tc := range cases {
		if got := friendlyError(tc.in); !strings.Contains(got, tc.want) {
			t.Fatalf("friendlyError(%v) = %q, want substring %q", tc.in, got, tc.want)
		}
	}

	rawSecret := "GET https://alice:secret123@dav.example.com/dav?token=xyz&foo=1 failed"
	redacted := redactErrorDetail(rawSecret)
	if strings.Contains(redacted, "secret123") || strings.Contains(redacted, "xyz") || !strings.Contains(redacted, "foo=1") {
		t.Fatalf("redactErrorDetail failed: %q", redacted)
	}

	for _, unsafe := range []string{
		"open /Users/alice/secret.pdf: is a directory",
		"请求失败 https://user:pass@host/path",
		"internal x509 error",
		"无法解析设置文件，已中止备份：invalid character 'b'",
	} {
		got := friendlyError(errors.New(unsafe))
		if strings.Contains(got, "secret.pdf") || strings.Contains(got, "user:pass") || strings.Contains(got, "x509") || strings.Contains(got, "invalid character") {
			t.Fatalf("raw technical detail leaked in friendlyError(%q): %q", unsafe, got)
		}
	}

	for _, safe := range []string{"找不到此笔记本", "测试错误"} {
		if got := friendlyError(errors.New(safe)); got != safe {
			t.Fatalf("expected safe Chinese error %q untouched, got %q", safe, got)
		}
	}
}

func TestAndroidUpdatePendingPathInstallStateAndSplitScreenResume(t *testing.T) {
	const pendingAPK = "/cache/updates/folio-0.9.5.apk"
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.updateMu.Lock()
	app.update = updateUIState{
		phase: updateAvailable,
		info: &updateInfo{
			Version:    "0.9.5",
			ReleaseURL: folioReleasesURL,
			UsingMyGo:  true,
		},
	}
	app.updateMu.Unlock()
	app.updateBannerDismissed = true

	var frameReadyCount int
	app.androidFrameReadyFn = func() { frameReadyCount++ }

	tester := ui.NewTester(app.view, 400, 800)
	tester.Frame()

	// 1. Entering updatePermissionRequired propagates PendingPath, enables attention/banner/badge, and shows cached-APK banner.
	app.installUpdateFn = func(context.Context, *updateInfo, func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{
			PermissionRequired: true,
			PendingPath:        pendingAPK,
		}, nil
	}
	app.installUpdate()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if app.updateSnapshot().phase == updatePermissionRequired {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	tester.Frame()

	st := app.updateSnapshot()
	if st.phase != updatePermissionRequired || st.info == nil || st.info.PendingPath != pendingAPK {
		t.Fatalf("expected PendingPath propagated on updatePermissionRequired, got %+v", st)
	}
	if !st.hasAttention() || !st.showsBanner() || !app.hasUpdateBadge() {
		t.Fatalf("expected hasAttention/showsBanner/hasUpdateBadge true in-session, st=%+v", st)
	}
	if app.updateBannerDismissed || !tester.HasText("新版本 v0.9.5 已下载，请开启安装权限") {
		t.Fatalf("expected cached-APK permission banner visible in-session; texts=%v", tester.Texts())
	}

	// 2. onAndroidInstallState refreshes UI signals via setUpdateState/notify, handles "error" cleanly, and ignores invalid payloads.
	rev0 := app.rev.Peek()
	app.onAndroidInstallState([]byte("{bad"))
	app.onAndroidInstallState([]byte(`{"status":"unknown"}`))
	tester.Frame()
	if app.rev.Peek() != rev0 || app.updateSnapshot().phase != updatePermissionRequired {
		t.Fatalf("invalid/unknown installState must not bump rev or change phase (rev=%d->%d phase=%d)", rev0, app.rev.Peek(), app.updateSnapshot().phase)
	}

	app.openPreferences()
	tester.Frame()
	settleMobileOverlay(tester)
	scrollSettings := func() {
		tester.Frame()
		tester.Scroll(ui.Point{X: 200, Y: 400}, 0, 2000)
		tester.Frame()
	}

	revBeforeLaunch := app.rev.Peek()
	app.onAndroidInstallState([]byte(`{"status":"launched"}`))
	tester.Frame()
	scrollSettings()
	if app.rev.Peek() <= revBeforeLaunch || app.updateSnapshot().phase != updateInstallerLaunched {
		t.Fatalf("launched installState must bump rev and update phase (rev=%d->%d phase=%d)", revBeforeLaunch, app.rev.Peek(), app.updateSnapshot().phase)
	}
	if !tester.HasText("已打开系统安装器，请按提示完成更新") {
		t.Fatalf("expected launched status text; texts=%v", tester.Texts())
	}

	revBeforePerm := app.rev.Peek()
	app.updateBannerDismissed = true
	app.onAndroidInstallState([]byte(`{"status":"permission_required"}`))
	tester.Frame()
	if app.rev.Peek() <= revBeforePerm || app.updateSnapshot().phase != updatePermissionRequired || app.updateBannerDismissed {
		t.Fatalf("permission_required installState must bump rev and clear banner dismissal (rev=%d->%d phase=%d dismissed=%v)",
			revBeforePerm, app.rev.Peek(), app.updateSnapshot().phase, app.updateBannerDismissed)
	}

	revBeforeErr := app.rev.Peek()
	app.onAndroidInstallState([]byte(`{"status":"error","error":"open /cache/updates/folio-0.9.5.apk: permission denied"}`))
	tester.Frame()
	scrollSettings()
	stErr := app.updateSnapshot()
	if app.rev.Peek() <= revBeforeErr || stErr.phase != updateError || stErr.info == nil || stErr.info.PendingPath != pendingAPK {
		t.Fatalf("error installState must bump rev, transition to updateError, and retain PendingPath, got %+v", stErr)
	}
	if stErr.errText == "" || strings.Contains(stErr.errText, "/cache/updates") {
		t.Fatalf("expected sanitized errText on error installState, got %q", stErr.errText)
	}
	if !tester.HasText("重试安装") || tester.HasText("重试下载") {
		t.Fatalf("expected 重试安装 (not 重试下载) when PendingPath is retained; texts=%v", tester.Texts())
	}

	// 3. Split-screen activityResumed triggers permission check and auto-install without frameReady or surfaceResumed.
	app.setUpdateState(func(s *updateUIState) {
		s.phase = updatePermissionRequired
		s.errText = ""
	})
	tester.Frame()

	permChecked := make(chan struct{}, 2)
	permAllowed := false
	var permMu = &app.updateMu
	app.canInstallAndroidAPKFn = func(context.Context) (bool, error) {
		permMu.Lock()
		ok := permAllowed
		permMu.Unlock()
		permChecked <- struct{}{}
		return ok, nil
	}
	installedPath := make(chan string, 1)
	app.installUpdateFn = func(_ context.Context, info *updateInfo, _ func(int64, int64)) (updateInstallResult, error) {
		installedPath <- info.PendingPath
		return updateInstallResult{PendingPath: info.PendingPath}, nil
	}

	app.onAndroidActivityResumed(nil)
	select {
	case <-permChecked:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for split-screen permission check (denied)")
	}
	// Wait for goroutine to clear in-flight guard before re-firing.
	deadline = time.Now().Add(2 * time.Second)
	for app.androidPermCheckActive.Load() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if len(installedPath) != 0 || frameReadyCount != 0 {
		t.Fatalf("denied permission check must not install or mark frameReady (frameReady=%d)", frameReadyCount)
	}

	permMu.Lock()
	permAllowed = true
	permMu.Unlock()
	app.onAndroidActivityResumed(nil)
	select {
	case <-permChecked:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for split-screen permission check (allowed)")
	}
	deadline = time.Now().Add(2 * time.Second)
	var got string
	for got == "" && time.Now().Before(deadline) {
		tester.Frame()
		select {
		case got = <-installedPath:
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}
	if got != pendingAPK {
		t.Fatalf("auto-install received %q, want %q", got, pendingAPK)
	}
	if frameReadyCount != 0 {
		t.Fatalf("split-screen activityResumed must not trigger frameReady (got %d)", frameReadyCount)
	}

	// Guard against triggering permission checks while downloading or checking.
	for _, busyPhase := range []updatePhase{updateDownloading, updateChecking} {
		deadline = time.Now().Add(2 * time.Second)
		for app.androidPermCheckActive.Load() && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		app.setUpdateState(func(s *updateUIState) { s.phase = busyPhase })
		tester.Frame()
		app.onAndroidActivityResumed(nil)
		time.Sleep(20 * time.Millisecond)
		if len(permChecked) != 0 {
			t.Fatalf("activityResumed must not check install permission during phase %d", busyPhase)
		}
	}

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

func TestMacOSMyGoCheckFailureDoesNotPersistLastUpdateCheckUnix(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	staleCheckUnix := time.Now().Add(-13 * time.Hour).Unix()
	if err := store.SaveSettings(notebook.Settings{LastUpdateCheckUnix: staleCheckUnix}); err != nil {
		t.Fatalf("save initial settings: %v", err)
	}

	app := &workspace{
		store:    store,
		settings: notebook.Settings{LastUpdateCheckUnix: staleCheckUnix},
	}
	app.isOnlineFn = func() bool { return true }

	cdnErr := errors.New(`mygo: checking for updates: Get "https://github.com/dongyu-will/folio/releases/latest/download/update-darwin-arm64.json": dial tcp 20.205.243.166:443: i/o timeout`)
	mygoCalls := 0
	githubCalls := 0
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return checkAppUpdateWith(
			ctx,
			"darwin",
			func() bool { return true },
			func(context.Context) (*mygo.Update, error) {
				mygoCalls++
				return nil, cdnErr
			},
			func(context.Context) (*updateInfo, error) {
				t.Fatal("androidCheck must not run on darwin")
				return nil, nil
			},
			func(context.Context) (*updateInfo, error) {
				githubCalls++
				return &updateInfo{Version: "0.9.0", ReleaseURL: folioReleasesURL}, nil
			},
		)
	}

	// 1. Background auto-check: stays silent and leaves LastUpdateCheckUnix unchanged
	// so the next launch retries instead of caching a degraded fallback for 12 hours.
	app.maybeAutoCheckUpdates()
	if mygoCalls != 1 || githubCalls != 0 {
		t.Fatalf("auto-check calls: mygo=%d github=%d, want mygo=1 github=0", mygoCalls, githubCalls)
	}
	if st := app.updateSnapshot(); st.phase != updateIdle || st.errText != "" || st.info != nil {
		t.Fatalf("background macOS mygo failure must stay silent, got %+v", st)
	}
	if app.settings.LastUpdateCheckUnix != staleCheckUnix {
		t.Fatalf("background failure modified in-memory LastUpdateCheckUnix: got %d, want %d", app.settings.LastUpdateCheckUnix, staleCheckUnix)
	}
	if saved, err := store.ReadSettings(); err != nil || saved.LastUpdateCheckUnix != staleCheckUnix {
		t.Fatalf("background failure modified persisted LastUpdateCheckUnix: saved=%+v err=%v", saved, err)
	}

	// 2. Manual check: transitions to updateError with friendly message and leaves
	// LastUpdateCheckUnix unchanged.
	app.checkForUpdates()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if app.updateSnapshot().phase == updateError {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	st := app.updateSnapshot()
	if st.phase != updateError {
		t.Fatalf("manual check phase = %d, want updateError (%d)", st.phase, updateError)
	}
	wantFriendly := summarizeUpdateError(cdnErr)
	if st.errText != wantFriendly || st.errText == "" || strings.Contains(st.errText, "https://") || strings.Contains(st.errText, "20.205.243.166") {
		t.Fatalf("manual check errText = %q, want friendly %q without raw URL/IP", st.errText, wantFriendly)
	}
	if mygoCalls != 2 || githubCalls != 0 {
		t.Fatalf("manual check calls: mygo=%d github=%d, want mygo=2 github=0", mygoCalls, githubCalls)
	}
	if app.settings.LastUpdateCheckUnix != staleCheckUnix {
		t.Fatalf("manual failure modified in-memory LastUpdateCheckUnix: got %d, want %d", app.settings.LastUpdateCheckUnix, staleCheckUnix)
	}
	if saved, err := store.ReadSettings(); err != nil || saved.LastUpdateCheckUnix != staleCheckUnix {
		t.Fatalf("manual failure modified persisted LastUpdateCheckUnix: saved=%+v err=%v", saved, err)
	}
}

func TestBatch1FriendlyErrorSettingsBackupAndRelaunchGuard(t *testing.T) {
	// 1. PartialRollbackError surfaces preserved folder basename without leaking absolute path.
	pErr := &notebook.PartialRollbackError{
		BackupDir: "/Users/alice/Folio/.mgnote-old-12345",
		Cause:     errors.New("rename failed"),
	}
	gotRollback := friendlyError(pErr)
	if !strings.Contains(gotRollback, ".mgnote-old-12345") || strings.Contains(gotRollback, "/Users/alice") {
		t.Fatalf("unexpected PartialRollbackError friendly text: %q", gotRollback)
	}

	// 2. Disk-space messages omit "无法导入", keep size details, and match ENOSPC / no space left.
	gotSpace := friendlyError(errors.New("设备存储空间不足（至少需要 2.0 GB，当前剩余 512.0 MB）"))
	if strings.Contains(gotSpace, "无法导入") || !strings.Contains(gotSpace, "至少需要 2.0 GB") || !strings.Contains(gotSpace, "当前剩余 512.0 MB") {
		t.Fatalf("unexpected disk space friendly text: %q", gotSpace)
	}
	for _, raw := range []string{"write /x: ENOSPC", "write /x: no space left on device"} {
		if got := friendlyError(errors.New(raw)); got != "设备存储空间不足，请清理空间后重试" {
			t.Fatalf("friendlyError(%q) = %q, want disk space message", raw, got)
		}
	}

	// 3. Corrupt settings wraps ErrSettingsCorrupt and BackupCorruptSettings creates a copy.
	storeDir := t.TempDir()
	store := notebook.NewStore(storeDir)
	settingsPath := filepath.Join(storeDir, "settings.json")
	rawCorrupt := []byte("{bad-settings-json")
	if err := os.WriteFile(settingsPath, rawCorrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReadSettings(); !errors.Is(err, notebook.ErrSettingsCorrupt) {
		t.Fatalf("expected ErrSettingsCorrupt, got %v", err)
	}
	backupPath, err := store.BackupCorruptSettings()
	if err != nil {
		t.Fatalf("BackupCorruptSettings: %v", err)
	}
	if !strings.Contains(filepath.Base(backupPath), "settings.json.corrupt-") {
		t.Fatalf("unexpected backup settings filename: %q", backupPath)
	}
	if got, err := os.ReadFile(backupPath); err != nil || string(got) != string(rawCorrupt) {
		t.Fatalf("backup content mismatch: got=%q err=%v", string(got), err)
	}

	// 4. settingsLoadFailed prevents setLibrary, recordUpdateCheckUnix, and saveSettings from overwriting settings.json.
	app := &workspace{store: store, settingsLoadFailed: true}
	book := notebook.Book{ID: "b-guard", Title: "保护测试", Roots: []string{"n1"}, Notes: []notebook.Note{{ID: "n1", Title: "N1"}}}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.recordUpdateCheckUnix(time.Now().Unix())
	if app.saveSettings(notebook.Settings{Appearance: "dark"}) {
		t.Fatal("expected saveSettings rejected when settingsLoadFailed=true")
	}
	if got, err := os.ReadFile(settingsPath); err != nil || string(got) != string(rawCorrupt) {
		t.Fatalf("settings.json must not be overwritten when settingsLoadFailed=true; got=%q err=%v", string(got), err)
	}

	// 5. relaunchApp blocks while busy, editing, or when flushPendingWrites fails, and flushes pending writes before relaunching.
	relaunched := 0
	app.relaunchFn = func() { relaunched++ }
	app.busy = true
	app.relaunchApp()
	if relaunched != 0 || !app.messageError {
		t.Fatalf("expected relaunch blocked while busy; relaunched=%d err=%v msg=%q", relaunched, app.messageError, app.message)
	}
	app.busy = false
	app.editMode = editNote
	app.relaunchApp()
	if relaunched != 0 || !app.messageError {
		t.Fatalf("expected relaunch blocked while editing; relaunched=%d err=%v msg=%q", relaunched, app.messageError, app.message)
	}
	app.editMode = editNone
	app.settingsLoadFailed = false
	app.saveSettings(app.settings)
	// Inject a failing drawing write (regular file blocking drawings directory).
	drawDir := filepath.Join(storeDir, "drawings")
	if err := os.WriteFile(drawDir, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.drawingWrites.enqueue(store, drawingSave{
		bookID: book.ID,
		after:  notebook.Drawing{Ink: []notebook.Stroke{{Points: []notebook.InkPoint{{X: 3, Y: 4}}}}},
	}, func(error) {})
	app.drawingWrites.wait()
	app.relaunchApp()
	if relaunched != 0 || !app.messageError {
		t.Fatalf("expected relaunch aborted when flushPendingWrites fails; relaunched=%d err=%v msg=%q", relaunched, app.messageError, app.message)
	}
	_ = os.Remove(drawDir)
	app.drawingWrites.reset()
	app.pendingSplitSave = struct {
		valid    bool
		vertical bool
		ratio    float32
	}{valid: true, vertical: false, ratio: 0.57}
	app.relaunchApp()
	if relaunched != 1 {
		t.Fatalf("expected relaunchFn invoked once when idle, got %d", relaunched)
	}
	if persisted, err := store.ReadSettings(); err != nil || persisted.SplitRatioH != 0.57 {
		t.Fatalf("expected pending SplitRatioH flushed before relaunch, got %+v err=%v", persisted, err)
	}
}

func TestBatch4SettingsModeDismissAndUpdateUX(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	docID := strings.Repeat("a", 64)
	bookWithPDF := notebook.Book{
		ID:        "b-pdf",
		Title:     "带文档笔记",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "第一章"}},
		Documents: []notebook.Document{{ID: docID, Title: "book.pdf"}},
	}
	bookNoPDF := notebook.Book{
		ID:    "b-nopdf",
		Title: "纯笔记",
		Roots: []string{"n2"},
		Notes: []notebook.Note{{ID: "n2", Title: "笔记"}},
	}
	app := &workspace{store: store, forceTouchUI: true}
	t.Cleanup(func() {
		if err := app.flushPendingWrites(); err != nil {
			t.Error(err)
		}
	})
	app.setLibrary(notebook.Library{Books: []notebook.Book{bookWithPDF, bookNoPDF}}, bookWithPDF.ID)

	// 1. WorkspaceMode persisted and restored on PDF-backed books, falls back on doc-less books.
	app.setMode(splitMode)
	if persisted, err := store.ReadSettings(); err != nil || persisted.WorkspaceMode != notebook.WorkspaceSplit {
		t.Fatalf("expected WorkspaceMode=split persisted, got %+v err=%v", persisted, err)
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{bookWithPDF, bookNoPDF}}, bookNoPDF.ID)
	if app.mode != canvasMode || app.settings.WorkspaceMode != notebook.WorkspaceSplit {
		t.Fatalf("expected doc-less book fallback to canvas without overwriting saved mode: mode=%v saved=%q", app.mode, app.settings.WorkspaceMode)
	}
	reopened := &workspace{store: store, settings: app.settings}
	reopened.setLibrary(notebook.Library{Books: []notebook.Book{bookWithPDF, bookNoPDF}}, bookWithPDF.ID)
	if reopened.mode != splitMode {
		t.Fatalf("expected reopened PDF-backed book to restore splitMode, got %v", reopened.mode)
	}

	// 2. Persistent DismissedUpdateVersion across auto-check; newer version re-shows banner.
	app.setUpdateState(func(st *updateUIState) {
		*st = updateUIState{phase: updateAvailable, info: &updateInfo{Version: "1.2.0"}}
	})
	app.dismissUpdateBanner()
	if persisted, err := store.ReadSettings(); err != nil || persisted.DismissedUpdateVersion != "1.2.0" {
		t.Fatalf("expected DismissedUpdateVersion=1.2.0 persisted, got %+v err=%v", persisted, err)
	}
	app.settings.LastUpdateCheckUnix = 0
	app.isOnlineFn = func() bool { return true }
	app.checkUpdateFn = func(context.Context) (*updateInfo, error) {
		return &updateInfo{Version: "1.2.0"}, nil
	}
	app.setUpdateState(func(st *updateUIState) { *st = updateUIState{phase: updateIdle} })
	app.maybeAutoCheckUpdates()
	if !app.updateBannerDismissed {
		t.Fatal("expected auto-check to keep same dismissed version hidden")
	}
	app.settings.LastUpdateCheckUnix = 0
	app.checkUpdateFn = func(context.Context) (*updateInfo, error) {
		return &updateInfo{Version: "1.3.0"}, nil
	}
	app.setUpdateState(func(st *updateUIState) { *st = updateUIState{phase: updateIdle} })
	app.maybeAutoCheckUpdates()
	if app.updateBannerDismissed {
		t.Fatal("expected auto-check to re-show banner for newer version 1.3.0")
	}

	// 3. Manual checkForUpdates preserves pending verified Android APK when offline.
	uiCh := make(chan func(), 16)
	app.postUI = func(fn func()) { uiCh <- fn }
	drain := func() {
		for {
			select {
			case fn := <-uiCh:
				fn()
			default:
				return
			}
		}
	}
	app.checkUpdateFn = func(context.Context) (*updateInfo, error) {
		return nil, errors.New("offline")
	}
	app.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
		return &updateInfo{Version: "1.4.0", PendingPath: "/cache/updates/folio-1.4.0.apk", APKSize: 10 << 20}, true
	}
	app.checkForUpdates()
	deadline := time.Now().Add(2 * time.Second)
	for app.updateSnapshot().phase == updateChecking && time.Now().Before(deadline) {
		drain()
		time.Sleep(10 * time.Millisecond)
	}
	drain()
	st := app.updateSnapshot()
	if st.phase != updateAvailable || st.info == nil || st.info.PendingPath == "" {
		t.Fatalf("expected manual check offline to preserve pending APK, got %+v", st)
	}

	// 4. Update install error when Settings closed surfaces error toast with "查看更新".
	app.preferencesOpen = false
	app.installUpdateFn = func(context.Context, *updateInfo, func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{}, errors.New("网络中断")
	}
	app.installUpdate()
	deadline = time.Now().Add(2 * time.Second)
	for app.updateSnapshot().phase == updateDownloading && time.Now().Before(deadline) {
		drain()
		time.Sleep(10 * time.Millisecond)
	}
	drain()
	if !app.messageError || app.toastActionLabel != "查看更新" {
		t.Fatalf("expected error toast with 查看更新 when Settings closed: err=%v msg=%q action=%q", app.messageError, app.message, app.toastActionLabel)
	}
	app.toastActionFn()
	if !app.preferencesOpen || app.settingsUpdateReq == 0 {
		t.Fatalf("expected 查看更新 action to open Settings and bump settingsUpdateReq: open=%v req=%d", app.preferencesOpen, app.settingsUpdateReq)
	}

	// 5. Command palette pruning + appearance switch triggers notifyAll (canvas/pdf/ink channels).
	app.preferencesOpen = false
	app.setLibrary(notebook.Library{Books: []notebook.Book{bookNoPDF}}, bookNoPDF.ID)
	app.settings.Appearance = "light"
	app.mode = canvasMode
	var cache commandPaletteCache
	items := app.commandPaletteItems(false, &cache)
	for _, it := range items {
		switch it.ID {
		case "cmd:mode-split", "cmd:mode-pdf", "cmd:pdf-margin", "cmd:pdf-night", "cmd:scope-all", "cmd:theme-light":
			t.Fatalf("expected %q pruned from command palette", it.ID)
		}
	}

	// 6. Mobile settings hide desktop-only wheel gesture rows.
	app.openPreferences()
	tester := ui.NewTester(app.view, 480, 800)
	defer tester.Close()
	tester.Frame()
	settleMobileOverlay(tester)
	if err := tester.Click("展开或折叠快捷键设置"); err != nil {
		t.Fatalf("expand mobile shortcut settings: %v", err)
	}
	if tester.HasText("横向移动画布 / 窗口") || tester.HasText("缩放画布 / PDF") {
		t.Fatalf("expected desktop wheel modifier rows hidden on touch UI; texts=%v", tester.Texts())
	}
	if !tester.HasText("连接外接键盘时可用快捷键") {
		t.Fatalf("expected mobile shortcut summary copy; texts=%v", tester.Texts())
	}
	// Switching theme via Command Palette updates canvas/pdf/ink channels via notifyAll().
	app.preferencesOpen = false
	app.notify()
	tester.Frame()
	beforeCanvas := app.canvasRev.Peek()
	beforePDF := app.pdfRev.Peek()
	beforeInk := app.inkRev.Peek()
	app.runCommandPaletteItem("cmd:theme-dark")
	if app.canvasRev.Peek() <= beforeCanvas || app.pdfRev.Peek() <= beforePDF || app.inkRev.Peek() <= beforeInk {
		t.Fatalf("expected theme change via command palette to notifyAll: canvas %d->%d pdf %d->%d ink %d->%d",
			beforeCanvas, app.canvasRev.Peek(), beforePDF, app.pdfRev.Peek(), beforeInk, app.inkRev.Peek())
	}
}

func TestDesktopSettingsRootOverlayModalAndFocusTrap(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	bookA := notebook.Book{
		ID:    "book-a",
		Title: "笔记本甲",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "卡片一", Body: "正文"}},
	}
	bookB := notebook.Book{
		ID:    "book-b",
		Title: "笔记本乙",
		Roots: []string{"n2"},
		Notes: []notebook.Note{{ID: "n2", Title: "卡片二", Body: "正文"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{bookA, bookB}}, bookA.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()
	settleFrames(tester, 400*time.Millisecond)

	// Record sidebar collapse button position before opening Settings.
	collapseRect, ok := tester.Find("折叠侧边栏")
	if !ok {
		t.Fatalf("expected 折叠侧边栏 in desktop sidebar; texts=%v", tester.Texts())
	}

	// Focus and click the sidebar Settings trigger.
	if err := tester.Focus("设置"); err != nil {
		t.Fatalf("focus 设置: %v", err)
	}
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("click 设置: %v", err)
	}
	settleFrames(tester, 400*time.Millisecond)
	if !app.preferencesOpen {
		t.Fatal("expected Settings open after clicking sidebar trigger")
	}
	if app.activeOverlayDepth == 0 {
		t.Fatal("expected trackOverlayMount to increment activeOverlayDepth for desktop Settings")
	}

	// Verify settings-card is centered in the full 1280px window (cardW=640 => X in [320, 960]),
	// NOT shifted into main-surface (which starts at X=240 and centers at X=760).
	closeRect, ok := tester.Find("关闭设置")
	if !ok {
		t.Fatalf("expected 关闭设置 button inside settings-card; texts=%v", tester.Texts())
	}
	if closeRect.X+closeRect.W > 965 || closeRect.X < 880 {
		t.Fatalf("expected 关闭设置 near right edge of 640px centered card (x~916..946), got %+v", closeRect)
	}

	// Verify clicking the dimmed sidebar area (directly over 折叠侧边栏) dismisses Settings
	// via settings-scrim instead of collapsing the sidebar.
	tester.ClickAt(ui.Point{X: collapseRect.X + collapseRect.W/2, Y: collapseRect.Y + collapseRect.H/2})
	settleFrames(tester, 400*time.Millisecond)
	if app.preferencesOpen {
		t.Fatal("expected clicking dimmed sidebar area to dismiss Settings via settings-scrim")
	}
	if app.settings.SidebarCollapsed {
		t.Fatal("expected dimmed sidebar click not to collapse sidebar")
	}
	if app.activeOverlayDepth != 0 {
		t.Fatalf("expected activeOverlayDepth=0 after dismissing Settings, got %d", app.activeOverlayDepth)
	}

	// Reopen Settings from the sidebar trigger and verify Tab focus trap + Escape focus restoration.
	if err := tester.Focus("设置"); err != nil {
		t.Fatalf("refocus 设置: %v", err)
	}
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("reopen 设置: %v", err)
	}
	settleFrames(tester, 400*time.Millisecond)
	if !app.preferencesOpen {
		t.Fatal("expected Settings reopened")
	}

	// Background sidebar items must be inert in the accessibility tree while modal is open.
	if _, visible := tester.AccessNamed("折叠侧边栏"); visible {
		t.Fatal("expected background sidebar control 折叠侧边栏 inert while desktop Settings modal is open")
	}

	// Tab cycling must stay inside settings-card and never focus sidebar/canvas controls.
	for i := 0; i < 20; i++ {
		if tester.Focused("设置") || tester.Focused("折叠侧边栏") || tester.Focused("视图样式：卡片树") {
			t.Fatalf("Tab step %d escaped Settings modal to background control", i)
		}
		tester.Key(0, ui.KeyTab)
		tester.Frame()
	}

	// Pressing Escape closes Settings via OverlayShortcut and restores focus to trigger.
	tester.Key(0, ui.KeyEscape)
	settleFrames(tester, 400*time.Millisecond)
	if app.preferencesOpen {
		t.Fatal("expected Escape to close desktop Settings modal")
	}
	if app.activeOverlayDepth != 0 {
		t.Fatalf("expected activeOverlayDepth=0 after Escape, got %d", app.activeOverlayDepth)
	}
	if !tester.Focused("设置") {
		t.Fatal("expected focus restored to sidebar 设置 button after closing desktop Settings")
	}

	// Wide empty-state layout uses the same root ui.Overlay().Modal() host.
	app.setLibrary(notebook.Library{}, "")
	app.notify()
	settleFrames(tester, 400*time.Millisecond)

	app.openPreferences()
	settleFrames(tester, 400*time.Millisecond)
	if !app.preferencesOpen || app.activeOverlayDepth == 0 {
		t.Fatalf("expected empty-state desktop Settings in root overlay, open=%v depth=%d", app.preferencesOpen, app.activeOverlayDepth)
	}
	tester.Key(0, ui.KeyTab)
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	settleFrames(tester, 400*time.Millisecond)
	if app.preferencesOpen || app.activeOverlayDepth != 0 {
		t.Fatalf("expected Escape to close empty-state Settings cleanly, open=%v depth=%d", app.preferencesOpen, app.activeOverlayDepth)
	}

	assertReactiveClean(t, tester)
}

func TestSettingsPreviewModalGuards(t *testing.T) {
	openers := []struct {
		name string
		fn   func(*workspace)
	}{
		{"openPreferences", (*workspace).openPreferences},
		{"openPreferencesAtStorage", (*workspace).openPreferencesAtStorage},
		{"openPreferencesAtUpdate", (*workspace).openPreferencesAtUpdate},
	}

	for _, tc := range openers {
		t.Run(tc.name+"/imagePreview", func(t *testing.T) {
			app := &workspace{preview: "img-1.png"}
			tc.fn(app)
			if app.preferencesOpen {
				t.Fatalf("%s opened Settings while image preview was active", tc.name)
			}
		})
		t.Run(tc.name+"/figraPreview", func(t *testing.T) {
			app := &workspace{figraPreview: "figra-spec"}
			tc.fn(app)
			if app.preferencesOpen {
				t.Fatalf("%s opened Settings while Figra preview was active", tc.name)
			}
		})
		t.Run(tc.name+"/editing", func(t *testing.T) {
			app := &workspace{editMode: editNote}
			tc.fn(app)
			if app.preferencesOpen {
				t.Fatalf("%s opened Settings while editing", tc.name)
			}
		})
	}
}
