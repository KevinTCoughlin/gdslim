# gdslim design

## Goal

Make the build a Godot game ships smaller and faster to load, and prove it
still works. The proof is the product: stripping the engine is documented,
but nobody wants to learn from players that a dropdown stopped opening.

## One engine, three ways to run it

A single Go binary does the work. The CLI runs it on a developer's machine or
in CI; `gdslim serve` runs it behind a web interface and a job queue. All
three read the same job spec and write the same report, so a hosted result can
be reproduced locally.

Why Go: one static binary for every OS, fast to build and release with
GoReleaser, native fuzzing for the parsers, and a straightforward HTTP server
and job manager for `serve`. The engine mostly drives other programs (Godot,
SCons, Emscripten, a browser), so Rust's strengths matter less here, and a JVM
is a heavy dependency for a CLI. Gradle stays where it belongs: inside the
Android target, which already builds with Godot's Gradle template.

## Stages

Each stage is a function of its inputs, so its output can be cached and a
failed job can resume.

1. **Analyze**: scan the project, generate a build profile (`.gdbuild`), run
   the project checks, compute the tips.
2. **Build**: compile the export template, or take it from the cache, and a
   baseline: the same source tree, Emscripten and flags, no profile.
3. **Export**: run the Godot editor headless with that template, the project's
   own Web export preset and an export filter (the same one Analyze left out);
   also with the baseline and the official template, without the filter.
4. **Verify**: load the slim export and the baseline's (or the official one)
   in a headless browser, play the same script against both, and compare
   screenshots. Then time each build's first frame on a throttled
   connection, served with brotli.
5. **Report**: JSON for machines, HTML for people.

### Analyze

The editor detects used classes only from its GUI
(`EditorBuildProfileManager::_detect_from_project`). gdslim re-implements its
rules for each supported Godot version: the classes a project names, each
file's own resource type, every class that keeps a hardcoded one, and the
`ADD_CLASS_DEPENDENCY` table read from that version's source. Detection
over-detects on purpose: keeping an unused class costs bytes, and dropping a
used one breaks the game.

Engine modules (`module_<name>_enabled`) get the same treatment. A table
generated from that version's source lists the classes each module declares
and the modules it depends on; hand-written rules say what else needs each
one: an image format the game loads as it is (the project icon is stored
unimported), a script word such as `rpc`, an import that may hold
VRAM-compressed textures. A module is kept when one of its classes is kept,
a rule asks for it or a kept module depends on it; a module without a rule is
kept.

A class used only by name at run time (`ClassDB.instantiate("Name")`) can't be
seen by a scan. The project can list such classes, and the report states what
verification exercised and what it didn't.

### Tips

For each optional engine feature (advanced GUI, 3D, 2D physics, the advanced
text server, the SVG module, ...), the report says:

- whether the project's build can drop it;
- if not, **what in the project keeps it**: the node type, the file and the line;
- **what dropping it would save**, raw and compressed.

The savings come from a table measured per Godot version on reference builds,
not from a build of each project, so tips are free to compute. Example from
the spike: magic-square's single `OptionButton` is the only thing keeping the
advanced GUI classes, and dropping them saves 1.05 MB raw (0.22 MB brotli).

A tip never changes the project. The developer decides whether a dropdown is
worth 0.22 MB.

### Presets

- **Safe**: changes nothing a player can see. Verified pixel-identical with
  the baseline build (see below) on a fixed seed.
- **Smallest**: also takes changes a player could see, such as the simpler
  text server (no kerning or shaping), and lists each one in the report.

A preset whose verification fails is refused, not shipped.

### Baseline

The official template is built by Godot's release scripts with their own
Emscripten and flags; gdslim's presets build with full link-time
optimization and `optimize=size_extra`. Compared with
the official build alone, a size or a pixel difference could come from
either the profile or the toolchain. So `build` also builds a baseline: the
same source tree, Emscripten and SCons flags as the slim template, with no
build profile, so every class and module is in. It depends on the toolchain
alone, so one cache entry serves every project and both presets.

- **Size**: the baseline export has the official export's files, so
  official − baseline is the toolchain and flags, and baseline − slim is the
  profile (the engine files) plus `-exclude` (the `.pck`). `build.json`'s
  `sizes` gives the three parts, which add up to what slim saves.
- **Verify** compares slim with the baseline by default: the same compiler
  and flags, so a difference is the profile's. `-against official` compares
  with the official build, what users ship today, so a difference the
  toolchain makes counts too.

### Template cache

A compiled template depends on the Godot source (its version, and the
commit and local changes of a git checkout), the Emscripten version, the
build profile, the build flags, the source tree's `custom.py`, and the
environment SCons and the compiler read (`SCONSFLAGS` and the option files
and module folders it names, `BUILD_NAME`, `GODOT_VERSION_STATUS`, `EM_*`,
`EMCC_*`, the C include paths). The hash of those is its cache key. Similar
games produce similar profiles, so most hosted jobs should skip compiling.
The cache holds engine binaries built from Godot's own source, never project
files.

Builds may run at once, so:

- SCons writes objects, generated headers and the template into the source
  tree, so a build holds a lock on the tree (`bin/.gdslim.lock`) for as long as
  SCons runs there. A second build in that tree waits, says so, and gives up
  at its timeout. Builds in different trees run in parallel.
- A build compiles into a folder of its own and renames it into the cache
  only once it is complete. The folder records the build's process (pid,
  host and start time). A build killed outright (SIGKILL, a crash) can't
  remove it, so the next build does, once that process is gone: no process
  has the pid, or the one that has it started at another time. A folder
  whose process may still run is kept.
- Each entry has a manifest: its key and the template's size and SHA-256. An
  entry whose manifest or template doesn't match is rebuilt, never used.
- Stopping a build (its timeout, Ctrl-C) stops SCons and every compiler it
  started: they run in a process group of their own, which gdslim stops. On
  Windows, gdslim stops SCons's process tree with `taskkill /T /F`.
- A build killed outright (SIGKILL, the OOM killer) can't stop anything, and
  its lock on the tree goes with it. On Unix, SCons runs under a guard: gdslim
  started again as SCons's parent, holding a pipe that only the build's
  process can write to. The pipe closes when the build dies, however it dies,
  and the guard stops SCons and all it started. On Linux the guard is a child
  subreaper, so every process SCons started, even one that left its process
  group, is handed to it as its parent exits, and it kills them until none
  is left. It also kills what SCons leaves running when it exits, so the lock
  is held until nothing SCons started runs. On other Unix, the guard kills
  the process group.
- In every system, the tree records the SCons a build runs there
  (`bin/.gdslim.scons.json`: its pid and start time, and the build's). The
  next build in the tree waits while that process runs, says so, and refuses
  at its timeout. On Windows, where nothing stops SCons when a build is
  killed, this is what keeps the next build off a tree SCons still writes to.

## serve: the hosted interface

MVP: `gdslim serve` is one process with an HTTP API, a web interface, a job
queue and a worker pool, deployable as one container. Progress streams to
the browser as server-sent events. The queue keeps each job as a JSON file in
a folder of its own, next to its project and results: one process needs no
database, and the standard library needs no C compiler. SQLite or D1 comes
with more than one process.

Each job runs `gdslim build` and `gdslim verify` as the CLI does, as child
processes, so cancelling a job (or the server dying) stops their process
trees the way Ctrl-C stops the CLI's.

Later, if load needs it: the API and web interface on Cloudflare Workers, jobs
in D1, files in R2, the queue in Cloudflare Queues, and build workers that pull
from the queue on machines with enough cores.

### Job lifecycle

A job is one project archive plus one job spec. Its id is the hash of both, so
the same submission returns the existing job.

1. Submitted: archive stored, job recorded, id queued.
2. Analyzing, Building, Exporting, Verifying: each stage writes its output
   before it acknowledges, so a redelivered job resumes after its last
   finished stage.
3. Done or Failed: report and build stored, final event sent, webhook fired.

Infrastructure failures retry; a project that fails to build or verify fails
once and says why. Every stage has a time limit (analyze 2 min, build 10 min,
export 5 min, verify 3 min).

### Running untrusted projects

Opening a project in the Godot editor runs its `@tool` scripts and editor
plugins, and exporting runs export plugins. Every hosted job is treated as
hostile:

- a fresh sandbox per job, discarded afterwards;
- no network inside it: inputs are fetched before, results uploaded after;
- limits on CPU, memory, disk, processes and time;
- the shared cache only ever receives templates built from Godot's source;
- uploads and builds deleted after a retention period, with a delete button.

Teams that can't upload a game run the CLI instead.

## Targets

1. **Web** first: the platform where size decides whether a game is played.
2. **Android**: custom templates through Godot's Gradle build template.
3. **Desktop** (Linux, Windows, macOS) and **retro handhelds** (aarch64 Linux).
4. **iOS**.

## Benchmarks

Confidence comes from a fixed set of MIT-licensed Godot 4 projects, pinned by
commit, measured on every change to the engine: size raw, gzip and brotli,
time to first frame, and verification results. See
[benchmarks/](../benchmarks/).
