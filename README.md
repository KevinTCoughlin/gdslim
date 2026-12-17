# gdslim

Smaller Godot exports, proven to still work.

Point gdslim at a Godot project and a target. It builds a custom export
template that leaves out the engine features your game doesn't use, drops
files the game doesn't need, plays the result in a headless browser, and
compares it with the official build. You get a slimmer build and a
before-and-after report, or a clear reason why a preset was refused.

**Status: prototype.** The [spike](spike/) proved the idea on one game. The Go
CLI is being built in small steps; see [the design](docs/design.md).

## What the spike showed

On [magic-square](https://github.com/KevinTCoughlin/magic-square), a Godot 4.8
puzzle game, transferred with brotli:

| Build | Download | First frame at 10 Mbit/s | Looks like the official build |
|---|---:|---:|---|
| Official template | 8.18 MB | 7.3 s | baseline |
| **Safe** preset | **3.65 MB** | **3.5 s** | pixel-identical |
| Smallest preset | 3.23 MB | 3.2 s | text spacing differs |

Each custom template compiled in 65 to 112 seconds on a 10-core laptop.
magic-square is a best case (UI only); the benchmark set will show what
heavier games gain. Details and the scripts are in [spike/](spike/).

## Use

From a clone, with Go 1.26 or later:

```sh
go build ./cmd/gdslim
./gdslim analyze -exclude 'tests/*, addons/gut/*' path/to/project > report.json
```

`gdslim analyze` scans the project and writes `gdslim.gdbuild`, a build
profile that disables the engine classes the project does not use and turns
off the build options it does not need, such as 3D, physics or XR, by the
editor's own rules. It also turns off the engine modules the project does not
need, such as networking, audio codecs or image formats; the report says why
it keeps each one it keeps. Godot 4.8 is supported. `-exclude` takes the files your
export leaves out (see [Excluding files](#excluding-files)); the JSON report lists the classes used and disabled, the
build options set and the tips (below). Like the editor, the scan skips hidden folders, folders
with a `.gdignore` file and nested projects, and reads only the
imported files in `.godot` (compressed ones, such as imported 3D scenes,
decompressed), so the profile is the same whether or not the
project was exported before. A project that was never imported, such as a
fresh clone, or one with files the editor would import again (added or
changed since the last import, by the editor's own checks), is imported on a
copy first when `-editor` (or `GODOT`) names a Godot editor at the project's
version; without one, the report lists those files under `not_imported`.
Godot 3 class names that Godot 4 still loads, such as `Spatial` or
`OpenSimplexNoise`, keep the class they stand for.

A script can reach classes it never names: `get_world_3d().get_space()` needs
`World3D`, because GDScript types each engine call and property read by its
signature and fails to parse when a class in it is disabled. So for every
kept class, analyze also keeps the classes in the signatures of the methods
and properties your scripts name (any word in a script counts), and repeats
until nothing new is added. The report lists them under `reached`, with the
member, such as `"World3D": "Node3D.get_world_3d"`. `-all-members` follows
every member of every kept class instead, whether scripts name it or not;
that keeps 3D, image loaders and networking in every project of the
benchmark corpus, so it is a fallback, not the default.

The report's `tips` say, for each build option the build keeps (3D, 2D
physics, a renderer, the advanced text server, ...), what in the project
keeps it, so you can decide whether that feature is worth its bytes:

- a kept class the option asks for, with the chain back to a class the
  project names and the file and line that name it (`level.tscn:3` uses
  `MeshInstance3D`, which inherits from ... `Node3D`), or `gdslim.keep`'s
  line, or the editor's always-kept classes;
- a `project.godot` setting, marked `default` when the file leaves it out;
- an `.import` file, such as a font imported as a multichannel signed
  distance field;
- for an option no rule of its own decides, such as FreeType, the kept
  option it goes with (the advanced text server).

`-tips` also prints them on stderr, a line for each:

```
disable_3d:
  level.tscn:3 uses MeshInstance3D, which inherits from GeometryInstance3D, which inherits from VisualInstance3D, which inherits from Node3D
opengl3:
  project.godot sets rendering/renderer/rendering_method to "gl_compatibility"
```

Options the profile turns off get no tip, and neither do those no rule
decides, such as the platform's audio drivers. What dropping a feature
would save is not in the tips yet.

What the game makes from a name it builds at run time, such as
`ClassDB.instantiate(kind)` with `kind` read from level data, no scan can
see. List it in `gdslim.keep` at the project root, one class to a line, or
`module <name>` for an engine module, such as an image format the game
decodes from downloads:

```
# Spawned by name from level data.
Sprite2D
module jpg  # Image.load_jpg_from_buffer
```

A class named in a script's string, such as `ClassDB.instantiate("Sprite2D")`,
is kept without one.

### Build and verify for Web

```sh
./gdslim build -preset safe -exclude 'tests/*, addons/gut/*' -o out path/to/project
./gdslim verify -scenario my-game.txt out
```

`gdslim build` analyzes the project as `gdslim analyze` does (on a copy,
imported first) and writes the profile and the analysis next to the build
(`out/gdslim.gdbuild`, `out/analyze.json`); pass `-profile` to build from a
profile you made with `gdslim analyze` instead. It then compiles a custom Web
export template from the profile, or
takes it from the cache (`~/.cache/gdslim`, keyed by the Godot version, the
Emscripten version, the profile, the build flags, the source tree's local
changes and `custom.py`, and the environment SCons reads, such as
`SCONSFLAGS`), then exports the project three times with the headless editor: with the official template
(`out/official`), with the baseline (`out/baseline`), and with the custom one and `-exclude` (`out/slim`).
The baseline is a template built from the same source tree, with the same
Emscripten and flags as the custom one but no profile (every class and
module in), cached once for every project; its export has the official
export's files. So the official build is what you ship today, and the
baseline tells the toolchain's effect apart from the profile's:
`build.json`'s `sizes` splits what slim saves into toolchain and flags
(official to baseline), the profile (baseline to slim, engine files) and
`-exclude` (the `.pck`).
Builds can run at once: builds in one source tree take turns (the second
waits, and says so), and the cache only ever holds complete templates, each
checked against its manifest before it is used. What a killed build left in
the cache is removed by the next build, once the killed one's process is gone.
A killed build's SCons and compilers stop with it on Unix; on Windows, the
next build in that tree waits for them to finish.
The project's Godot version comes from `config/features` in
`project.godot`, and the editor and source tree must be at that version. A
project saved by an older version, such as 4.7 for a 4.8 editor, builds
with `-godot 4.8`, as `gdslim analyze -godot 4.8` analyzes it: the editor
upgrades the copy when it imports it, and `build.json` records both
versions (`project_godot`, `godot_override`). The editor is `-editor` (or
`GODOT`).
It needs the Godot editor, a Godot source tree at the same version, SCons and
Emscripten; `gdslim build -h` says where to get them. The **safe** preset
builds with full link-time optimization for size; **smallest** also swaps in
the simpler text server (no kerning or shaping).

Both exports use the project's own Web export preset from
`export_presets.cfg`, so the comparison matches what you ship: its custom
HTML shell, head include, canvas resize policy, progressive web app,
VRAM compression, exclude filter and every other option, as written. Two
things change: encryption is off (the templates have no key), and the
templates are the official and the slim one. With more than one Web preset,
it takes the one the editor runs, or the first; `-export-preset <name>`
picks another, and `-export-preset none` takes gdslim's stock preset (the
editor's defaults, every file), as does a project without a Web preset.
`build.json` says which. An `export_presets.cfg` the editor cannot parse, such
as one with a merge conflict, makes it load none of its presets, so build
refuses it up front, saying where it stops; with `-export-preset none`, the
copy exports with gdslim's presets alone.

The template variant follows the preset too. With thread support on
(`variant/thread_support`), all three templates are the threaded ones
(SCons `threads=yes`, the official `web_release.zip`); otherwise the
no-threads ones (`web_nothreads_release.zip`). `-debug` exports all three
with debug templates (`target=template_debug`, `web_debug.zip` or
`web_nothreads_debug.zip`). Each variant, and each variant's baseline, is a
cache entry of its own, and `build.json`'s `variant` says which was built.
The official template is the one installed for the editor's version;
`-official-template` names the file, or a folder of Godot's export
templates to take the variant's from.
A preset with GDExtension support is refused: it needs a dynamically linked
(dlink) template, and an extension can call any engine class, which
analyzing the project can't see.

### Excluding files

`-exclude` works the same in `analyze` and `build`: it takes the editor's
own export filter (an export preset's "Filters to exclude files"), so one
value leaves the same files out of the analysis and the slim export.
Patterns are comma-separated, and the flag can be repeated. Each is a glob
over the path from the project root, matched as the editor matches it: `*`
is any text, slashes included, `?` one character other than `.`, letters
match in either case, and a pattern may start with `res://`. So `tests/*`
is everything under `tests/`, `*.md` every Markdown file, and `LICENSE`
only the root's. The project Web preset's own exclude filter is added
(unless `-export-preset none`); the official export leaves out only that one.

`gdslim verify` loads the slim export and the baseline's in headless Chrome
or Chromium (`-against official`: the official export's instead), plays a
scenario (`wait`, `click`, `key`, `press`, `release`, `type`, `sound`,
`screenshot`; see [benchmarks/scenarios](benchmarks/scenarios/)) and
compares the screenshots. The game runs on verify's own clock, a frame at a
time at 60 frames a second of game time, so a scenario plays the same on a
busy machine. It refuses the preset, with exit status 3, if the slim build
doesn't start, fails a step (such as playing no sound), logs an error the
other one doesn't, or looks different: safe allows no differing pixel,
smallest 2 %. Against the baseline, built by the same compiler with the
same flags, a difference can only come from the profile; against the
official build, what the toolchain changes counts too. A threaded export
is served with `Cross-Origin-Opener-Policy: same-origin` and
`Cross-Origin-Embedder-Policy: require-corp`, as it needs for
`SharedArrayBuffer`, and a load whose page isn't cross-origin isolated
fails.

Then it times the first frame of the official and slim exports, and the
baseline when it compares against it, on
a throttled connection (default 10 Mbit/s, 40 ms latency, `-mbps 0` to
skip), every file served with brotli as a CDN would, and reports the
medians of three loads and the slim build's difference from each. These
loads run without verify's clock, timed in real time, and never refuse a
preset. Results for the whole benchmark set are in
[benchmarks/](benchmarks/README.md#gdslim-safe-and-smallest).

### Serve

```sh
./gdslim serve -editor path/to/godot -godot-src path/to/godot-src -emsdk path/to/emsdk
```

`gdslim serve` runs `gdslim build` and `gdslim verify` as jobs behind a web
page, at <http://localhost:8370/> by default. Upload the project as a zip
archive (or, since the server listens on loopback, name its folder), pick
the preset, the `-exclude` filter and a scenario, and follow the log and the
stage as the job runs. The results page shows `build.json`'s sizes
(official, baseline and slim, and what the saving comes from), verify's
verdict with its screenshots and first-frame times, and the slim export to
download, whole as a zip or file by file. A job is the same `gdslim build`
and `gdslim verify` the CLI runs, with the toolchain flags `serve` was given
(`-editor`, `-godot-src`, `-emsdk`, `-scons`, `-cache`, `-chrome`, ...), so
a result can be reproduced locally.

Jobs run one at a time (`-workers` for more: a template link takes up to
about 5 GB of memory). They are kept in `-data` (`~/.cache/gdslim/serve`)
and survive a restart; a job that was running when the server stopped is
marked interrupted. Cancel stops the job and every process it started.
`GET /api/jobs` and `/api/jobs/<id>` return the jobs as JSON, and a `POST
/jobs` that accepts `application/json` answers with the new job's id.

Opening a project in the Godot editor runs its `@tool` scripts and plugins,
so `serve` runs the code of every project it is given, and it has no
accounts. It listens on 127.0.0.1 unless `-listen` names another address,
and then warns, and stops taking local folders. Archives are size-limited
(`-max-upload`, `-max-extract`, `-max-files`) and refused if an entry leaves
the archive's folder or is a link; downloads come only from the exports,
screenshots, logs and reports, served sandboxed; and a POST from another
origin is refused.

The server answers only the Host headers it expects, so a web page whose
name is rebound to its address (DNS rebinding) gets a 421. On loopback
those are `localhost`, `127.0.0.1` and `[::1]` at its port. Beyond loopback,
they are the names given with `-host` (repeat it; a name without a port
matches at any port) and IP literals of the listen address. The startup
log prints the list.

Slow and idle clients are cut off: headers within 10 s, other requests
within a minute, idle connections after 2 minutes. An upload must keep up
`-upload-min-rate` (32 KiB/s) after its first 30 s and finish within
`-upload-timeout` (30 min). The live log and downloads stream for as long
as they need, but any one write that stalls for a minute ends them. These
limits refuse new work with a 503 that says why:

- `-max-uploads` (4) uploads at once;
- `-max-queued` (50) jobs waiting in the queue.

An archive's directory is counted before it is read, and refused past
`-max-files` entries or 1 KiB of directory for each, so reading it takes at
most about 2.2 KB of memory per entry `-max-files` allows (about 225 MB at
the default), whatever `-max-upload` is, for each of `-max-uploads`. Beyond
loopback, `-template-builds` (4) caps the new templates built for jobs each
hour, since each new build profile costs a template build of about 5 GB and
many minutes outside the job's sandbox. A job past the cap fails and says
when to retry. On loopback there's no cap unless the flag is named.

On Linux with bubblewrap (`bwrap`), each stage of a job runs in a sandbox of
its own (`-sandbox auto`, the default): no network but its own loopback, its
own `/tmp` and an empty home folder, the editor, Chrome and the caches
read-only, and only the job's output folder writable. Templates the cache
lacks are built outside the job's sandbox, from the build profile the job
wrote once it is checked, so a job never writes to the cache. Each stage
runs under `-job-memory`, `-job-cpus` and `-job-tasks` (a systemd scope), and
`-job-disk` caps the job's folder; a job stopped at a limit fails and says
which. Without bwrap, or on macOS and Windows, jobs run unsandboxed and the
server warns. Where those limits can't be enforced (no systemd user manager,
or one without the memory, cpu and pids controllers), the server stays on
loopback: `-listen` beyond it is refused unless `-unsafe-no-limits` is named,
which warns loudly. See [the design](docs/design.md#the-job-sandbox-linux).

## Planned

- Project checks and **tips** in `gdslim analyze`: which of your nodes keep a
  whole engine feature in the build, and what removing them would save. For
  magic-square: one `OptionButton` keeps the advanced GUI classes; replacing it
  would save 0.22 MB more.
- `gdslim serve`: a sandbox per job, retention, webhooks and resuming a job
  from its last finished stage.
- Targets after Web: Android, desktop, retro handhelds.

## License

MIT. See [LICENSE](LICENSE). Not affiliated with the Godot Foundation.
