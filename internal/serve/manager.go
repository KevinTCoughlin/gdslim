package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/sandbox"
)

// Pipeline runs one job: analyze, build and verify a project.
type Pipeline interface {
	// Run builds r.Project into r.Out and verifies the result, writing
	// progress to log and calling stage as each stage starts. It returns
	// nil once verify has judged the preset, accepted or refused (its
	// verify.json says which), and ctx's error when ctx is done.
	Run(ctx context.Context, r RunSpec, log io.Writer, stage func(Stage)) error
}

// RunSpec is one run of the pipeline.
type RunSpec struct {
	// ID is the job's.
	ID   string
	Spec Spec
	// Dir is the job's folder.
	Dir string
	// Project is the Godot project's folder.
	Project string
	// Out is gdslim build's output folder.
	Out string
	// Scenario is the scenario file, if Spec has one.
	Scenario string
}

// ErrNotFound is returned for a job id the manager doesn't have.
var ErrNotFound = errors.New("no such job")

// ErrQueueFull is returned for a job submitted while MaxQueued jobs wait.
var ErrQueueFull = errors.New("the queue is full")

// queueFull is ErrQueueFull, saying how many jobs wait.
type queueFull int

func (n queueFull) Error() string { return queueFullMessage(int(n)) }
func (queueFull) Unwrap() error   { return ErrQueueFull }

// queueFullMessage says, for a person, that n jobs wait and no more fit.
func queueFullMessage(n int) string {
	return fmt.Sprintf("the queue is full: %d jobs are waiting, the server's limit (-max-queued). Try again once some have run.", n)
}

// Manager keeps the jobs, in memory and in a folder per job, and runs the
// queued ones on its workers, oldest first.
type Manager struct {
	// Isolation, if set before Start, is recorded in each job as it starts,
	// and its disk limit is enforced: a job whose folder grows past it is
	// stopped and fails.
	Isolation *Isolation
	// DiskInterval is how often a running job's folder is measured
	// (default 2 s).
	DiskInterval time.Duration
	// MaxQueued, if more than 0, is the most jobs that may wait in the
	// queue: Create refuses another with ErrQueueFull. Jobs queued before
	// a restart are queued again whatever their number.
	MaxQueued int

	dir  string
	pipe Pipeline

	mu   sync.Mutex
	jobs map[string]*Job
	// queue holds the ids of queued jobs, oldest first.
	queue []string
	wake  *sync.Cond
	seq   int64
	// running cancels a running job; cancelled marks those a user stopped.
	running   map[string]context.CancelCauseFunc
	cancelled map[string]bool
	// changed is closed, and replaced, whenever a job changes or its log
	// grows.
	changed map[string]chan struct{}
	closed  bool

	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
}

// Open loads the jobs kept in dir, creating it if needed. A job that was
// running when the server stopped, however it stopped, is now interrupted;
// queued jobs are queued again, in their order.
func Open(dir string, p Pipeline) (*Manager, error) {
	m := &Manager{
		dir: dir, pipe: p, jobs: map[string]*Job{},
		running: map[string]context.CancelCauseFunc{}, cancelled: map[string]bool{}, changed: map[string]chan struct{}{},
	}
	m.wake = sync.NewCond(&m.mu)
	m.ctx, m.stop = context.WithCancel(context.Background())
	if err := os.MkdirAll(m.jobsDir(), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.tmpDir(), 0o755); err != nil {
		return nil, err
	}
	// Uploads cut short by a stop.
	if tmp, err := os.ReadDir(m.tmpDir()); err == nil {
		for _, e := range tmp {
			_ = os.RemoveAll(filepath.Join(m.tmpDir(), e.Name()))
		}
	}
	entries, err := os.ReadDir(m.jobsDir())
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || !validID(e.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(m.jobsDir(), e.Name(), jobFile))
		if errors.Is(err, os.ErrNotExist) {
			// A submission that never finished: its folder is all there is.
			_ = os.RemoveAll(filepath.Join(m.jobsDir(), e.Name()))
			continue
		}
		if err != nil {
			return nil, err
		}
		j := new(Job)
		if err := json.Unmarshal(data, j); err != nil || j.ID != e.Name() {
			return nil, fmt.Errorf("%s: not a job (%v)", filepath.Join(m.jobsDir(), e.Name(), jobFile), err)
		}
		if j.State == Running {
			j.State, j.Error, j.Finished = Interrupted, "the server stopped while the job ran", time.Now().UTC()
			if err := j.save(m.JobDir(j.ID)); err != nil {
				return nil, err
			}
		}
		m.jobs[j.ID] = j
		m.seq = max(m.seq, j.Seq)
	}
	for _, j := range m.sorted() {
		if j.State == Queued {
			m.queue = append(m.queue, j.ID)
		}
	}
	slices.Reverse(m.queue)
	return m, nil
}

func (m *Manager) jobsDir() string { return filepath.Join(m.dir, "jobs") }
func (m *Manager) tmpDir() string  { return filepath.Join(m.dir, "tmp") }

// JobDir is the folder of the job id.
func (m *Manager) JobDir(id string) string { return filepath.Join(m.jobsDir(), id) }

// Start starts n workers.
func (m *Manager) Start(n int) {
	for range max(n, 1) {
		m.wg.Go(m.work)
	}
}

// Close stops the workers. Running jobs are stopped, process trees and
// all, and recorded as interrupted; queued ones stay queued for the next
// start.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.wake.Broadcast()
	m.mu.Unlock()
	m.stop()
	m.wg.Wait()
}

// queueFull reports whether MaxQueued jobs are waiting, and how many wait.
func (m *Manager) queueFull() (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.queue), m.MaxQueued > 0 && len(m.queue) >= m.MaxQueued
}

// Create adds a job: it makes the job's folder, lets prepare fill it (such
// as extracting an upload; on an error the folder is removed and nothing is
// added), then records and queues the job. j's ID, Seq, State and Created
// are set here. With MaxQueued jobs waiting, before or after prepare, it
// refuses the job with ErrQueueFull.
func (m *Manager) Create(j Job, prepare func(dir string) error) (Job, error) {
	if n, full := m.queueFull(); full {
		return Job{}, queueFull(n)
	}
	j.ID = newID()
	dir := m.JobDir(j.ID)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return Job{}, err
	}
	if prepare != nil {
		if err := prepare(dir); err != nil {
			_ = os.RemoveAll(dir)
			return Job{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.MaxQueued > 0 && len(m.queue) >= m.MaxQueued {
		_ = os.RemoveAll(dir)
		return Job{}, queueFull(len(m.queue))
	}
	m.seq++
	j.Seq, j.State, j.Created = m.seq, Queued, time.Now().UTC()
	if err := j.save(dir); err != nil {
		_ = os.RemoveAll(dir)
		return Job{}, err
	}
	m.jobs[j.ID] = &j
	m.queue = append(m.queue, j.ID)
	m.wake.Signal()
	return j, nil
}

// FindKey returns the job of an earlier submission with the same key that
// is queued, running or done.
func (m *Manager) FindKey(key string) (Job, bool) {
	if key == "" {
		return Job{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.Key == key && (j.State == Queued || j.State == Running || j.State == Done) {
			return *j, true
		}
	}
	return Job{}, false
}

// Get returns the job id.
func (m *Manager) Get(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *j, true
}

// List returns every job, newest first.
func (m *Manager) List() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Job
	for _, j := range m.sorted() {
		out = append(out, *j)
	}
	return out
}

// sorted returns the jobs newest first. m.mu is held.
func (m *Manager) sorted() []*Job {
	js := make([]*Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		js = append(js, j)
	}
	slices.SortFunc(js, func(a, b *Job) int { return cmp.Compare(b.Seq, a.Seq) })
	return js
}

// Changed returns a channel closed at the job's next change: its state or
// stage, or its log.
func (m *Manager) Changed(id string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.changedLocked(id)
}

func (m *Manager) changedLocked(id string) chan struct{} {
	ch, ok := m.changed[id]
	if !ok {
		ch = make(chan struct{})
		m.changed[id] = ch
	}
	return ch
}

func (m *Manager) notify(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifyLocked(id)
}

func (m *Manager) notifyLocked(id string) {
	if ch, ok := m.changed[id]; ok {
		close(ch)
		delete(m.changed, id)
	}
}

// Cancel stops the job id: a queued one leaves the queue, a running one is
// stopped with every process it started. Cancelling a finished job does
// nothing.
func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return ErrNotFound
	}
	switch j.State {
	case Queued:
		m.queue = slices.DeleteFunc(m.queue, func(q string) bool { return q == id })
		j.State, j.Finished = Cancelled, time.Now().UTC()
		m.notifyLocked(id)
		return j.save(m.JobDir(id))
	case Running:
		m.cancelled[id] = true
		m.running[id](nil)
	}
	return nil
}

// update changes the job id and saves it. m.mu is held.
func (m *Manager) updateLocked(id string, f func(*Job)) error {
	j := m.jobs[id]
	f(j)
	m.notifyLocked(id)
	return j.save(m.JobDir(id))
}

func (m *Manager) update(id string, f func(*Job)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.updateLocked(id, f)
}

// next waits for a queued job and marks it running.
func (m *Manager) next() (string, context.Context, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(m.queue) == 0 && !m.closed {
		m.wake.Wait()
	}
	if m.closed {
		return "", nil, false
	}
	id := m.queue[0]
	m.queue = m.queue[1:]
	ctx, cancel := context.WithCancelCause(m.ctx)
	m.running[id] = cancel
	err := m.updateLocked(id, func(j *Job) {
		j.State, j.Stage, j.Started = Running, StageAnalyze, time.Now().UTC()
		if m.Isolation != nil {
			iso := *m.Isolation
			j.Sandbox = &iso
		}
	})
	if err != nil {
		// The job stays running in memory; its run fails below as it
		// would write nothing either.
		m.jobs[id].Error = err.Error()
	}
	return id, ctx, true
}

func (m *Manager) work() {
	for {
		id, ctx, ok := m.next()
		if !ok {
			return
		}
		m.run(ctx, id)
	}
}

// run runs the job id's pipeline and records how it ended.
func (m *Manager) run(ctx context.Context, id string) {
	j, _ := m.Get(id)
	dir := m.JobDir(id)
	r := RunSpec{ID: id, Spec: j.Spec, Dir: dir, Project: j.Path, Out: filepath.Join(dir, outDir)}
	if r.Project == "" {
		r.Project = filepath.Join(dir, projectDir)
		if root, err := projectRoot(r.Project); err == nil {
			r.Project = root
		}
	}
	if j.Spec.Scenario != "" {
		r.Scenario = filepath.Join(dir, scenarioFile)
	}
	if m.Isolation != nil && m.Isolation.Disk > 0 {
		m.mu.Lock()
		stop := m.running[id]
		m.mu.Unlock()
		limit := m.Isolation.Disk
		defer watchDisk(ctx, dir, limit, cmp.Or(m.DiskInterval, 2*time.Second), func(used int64, err error) {
			if err != nil {
				stop(fmt.Errorf("the job's folder can't be measured for its disk limit (-job-disk): %w", err))
				return
			}
			stop(fmt.Errorf("the job's folder grew past its disk limit, %s (-job-disk): it held %s", sandbox.FormatBytes(limit), formatBytes(used)))
		})()
	}
	var err error
	log, err := os.OpenFile(filepath.Join(dir, logFile), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err == nil {
		err = m.pipe.Run(ctx, r, notifyWriter{w: log, notify: func() { m.notify(id) }}, func(s Stage) {
			_ = m.update(id, func(j *Job) { j.Stage = s })
		})
		_ = log.Close()
	}
	verdict := readVerdict(r.Out)

	m.mu.Lock()
	defer m.mu.Unlock()
	cancel := m.running[id]
	delete(m.running, id)
	cancel(nil)
	user := m.cancelled[id]
	delete(m.cancelled, id)
	_ = m.updateLocked(id, func(j *Job) {
		j.Finished, j.Verdict = time.Now().UTC(), verdict
		switch {
		case user:
			j.State, j.Error = Cancelled, ""
		case m.ctx.Err() != nil:
			j.State, j.Error = Interrupted, "the server stopped while the job ran"
		case err != nil:
			j.State, j.Error = Failed, err.Error()
		default:
			j.State, j.Error = Done, ""
		}
	})
}

// notifyWriter is the job's log: each write tells the job's watchers.
type notifyWriter struct {
	w      io.Writer
	notify func()
}

func (n notifyWriter) Write(p []byte) (int, error) {
	k, err := n.w.Write(p)
	n.notify()
	return k, err
}

// watchDisk measures the job's folder dir every interval until ctx is done
// or the returned func is called, and calls over, once, if it holds more
// than limit bytes, or with the error if part of it can't be measured.
func watchDisk(ctx context.Context, dir string, limit int64, interval time.Duration, over func(used int64, err error)) func() {
	quit := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-quit:
				return
			case <-t.C:
			}
			if used, err := diskUsage(dir); err != nil || used > limit {
				over(used, err)
				return
			}
		}
	}()
	return func() {
		close(quit)
		<-done
	}
}

// diskUsage returns what the folder dir takes on disk: each file's blocks,
// and at least one block (4 KiB) for every file and folder, so a million
// empty files count too. Links are not followed. A folder it can't read,
// such as one the job made unreadable or put below a path longer than the
// system allows, could hide anything: that is an error. A file removed
// while it looks is not.
func diskUsage(dir string) (int64, error) {
	var used int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		used += 4096
		if fi, err := d.Info(); err == nil {
			used += max(allocated(fi)-4096, 0)
		}
		return nil
	})
	return used, err
}

// formatBytes writes n bytes for a person: 1.5 GB.
func formatBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KiB", n>>10)
}

// readVerdict returns verify's verdict from the job's verify.json, or ""
// if verify wrote none.
func readVerdict(out string) string {
	data, err := readOut(out, "verify.json", maxReport)
	if err != nil {
		return ""
	}
	var v struct {
		Verdict struct {
			Accepted bool `json:"accepted"`
		} `json:"verdict"`
	}
	if json.Unmarshal(data, &v) != nil {
		return ""
	}
	if v.Verdict.Accepted {
		return Accepted
	}
	return Refused
}
