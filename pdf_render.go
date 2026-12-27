package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type pageRef struct {
	document string
	page     int
}

type renderedPDFPage struct {
	light, night  *ui.Bitmap
	nightReleased bool
	raster        *image.RGBA
	count         int
	side          int
	failedSide    int
	aspect        float32
	err           error
}

func (p renderedPDFPage) aspectRatio() float32 {
	if p.aspect > 0 {
		return p.aspect
	}
	if p.light != nil {
		w, h := p.light.Size()
		return float32(h) / float32(max(1, w))
	}
	return 1.414
}

type pdfRenderResult struct {
	Count  int            `json:"count"`
	Error  string         `json:"error"`
	Width  float32        `json:"width"`
	Height float32        `json:"height"`
	Hits   []pdfSearchHit `json:"hits,omitempty"`
}

type pdfDaemonRequest struct {
	Action  string `json:"action,omitempty"`
	Path    string `json:"path"`
	Page    *int   `json:"page,omitempty"`
	MaxSide int    `json:"maxSide,omitempty"`
	Output  string `json:"output,omitempty"`
	Query   string `json:"query,omitempty"`
	MaxHits int    `json:"maxHits,omitempty"`
}

const pdfBackgroundPoolSize = 3

type darwinPDFSlot = pdfDaemonSlot

type pdfDaemonSlot struct {
	mu           sync.Mutex
	rendererPath string
	rendererArgs string
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	reader       *bufio.Reader
	done         chan struct{}
	timer        *time.Timer
	gen          uint64
	idleTTL      time.Duration
}

// detachLocked closes pipes and kills the child process without waiting for exit
// while holding s.mu, so unrelated workers and close/cancel callers never stall.
func (s *pdfDaemonSlot) detachLocked() chan struct{} {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.gen++
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	done := s.done
	s.cmd = nil
	s.reader = nil
	s.done = nil
	s.rendererPath = ""
	s.rendererArgs = ""
	return done
}

func (s *pdfDaemonSlot) close() {
	s.mu.Lock()
	done := s.detachLocked()
	s.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (s *pdfDaemonSlot) startLocked(renderer string, args []string) error {
	if len(args) == 0 {
		args = []string{"--daemon"}
	}
	argsKey := fmt.Sprintf("%q", args)
	if s.cmd != nil && s.rendererPath == renderer && s.rendererArgs == argsKey {
		select {
		case <-s.done:
			s.detachLocked()
		default:
			return nil
		}
	} else if s.cmd != nil {
		s.detachLocked()
	}

	cmd := exec.Command(renderer, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return err
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	s.rendererPath = renderer
	s.rendererArgs = argsKey
	s.cmd = cmd
	s.stdin = stdin
	s.reader = bufio.NewReader(stdout)
	s.done = done
	return nil
}

func (s *pdfDaemonSlot) scheduleIdleLocked() {
	if s.timer != nil {
		s.timer.Stop()
	}
	ttl := s.idleTTL
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	gen := s.gen
	s.timer = time.AfterFunc(ttl, func() {
		var done chan struct{}
		s.mu.Lock()
		if s.gen == gen {
			done = s.detachLocked()
		}
		s.mu.Unlock()
		if done != nil {
			<-done
		}
	})
}

func (s *pdfDaemonSlot) request(ctx context.Context, renderer string, args []string, req pdfDaemonRequest) (pdfRenderResult, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return pdfRenderResult{}, err
	}
	payload = append(payload, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}

	for range 2 {
		if err := ctx.Err(); err != nil {
			return pdfRenderResult{}, err
		}
		if err := s.startLocked(renderer, args); err != nil {
			break
		}
		if _, err := s.stdin.Write(payload); err != nil {
			s.detachLocked()
			continue
		}
		type lineResult struct {
			line []byte
			err  error
		}
		ch := make(chan lineResult, 1)
		reader := s.reader
		go func() {
			line, readErr := reader.ReadBytes('\n')
			ch <- lineResult{line: line, err: readErr}
		}()
		select {
		case res := <-ch:
			if res.err != nil {
				s.detachLocked()
				continue
			}
			var out pdfRenderResult
			if err := json.Unmarshal(bytes.TrimSpace(res.line), &out); err != nil {
				s.detachLocked()
				return pdfRenderResult{}, err
			}
			s.scheduleIdleLocked()
			return out, nil
		case <-ctx.Done():
			// ch is buffered and cmd.Wait() reaps the detached process asynchronously.
			s.detachLocked()
			return pdfRenderResult{}, ctx.Err()
		}
	}

	return pdfRenderResult{}, errors.New("PDF 渲染进程无响应")
}

type pdfDaemonPool struct {
	slots []*pdfDaemonSlot
	free  chan *pdfDaemonSlot
}

func newPDFDaemonPool(size int, idleTTL time.Duration) *pdfDaemonPool {
	if size < 1 {
		size = 1
	}
	p := &pdfDaemonPool{
		slots: make([]*pdfDaemonSlot, size),
		free:  make(chan *pdfDaemonSlot, size),
	}
	for i := range p.slots {
		slot := &pdfDaemonSlot{idleTTL: idleTTL}
		p.slots[i] = slot
		p.free <- slot
	}
	return p
}

func (p *pdfDaemonPool) acquire(ctx context.Context) (*pdfDaemonSlot, error) {
	select {
	case slot := <-p.free:
		return slot, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *pdfDaemonPool) release(slot *pdfDaemonSlot) {
	p.free <- slot
}

func (p *pdfDaemonPool) render(ctx context.Context, renderer, path string, page, maxSide int, output string, args ...string) (pdfRenderResult, error) {
	slot, err := p.acquire(ctx)
	if err != nil {
		return pdfRenderResult{}, err
	}
	defer p.release(slot)
	return slot.render(ctx, renderer, path, page, maxSide, output, args...)
}

func (p *pdfDaemonPool) close() {
	var wg sync.WaitGroup
	wg.Add(len(p.slots))
	for _, slot := range p.slots {
		go func() {
			defer wg.Done()
			slot.close()
		}()
	}
	wg.Wait()
}

func (s *pdfDaemonSlot) render(ctx context.Context, renderer, path string, page, maxSide int, output string, args ...string) (pdfRenderResult, error) {
	res, err := s.request(ctx, renderer, args, pdfDaemonRequest{
		Path:    path,
		Page:    &page,
		MaxSide: maxSide,
		Output:  output,
	})
	if err == nil {
		return res, nil
	}
	if len(args) == 0 && ctx.Err() == nil {
		return renderPDFOneShot(ctx, renderer, path, page, maxSide, output)
	}
	return pdfRenderResult{}, err
}

func (s *pdfDaemonSlot) search(ctx context.Context, renderer, path, query string, maxHits int, args ...string) ([]pdfSearchHit, error) {
	res, err := s.request(ctx, renderer, args, pdfDaemonRequest{
		Action:  "search",
		Path:    path,
		Query:   query,
		MaxHits: maxHits,
	})
	if err != nil {
		return nil, err
	}
	if res.Error != "" {
		return nil, errors.New(res.Error)
	}
	return res.Hits, nil
}

func renderPDFOneShot(ctx context.Context, renderer, path string, page, maxSide int, output string) (pdfRenderResult, error) {
	data, err := exec.CommandContext(ctx, renderer, path, strconv.Itoa(page), strconv.Itoa(maxSide), output).Output()
	if err != nil {
		return pdfRenderResult{}, err
	}
	var out pdfRenderResult
	if err := json.Unmarshal(data, &out); err != nil {
		return pdfRenderResult{}, err
	}
	return out, nil
}

type pdfDaemonRenderer interface {
	render(ctx context.Context, renderer, path string, page, maxSide int, output string, args ...string) (pdfRenderResult, error)
}

var (
	pdfDaemonForeground = &pdfDaemonSlot{idleTTL: 60 * time.Second}
	pdfDaemonBackground = newPDFDaemonPool(pdfBackgroundPoolSize, 60*time.Second)
	pdfDaemonSearch     = &pdfDaemonSlot{idleTTL: 60 * time.Second}
)

func pdfDaemonSlotFor(background bool) pdfDaemonRenderer {
	if background {
		return pdfDaemonBackground
	}
	return pdfDaemonForeground
}

func closePDFRendererCache() {
	pdfDaemonForeground.close()
	pdfDaemonBackground.close()
	pdfDaemonSearch.close()
	closePDFRendererCachePlatform()
}

func searchPDFDaemon(ctx context.Context, renderer, docPath, query string, maxHits int) ([]pdfSearchHit, bool) {
	if renderer == "" || docPath == "" {
		return nil, false
	}
	hits, err := pdfDaemonSearch.search(ctx, renderer, docPath, query, maxHits)
	if err != nil {
		return nil, false
	}
	return hits, true
}

func findPDFHelperBinary(platformSubdir, binaryName string, includeExeDir bool) string {
	var resourcesRoot, exePath string
	if root, err := mygo.App.Path(mygo.PathResources); err == nil {
		resourcesRoot = root
	}
	if includeExeDir {
		if exe, err := os.Executable(); err == nil {
			exePath = exe
		}
	}
	return lookupPDFHelperBinary(resourcesRoot, exePath, platformSubdir, binaryName)
}

func lookupPDFHelperBinary(resourcesRoot, exePath, platformSubdir, binaryName string) string {
	var dirs []string
	if resourcesRoot != "" {
		dirs = append(dirs, resourcesRoot, filepath.Join(resourcesRoot, platformSubdir))
	}
	if exePath != "" {
		dirs = append(dirs, filepath.Dir(exePath))
	}
	dirs = append(dirs, filepath.Join("resources", platformSubdir))
	for _, dir := range dirs {
		p := filepath.Join(dir, binaryName)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func renderPDF(path string, page, maxSide int, background bool) (renderedPDFPage, error) {
	return renderPDFWithContext(context.Background(), path, page, maxSide, background)
}

func renderPDFWithContext(ctx context.Context, path string, page, maxSide int, background bool) (renderedPDFPage, error) {
	f, err := os.CreateTemp("", "mgnote-pdf-*.png")
	if err != nil {
		return renderedPDFPage{}, err
	}
	output := f.Name()
	defer os.Remove(output)
	if err := f.Close(); err != nil {
		return renderedPDFPage{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	result, err := renderPDFPlatform(ctx, path, page, maxSide, output, background)
	if err != nil {
		return renderedPDFPage{}, fmt.Errorf("无法渲染 PDF：%w", err)
	}
	if result.Error != "" {
		return renderedPDFPage{}, errors.New(result.Error)
	}
	file, err := os.Open(output)
	if err != nil {
		return renderedPDFPage{}, err
	}
	defer file.Close()
	src, _, err := image.Decode(file)
	if err != nil {
		return renderedPDFPage{}, err
	}
	light := image.NewRGBA(src.Bounds())
	draw.Draw(light, light.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(light, light.Bounds(), src, src.Bounds().Min, draw.Over)
	var aspect float32
	if result.Width > 0 && result.Height > 0 {
		aspect = result.Height / result.Width
	}
	return renderedPDFPage{light: ui.NewBitmap(light), raster: light, count: result.Count, side: maxSide, aspect: aspect}, nil
}

var (
	pdfInfoPagesRe    = regexp.MustCompile(`(?m)^Pages:\s*(\d+)`)
	pdfInfoPageSizeRe = regexp.MustCompile(`(?m)^Page size:\s*([0-9.]+)\s*x\s*([0-9.]+)`)
	mutoolPagesRe     = regexp.MustCompile(`(?i)Pages:\s*(\d+)`)
	mutoolBoxRe       = regexp.MustCompile(`\[\s*([0-9.-]+)\s+([0-9.-]+)\s+([0-9.-]+)\s+([0-9.-]+)\s*\]`)

	errNoWindowsPDFRenderer = errors.New("找不到可用 PDF 渲染器（请确认系统支持 Windows WinRT PDF 或安装 MuPDF/Poppler）")
	windowsWinRTDisabled    atomic.Bool
)

const pdfCLIMetaCacheMaxEntries = 64

type windowsPDFRenderBackends struct {
	helperPath    func() string
	lookPath      func(name string) (string, error)
	winrtDisabled *atomic.Bool
	runHelper     func(ctx context.Context, helper string) (pdfRenderResult, error)
	runWinRT      func(ctx context.Context, powershell string) (pdfRenderResult, error)
	runMutool     func(ctx context.Context, mutool string) (pdfRenderResult, error)
	runPdftoppm   func(ctx context.Context, pdftoppm string) (pdfRenderResult, error)
}

func renderWindowsPDFWithFallback(ctx context.Context, b windowsPDFRenderBackends) (pdfRenderResult, error) {
	if err := ctx.Err(); err != nil {
		return pdfRenderResult{}, err
	}
	var lastErr error
	recordErr := func(res pdfRenderResult, err error) {
		if err != nil {
			lastErr = err
		} else if res.Error != "" {
			lastErr = errors.New(res.Error)
		}
	}
	// 1. Prefer bundled WinRT C# helper daemon when packaged alongside the app.
	if b.helperPath != nil && b.runHelper != nil {
		if helper := b.helperPath(); helper != "" {
			res, err := b.runHelper(ctx, helper)
			if err == nil && res.Error == "" {
				return res, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return pdfRenderResult{}, ctxErr
			}
			recordErr(res, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return pdfRenderResult{}, err
	}
	// 2. Prefer built-in zero-dependency Windows 10/11 WinRT PdfDocument PowerShell daemon,
	// unless WinRT was previously tripped as unavailable in this session.
	if b.lookPath != nil && b.runWinRT != nil && (b.winrtDisabled == nil || !b.winrtDisabled.Load()) {
		if ps, err := b.lookPath("powershell"); err == nil && ps != "" {
			res, err := b.runWinRT(ctx, ps)
			if err == nil && res.Error == "" {
				return res, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return pdfRenderResult{}, ctxErr
			}
			// Trip the session circuit breaker only on environment/init/transport failures
			// (non-nil error), not on per-document JSON errors (res.Error != "").
			if err != nil && b.winrtDisabled != nil {
				b.winrtDisabled.Store(true)
			}
			recordErr(res, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return pdfRenderResult{}, err
	}
	// 3. Fallback to installed CLI PDF tools if present on PATH.
	if b.lookPath != nil && b.runMutool != nil {
		if mutool, err := b.lookPath("mutool"); err == nil && mutool != "" {
			res, err := b.runMutool(ctx, mutool)
			if err == nil && res.Error == "" {
				return res, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return pdfRenderResult{}, ctxErr
			}
			recordErr(res, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return pdfRenderResult{}, err
	}
	if b.lookPath != nil && b.runPdftoppm != nil {
		if pdftoppm, err := b.lookPath("pdftoppm"); err == nil && pdftoppm != "" {
			res, err := b.runPdftoppm(ctx, pdftoppm)
			if err == nil && res.Error == "" {
				return res, nil
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return pdfRenderResult{}, ctxErr
			}
			recordErr(res, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return pdfRenderResult{}, err
	}
	if lastErr != nil {
		return pdfRenderResult{}, lastErr
	}
	return pdfRenderResult{}, errNoWindowsPDFRenderer
}

type pdfExecLookupResult struct {
	path string
	err  error
}

type pdfExecPathCache struct {
	mu      sync.RWMutex
	gen     uint64
	entries map[string]pdfExecLookupResult
	lookup  func(string) (string, error)
}

func newPDFExecPathCache(lookup func(string) (string, error)) *pdfExecPathCache {
	if lookup == nil {
		lookup = exec.LookPath
	}
	return &pdfExecPathCache{
		entries: make(map[string]pdfExecLookupResult),
		lookup:  lookup,
	}
}

func (c *pdfExecPathCache) lookPath(name string) (string, error) {
	c.mu.RLock()
	gen := c.gen
	if res, ok := c.entries[name]; ok {
		c.mu.RUnlock()
		return res.path, res.err
	}
	c.mu.RUnlock()

	lookup := c.lookup
	if lookup == nil {
		lookup = exec.LookPath
	}
	path, err := lookup(name)

	c.mu.Lock()
	if c.gen == gen {
		if c.entries == nil {
			c.entries = make(map[string]pdfExecLookupResult)
		}
		if existing, ok := c.entries[name]; ok {
			c.mu.Unlock()
			return existing.path, existing.err
		}
		c.entries[name] = pdfExecLookupResult{path: path, err: err}
	}
	c.mu.Unlock()
	return path, err
}

func (c *pdfExecPathCache) reset() {
	c.mu.Lock()
	c.gen++
	clear(c.entries)
	c.mu.Unlock()
}

type pdfCLIMetaKey struct {
	tool    string
	path    string
	size    int64
	modNano int64
}

type pdfCLIMeta struct {
	count  int
	width  float32
	height float32
}

type pdfCLIMetaCache struct {
	mu      sync.Mutex
	gen     uint64
	maxSize int
	entries map[pdfCLIMetaKey]pdfCLIMeta
	order   []pdfCLIMetaKey
}

func newPDFCLIMetaCache(maxSize int) *pdfCLIMetaCache {
	if maxSize <= 0 {
		maxSize = pdfCLIMetaCacheMaxEntries
	}
	return &pdfCLIMetaCache{
		maxSize: maxSize,
		entries: make(map[pdfCLIMetaKey]pdfCLIMeta),
	}
}

func pdfCLIMetaKeyForFile(tool, path string) (pdfCLIMetaKey, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return pdfCLIMetaKey{}, false
	}
	return pdfCLIMetaKey{
		tool:    tool,
		path:    path,
		size:    fi.Size(),
		modNano: fi.ModTime().UnixNano(),
	}, true
}

func (c *pdfCLIMetaCache) get(key pdfCLIMetaKey) (pdfCLIMeta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	meta, ok := c.entries[key]
	return meta, ok
}

func (c *pdfCLIMetaCache) put(key pdfCLIMetaKey, meta pdfCLIMeta) {
	if meta.count <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.putLocked(key, meta)
}

func (c *pdfCLIMetaCache) putLocked(key pdfCLIMetaKey, meta pdfCLIMeta) {
	if c.entries == nil {
		c.entries = make(map[pdfCLIMetaKey]pdfCLIMeta)
	}
	if _, exists := c.entries[key]; exists {
		c.entries[key] = meta
		return
	}
	maxSize := c.maxSize
	if maxSize <= 0 {
		maxSize = pdfCLIMetaCacheMaxEntries
	}
	for len(c.entries) >= maxSize && len(c.order) > 0 {
		oldest := c.order[0]
		copy(c.order, c.order[1:])
		c.order = c.order[:len(c.order)-1]
		delete(c.entries, oldest)
	}
	c.entries[key] = meta
	c.order = append(c.order, key)
}

func (c *pdfCLIMetaCache) getOrProbe(tool, path string, probe func() (pdfCLIMeta, bool)) pdfCLIMeta {
	key, hasKey := pdfCLIMetaKeyForFile(tool, path)
	var gen uint64
	if hasKey {
		c.mu.Lock()
		gen = c.gen
		if meta, ok := c.entries[key]; ok {
			c.mu.Unlock()
			return meta
		}
		c.mu.Unlock()
	}
	meta, ok := probe()
	if ok && meta.count > 0 && hasKey {
		c.mu.Lock()
		if c.gen == gen {
			c.putLocked(key, meta)
		}
		c.mu.Unlock()
	}
	return meta
}

func (c *pdfCLIMetaCache) reset() {
	c.mu.Lock()
	c.gen++
	clear(c.entries)
	c.order = c.order[:0]
	c.mu.Unlock()
}

func parsePDFInfoOutput(raw string) (count int, width, height float32) {
	if m := pdfInfoPagesRe.FindStringSubmatch(raw); len(m) == 2 {
		count, _ = strconv.Atoi(m[1])
	}
	if m := pdfInfoPageSizeRe.FindStringSubmatch(raw); len(m) == 3 {
		w, _ := strconv.ParseFloat(m[1], 32)
		h, _ := strconv.ParseFloat(m[2], 32)
		width, height = float32(w), float32(h)
	}
	return count, width, height
}

func parseMutoolInfoOutput(raw string) (count int, width, height float32) {
	if m := mutoolPagesRe.FindStringSubmatch(raw); len(m) == 2 {
		count, _ = strconv.Atoi(m[1])
	}
	if m := mutoolBoxRe.FindStringSubmatch(raw); len(m) == 5 {
		x0, _ := strconv.ParseFloat(m[1], 32)
		y0, _ := strconv.ParseFloat(m[2], 32)
		x1, _ := strconv.ParseFloat(m[3], 32)
		y1, _ := strconv.ParseFloat(m[4], 32)
		if w := float32(x1 - x0); w > 0 {
			width = w
		}
		if h := float32(y1 - y0); h > 0 {
			height = h
		}
	}
	if count == 0 {
		// Fall back to counting <page lines or Page lines when Pages: header is absent.
		for line := range strings.SplitSeq(raw, "\n") {
			if strings.Contains(line, "<page ") || strings.HasPrefix(strings.TrimSpace(line), "Page ") {
				count++
			}
		}
	}
	return count, width, height
}

// Shift paper and neutral text into a dark palette while preserving hue
// and increasing the luminance of dark colored content for readability.
func nightPDF(src *image.RGBA) *image.RGBA {
	dst := image.NewRGBA(src.Bounds())
	for i := 0; i < len(src.Pix); i += 4 {
		r, g, b := float32(src.Pix[i]), float32(src.Pix[i+1]), float32(src.Pix[i+2])
		y := (r*54 + g*183 + b*19) / 256
		c := max(r, g, b) - min(r, g, b)
		weight := clamp((c-14)/78, 0, 1)
		yDark := 24 + (255-y)*.79
		shift := (yDark-y)*(1-weight) + max(0, 130-y)*weight
		dst.Pix[i] = uint8(clamp(r+shift, 0, 255))
		dst.Pix[i+1] = uint8(clamp(g+shift, 0, 255))
		dst.Pix[i+2] = uint8(clamp(b+shift, 0, 255))
		dst.Pix[i+3] = 255
	}
	return dst
}

func releasePDFNightPixels(page renderedPDFPage) {
	if page.night == nil || page.raster == nil {
		return
	}
	raster := page.raster
	page.night.ReleasePixelsWith(func() (image.Image, error) {
		return nightPDF(raster), nil
	})
}
