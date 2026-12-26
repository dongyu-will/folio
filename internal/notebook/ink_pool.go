package notebook

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	inkStartTimeout  = 3 * time.Second
	inkRenderTimeout = 3 * time.Second
)

const maxInkResponseBytes = 64 << 20

var (
	errInkRenderRejected = errors.New("ink renderer rejected drawing")
	pngSignatureLine     = []byte("\x89PNG\r\n")
)

type inkPoolMode int32

const (
	inkModeUnknown inkPoolMode = iota
	inkModeDaemon
	inkModeOneShot
)

type inkWorkerSlot struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  *os.File
	stdout *os.File
	reader *bufio.Reader
	done   chan struct{}
}

// killLocked forcefully closes pipes and terminates the child process without
// waiting for exit while holding s.mu.
func (s *inkWorkerSlot) killLocked() chan struct{} {
	if s.stdin != nil {
		_ = s.stdin.Close()
		s.stdin = nil
	}
	if s.stdout != nil {
		_ = s.stdout.Close()
		s.stdout = nil
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	done := s.done
	s.cmd = nil
	s.reader = nil
	s.done = nil
	return done
}

func (s *inkWorkerSlot) close() {
	s.mu.Lock()
	cmd := s.cmd
	stdin := s.stdin
	stdout := s.stdout
	done := s.done
	s.cmd = nil
	s.stdin = nil
	s.stdout = nil
	s.reader = nil
	s.done = nil
	s.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(150 * time.Millisecond):
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			<-done
		}
	}
	if stdout != nil {
		_ = stdout.Close()
	}
}

type inkStartResult struct {
	legacyPNG   []byte
	unsupported bool
	err         error
}

func (s *inkWorkerSlot) ensureStarted(ctx context.Context, renderer string, allowOneShotProbe bool) inkStartResult {
	if err := ctx.Err(); err != nil {
		return inkStartResult{err: err}
	}

	s.mu.Lock()
	if s.cmd != nil {
		select {
		case <-s.done:
			s.killLocked()
		default:
			s.mu.Unlock()
			return inkStartResult{}
		}
	}
	startCtx, cancel := context.WithTimeout(ctx, inkStartTimeout)
	defer cancel()
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		s.mu.Unlock()
		return inkStartResult{err: err}
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		s.mu.Unlock()
		return inkStartResult{err: err}
	}
	cmd := exec.Command(renderer, "--daemon")
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	startErr := cmd.Start()
	_ = stdinR.Close()
	_ = stdoutW.Close()
	if startErr != nil {
		_ = stdinW.Close()
		_ = stdoutR.Close()
		s.mu.Unlock()
		return inkStartResult{unsupported: allowOneShotProbe, err: startErr}
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	s.cmd = cmd
	s.stdin = stdinW
	s.stdout = stdoutR
	s.reader = bufio.NewReader(stdoutR)
	s.done = done
	reader := s.reader

	ch := make(chan inkStartResult, 1)
	go func() {
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil {
			ch <- inkStartResult{unsupported: allowOneShotProbe, err: readErr}
			return
		}
		if strings.TrimSpace(string(line)) == "READY" {
			ch <- inkStartResult{}
			return
		}
		// Legacy one-shot scripts (such as test mocks) may ignore --daemon and
		// immediately emit raw PNG bytes to stdout before exiting.
		if allowOneShotProbe && bytes.HasPrefix(line, pngSignatureLine) {
			rest, _ := io.ReadAll(io.LimitReader(reader, maxInkResponseBytes))
			combined := make([]byte, 0, len(line)+len(rest))
			combined = append(combined, line...)
			combined = append(combined, rest...)
			if _, _, ok := imageConfig(combined); ok {
				ch <- inkStartResult{legacyPNG: combined, unsupported: true}
				return
			}
			ch <- inkStartResult{unsupported: true, err: errors.New("invalid legacy ink PNG output")}
			return
		}
		ch <- inkStartResult{
			unsupported: allowOneShotProbe,
			err:         fmt.Errorf("unexpected ink daemon handshake: %q", strings.TrimSpace(string(line))),
		}
	}()

	select {
	case res := <-ch:
		if res.unsupported || res.err != nil {
			done := s.killLocked()
			s.mu.Unlock()
			if done != nil {
				<-done
			}
			return res
		}
		s.mu.Unlock()
		return res
	case <-startCtx.Done():
		done := s.killLocked()
		s.mu.Unlock()
		if done != nil {
			<-done
		}
		return inkStartResult{err: startCtx.Err()}
	}
}

type inkExchangeResult struct {
	png      []byte
	rejected bool
	err      error
}

func (s *inkWorkerSlot) exchange(ctx context.Context, renderer string, data []byte, width, height, pixels int) inkExchangeResult {
	if err := ctx.Err(); err != nil {
		return inkExchangeResult{err: err}
	}
	if startRes := s.ensureStarted(ctx, renderer, false); startRes.err != nil {
		return inkExchangeResult{err: startRes.err}
	}
	renderCtx, cancel := context.WithTimeout(ctx, inkRenderTimeout)
	defer cancel()

	s.mu.Lock()
	if s.cmd == nil || s.stdin == nil || s.reader == nil {
		s.mu.Unlock()
		return inkExchangeResult{err: errors.New("ink daemon worker not running")}
	}
	stdin := s.stdin
	reader := s.reader
	header := fmt.Sprintf("%d %d %d %d\n", width, height, pixels, len(data))

	ch := make(chan inkExchangeResult, 1)
	go func() {
		_, writeErr := io.WriteString(stdin, header)
		if writeErr == nil && len(data) > 0 {
			_, writeErr = stdin.Write(data)
		}
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil {
			if writeErr != nil && len(line) == 0 {
				ch <- inkExchangeResult{err: writeErr}
				return
			}
			ch <- inkExchangeResult{err: readErr}
			return
		}
		status, n, ok := parseInkDaemonHeader(line)
		if !ok {
			ch <- inkExchangeResult{
				err: fmt.Errorf("invalid ink daemon response header: %q", strings.TrimSpace(string(line))),
			}
			return
		}
		if status == "ERR" {
			if n > 0 {
				if _, err := io.CopyN(io.Discard, reader, int64(n)); err != nil {
					ch <- inkExchangeResult{err: err}
					return
				}
			}
			ch <- inkExchangeResult{rejected: true}
			return
		}
		if n <= 0 || n > maxInkResponseBytes {
			ch <- inkExchangeResult{err: fmt.Errorf("invalid ink daemon PNG length: %d", n)}
			return
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(reader, buf); err != nil {
			ch <- inkExchangeResult{err: err}
			return
		}
		if writeErr != nil {
			ch <- inkExchangeResult{err: writeErr}
			return
		}
		ch <- inkExchangeResult{png: buf}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			done := s.killLocked()
			s.mu.Unlock()
			if done != nil {
				<-done
			}
			return res
		}
		s.mu.Unlock()
		return res
	case <-renderCtx.Done():
		done := s.killLocked()
		s.mu.Unlock()
		if done != nil {
			<-done
		}
		return inkExchangeResult{err: renderCtx.Err()}
	}
}

func parseInkDaemonHeader(line []byte) (status string, length int, ok bool) {
	fields := strings.Fields(strings.TrimSpace(string(line)))
	if len(fields) == 0 {
		return "", 0, false
	}
	switch fields[0] {
	case "OK":
		if len(fields) != 2 {
			return "", 0, false
		}
		n, err := strconv.Atoi(fields[1])
		if err != nil || n < 0 {
			return "", 0, false
		}
		return "OK", n, true
	case "ERR":
		if len(fields) == 1 {
			return "ERR", 0, true
		}
		if len(fields) != 2 {
			return "", 0, false
		}
		n, err := strconv.Atoi(fields[1])
		if err != nil || n < 0 {
			return "", 0, false
		}
		return "ERR", n, true
	default:
		return "", 0, false
	}
}

type inkWorkerPool struct {
	renderer string
	mode     atomic.Int32
	probeMu  sync.Mutex
	slots    []*inkWorkerSlot
	free     chan *inkWorkerSlot
	closed   atomic.Bool
}

func newInkWorkerPool(renderer string, size int) *inkWorkerPool {
	if size < 1 {
		size = 1
	}
	p := &inkWorkerPool{
		renderer: renderer,
		slots:    make([]*inkWorkerSlot, size),
		free:     make(chan *inkWorkerSlot, size),
	}
	for i := range p.slots {
		slot := &inkWorkerSlot{}
		p.slots[i] = slot
		p.free <- slot
	}
	return p
}

func (p *inkWorkerPool) acquire(ctx context.Context) (*inkWorkerSlot, error) {
	select {
	case slot := <-p.free:
		return slot, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *inkWorkerPool) release(slot *inkWorkerSlot) {
	p.free <- slot
}

func (p *inkWorkerPool) render(ctx context.Context, data []byte, width, height, pixels int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.closed.Load() {
		return renderInkOneShotWithTimeout(ctx, p.renderer, data, width, height, pixels)
	}

	mode := inkPoolMode(p.mode.Load())
	if mode == inkModeOneShot {
		return renderInkOneShotWithTimeout(ctx, p.renderer, data, width, height, pixels)
	}
	if mode == inkModeUnknown {
		p.probeMu.Lock()
		if err := ctx.Err(); err != nil {
			p.probeMu.Unlock()
			return nil, err
		}
		mode = inkPoolMode(p.mode.Load())
		if mode == inkModeOneShot {
			p.probeMu.Unlock()
			return renderInkOneShotWithTimeout(ctx, p.renderer, data, width, height, pixels)
		}
		if mode == inkModeUnknown {
			slot, err := p.acquire(ctx)
			if err != nil {
				p.probeMu.Unlock()
				return nil, err
			}
			startRes := slot.ensureStarted(ctx, p.renderer, true)
			if startRes.unsupported {
				p.release(slot)
				p.mode.Store(int32(inkModeOneShot))
				p.probeMu.Unlock()
				if len(startRes.legacyPNG) > 0 {
					return startRes.legacyPNG, nil
				}
				if ctx.Err() == nil {
					return renderInkOneShotWithTimeout(ctx, p.renderer, data, width, height, pixels)
				}
				return nil, ctx.Err()
			}
			if startRes.err != nil {
				p.release(slot)
				p.probeMu.Unlock()
				return nil, startRes.err
			}
			// Handshake READY\n succeeded: lock in daemon mode immediately so
			// a crash on the very first drawing only recycles this worker and
			// falls back to Go for that entry instead of downgrading to one-shot.
			p.mode.Store(int32(inkModeDaemon))
			p.probeMu.Unlock()

			res := slot.exchange(ctx, p.renderer, data, width, height, pixels)
			p.release(slot)
			if res.err != nil {
				return nil, res.err
			}
			if res.rejected {
				return nil, errInkRenderRejected
			}
			return res.png, nil
		}
		p.probeMu.Unlock()
	}

	slot, err := p.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer p.release(slot)

	res := slot.exchange(ctx, p.renderer, data, width, height, pixels)
	if res.err != nil {
		return nil, res.err
	}
	if res.rejected {
		return nil, errInkRenderRejected
	}
	return res.png, nil
}

func (p *inkWorkerPool) close() {
	if !p.closed.CompareAndSwap(false, true) {
		return
	}
	var wg sync.WaitGroup
	wg.Add(len(p.slots))
	for _, slot := range p.slots {
		slot := slot
		go func() {
			defer wg.Done()
			slot.close()
		}()
	}
	wg.Wait()
}

func renderInkOneShot(ctx context.Context, renderer string, data []byte, width, height, pixels int) ([]byte, error) {
	command := exec.CommandContext(ctx, renderer, strconv.Itoa(width), strconv.Itoa(height), strconv.Itoa(pixels))
	command.Stdin = bytes.NewReader(data)
	return command.Output()
}

func renderInkOneShotWithTimeout(ctx context.Context, renderer string, data []byte, width, height, pixels int) ([]byte, error) {
	oneShotCtx, cancel := context.WithTimeout(ctx, inkRenderTimeout)
	defer cancel()
	return renderInkOneShot(oneShotCtx, renderer, data, width, height, pixels)
}
