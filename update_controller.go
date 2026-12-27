package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type updatePhase uint8

const (
	updateIdle updatePhase = iota
	updateChecking
	updateUpToDate
	updateNoRelease
	updateAvailable
	updateDownloading
	updateRelaunchRequired
	updatePermissionRequired
	updateDeferredForeground
	updateInstallerLaunched
	updateError
)

const (
	autoUpdateCheckDelay    = 2 * time.Second
	autoUpdateCheckInterval = 12 * time.Hour
)

type updateUIState struct {
	phase      updatePhase
	info       *updateInfo
	downloaded int64
	total      int64
	errText    string
}

func (st updateUIState) hasAttention() bool {
	switch st.phase {
	case updateAvailable, updateRelaunchRequired, updateDeferredForeground:
		return true
	case updatePermissionRequired:
		return st.info != nil && st.info.PendingPath != ""
	default:
		return false
	}
}

func (st updateUIState) showsBanner() bool {
	switch st.phase {
	case updateAvailable, updateRelaunchRequired:
		return true
	case updatePermissionRequired:
		return st.info != nil && st.info.PendingPath != ""
	default:
		return false
	}
}

func (a *workspace) updateSnapshot() updateUIState {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	st := a.update
	if st.info != nil {
		cp := *st.info
		st.info = &cp
	}
	return st
}

func (a *workspace) updateViewState() (updateUIState, bool) {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	st := a.update
	if st.info != nil {
		cp := *st.info
		st.info = &cp
	}
	return st, a.updateBannerDismissed
}

func (a *workspace) hasUpdateBadge() bool {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	return a.update.hasAttention()
}

func (a *workspace) dismissUpdateBanner() {
	var ver string
	a.updateMu.Lock()
	a.updateBannerDismissed = true
	if a.update.info != nil {
		ver = strings.TrimSpace(a.update.info.Version)
	}
	a.updateMu.Unlock()
	if ver != "" && a.settings.DismissedUpdateVersion != ver && !a.settingsLoadFailed {
		next := a.settings
		next.DismissedUpdateVersion = ver
		a.settings = next
		if a.store != nil {
			if err := a.store.SaveSettings(next); err != nil {
				log.Printf("folio warning: save dismissedUpdateVersion %q: %v", ver, err)
			}
		}
	}
}

func (a *workspace) setUpdateState(fn func(*updateUIState)) {
	a.setUpdateStateAndProgress(fn, nil)
}

func (a *workspace) setUpdateStateAndProgress(fn func(*updateUIState), onApplied func()) {
	apply := func() {
		a.updateMu.Lock()
		fn(&a.update)
		a.updateMu.Unlock()
		if onApplied != nil {
			onApplied()
		}
	}
	if win := a.window(); win != nil {
		win.Update(func() {
			apply()
			a.notify()
		})
		return
	}
	if a.hasUI() {
		a.updateUI(func() {
			apply()
		})
		return
	}
	apply()
	if c := a.uiCtx; c != nil {
		c.Post(func() { a.notify() })
	}
}

func (a *workspace) scheduleAutoCheckUpdates() {
	go func() {
		time.Sleep(autoUpdateCheckDelay)
		a.maybeAutoCheckUpdates()
	}()
}

func (a *workspace) readLastUpdateCheckUnix() int64 {
	if a.window() != nil && a.store != nil {
		if s, err := a.store.ReadSettings(); err == nil {
			return s.LastUpdateCheckUnix
		}
		return 0
	}
	return a.settings.LastUpdateCheckUnix
}

func (a *workspace) recordUpdateCheckUnix(nowUnix int64) {
	apply := func() {
		if a.settings.LastUpdateCheckUnix >= nowUnix {
			return
		}
		next := a.settings
		next.LastUpdateCheckUnix = nowUnix
		a.settings = next
		if a.store != nil && !a.settingsLoadFailed {
			if err := a.store.SaveSettings(next); err != nil {
				log.Printf("folio warning: save lastUpdateCheckUnix %d: %v", nowUnix, err)
			}
		}
	}
	if a.hasUI() {
		a.updateUI(apply)
		return
	}
	apply()
}

func (a *workspace) isNetworkOnline() bool {
	if a.isOnlineFn != nil {
		return a.isOnlineFn()
	}
	// mygo.Network.Status() requires App.Run to have started; skip it in headless tests.
	if a.window() == nil {
		return true
	}
	return mygo.Network.Status().Online
}

func (a *workspace) maybeAutoCheckUpdates() {
	a.updateMu.Lock()
	if a.update.phase != updateIdle || a.autoCheckRunning {
		a.updateMu.Unlock()
		return
	}
	a.autoCheckRunning = true
	startDownloadGen := a.updateDownloadGen
	pendingFn := a.checkPendingAndroidUpdateFn
	if pendingFn == nil && runtime.GOOS == "android" {
		pendingFn = checkPendingAndroidUpdate
	}
	checkFn := a.checkUpdateFn
	if checkFn == nil {
		checkFn = checkAppUpdate
	}
	a.updateMu.Unlock()

	defer func() {
		a.updateMu.Lock()
		a.autoCheckRunning = false
		a.updateMu.Unlock()
	}()

	// 1. On Android, check first for an already-downloaded verified pending APK
	// (e.g. after Android restarted the app when granting Unknown Sources permission).
	// Keep continuing into the throttled remote check below so newer releases can
	// still supersede an abandoned pending APK when online.
	var (
		pendingInfo  *updateInfo
		pendingPhase updatePhase
	)
	if pendingFn != nil {
		if found, canInstallNow := pendingFn(); found != nil {
			pendingCopy := *found
			pendingInfo = &pendingCopy
			cp := *found
			pendingPhase = updateAvailable
			if !canInstallNow {
				pendingPhase = updatePermissionRequired
			}
			a.setUpdateState(func(st *updateUIState) {
				if st.phase != updateIdle {
					return
				}
				*st = updateUIState{
					phase: pendingPhase,
					info:  &cp,
				}
				a.updateBannerDismissed = false
			})
		}
	}

	// 2. Throttle automatic background checks to once every 12 hours.
	lastCheckUnix := a.readLastUpdateCheckUnix()
	if lastCheckUnix > 0 && time.Since(time.Unix(lastCheckUnix, 0)) < autoUpdateCheckInterval {
		return
	}

	// 3. Avoid unnecessary requests while offline.
	if !a.isNetworkOnline() {
		return
	}

	// 4. Run a silent check: persist timestamp on success (including up-to-date
	// and errNoPublishedRelease), stay completely silent on network errors.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := checkFn(ctx)
	if err != nil && !errors.Is(err, errNoPublishedRelease) {
		return
	}
	a.recordUpdateCheckUnix(time.Now().Unix())
	if info == nil {
		return
	}
	if pendingInfo != nil && compareSemver(info.Version, pendingInfo.Version) <= 0 {
		return
	}
	cp := *info
	a.setUpdateState(func(st *updateUIState) {
		if a.updateDownloadGen != startDownloadGen {
			return
		}
		canReplace := st.phase == updateIdle || st.phase == updateUpToDate || st.phase == updateNoRelease
		if !canReplace && pendingInfo != nil {
			canReplace = st.phase == pendingPhase &&
				st.info != nil &&
				st.info.Version == pendingInfo.Version &&
				st.info.PendingPath == pendingInfo.PendingPath
		}
		if !canReplace {
			return
		}
		*st = updateUIState{
			phase: updateAvailable,
			info:  &cp,
		}
		a.updateBannerDismissed = cp.Version != "" && cp.Version == a.settings.DismissedUpdateVersion
	})
}

func (a *workspace) checkForUpdates() {
	a.updateMu.Lock()
	if a.update.phase == updateChecking || a.update.phase == updateDownloading {
		a.updateMu.Unlock()
		return
	}
	a.update = updateUIState{phase: updateChecking}
	checkFn := a.checkUpdateFn
	if checkFn == nil {
		checkFn = checkAppUpdate
	}
	pendingFn := a.checkPendingAndroidUpdateFn
	if pendingFn == nil && runtime.GOOS == "android" {
		pendingFn = checkPendingAndroidUpdate
	}
	a.updateMu.Unlock()
	a.notify()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		info, err := checkFn(ctx)
		var pendingInfo *updateInfo
		var canInstallNow bool
		if pendingFn != nil {
			pendingInfo, canInstallNow = pendingFn()
		}
		a.setUpdateState(func(st *updateUIState) {
			switch {
			case errors.Is(err, errNoPublishedRelease):
				*st = updateUIState{phase: updateNoRelease}
			case err != nil && pendingInfo != nil:
				cp := *pendingInfo
				targetPhase := updateAvailable
				if !canInstallNow {
					targetPhase = updatePermissionRequired
				}
				*st = updateUIState{
					phase: targetPhase,
					info:  &cp,
				}
				a.updateBannerDismissed = false
			case err != nil:
				*st = updateUIState{
					phase:   updateError,
					errText: summarizeUpdateError(err),
				}
			case info == nil:
				*st = updateUIState{phase: updateUpToDate}
			default:
				cp := *info
				if pendingInfo != nil && pendingInfo.Version == cp.Version {
					cp.PendingPath = pendingInfo.PendingPath
				}
				*st = updateUIState{
					phase: updateAvailable,
					info:  &cp,
				}
				a.updateBannerDismissed = false
			}
		})
		if (err == nil || errors.Is(err, errNoPublishedRelease)) && a.window() != nil {
			a.recordUpdateCheckUnix(time.Now().Unix())
		}
	}()
}

func (a *workspace) isDownloadSuperseded(gen uint64) bool {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	return a.updateDownloadGen != gen || a.updateCanceledGen == gen
}

func (a *workspace) cancelUpdateDownload() {
	a.updateMu.Lock()
	if a.update.phase != updateDownloading {
		a.updateMu.Unlock()
		return
	}
	cancel := a.updateCancel
	a.updateCancel = nil
	a.updateCanceledGen = a.updateDownloadGen
	info := a.update.info
	a.update = updateUIState{
		phase: updateAvailable,
		info:  info,
	}
	a.updateMu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.clearUpdateProgress()
	if win := a.window(); win != nil {
		win.Update(func() { a.notify() })
	}
}

func (a *workspace) installUpdate() {
	ctx, cancel := context.WithCancel(context.Background())
	a.updateMu.Lock()
	if a.update.phase == updateChecking || a.update.phase == updateDownloading || a.update.info == nil {
		a.updateMu.Unlock()
		cancel()
		return
	}
	a.updateDownloadGen++
	gen := a.updateDownloadGen
	a.updateCancel = cancel
	infoCopy := *a.update.info
	a.update = updateUIState{
		phase: updateDownloading,
		info:  &infoCopy,
	}
	installFn := a.installUpdateFn
	if installFn == nil {
		installFn = installAppUpdate
	}
	a.updateMu.Unlock()
	a.setUpdateProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
	a.notify()

	go func() {
		defer cancel()

		var (
			progMu     sync.Mutex
			lastReport time.Time
			lastPct    = -1
		)
		progress := func(downloaded, total int64) {
			progMu.Lock()
			now := time.Now()
			pct := -1
			if total > 0 {
				pct = int(min(100, max(0, downloaded*100/total)))
			}
			shouldPublish := lastReport.IsZero() ||
				(pct >= 0 && pct != lastPct) ||
				(total > 0 && downloaded >= total) ||
				now.Sub(lastReport) >= 120*time.Millisecond
			if !shouldPublish {
				progMu.Unlock()
				return
			}
			lastReport = now
			lastPct = pct
			progMu.Unlock()

			applied := false
			a.setUpdateStateAndProgress(func(st *updateUIState) {
				if st.phase != updateDownloading || a.updateDownloadGen != gen || a.updateCanceledGen == gen {
					return
				}
				st.downloaded = downloaded
				st.total = total
				applied = true
			}, func() {
				if applied {
					a.setUpdateProgress(fractionProgressBar(downloaded, total))
				}
			})
		}

		res, err := installFn(ctx, &infoCopy, progress)
		completed := false
		a.setUpdateStateAndProgress(func(st *updateUIState) {
			if a.updateDownloadGen == gen {
				a.updateCancel = nil
			}
			if a.updateDownloadGen != gen || a.updateCanceledGen == gen {
				return
			}
			completed = true
			if res.PendingPath != "" {
				infoCopy.PendingPath = res.PendingPath
			}
			if err != nil {
				*st = updateUIState{
					phase:   updateError,
					info:    &infoCopy,
					errText: summarizeUpdateError(err),
				}
				return
			}
			if st.info == nil {
				st.info = &infoCopy
			} else if res.PendingPath != "" {
				st.info.PendingPath = res.PendingPath
			}
			switch {
			case res.RelaunchRequired:
				st.phase = updateRelaunchRequired
			case res.PermissionRequired:
				st.phase = updatePermissionRequired
				a.updateBannerDismissed = false
			case res.DeferredUntilForeground:
				st.phase = updateDeferredForeground
			case res.FallbackURL != "":
				st.phase = updateAvailable
			default:
				st.phase = updateInstallerLaunched
			}
		}, func() {
			if completed {
				a.clearUpdateProgress()
				if err != nil && !a.preferencesOpen {
					a.showErrorAction(summarizeUpdateError(err), "查看更新", a.openPreferencesAtUpdate)
				}
			}
		})
		if err == nil && res.FallbackURL != "" && ui.SafeToOpen(res.FallbackURL) && !a.isDownloadSuperseded(gen) {
			urlToOpen := res.FallbackURL
			a.updateUI(func() {
				if a.uiCtx != nil {
					a.uiCtx.OpenURL(urlToOpen)
				}
			})
		}
	}()
}

func (a *workspace) relaunchApp() {
	if a.busy || a.editing() {
		a.showMessage("当前有导入、备份或编辑正在进行，请完成后再重启", true)
		a.notify()
		return
	}
	if err := a.flushPendingWrites(); err != nil {
		a.showError(err)
		a.notify()
		return
	}
	if a.relaunchFn != nil {
		a.relaunchFn()
		return
	}
	mygo.App.Relaunch()
}

func summarizeUpdateError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errDownloadStalled) {
		return errDownloadStalled.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "连接超时，请检查网络连接后重试"
	}
	if errors.Is(err, context.Canceled) {
		return "已取消更新操作"
	}
	return friendlyError(err)
}

func (a *workspace) onAndroidInstallState(raw []byte) {
	var payload struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return
	}
	var (
		nextPhase updatePhase
		errText   string
	)
	switch payload.Status {
	case "permission_required":
		nextPhase = updatePermissionRequired
	case "launched":
		nextPhase = updateInstallerLaunched
	case "error":
		nextPhase = updateError
		if msg := strings.TrimSpace(payload.Error); msg != "" {
			errText = summarizeUpdateError(errors.New(msg))
		} else {
			errText = "无法启动系统安装程序，请稍后重试"
		}
	default:
		return
	}
	a.setUpdateStateAndProgress(func(st *updateUIState) {
		st.phase = nextPhase
		st.errText = errText
		if nextPhase == updatePermissionRequired {
			a.updateBannerDismissed = false
		}
	}, func() {
		if nextPhase == updateError && !a.preferencesOpen {
			a.showErrorAction(errText, "查看更新", a.openPreferencesAtUpdate)
		}
	})
}
