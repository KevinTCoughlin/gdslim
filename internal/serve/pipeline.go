package serve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/proc"
	"github.com/kevintcoughlin/gdslim/internal/sandbox"
	gdtemplate "github.com/kevintcoughlin/gdslim/internal/template"
)

// ExecPipeline runs the pipeline as the CLI does: gdslim build, then gdslim
// verify, each a process of its own started with proc.Command. Stopping a
// job stops each one's whole process tree (the editor, SCons and its
// compilers, the browser), and so does the server dying: each runs under
// proc's guard.
//
// With a Runner that isolates (bwrap), each stage runs in a sandbox of its
// own: no network, its own /tmp and home folder, the tools and the caches
// read-only, and only the job's output folder writable. A sandboxed build
// only takes templates from the cache (gdslim build -from-cache); one the
// cache lacks, the pipeline builds outside the job's sandbox with gdslim
// template, from the build profile the job wrote once it is checked
// (analyze.CheckProfile), then runs the build again. So a job never writes
// to the cache, and the cache only receives templates built from Godot's
// source. Each stage runs under Limits when the Runner enforces them.
type ExecPipeline struct {
	// Exe is the gdslim program.
	Exe string
	// Build and Verify are flags added to every gdslim build and gdslim
	// verify, such as the toolchain's.
	Build, Verify []string

	// Runner runs each stage; its zero value runs them as they are.
	Runner sandbox.Runner
	// Limits bound each stage, when Runner enforces them.
	Limits sandbox.Limits
	// Job is what a sandboxed stage sees besides the job's own folders:
	// the tools and caches, read-only. Its Env is the stage's whole
	// environment.
	Job sandbox.Box
	// Toolchain is what gdslim template sees when it builds a template a
	// job needs: the source tree, emsdk and the template cache, writable.
	// It has no network either, but no limits: it is the server's own
	// work, from Godot's source.
	Toolchain sandbox.Box
	// Template are the flags of every gdslim template: the toolchain's and
	// -cache.
	Template []string
	// Templates, if not nil, caps the distinct templates built for jobs
	// (-template-builds): a job whose template would go past it fails,
	// saying so, before anything is built. Without a sandbox the job's
	// own build makes what it needs, and this has no say.
	Templates *TemplateBudget
}

// exitRefused is gdslim verify's exit status for a refused preset, and
// exitNeedTemplates gdslim build -from-cache's for a template the cache
// lacks.
const (
	exitRefused       = 3
	exitNeedTemplates = 4
)

// Files the pipeline keeps in a sandboxed job's folder, outside what the
// sandbox can write.
const (
	// toolchainFile is gdslim template -identify's output, which the
	// sandboxed build keys the cache with.
	toolchainFile = "toolchain.json"
	// requestedProfile is the checked profile a template is built from,
	// and templateLog the build's SCons output.
	requestedProfile = "requested.gdbuild"
	templateLog      = "template-build.log"
	// maxRequest is the most bytes of a template request read, and
	// maxReport of build.json or verify.json.
	maxRequest = 4 << 20
	maxReport  = 64 << 20
)

func (p ExecPipeline) Run(ctx context.Context, r RunSpec, log io.Writer, stage func(Stage)) error {
	args := []string{"build", "-preset", r.Spec.Preset}
	if r.Spec.Exclude != "" {
		args = append(args, "-exclude", r.Spec.Exclude)
	}
	if r.Spec.Godot != "" {
		args = append(args, "-godot", r.Spec.Godot)
	}
	args = append(args, p.Build...)
	stage(StageAnalyze)
	stages := &stageWriter{stage: stage}
	if !p.Runner.Isolated() {
		args = append(args, "-o", r.Out, r.Project)
		if _, err := p.run(ctx, log, stages, r, "build", nil, true, args); err != nil {
			return err
		}
	} else if err := p.sandboxedBuild(ctx, log, stages, r, args); err != nil {
		return err
	}

	stage(StageVerify)
	args = []string{"verify"}
	if r.Scenario != "" {
		args = append(args, "-scenario", r.Scenario)
	}
	args = append(append(args, p.Verify...), r.Out)
	_, err := p.run(ctx, log, nil, r, "verify", p.jobBox(r), true, args)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == exitRefused && ctx.Err() == nil {
		// Refused: verify judged the preset, as asked.
		return nil
	}
	return err
}

// sandboxedBuild runs gdslim build in the job's sandbox, taking templates
// from the cache only, and builds those the cache lacks outside it.
func (p ExecPipeline) sandboxedBuild(ctx context.Context, log io.Writer, stages *stageWriter, r RunSpec, args []string) error {
	if err := os.MkdirAll(r.Out, 0o755); err != nil {
		return err
	}
	out, err := p.run(ctx, log, nil, r, "identify", &p.Toolchain, false, append([]string{"template", "-identify"}, p.Template...))
	if err != nil {
		return fmt.Errorf("reading the toolchain: %w", err)
	}
	// gdslim template's report: the identity is its toolchain.
	var report struct {
		Toolchain gdtemplate.Identity `json:"toolchain"`
	}
	if err := json.Unmarshal(out, &report); err != nil || report.Toolchain.Godot == "" {
		return fmt.Errorf("reading the toolchain: gdslim template -identify printed %q (%v)", out, err)
	}
	id, err := json.MarshalIndent(report.Toolchain, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(r.Dir, toolchainFile), append(id, '\n')); err != nil {
		return err
	}
	args = append(args, "-from-cache", filepath.Join(r.Dir, toolchainFile), "-o", r.Out, r.Project)
	box := p.jobBox(r)
	for attempt := 0; ; attempt++ {
		_, err := p.run(ctx, log, stages, r, "build", box, true, args)
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exit.ExitCode() != exitNeedTemplates || ctx.Err() != nil {
			return err
		}
		if attempt > 0 {
			return errors.New("the build asked again for a template just built for it: its build profile changed between two runs of the same project")
		}
		if err := p.buildTemplates(ctx, log, r); err != nil {
			return err
		}
	}
}

// buildTemplates builds, outside the job's sandbox, the templates the
// job's build asked for: from its build profile, once checked.
func (p ExecPipeline) buildTemplates(ctx context.Context, log io.Writer, r RunSpec) error {
	req, err := readRequest(r.Out)
	if err != nil {
		return fmt.Errorf("the build's template request: %w", err)
	}
	var id gdtemplate.Identity
	data, err := os.ReadFile(filepath.Join(r.Dir, toolchainFile))
	if err == nil {
		err = json.Unmarshal(data, &id)
	}
	if err != nil {
		return err
	}
	if req.Preset != r.Spec.Preset || req.Godot != id.Godot {
		return fmt.Errorf("the build asked for a template for preset %q and Godot %s, not the job's %q and %s", req.Preset, req.Godot, r.Spec.Preset, id.Godot)
	}
	// It sees, of the job's folder, only the checked profile, and its log.
	box := p.Toolchain
	logPath := filepath.Join(r.Dir, templateLog)
	if err := os.WriteFile(logPath, nil, 0o644); err != nil {
		return err
	}
	box.Mounts = append(slices.Clone(box.Mounts), sandbox.Mount{Path: logPath, Write: true})
	args := []string{"template", "-preset", r.Spec.Preset, "-log", logPath}
	if req.Variant.Threads {
		args = append(args, "-threads")
	}
	if req.Variant.Debug {
		args = append(args, "-debug")
	}
	if slices.Contains(req.Missing, "template") {
		profile := []byte(req.Profile)
		if err := analyze.CheckProfile(dataVersion(id.Godot), profile); err != nil {
			return fmt.Errorf("refusing to build a template from the job's profile: %w", err)
		}
		path := filepath.Join(r.Dir, requestedProfile)
		if err := writeAtomic(path, profile); err != nil {
			return err
		}
		args = append(args, "-profile", path)
		box.Mounts = append(box.Mounts, sandbox.Mount{Path: path})
	}
	if p.Templates != nil {
		key, _ := json.Marshal(struct {
			Preset, Godot string
			Toolchain     gdtemplate.Identity
			Variant       any
			Missing       []string
			Profile       string
		}{r.Spec.Preset, req.Godot, id, req.Variant, req.Missing, string(req.Profile)})
		sum := sha256.Sum256(key)
		if err := p.Templates.Take(hex.EncodeToString(sum[:])); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(log, "Template: building the %s outside the job's sandbox, from the checked profile\n", strings.Join(req.Missing, " and "))
	if _, err := p.run(ctx, log, nil, r, "template", &box, false, append(args, p.Template...)); err != nil {
		return fmt.Errorf("building the template: %w (see %s in the job's folder)", err, templateLog)
	}
	return nil
}

// readRequest reads the build's template request from its output folder,
// which the job's sandbox could write: through an os.Root, so a link there
// reaches nothing outside, and at most maxRequest bytes.
func readRequest(out string) (gdtemplate.Request, error) {
	var req gdtemplate.Request
	data, err := readOut(out, gdtemplate.RequestName, maxRequest)
	if err != nil {
		return req, err
	}
	if err := json.Unmarshal(data, &req); err != nil {
		return req, err
	}
	for _, m := range req.Missing {
		if m != "template" && m != "baseline" {
			return req, fmt.Errorf("asks for %q", m)
		}
	}
	if len(req.Missing) == 0 {
		return req, errors.New("asks for nothing")
	}
	return req, nil
}

// readOut reads the file name in a job's output folder, which a sandbox
// may have written: through an os.Root, so a link reaches nothing outside
// the folder, only if it is a regular file (never waiting on a FIFO), and
// at most limit bytes.
func readOut(out, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(out)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	f, err := openRegular(root, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return data, err
}

// dataVersion is the Godot version gdslim's engine data is kept by
// (major.minor) for a toolchain's, such as 4.8 for 4.8.stable.
func dataVersion(godot string) string {
	parts := strings.SplitN(godot, ".", 3)
	if len(parts) < 2 {
		return godot
	}
	return parts[0] + "." + parts[1]
}

// jobBox is what a job's sandboxed stage sees: p.Job, the project and the
// scenario read-only, and the output folder writable. The rest of the
// job's folder (job.json, the log, the upload) it doesn't see.
func (p ExecPipeline) jobBox(r RunSpec) *sandbox.Box {
	b := p.Job
	b.Mounts = append(slices.Clone(b.Mounts),
		sandbox.Mount{Path: r.Project},
		sandbox.Mount{Path: r.Out, Write: true},
		sandbox.Mount{Path: r.Scenario, Try: true},
		sandbox.Mount{Path: filepath.Join(r.Dir, toolchainFile), Try: true},
	)
	return &b
}

// run runs gdslim with args, its standard error (its progress) into log and
// stages, and says how it failed. box, if not nil, is the sandbox it runs
// in, under p.Limits if limited. It returns gdslim's standard output
// when it is gdslim template's.
func (p ExecPipeline) run(ctx context.Context, log io.Writer, stages *stageWriter, r RunSpec, what string, box *sandbox.Box, limited bool, args []string) ([]byte, error) {
	_, _ = fmt.Fprintf(log, "$ gdslim %s\n", strings.Join(args, " "))
	var limits sandbox.Limits
	if limited {
		limits = p.Limits
	}
	var b sandbox.Box
	if box != nil {
		b = *box
	}
	unit := sandbox.UnitName(r.ID + "-" + what)
	argv := p.Runner.Command(unit, limits, b, append([]string{p.Exe}, args...))
	cmd := proc.Command(ctx, argv[0], argv[1:]...)
	var stdout bytes.Buffer
	cmd.Stdout = io.Discard // the report, which it also writes to the output folder
	if args[0] == "template" {
		cmd.Stdout = &stdout
	}
	// gdslim says why it failed in a line of its own, "gdslim build: ...".
	why := &lastLine{prefix: "gdslim " + args[0] + ": ", w: log}
	cmd.Stderr = why
	if stages != nil {
		stages.w = why
		cmd.Stderr = stages
	}
	watched := p.Runner.Watch(unit)
	err := cmd.Run()
	usage := watched()
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	if usage.OOM && limits.Memory > 0 {
		return nil, fmt.Errorf("gdslim %s was stopped at the job's memory limit, %s (-job-memory)", args[0], sandbox.FormatBytes(limits.Memory))
	}
	if err != nil {
		if why.line != "" {
			err = fmt.Errorf("%s (%w)", why.line, err)
		} else {
			err = fmt.Errorf("gdslim %s: %w", args[0], err)
		}
		if usage.TasksMax && limits.Tasks > 0 {
			err = fmt.Errorf("%w; it reached the job's limit of %d tasks (-job-tasks)", err, limits.Tasks)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

// lastLine passes writes to w and keeps the last whole line that starts
// with prefix.
type lastLine struct {
	prefix  string
	w       io.Writer
	partial []byte
	line    string
}

func (l *lastLine) Write(p []byte) (int, error) {
	l.partial = append(l.partial, p...)
	for {
		i := bytes.IndexByte(l.partial, '\n')
		if i < 0 {
			break
		}
		if line := string(l.partial[:i]); strings.HasPrefix(line, l.prefix) {
			l.line = line
		}
		l.partial = l.partial[i+1:]
	}
	l.partial = clipLine(l.partial)
	return l.w.Write(p)
}

// maxLine is the most of a line the log's watchers keep while it is
// written: a stage writes what it likes, and a line with no end must not
// grow the server's memory. What is past it is dropped.
const maxLine = 64 << 10

// clipLine returns the partial line b, cut to maxLine bytes in a buffer of
// its own if it is longer.
func clipLine(b []byte) []byte {
	if len(b) <= maxLine {
		return b
	}
	return append(make([]byte, 0, maxLine), b[:maxLine]...)
}

// stageWriter passes gdslim build's progress to w, and calls stage when
// a line says a stage started: "Template: ..." the template build, the
// first "Export: <folder>..." after it the exports.
type stageWriter struct {
	w     io.Writer
	stage func(Stage)

	mu      sync.Mutex
	partial []byte
	at      Stage
}

func (s *stageWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	s.partial = append(s.partial, p...)
	for {
		i := bytes.IndexByte(s.partial, '\n')
		if i < 0 {
			break
		}
		line := string(s.partial[:i])
		s.partial = s.partial[i+1:]
		var next Stage
		switch {
		case strings.HasPrefix(line, "Template: ") && s.at == "":
			next = StageBuild
		case strings.HasPrefix(line, "Export: ") && strings.HasSuffix(line, "...") && s.at == StageBuild:
			next = StageExport
		}
		if next != "" {
			s.at = next
			s.stage(next)
		}
	}
	s.partial = clipLine(s.partial)
	s.mu.Unlock()
	return s.w.Write(p)
}
