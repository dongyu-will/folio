//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

var (
	windowsPDFExecCache = newPDFExecPathCache(nil)
	windowsPDFMetaCache = newPDFCLIMetaCache(pdfCLIMetaCacheMaxEntries)
)

func closePDFRendererCachePlatform() {
	windowsPDFExecCache.reset()
	windowsPDFMetaCache.reset()
	windowsWinRTDisabled.Store(false)
}

func renderPDFPlatform(ctx context.Context, path string, page, maxSide int, output string, background bool) (pdfRenderResult, error) {
	return renderWindowsPDFWithFallback(ctx, windowsPDFRenderBackends{
		helperPath:    windowsPDFHelperPath,
		lookPath:      windowsPDFExecCache.lookPath,
		winrtDisabled: &windowsWinRTDisabled,
		runHelper: func(ctx context.Context, helper string) (pdfRenderResult, error) {
			return pdfDaemonSlotFor(background).render(ctx, helper, path, page, maxSide, output)
		},
		runWinRT: func(ctx context.Context, ps string) (pdfRenderResult, error) {
			return pdfDaemonSlotFor(background).render(ctx, ps, path, page, maxSide, output,
				"-NoProfile", "-NonInteractive", "-NoLogo", "-WindowStyle", "Hidden", "-Command", winrtPowerShellDaemonScript)
		},
		runMutool: func(ctx context.Context, mutool string) (pdfRenderResult, error) {
			return renderWithMutool(ctx, mutool, path, page, maxSide, output)
		},
		runPdftoppm: func(ctx context.Context, pdftoppm string) (pdfRenderResult, error) {
			return renderWithPdftoppm(ctx, pdftoppm, path, page, maxSide, output)
		},
	})
}

func searchPDFPlatform(ctx context.Context, docPath, query string, maxHits int) ([]pdfSearchHit, bool) {
	return searchPDFDaemon(ctx, windowsPDFHelperPath(), docPath, query, maxHits)
}

func windowsPDFHelperPath() string {
	return findPDFHelperBinary("windows", "mgnote-pdf.exe", true)
}

func hiddenWindowsCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func renderWithMutool(ctx context.Context, mutool, path string, page, maxSide int, output string) (pdfRenderResult, error) {
	meta := windowsPDFMetaCache.getOrProbe("mutool", path, func() (pdfCLIMeta, bool) {
		infoOut, err := hiddenWindowsCmd(ctx, mutool, "info", "-M", path).CombinedOutput()
		if ctx.Err() != nil {
			return pdfCLIMeta{}, false
		}
		count, w, h := parseMutoolInfoOutput(string(infoOut))
		return pdfCLIMeta{count: count, width: w, height: h}, err == nil && count > 0
	})
	if err := ctx.Err(); err != nil {
		return pdfRenderResult{}, err
	}
	count, w, h := meta.count, meta.width, meta.height
	dpi := 144
	if maxPts := max(w, h); maxPts > 0 && maxSide > 0 {
		dpi = clampInt(int(float32(maxSide)*72.0/maxPts+0.5), 48, 300)
	}
	out, err := hiddenWindowsCmd(ctx, mutool, "draw", "-o", output, "-r", strconv.Itoa(dpi), path, strconv.Itoa(page+1)).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return pdfRenderResult{}, errors.New(msg)
		}
		return pdfRenderResult{}, err
	}
	if count == 0 {
		count = page + 1
	}
	return pdfRenderResult{Count: count, Width: w, Height: h}, nil
}

func renderWithPdftoppm(ctx context.Context, pdftoppm, path string, page, maxSide int, output string) (pdfRenderResult, error) {
	meta := windowsPDFMetaCache.getOrProbe("pdfinfo", path, func() (pdfCLIMeta, bool) {
		pdfinfo, err := windowsPDFExecCache.lookPath("pdfinfo")
		if err != nil {
			return pdfCLIMeta{}, false
		}
		infoOut, err := hiddenWindowsCmd(ctx, pdfinfo, path).CombinedOutput()
		if err != nil || ctx.Err() != nil {
			return pdfCLIMeta{}, false
		}
		count, w, h := parsePDFInfoOutput(string(infoOut))
		return pdfCLIMeta{count: count, width: w, height: h}, count > 0
	})
	if err := ctx.Err(); err != nil {
		return pdfRenderResult{}, err
	}
	count, w, h := meta.count, meta.width, meta.height
	prefix := strings.TrimSuffix(output, filepath.Ext(output))
	out, err := hiddenWindowsCmd(ctx, pdftoppm,
		"-png", "-singlefile",
		"-f", strconv.Itoa(page+1),
		"-l", strconv.Itoa(page+1),
		"-scale-to", strconv.Itoa(max(120, maxSide)),
		path, prefix,
	).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return pdfRenderResult{}, errors.New(msg)
		}
		return pdfRenderResult{}, err
	}
	generated := prefix + ".png"
	if generated != output {
		_ = os.Rename(generated, output)
	}
	if count == 0 {
		count = page + 1
	}
	return pdfRenderResult{Count: count, Width: w, Height: h}, nil
}

const winrtPowerShellDaemonScript = `
$ErrorActionPreference = 'Stop'
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[Console]::InputEncoding = $utf8NoBom
[Console]::OutputEncoding = $utf8NoBom
$OutputEncoding = $utf8NoBom
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Data.Pdf.PdfDocument, Windows.Data.Pdf, ContentType=WindowsRuntime]
$null = [Windows.Storage.StorageFile, Windows.Storage, ContentType=WindowsRuntime]
$null = [Windows.Storage.Streams.InMemoryRandomAccessStream, Windows.Storage.Streams, ContentType=WindowsRuntime]
$null = [Windows.Data.Pdf.PdfPageRenderOptions, Windows.Data.Pdf, ContentType=WindowsRuntime]
$null = [System.IO.WindowsRuntimeStreamExtensions]

$asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
  $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`1" + `'
})[0]
$asTaskAction = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
  $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncAction'
})[0]
if ($null -eq $asTaskGeneric -or $null -eq $asTaskAction) {
  throw "WinRT AsTask unavailable"
}

function Await-Async($op, [type]$resType) {
  $m = $asTaskGeneric.MakeGenericMethod($resType)
  $t = $m.Invoke($null, @($op))
  return $t.GetAwaiter().GetResult()
}
function Await-Action($op) {
  $t = $asTaskAction.Invoke($null, @($op))
  $t.GetAwaiter().GetResult()
}

$cachedPath = $null
$cachedDoc = $null
$cachedAttrs = $null

while (($line = [Console]::In.ReadLine()) -ne $null) {
  if ([string]::IsNullOrWhiteSpace($line)) { continue }
  try {
    $req = ConvertFrom-Json $line
    $fi = Get-Item -LiteralPath $req.path
    $attrKey = "$($fi.Length):$($fi.LastWriteTimeUtc.Ticks)"
    if ($cachedDoc -eq $null -or $cachedPath -ne $req.path -or $cachedAttrs -ne $attrKey) {
      $sf = Await-Async ([Windows.Storage.StorageFile]::GetFileFromPathAsync($req.path)) ([Windows.Storage.StorageFile])
      $cachedDoc = Await-Async ([Windows.Data.Pdf.PdfDocument]::LoadFromFileAsync($sf)) ([Windows.Data.Pdf.PdfDocument])
      $cachedPath = $req.path
      $cachedAttrs = $attrKey
    }
    $count = [int]$cachedDoc.PageCount
    $idx = [uint32]$req.page
    if ($idx -ge $cachedDoc.PageCount) {
      throw "页码超出范围"
    }
    $p = $cachedDoc.GetPage($idx)
    try {
      $sz = $p.Size
      $w = [double]$sz.Width
      $h = [double]$sz.Height
      $scale = [double]$req.maxSide / [Math]::Max($w, $h)
      $dw = [uint32][Math]::Max(1, [Math]::Ceiling($w * $scale))
      $dh = [uint32][Math]::Max(1, [Math]::Ceiling($h * $scale))
      $mem = New-Object Windows.Storage.Streams.InMemoryRandomAccessStream
      try {
        $opts = New-Object Windows.Data.Pdf.PdfPageRenderOptions
        $opts.DestinationWidth = $dw
        $opts.DestinationHeight = $dh
        Await-Action ($p.RenderToStreamAsync($mem, $opts))
        $mem.Seek(0)
        $bytes = New-Object byte[] $mem.Size
        $stream = [System.IO.WindowsRuntimeStreamExtensions]::AsStream($mem)
        [void]$stream.Read($bytes, 0, $bytes.Length)
        [System.IO.File]::WriteAllBytes($req.output, $bytes)
      } finally {
        $mem.Dispose()
      }
      $resp = @{ count = $count; width = $w; height = $h } | ConvertTo-Json -Compress
      [Console]::Out.WriteLine($resp)
    } finally {
      $p.Dispose()
    }
  } catch {
    $resp = @{ error = $_.Exception.Message } | ConvertTo-Json -Compress
    [Console]::Out.WriteLine($resp)
  }
  [Console]::Out.Flush()
}
`
