package main

import (
	"errors"
	"maps"
	"sync"

	"github.com/dongyu-will/folio/internal/notebook"
)

func cloneSettings(s notebook.Settings) notebook.Settings {
	if s.Shortcuts != nil {
		s.Shortcuts = maps.Clone(s.Shortcuts)
	}
	return s
}

type writerFlushBatch struct {
	done    chan struct{}
	pending int
	errs    []error
}

func finishWriterFlushBatches(batches []*writerFlushBatch, err error) {
	for _, batch := range batches {
		if err != nil {
			batch.errs = append(batch.errs, err)
		}
		batch.pending--
		if batch.pending == 0 {
			close(batch.done)
		}
	}
}

type settingsSave struct {
	rev      uint64
	epoch    uint64
	settings notebook.Settings
	report   func(error)

	store   *notebook.Store
	batches []*writerFlushBatch
}

type settingsWriter struct {
	flushMu           sync.Mutex
	mu                sync.Mutex
	flushPaused       bool
	epoch             uint64
	waiting           *settingsSave
	failed            *settingsSave
	active            *settingsSave
	lastSavedRev      uint64
	lastSavedSettings notebook.Settings
	hasLastSaved      bool
	idle              chan struct{}
	saveFn            func(*notebook.Store, notebook.Settings) error
}

func (w *settingsWriter) currentEpoch() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.epoch + 1
}

func (w *settingsWriter) recordSaved(rev uint64, s notebook.Settings) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if rev >= w.lastSavedRev {
		w.lastSavedRev = rev
		w.lastSavedSettings = cloneSettings(s)
		w.hasLastSaved = true
	}
}

// Rollback and flush compete for the same failed job. Once a retry has
// claimed it, only a new failure can make that revision eligible again.
func (w *settingsWriter) takeRollback(rev, epoch uint64, baseline notebook.Settings) (notebook.Settings, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if epoch != w.epoch+1 || w.failed == nil || w.failed.rev != rev || w.lastSavedRev >= rev {
		return notebook.Settings{}, false
	}
	w.failed = nil
	if !w.hasLastSaved {
		return baseline, true
	}
	return cloneSettings(w.lastSavedSettings), true
}

func (w *settingsWriter) enqueue(store *notebook.Store, job settingsSave) bool {
	job.settings = cloneSettings(job.settings)
	job.store = store
	job.batches = nil

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.flushPaused || (job.epoch != 0 && job.epoch != w.epoch+1) {
		return false
	}
	if w.waiting != nil {
		job.batches = w.waiting.batches
	}
	w.waiting = &job
	w.failed = nil
	if w.idle == nil {
		w.idle = make(chan struct{})
		go w.run(store)
	}
	return true
}

func (w *settingsWriter) run(defaultStore *notebook.Store) {
	for {
		w.mu.Lock()
		if w.waiting == nil {
			close(w.idle)
			w.idle = nil
			w.mu.Unlock()
			return
		}
		job := *w.waiting
		w.waiting = nil
		w.active = &job
		save := w.saveFn
		w.mu.Unlock()

		store := job.store
		if store == nil {
			store = defaultStore
		}
		var err error
		if save != nil {
			err = save(store, job.settings)
		} else {
			err = store.SaveSettings(job.settings)
		}

		w.mu.Lock()
		w.active = nil
		stale := job.epoch != 0 && job.epoch != w.epoch+1
		if err != nil && !stale {
			if w.waiting == nil {
				failedCopy := settingsSave{
					rev:      job.rev,
					epoch:    job.epoch,
					settings: job.settings,
					report:   job.report,
				}
				w.failed = &failedCopy
			}
		} else if err == nil && !stale {
			if job.rev >= w.lastSavedRev {
				w.lastSavedRev = job.rev
				w.lastSavedSettings = cloneSettings(job.settings)
				w.hasLastSaved = true
			}
		}
		w.mu.Unlock()

		if err != nil && !stale && job.report != nil {
			job.report(err)
		}

		if len(job.batches) > 0 {
			w.mu.Lock()
			finishWriterFlushBatches(job.batches, err)
			w.mu.Unlock()
		}
	}
}

func (w *settingsWriter) wait() {
	w.mu.Lock()
	idle := w.idle
	w.mu.Unlock()
	if idle != nil {
		<-idle
	}
}

func (w *settingsWriter) isSaved(rev uint64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastSavedRev >= rev
}

func (w *settingsWriter) reset() {
	w.wait()
	w.mu.Lock()
	if w.waiting != nil {
		finishWriterFlushBatches(w.waiting.batches, nil)
	}
	w.waiting = nil
	w.failed = nil
	w.lastSavedRev = 0
	w.lastSavedSettings = notebook.Settings{}
	w.hasLastSaved = false
	w.epoch++
	w.mu.Unlock()
}

func (w *settingsWriter) suspendFlush() {
	w.flushMu.Lock()
	w.mu.Lock()
	w.flushPaused = true
	w.mu.Unlock()
	w.flushMu.Unlock()
	w.wait()
}

func (w *settingsWriter) resumeFlush(discardFailed bool) {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.mu.Lock()
	if discardFailed {
		if w.waiting != nil {
			finishWriterFlushBatches(w.waiting.batches, nil)
		}
		w.waiting = nil
		w.failed = nil
		w.lastSavedRev = 0
		w.lastSavedSettings = notebook.Settings{}
		w.hasLastSaved = false
		w.epoch++
	}
	w.flushPaused = false
	w.mu.Unlock()
}

func (w *settingsWriter) flush(store *notebook.Store) error {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()

	for {
		w.mu.Lock()
		if w.flushPaused {
			w.mu.Unlock()
			return nil
		}
		w.mu.Unlock()

		w.wait()

		w.mu.Lock()
		if w.flushPaused {
			w.mu.Unlock()
			return nil
		}
		if w.failed == nil {
			if w.idle == nil {
				w.mu.Unlock()
				return nil
			}
			w.mu.Unlock()
			continue
		}
		batch := &writerFlushBatch{done: make(chan struct{}), pending: 1}
		if w.waiting != nil {
			if w.waiting.store == nil {
				w.waiting.store = store
			}
			w.waiting.batches = append(w.waiting.batches, batch)
		} else {
			job := *w.failed
			job.store = store
			job.batches = []*writerFlushBatch{batch}
			w.waiting = &job
		}
		w.failed = nil
		if w.idle == nil {
			w.idle = make(chan struct{})
			go w.run(store)
		}
		w.mu.Unlock()

		<-batch.done
		return errors.Join(batch.errs...)
	}
}

type pdfPageKey struct {
	bookID string
	docID  string
}

type pdfPageSave struct {
	bookID string
	docID  string
	page   int
	epoch  uint64

	store     *notebook.Store
	report    func(pdfPageSave, error)
	batches   []*writerFlushBatch
	forgotten bool
}

type pdfPageWriter struct {
	flushMu     sync.Mutex
	mu          sync.Mutex
	flushPaused bool
	epoch       uint64
	waiting     map[pdfPageKey]pdfPageSave
	failed      map[pdfPageKey]pdfPageSave
	active      *pdfPageSave
	idle        chan struct{}
	saveFn      func(*notebook.Store, string, string, int) error
}

func (w *pdfPageWriter) currentEpoch() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.epoch + 1
}

func (w *pdfPageWriter) isStaleEpoch(epoch uint64) bool {
	if epoch == 0 {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return epoch != w.epoch+1
}

func (w *pdfPageWriter) enqueue(store *notebook.Store, job pdfPageSave, report func(pdfPageSave, error)) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.flushPaused || (job.epoch != 0 && job.epoch != w.epoch+1) {
		return false
	}
	key := pdfPageKey{bookID: job.bookID, docID: job.docID}
	job.store = store
	job.report = report
	job.batches = nil
	job.forgotten = false
	if older, ok := w.waiting[key]; ok {
		job.batches = older.batches
		if job.report == nil {
			job.report = older.report
		}
	}
	delete(w.failed, key)
	if w.waiting == nil {
		w.waiting = make(map[pdfPageKey]pdfPageSave)
	}
	w.waiting[key] = job
	if w.idle == nil {
		w.idle = make(chan struct{})
		go w.run(store)
	}
	return true
}

func (w *pdfPageWriter) run(defaultStore *notebook.Store) {
	for {
		w.mu.Lock()
		var key pdfPageKey
		var job pdfPageSave
		found := false
		for key, job = range w.waiting {
			found = true
			break
		}
		if !found {
			close(w.idle)
			w.idle = nil
			w.mu.Unlock()
			return
		}
		delete(w.waiting, key)
		w.active = &job
		save := w.saveFn
		w.mu.Unlock()

		store := job.store
		if store == nil {
			store = defaultStore
		}
		var err error
		if save != nil {
			err = save(store, job.bookID, job.docID, job.page)
		} else {
			err = store.SaveDocumentPage(job.bookID, job.docID, job.page)
		}

		w.mu.Lock()
		forgotten := job.forgotten
		w.active = nil
		stale := job.epoch != 0 && job.epoch != w.epoch+1
		if err != nil && !forgotten && !stale {
			if _, ok := w.waiting[key]; !ok {
				if w.failed == nil {
					w.failed = make(map[pdfPageKey]pdfPageSave)
				}
				w.failed[key] = pdfPageSave{
					bookID: job.bookID,
					docID:  job.docID,
					page:   job.page,
					epoch:  job.epoch,
				}
			}
		}
		w.mu.Unlock()

		if err != nil && !forgotten && !stale && job.report != nil {
			job.report(job, err)
		}

		if len(job.batches) > 0 {
			w.mu.Lock()
			finishWriterFlushBatches(job.batches, err)
			w.mu.Unlock()
		}
	}
}

func (w *pdfPageWriter) wait() {
	w.mu.Lock()
	idle := w.idle
	w.mu.Unlock()
	if idle != nil {
		<-idle
	}
}

func (w *pdfPageWriter) forget(bookID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for key, job := range w.waiting {
		if key.bookID == bookID {
			delete(w.waiting, key)
			finishWriterFlushBatches(job.batches, nil)
		}
	}
	for key := range w.failed {
		if key.bookID == bookID {
			delete(w.failed, key)
		}
	}
	if w.active != nil && w.active.bookID == bookID {
		w.active.forgotten = true
	}
}

func (w *pdfPageWriter) reset() {
	w.wait()
	w.mu.Lock()
	for key, job := range w.waiting {
		delete(w.waiting, key)
		finishWriterFlushBatches(job.batches, nil)
	}
	w.waiting = nil
	w.failed = nil
	if w.active != nil {
		w.active.forgotten = true
	}
	w.epoch++
	w.mu.Unlock()
}

func (w *pdfPageWriter) suspendFlush() {
	w.flushMu.Lock()
	w.mu.Lock()
	w.flushPaused = true
	w.mu.Unlock()
	w.flushMu.Unlock()
	w.wait()
}

func (w *pdfPageWriter) resumeFlush(discardFailed bool) {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.mu.Lock()
	if discardFailed {
		for key, job := range w.waiting {
			delete(w.waiting, key)
			finishWriterFlushBatches(job.batches, nil)
		}
		w.waiting = nil
		w.failed = nil
		if w.active != nil {
			w.active.forgotten = true
		}
		w.epoch++
	}
	w.flushPaused = false
	w.mu.Unlock()
}

func (w *pdfPageWriter) flush(store *notebook.Store) error {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()

	for {
		w.mu.Lock()
		if w.flushPaused {
			w.mu.Unlock()
			return nil
		}
		w.mu.Unlock()

		w.wait()

		w.mu.Lock()
		if w.flushPaused {
			w.mu.Unlock()
			return nil
		}
		if len(w.failed) == 0 {
			if w.idle == nil {
				w.mu.Unlock()
				return nil
			}
			w.mu.Unlock()
			continue
		}
		if w.waiting == nil {
			w.waiting = make(map[pdfPageKey]pdfPageSave, len(w.failed))
		}
		batch := &writerFlushBatch{done: make(chan struct{})}
		for key, job := range w.failed {
			batch.pending++
			if next, ok := w.waiting[key]; ok {
				if next.store == nil {
					next.store = store
				}
				next.batches = append(next.batches, batch)
				w.waiting[key] = next
			} else {
				w.waiting[key] = pdfPageSave{
					bookID:  job.bookID,
					docID:   job.docID,
					page:    job.page,
					epoch:   job.epoch,
					store:   store,
					batches: []*writerFlushBatch{batch},
				}
			}
		}
		w.failed = nil
		if w.idle == nil {
			w.idle = make(chan struct{})
			go w.run(store)
		}
		w.mu.Unlock()

		<-batch.done
		return errors.Join(batch.errs...)
	}
}
