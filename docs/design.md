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
used one breaks the game. A class named in a script's string counts,
whatever the string is for. One named only in a script's comment does not:
comments are told from strings as GDScript's tokenizer tells them, and
nothing in an exported game reads them.

Engine modules (`module_<name>_enabled`) get the same treatment. A table
generated from that version's source lists the classes each module declares
and the modules it depends on; hand-written rules say what else needs each
one: an image format the game loads as it is (the project icon is stored
unimported), a script word such as `rpc`, an import that may hold
VRAM-compressed textures. A module is kept when one of its classes is kept,
a rule asks for it or a kept module depends on it; a module without a rule is
kept.

Which modules a platform's template builds at all is a third table,
generated too: SCons is asked for `modules/modules_enabled.gen.h` with
gdslim's build flags for each platform (Web, Android arm64) and no profile,
which runs every module's `can_build` and compiles nothing
(`genmodules -platform-modules`). A module the platform does not build is
left alone. In 4.8 Android builds five modules Web does not: `openxr`,
`glslang` and `texture_streaming`, which build options decide, and `camera`
and `raycast`, which have rules: `camera` is kept for `CameraServer`,
`CameraFeed` or `CameraTexture`, and `raycast` (3D occlusion culling, with
the Embree library) is turned off with `disable_3d`, although SCons would
still build it.

The editor's rules and the module rules each decide one option at a time,
and Godot's SConstruct only checks some combinations: it turns `vulkan` off
without RenderingDevice and 3D physics off without 3D, but not the reverse.
So a fourth table, `option_needs.json`, by hand, lists what a version does
not compile without, each entry with the line of the source that fails:

- **An Android template with RenderingDevice needs `vulkan`**, its only
  driver there (`platform/android/display_server_android.cpp`). The
  editor's rules turn `vulkan` off for a project that names another driver
  in every `rendering/rendering_device/driver` setting and turns
  `fallback_to_vulkan` off, while its rendering method keeps
  RenderingDevice.
- **The csg module needs 3D physics** (`modules/csg/csg_shape.cpp`), on
  every platform. A project that loads glTF at run time keeps the `gltf`
  module, which uses `csg`; if it names no physics class, the editor's
  rules set `disable_physics_3d`.

After the options and the modules are decided, analyze looks for a need
the build breaks, keeps the needed option, and decides both again with it
kept (so the 3D physics module comes back with 3D physics), until none is
left. The report lists what was kept this way under `needed`, the tip of
such an option says what needs it, and a note goes to standard error. A
need only ever keeps more. `genmodules -src` checks every entry's source
line is still in the tree, so one fixed upstream is noticed with the next
version's data. The table holds what has been seen to fail, not everything
that could: no check short of compiling finds a combination nobody has
built.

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
not from a build of each project, so tips are free to compute: for each
option, a Web template built with only that option off, against the baseline
with everything in (`go run ./internal/godotdata/gensavings`). Android has
a table of its own, of the arm64 engine library (`-platform android`): the
same option saves another amount there, and an analysis quotes only its
target's table. They overlap,
so they are never summed, and a project's own build keeps less than the
baseline, so what it saves can differ from the table either way.

The advanced GUI classes are a **class group**: the engine leaves them out
with `disable_advanced_gui`, an SCons option the editor's build profile has
no setting for. A profile can only disable them one at a time, and the
editor's rules always keep `Window` and what inherits from it (`FileDialog`,
`PopupMenu`, and what those depend on), so a profile gdslim writes never
drops the group. The tip reports what in the project keeps it and what the
option saves, and says how to add the option to the profile by hand. The
saving is measured for the build a profile leaves (the 7 classes every
profile keeps: 0.69 MB raw, 0.15 MB brotli), not only for all 30 classes
(1.53 MB raw). On a copy of magic-square without its `OptionButton`, the
only advanced GUI class the project names, the option saved 0.80 MB raw
(0.17 MB brotli); the spike's 1.05 MB (0.22 MB) was for its own hand-made
profile.

A tip never changes the project. The developer decides whether a dropdown is
worth 0.17 MB. Whether gdslim should set a group's option itself, once the
project names none of its classes, is open: it would change what the safe
preset builds for every project.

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
trees the way Ctrl-C stops the CLI's. On Linux each runs in a sandbox of its
own, under per-job limits (see Running untrusted projects).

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

#### The job sandbox (Linux)

`gdslim serve -sandbox auto|bwrap|none` (default `auto`: bwrap when it is
installed and this system lets it make a sandbox, otherwise none, with a
warning). Each stage of a job (build, then verify) runs in a bubblewrap
sandbox of its own, made fresh and gone when the stage ends:

- **Namespaces:** new user, process, network, IPC, UTS and cgroup
  namespaces. The network namespace has only its own loopback, so nothing
  in it reaches another machine, or a service on this one. Everything in
  it dies with bwrap (`--die-with-parent`, and the process namespace's
  init), so cancelling a job or the server dying still stops it all;
  `--new-session` keeps it off the server's terminal.
- **Files:** an empty root with the system folders read-only (`/usr`,
  `/etc`, `/opt`, a merged `/usr`'s links), a new `/proc` and `/dev`, its
  own `/tmp`, and an empty home folder at the user's home path, where the
  editor and Chrome keep their settings and caches. The host's home is not
  there: not its keys, tokens or other jobs. Shown read-only: gdslim, the
  editor, Chrome, brotli (with the prefix it was installed in, such as a
  package manager's, but never the home folder, one of its own folders, or
  one that holds the jobs or the cache), the official templates, and the
  cache's `templates/`, `sizes/` and `served/`. Of the job's folder, the
  project and the scenario are read-only, and only `out/` is writable:
  `job.json`, the log and the upload are not there at all. The environment
  is cleared, so every tool is named by a flag.
- **Verify** serves the exports on 127.0.0.1 and Chrome loads them in the
  same sandbox, over its loopback. Chrome's own sandbox still works inside
  it (it makes its own user namespace).
- **Reading results:** the server reads what a job wrote (`build.json`,
  `verify.json`, the template request) through an `os.Root` at `out/`, as
  it already served downloads, so a link the job left there reaches
  nothing outside it.

bwrap rather than a container runtime: it is one small program with no
daemon and no root, which needs only unprivileged user namespaces, starts in milliseconds, runs
the same `gdslim` binary on the same paths (a job is still exactly the CLI
run, with no image to build or keep in step with the toolchain), and nests
inside a container that runs `serve` itself.

#### Limits

Each sandboxed stage runs in a systemd scope of its own under the user's
manager (`systemd-run --user --scope`), with `-job-memory` (MemoryMax, and
MemorySwapMax=0 so it can't page out instead), `-job-cpus` (CPUQuota) and
`-job-tasks` (TasksMax, which also caps a fork bomb: a process namespace
alone does not). The scope's OOMPolicy is stop: when the kernel kills one of
its processes for memory, the rest stop too, the scope's Result is
`oom-kill`, and the job fails saying it was stopped at its memory limit. The
server also follows the scope's `pids.events`, so a job that failed after
reaching its task limit says so. Memory the sandbox's `/tmp` and home use
counts against its memory limit.

`-job-disk` is the server's own: the extraction limits (`-max-extract`,
`-max-files`) bound what an upload brings, and a watch measures the job's
folder every 2 s while it runs (allocated blocks, and at least 4 KiB for
every file, so a million empty files count). A job that grows past it is
stopped and fails saying so. A tmpfs's `--size` is set to it too, when bwrap
takes one.

`job.json` records the sandbox and the limits each job ran under, and its
page shows them. The memory, CPU and task limits need a systemd user
manager with those controllers delegated (Linux): elsewhere, or without one,
they are not enforced, the server says so, and naming them is an error.
Without them, one job can take all of the machine's memory (each sandbox's
tmpfs is RAM too), CPUs and processes. That is the owner's call on
loopback, where the server still starts with a note. Beyond loopback, it
refuses to listen unless `-unsafe-no-limits` is named, and then warns
loudly. `job.json`'s `limits_enforced` is true only when every controller is
there.

#### Requests and volume

The checks above bound what one job can do. These bound what clients can
make the server do before a job runs, and how many jobs they can make:

- **Host header (DNS rebinding).** A page whose name is rebound to the
  server's address is, to the browser, the same origin as the server, so
  the same-origin check alone lets its POSTs through. The server therefore
  answers only the Host headers it expects, with 421 for any other:
  - on loopback, `localhost`, `127.0.0.1` and `[::1]` at its port;
  - beyond loopback, the names given with `-host` (a name without a port
    matches at any port), plus IP literals of the address the connection
    arrived on (for `0.0.0.0`, any of the machine's addresses), and
    `localhost` on a loopback connection. A rebound name is never an IP
    literal, so with no `-host` only IP literals are answered. The startup
    log prints the effective list.
- **Slow clients.**
  - Headers must arrive within 10 s, any other request within a minute,
    and an idle kept-alive connection closes after 2 minutes.
  - Responses get a minute each. The event stream and downloads get it
    again for every write (`http.ResponseController`) and clear the read
    deadline, so they last as long as the job or the file needs. A client
    that stops reading is cut off when a write stalls for a minute.
  - An upload is paced instead of timed. After 30 s it must have arrived
    at `-upload-min-rate` (32 KiB/s) on average. The read deadline is moved
    before each read to when the next byte is due, so a client that stops
    sending is cut off then. It must also end within `-upload-timeout`
    (30 min). A body that falls behind gets 408 and the connection closes.
- **Concurrent uploads.** At most `-max-uploads` (4) submissions are taken
  at once, from the upload's first byte to the job being queued
  (extraction included). Another gets 503 before its body is read.
- **Queue.** At most `-max-queued` (50) jobs wait. Another submission gets
  503, before its upload is read, saying the queue is full. Jobs queued
  before a restart are queued again whatever their number.
- **Template builds.** Every new build profile costs a template build
  outside the job's sandbox and its limits: about 5 GB of memory at the
  link, and many minutes of every CPU. Beyond loopback, at most
  `-template-builds` (4) distinct templates are built for jobs in any hour.
  A template built within the hour, such as one whose build failed, can be
  built again without counting twice. A job past the cap fails before
  anything is built, saying when the oldest build stops counting.
  `-template-builds 0` builds none, so jobs need templates the cache
  already has. On loopback there's no cap unless the flag is named.
  Without a sandbox the job's own build makes what it needs, and the cap
  has no say; there, the job's code already runs as the server's user.
- **Archive directories.** `archive/zip` parses the whole central directory
  into memory, about 190 bytes for each record however small, so a crafted
  directory of minimal records costs about 4× its size (measured with Go
  1.27: 1 M records of 47 bytes held 186 MB). Its count of records can't
  bound that: `archive/zip` checks only the low 16 bits. So before
  `archive/zip` reads the directory, a scan finds it as `archive/zip`
  does, ZIP64 records included, and walks it reading each record's fixed
  46 bytes. It refuses more records than `-max-files`, a directory
  larger than 1 KiB for each entry `-max-files` allows, a name longer
  than 4096 bytes, and records that run past the directory's end. The
  folders names imply still count toward `-max-files` during
  extraction, which costs nothing in `archive/zip`. Memory for the
  directory is now bounded by `-max-files`, not `-max-upload`: at most
  about 190 bytes per record plus twice the directory's bytes (names and
  comments are copied), about 2.2 KB × `-max-files`. At the defaults that
  is at most about 225 MB per upload (measured: 100 K records with
  977-byte comments), 0.9 GB for `-max-uploads` at once, where it was 2
  GiB and 8 GiB. The 1 M-record bomb above is refused having allocated
  a few KiB.

Retention and deletion of finished jobs are not built yet. Neither is a
hard bound on `out/` (the disk watch samples every 2 s) or a narrower mount
than a tool's whole install prefix. Each needs a decision first.

#### Templates the cache lacks

A template build needs no network either, since its sources are local, but
it writes to the shared cache and to the source tree, so it does not run in
the job's sandbox. A sandboxed build only reads the cache: `gdslim build
-from-cache` keys it with the toolchain's identity (the Godot and Emscripten
versions and the rest of the key's inputs), which the server reads first
with `gdslim template -identify`, so the job's sandbox needs neither the
source tree nor Emscripten. When the cache lacks a template, the build
writes `template-request.json` and exits 4. The server then:

1. reads the request through `os.Root`, after the sandbox is gone;
2. checks its build profile against the Godot version's own tables
   (`analyze.CheckProfile`): only known classes, and only build options and
   module switches analyze writes. Godot's SConstruct applies a profile's
   options to the build's settings, so a profile the job forged must not
   reach SCons;
3. builds it with `gdslim template`, in a sandbox of the toolchain's: no
   network, the source tree, emsdk and the template cache writable, the job
   seen only as the checked profile and the build's log. It shares the
   host's process ids, since the tree's lock and its SCons record name pids
   other builds check. It runs without the job's limits: it is the
   server's own work, from Godot's source and a checked profile, bounded by
   the server's own limits;
4. runs the job's build again, which now finds it. A build that asks again
   fails: its profile changed between two runs.

So a job never writes to the cache, and the cache only ever holds templates
SCons built from Godot's source. The alternative, giving the job's sandbox
the cache under its lock, would let a project's export plugin replace a
template other jobs then ship. A cache miss costs a second import of the
project, next to minutes of compiling; a hit costs nothing more.

#### Without a sandbox

On macOS and Windows, and on Linux without bwrap or with `-sandbox none`,
stages run as they are, with the server's user's network and files. The
server warns when it starts so, and more loudly when it listens beyond
loopback.

## Targets

1. **Web** first: the platform where size decides whether a game is played.
2. **Android**: `gdslim build -platform android` builds the engine library
   (`libgodot_android.so`, release) for each ABI the preset turns on and
   puts it into the official template: the prebuilt APK template, or the
   release AAR of Godot's Gradle build template for presets that export
   with Gradle, as an APK or an Android App Bundle, whichever the preset
   exports. A GDExtension's library is read, for each ABI, for the engine
   classes it names, which are kept. Still to come: `verify` on a device,
   and debug exports.
3. **Desktop** (Linux, Windows, macOS) and **retro handhelds** (aarch64 Linux).
4. **iOS**.

## Benchmarks

Confidence comes from a fixed set of MIT-licensed Godot 4 projects, pinned by
commit, measured on every change to the engine: size raw, gzip and brotli,
time to first frame, and verification results. See
[benchmarks/](../benchmarks/).
