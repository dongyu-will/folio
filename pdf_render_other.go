//go:build !windows

package main

import (
	"context"
	"errors"
	"runtime"
	"time"

	"github.com/dongyu-will/folio/internal/androidopen"
	"github.com/egoist/mygo"
)

func closePDFRendererCachePlatform() {
	windowsWinRTDisabled.Store(false)
	if runtime.GOOS == "android" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = mygo.Native(androidopen.PluginID).Call(ctx, "closePDFCache", nil, nil)
		cancel()
	}
}

func renderPDFPlatform(ctx context.Context, path string, page, maxSide int, output string, background bool) (pdfRenderResult, error) {
	switch runtime.GOOS {
	case "android":
		var result pdfRenderResult
		args := map[string]any{"path": path, "output": output, "page": page, "maxSide": maxSide, "background": background}
		err := mygo.Native(androidopen.PluginID).Call(ctx, "renderPDF", args, &result)
		return result, err
	case "darwin":
		renderer := pdfRendererPath()
		if renderer == "" {
			return pdfRenderResult{}, errors.New("找不到 PDFKit 渲染器")
		}
		return pdfDaemonSlotFor(background).render(ctx, renderer, path, page, maxSide, output)
	default:
		return pdfRenderResult{}, errors.New("PDF 渲染支持 Android、macOS 和 Windows")
	}
}

func searchPDFPlatform(ctx context.Context, docPath, query string, maxHits int) ([]pdfSearchHit, bool) {
	if runtime.GOOS != "darwin" {
		return nil, false
	}
	return searchPDFDaemon(ctx, pdfRendererPath(), docPath, query, maxHits)
}

func pdfRendererPath() string {
	return findPDFHelperBinary("darwin", "mgnote-pdf", false)
}
