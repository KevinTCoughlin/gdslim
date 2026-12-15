package serve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"

	"github.com/kevintcoughlin/gdslim/internal/proc"
)

// ExecPipeline runs the pipeline as the CLI does: gdslim build, then gdslim
// verify, each a process of its own started with proc.Command. Stopping a
// job stops each one's whole process tree (the editor, SCons and its
// compilers, the browser), and so does the server dying: each runs under
// proc's guard.
type ExecPipeline struct {
	// Exe is the gdslim program.
	Exe string
	// Build and Verify are flags added to every gdslim build and gdslim
	// verify, such as the toolchain's.
	Build, Verify []string
}

// exitRefused is gdslim verify's exit status for a refused preset.
const exitRefused = 3

func (p ExecPipeline) Run(ctx context.Context, r RunSpec, log io.Writer, stage func(Stage)) error {
	args := []string{"build", "-preset", r.Spec.Preset}
	if r.Spec.Exclude != "" {
		args = append(args, "-exclude", r.Spec.Exclude)
	}
	if r.Spec.Godot != "" {
		args = append(args, "-godot", r.Spec.Godot)
	}
	args = append(append(args, p.Build...), "-o", r.Out, r.Project)
	stage(StageAnalyze)
	if err := p.run(ctx, log, &stageWriter{stage: stage}, args); err != nil {
		return err
	}

	stage(StageVerify)
	args = []string{"verify"}
	if r.Scenario != "" {
		args = append(args, "-scenario", r.Scenario)
	}
	args = append(append(args, p.Verify...), r.Out)
	err := p.run(ctx, log, nil, args)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == exitRefused && ctx.Err() == nil {
		// Refused: verify judged the preset, as asked.
		return nil
	}
	return err
}

// run runs gdslim with args, its standard error (its progress) into log and
// stages, and says how it failed.
func (p ExecPipeline) run(ctx context.Context, log io.Writer, stages *stageWriter, args []string) error {
	_, _ = fmt.Fprintf(log, "$ gdslim %s\n", strings.Join(args, " "))
	cmd := proc.Command(ctx, p.Exe, args...)
	cmd.Stdout = io.Discard // the report, which it also writes to the output folder
	// gdslim says why it failed in a line of its own, "gdslim build: ...".
	why := &lastLine{prefix: "gdslim " + args[0] + ": ", w: log}
	cmd.Stderr = why
	if stages != nil {
		stages.w = why
		cmd.Stderr = stages
	}
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if why.line != "" {
			return fmt.Errorf("%s (%w)", why.line, err)
		}
		return fmt.Errorf("gdslim %s: %w", args[0], err)
	}
	return nil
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
	return l.w.Write(p)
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
	s.mu.Unlock()
	return s.w.Write(p)
}
