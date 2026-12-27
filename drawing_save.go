package main

import (
	"errors"
	"sync"

	"github.com/dongyu-will/folio/internal/notebook"
)

type flushBatch struct {
	done    chan struct{}
	pending int
	errs    []error
}

type drawingSave struct {
	bookID        string
	before, after notebook.Drawing

	store     *notebook.Store
	report    func(error)
	batches   []*flushBatch
	forgotten bool
}

type drawingWriter struct {
	flushMu     sync.Mutex
	mu          sync.Mutex
	flushPaused bool
	waiting     map[string]drawingSave
	failed      map[string]drawingSave
	active      *drawingSave
	idle        chan struct{}
	saveFn      func(*notebook.Store, string, notebook.Drawing, notebook.Drawing) error
}

func finishFlushBatches(batches []*flushBatch, err error) {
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

func drawingKey(bookID string) string {
	if topic := notebook.BookTopicID(bookID); topic != "" {
		return "topic:" + topic
	}
	return "book:" + bookID
}

func (w *drawingWriter) enqueue(store *notebook.Store, job drawingSave, report func(error)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := drawingKey(job.bookID)
	job.store = store
	job.report = report
	job.batches = nil
	job.forgotten = false
	if older, ok := w.waiting[key]; ok {
		job.before = older.before
		job.batches = older.batches
		if job.report == nil {
			job.report = older.report
		}
	} else if older, ok := w.failed[key]; ok {
		job.before = older.before
		delete(w.failed, key)
	}
	if w.waiting == nil {
		w.waiting = make(map[string]drawingSave)
	}
	w.waiting[key] = job
	if w.idle == nil {
		w.idle = make(chan struct{})
		go w.run(store)
	}
}

func (w *drawingWriter) run(defaultStore *notebook.Store) {
	for {
		w.mu.Lock()
		var key string
		var job drawingSave
		for key, job = range w.waiting {
			break
		}
		if key == "" {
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
			err = save(store, job.bookID, job.before, job.after)
		} else {
			err = store.SaveDrawingChange(job.bookID, job.before, job.after)
		}

		w.mu.Lock()
		forgotten := job.forgotten
		w.active = nil
		if err != nil && !forgotten {
			if next, ok := w.waiting[key]; ok {
				next.before = job.before
				w.waiting[key] = next
			} else {
				if w.failed == nil {
					w.failed = make(map[string]drawingSave)
				}
				w.failed[key] = drawingSave{
					bookID: job.bookID,
					before: job.before,
					after:  job.after,
				}
			}
		}
		finishFlushBatches(job.batches, err)
		w.mu.Unlock()
		if err != nil && job.report != nil && !forgotten {
			job.report(err)
		}
	}
}

func (w *drawingWriter) latest(bookID string) (notebook.Drawing, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := drawingKey(bookID)
	if job, ok := w.waiting[key]; ok {
		return job.after, true
	}
	if w.active != nil && !w.active.forgotten && drawingKey(w.active.bookID) == key {
		return w.active.after, true
	}
	job, ok := w.failed[key]
	return job.after, ok
}

func (w *drawingWriter) wait() {
	w.mu.Lock()
	idle := w.idle
	w.mu.Unlock()
	if idle != nil {
		<-idle
	}
}

func (w *drawingWriter) forget(bookID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	key := drawingKey(bookID)
	if job, ok := w.waiting[key]; ok {
		delete(w.waiting, key)
		finishFlushBatches(job.batches, nil)
	}
	delete(w.failed, key)
	if w.active != nil && drawingKey(w.active.bookID) == key {
		w.active.forgotten = true
	}
}

func (w *drawingWriter) reset() {
	w.wait()
	w.mu.Lock()
	for key, job := range w.waiting {
		delete(w.waiting, key)
		finishFlushBatches(job.batches, nil)
	}
	w.waiting = nil
	w.failed = nil
	if w.active != nil {
		w.active.forgotten = true
	}
	w.mu.Unlock()
}

func (w *drawingWriter) suspendFlush() {
	w.flushMu.Lock()
	w.mu.Lock()
	w.flushPaused = true
	w.mu.Unlock()
	w.flushMu.Unlock()
	w.wait()
}

func (w *drawingWriter) resumeFlush(discardFailed bool) {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.mu.Lock()
	if discardFailed {
		for key, job := range w.waiting {
			delete(w.waiting, key)
			finishFlushBatches(job.batches, nil)
		}
		w.waiting = nil
		w.failed = nil
		if w.active != nil {
			w.active.forgotten = true
		}
	}
	w.flushPaused = false
	w.mu.Unlock()
}

func (w *drawingWriter) flush(store *notebook.Store) error {
	w.flushMu.Lock()
	defer w.flushMu.Unlock()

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
		idle := w.idle
		w.mu.Unlock()
		if idle != nil {
			<-idle
		}
		return nil
	}
	if w.waiting == nil {
		w.waiting = make(map[string]drawingSave, len(w.failed))
	}
	batch := &flushBatch{done: make(chan struct{})}
	for key, job := range w.failed {
		batch.pending++
		if next, ok := w.waiting[key]; ok {
			next.before = job.before
			if next.store == nil {
				next.store = store
			}
			next.batches = append(next.batches, batch)
			w.waiting[key] = next
		} else {
			w.waiting[key] = drawingSave{
				bookID:  job.bookID,
				before:  job.before,
				after:   job.after,
				store:   store,
				batches: []*flushBatch{batch},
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
