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

type settingsSave struct {
	rev      uint64
	settings notebook.Settings
	report   func(error)
}

type settingsWriter struct {
	flushMu      sync.Mutex
	mu           sync.Mutex
	flushPaused  bool
	waiting      *settingsSave
	failed       *settingsSave
	active       *settingsSave
	lastSavedRev uint64
	idle         chan struct{}
}

func (w *settingsWriter) enqueue(store *notebook.Store, job settingsSave) {
	job.settings = cloneSettings(job.settings)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.waiting = &job
	w.failed = nil
	if w.idle == nil {
		w.idle = make(chan struct{})
		go w.run(store)
	}
}

func (w *settingsWriter) run(store *notebook.Store) {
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
		w.mu.Unlock()

		err := store.SaveSettings(job.settings)
		w.mu.Lock()
		w.active = nil
		if err != nil {
			if w.waiting == nil {
				failedCopy := job
				w.failed = &failedCopy
			}
		} else if job.rev > w.lastSavedRev {
			w.lastSavedRev = job.rev
		}
		w.mu.Unlock()
		if err != nil && job.report != nil {
			job.report(err)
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

func (w *settingsWriter) discardFailed(rev uint64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed != nil && w.failed.rev == rev {
		w.failed = nil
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
	w.waiting = nil
	w.failed = nil
	w.mu.Unlock()
}

func (w *settingsWriter) suspendFlush() {
	w.wait()
	w.flushMu.Lock()
	w.mu.Lock()
	w.flushPaused = true
	w.mu.Unlock()
	w.flushMu.Unlock()
}

func (w *settingsWriter) resumeFlush(discardFailed bool) {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.mu.Lock()
	if discardFailed {
		w.waiting = nil
		w.failed = nil
	}
	w.flushPaused = false
	w.mu.Unlock()
}

func (w *settingsWriter) flush(store *notebook.Store) error {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.wait()
	w.mu.Lock()
	if w.flushPaused || w.failed == nil {
		w.mu.Unlock()
		return nil
	}
	job := *w.failed
	w.failed = nil
	w.mu.Unlock()
	if err := store.SaveSettings(job.settings); err != nil {
		w.mu.Lock()
		if w.waiting == nil && w.failed == nil {
			failedCopy := job
			w.failed = &failedCopy
		}
		w.mu.Unlock()
		return err
	}
	w.mu.Lock()
	if job.rev > w.lastSavedRev {
		w.lastSavedRev = job.rev
	}
	w.mu.Unlock()
	return nil
}

type pdfPageKey struct {
	bookID string
	docID  string
}

type pdfPageSave struct {
	bookID string
	docID  string
	page   int
}

type pdfPageWriter struct {
	flushMu     sync.Mutex
	mu          sync.Mutex
	flushPaused bool
	waiting     map[pdfPageKey]pdfPageSave
	failed      map[pdfPageKey]pdfPageSave
	active      *pdfPageSave
	idle        chan struct{}
}

func (w *pdfPageWriter) enqueue(store *notebook.Store, job pdfPageSave, report func(pdfPageSave, error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := pdfPageKey{bookID: job.bookID, docID: job.docID}
	delete(w.failed, key)
	if w.waiting == nil {
		w.waiting = make(map[pdfPageKey]pdfPageSave)
	}
	w.waiting[key] = job
	if w.idle == nil {
		w.idle = make(chan struct{})
		go w.run(store, report)
	}
}

func (w *pdfPageWriter) run(store *notebook.Store, report func(pdfPageSave, error)) {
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
		w.mu.Unlock()

		err := store.SaveDocumentPage(job.bookID, job.docID, job.page)
		w.mu.Lock()
		w.active = nil
		if err != nil {
			if _, ok := w.waiting[key]; !ok {
				if w.failed == nil {
					w.failed = make(map[pdfPageKey]pdfPageSave)
				}
				w.failed[key] = job
			}
		}
		w.mu.Unlock()
		if err != nil && report != nil {
			report(job, err)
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
	for key := range w.waiting {
		if key.bookID == bookID {
			delete(w.waiting, key)
		}
	}
	for key := range w.failed {
		if key.bookID == bookID {
			delete(w.failed, key)
		}
	}
}

func (w *pdfPageWriter) reset() {
	w.wait()
	w.mu.Lock()
	w.waiting = nil
	w.failed = nil
	w.mu.Unlock()
}

func (w *pdfPageWriter) suspendFlush() {
	w.wait()
	w.flushMu.Lock()
	w.mu.Lock()
	w.flushPaused = true
	w.mu.Unlock()
	w.flushMu.Unlock()
}

func (w *pdfPageWriter) resumeFlush(discardFailed bool) {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.mu.Lock()
	if discardFailed {
		w.waiting = nil
		w.failed = nil
	}
	w.flushPaused = false
	w.mu.Unlock()
}

func (w *pdfPageWriter) flush(store *notebook.Store) error {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.wait()
	w.mu.Lock()
	if w.flushPaused {
		w.mu.Unlock()
		return nil
	}
	failed := w.failed
	w.failed = nil
	w.mu.Unlock()
	var errs []error
	for key, job := range failed {
		if err := store.SaveDocumentPage(job.bookID, job.docID, job.page); err != nil {
			errs = append(errs, err)
			w.mu.Lock()
			if _, ok := w.waiting[key]; !ok {
				if _, ok := w.failed[key]; !ok {
					if w.failed == nil {
						w.failed = make(map[pdfPageKey]pdfPageSave)
					}
					w.failed[key] = job
				}
			}
			w.mu.Unlock()
		}
	}
	return errors.Join(errs...)
}
