// Package serve runs gdslim's pipeline (analyze, build, verify) as jobs
// behind a web interface: a queue with a worker pool, a store that keeps
// jobs across restarts, and HTML pages with live progress.
package serve

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/sandbox"
)

// State is where a job is in its life.
type State string

const (
	Queued  State = "queued"
	Running State = "running"
	// Done: the pipeline ran to the end. The preset may still be refused:
	// that is verify's verdict, not a failure.
	Done      State = "done"
	Failed    State = "failed"
	Cancelled State = "cancelled"
	// Interrupted: the server stopped while the job ran.
	Interrupted State = "interrupted"
)

// Finished reports whether a job in state s will not change again.
func (s State) Finished() bool { return s != Queued && s != Running }

// Stage is the step of the pipeline a running job is in.
type Stage string

const (
	StageAnalyze Stage = "analyze"
	StageBuild   Stage = "build"
	StageExport  Stage = "export"
	StageVerify  Stage = "verify"
)

// Stages are the pipeline's stages, in order.
var Stages = []Stage{StageAnalyze, StageBuild, StageExport, StageVerify}

// Spec is what to do with a project: gdslim build's and verify's options.
type Spec struct {
	Preset string `json:"preset"`
	// Exclude is gdslim build's -exclude.
	Exclude string `json:"exclude,omitempty"`
	// Godot is gdslim build's -godot: the version to build the project as.
	Godot string `json:"godot,omitempty"`
	// Scenario is the text of gdslim verify's -scenario; empty for its
	// default (one screenshot).
	Scenario string `json:"scenario,omitempty"`
}

// Job is one project run through the pipeline: job.json in its folder.
type Job struct {
	ID string `json:"id"`
	// Seq orders jobs by submission.
	Seq int64 `json:"seq"`
	// Name is the project's: the archive's file name or the folder's.
	Name string `json:"name"`
	// Path is the project folder named on the form, for a job that ran a
	// local folder rather than an upload.
	Path string `json:"path,omitempty"`
	// Key identifies an upload's archive and spec: submitting the same
	// again returns this job, unless it failed or was stopped.
	Key  string `json:"key,omitempty"`
	Spec Spec   `json:"spec"`

	State State `json:"state"`
	// Stage is the last stage the job reached.
	Stage Stage `json:"stage,omitempty"`
	// Error says why a job failed or was interrupted.
	Error string `json:"error,omitempty"`
	// Sandbox is how the job ran: in which sandbox, under which limits.
	Sandbox *Isolation `json:"sandbox,omitempty"`
	// Verdict is verify's: accepted or refused, once verify ran.
	Verdict  string    `json:"verdict,omitempty"`
	Created  time.Time `json:"created"`
	Started  time.Time `json:"started,omitzero"`
	Finished time.Time `json:"finished,omitzero"`
}

// Isolation is how jobs run: in which sandbox, under which limits.
type Isolation struct {
	// Mode is bwrap or none.
	Mode string `json:"mode"`
	// Enforced: a systemd scope enforced the memory, CPU and task limits.
	// The disk limit is gdslim serve's own, enforced whenever set.
	Enforced bool `json:"limits_enforced"`
	sandbox.Limits
}

// String says, for a person, how the job ran.
func (i Isolation) String() string {
	var r sandbox.Runner
	if i.Mode == sandbox.Bwrap {
		r.Bwrap = "bwrap"
	}
	if i.Enforced {
		r.SystemdRun = "systemd-run"
	}
	return r.Describe(i.Limits)
}

// Verdicts.
const (
	Accepted = "accepted"
	Refused  = "refused"
)

// newID returns a random job id: 16 hex digits.
func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// validID reports whether id could be one newID returned, so it is safe in
// a path.
func validID(id string) bool {
	if len(id) != 16 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// Files in a job's folder.
const (
	jobFile      = "job.json"
	logFile      = "log.txt"
	scenarioFile = "scenario.txt"
	uploadFile   = "upload.zip"
	// projectDir holds an upload's extracted archive.
	projectDir = "project"
	// outDir is gdslim build's -o.
	outDir = "out"
)

// save writes the job's job.json in dir, whole or not at all.
func (j *Job) save(dir string) error {
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, jobFile), append(data, '\n'))
}

// writeAtomic writes data to path through a temporary file renamed over it,
// so a crash leaves the old file or the new one, never half of one.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
