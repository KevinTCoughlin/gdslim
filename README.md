# gdslim

Smaller Godot exports, proven to still work.

Point gdslim at a Godot project and a target. It builds a custom export
template that leaves out the engine features your game doesn't use, drops
files the game doesn't need, plays the result in a headless browser, and
compares it with the official build. You get a slimmer build and a
before-and-after report, or a clear reason why a preset was refused.
Web is the first target; Android APKs build too, without a `verify` yet.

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

From a clone, with Go 1.28rc1 or later:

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
- for an option the engine does not compile without, what needs it: an
  Android template with RenderingDevice needs `vulkan`, and the csg module
  needs 3D physics. The editor's own rules would turn such an option off;
  the profile keeps it, and the report lists it under `needed`.

Each tip also has what dropping the option would save: `saving`, in bytes,
raw and with brotli, or `unmeasured` with the reason when nothing measured
it. The numbers come from a table measured once for each Godot version
([savings_web.json](internal/godotdata/4.8/savings_web.json)), not from a
build of your project: for each option, a reference Web template built with
only that option off, against one with everything in (an empty build
profile, with the safe preset's flags). With `-platform android` they come
from a table of its own
([savings_android.json](internal/godotdata/4.8/savings_android.json)), and
are of another thing: the engine library, `libgodot_android.so` for
arm64-v8a, which an APK stores as it is (raw), and the same library
compressed with brotli. So they are free to compute, and approximate:

- **Savings don't add up.** `disable_3d` also leaves out 3D physics, 3D
  navigation and XR, which have entries of their own, and features share
  code that goes only with the last of them.
- **Your build keeps less than the baseline**, so dropping a feature from it
  can save more or less than the entry says.
- An option for what the Web template never holds, such as Vulkan, Wayland
  or OpenXR, saves nothing, and the tip says so.
- The table is of Web templates. With `-platform android` no tip has a
  saving yet.
- What is not measured says so: the tip has `unmeasured` with the reason,
  and the table lists those options under the same name.

After the options come the **class groups**: classes the engine registers
only without an SCons option that the editor's build profile has no setting
for. Godot 4.8 has one, the advanced GUI classes (`disable_advanced_gui`:
`OptionButton`, `PopupMenu`, `Tree`, `TextEdit`, `RichTextLabel`, `SpinBox`,
`FileDialog`, ...; [class_groups.json](internal/godotdata/4.8/class_groups.json)).
A group's tip lists the classes of the group the build keeps (`kept`), what
keeps them, and the saving for the group's option. A profile disables a
group's classes one at a time, like any other class, and the editor's rules
always keep `Window` and what inherits from it (`FileDialog`, `PopupMenu`,
and what those depend on: 7 of the 30 classes), so **no profile gdslim
writes drops the whole group**: taking the `OptionButton` out of a game
changes nothing by itself. The tip's `by_project` says whether a class the
project names stands in the way. Once none does, add
`"disable_advanced_gui": true` to `disabled_build_options` in the profile
`gdslim analyze` wrote and build it with `gdslim build -profile`;
`gdslim verify` then checks the result as any other.

A group's saving is measured for the build a profile leaves, not only for
the whole group: the table's `keeping` entries are reference builds whose
profile had already disabled the group's other classes. A project whose
build keeps exactly those classes gets that figure (0.69 MB raw for the 7
classes every profile keeps, against 1.53 MB for all 30). For any other set
the tip gives the whole group's saving as an upper bound (`every_class`).
[benchmarks/](benchmarks/README.md#tips-the-savings-table-against-real-builds)
has the table checked against real builds: following the advanced GUI tip
on a copy of magic-square saved 0.80 MB raw (0.17 MB brotli).

`-tips` also prints them on stderr, a line for each:

```
disable_3d: saves 5.79 MB raw, 1.20 MB brotli
  level.tscn:3 uses MeshInstance3D, which inherits from GeometryInstance3D, which inherits from VisualInstance3D, which inherits from Node3D
vulkan: saves nothing: the template is the same without it
  rendering/rendering_device/driver is "vulkan" by default (project.godot leaves it out)
opengl3: no measured saving (not measured: the Web template has no other renderer, so a template without it draws nothing)
  project.godot sets rendering/renderer/rendering_method to "gl_compatibility"
module_text_server_adv_enabled: saves 1.57 MB raw, 0.45 MB brotli, measured with module_text_server_fb_enabled on
  main.gd:1 uses Control, which inherits from CanvasItem
disable_advanced_gui (class group advanced_gui: keeps AcceptDialog, ConfirmationDialog, FileDialog, OptionButton, PopupMenu, TextEdit, Tree): saves 0.69 MB raw, 0.15 MB brotli
  game.gd:40 uses OptionButton
  the editor always keeps AcceptDialog, ConfirmationDialog, FileDialog, PopupMenu
  gdslim never sets this option, and the classes the editor always keeps stay in every profile: to drop the group, do without the classes above, then add "disable_advanced_gui": true to the profile's disabled_build_options and build with -profile
Savings: measured on Godot 4.8.stable Web templates (safe preset, no threads, release) of 27.61 MB raw, 6.39 MB brotli with everything in. Each saving is what a reference template built with only that option off is smaller by than one with everything in. Savings overlap, so they don't add up, and a project's own build, which keeps less, can save more or less.
```

Options the profile turns off get no tip, and neither do those no rule
decides, such as the platform's audio drivers. Every option a tip can name
is measured for Godot 4.8 but two: `opengl3`, the Web template's only
renderer, and the fallback text server, which only comes in for the
advanced one. 3D physics is measured with the csg module off, which does not
compile without it. The modules gdslim decides by its own rules (SVG, audio
codecs, networking, ...) have no measured savings yet. Before the option tips,
`-tips` lists the modules the profile disables and why it keeps each remaining
module. When a class keeps a module, the tip traces the class back to its
source file and line when available. The table is
regenerated with `go run ./internal/godotdata/gensavings` (`-h` says how;
`-list` what is measured and what is not): a build for each option, several
minutes each on 6 cores (3 to 11 measured). The Android table
(`-platform android`) has every entry the Web one has but `vulkan`, which
an Android engine does not compile without, and what Android never builds
measured as zero; the
[benchmarks](benchmarks/README.md#tips-on-android-the-savings-table-of-the-engine-library)
list them beside Web's.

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

**What the copy holds.** The project is copied so the editor never writes
to it. The copy leaves out what neither the editor nor an export reads, and
says how much on stderr:

- folders the editor never enters: one with a `.gdignore` file or another
  `project.godot`, and hidden folders (`.venv`, `.cargo`). The file system
  scan skips them, and so do a preset's include and exclude filters;
- compiler output in a build tool's cache, such as a cargo `target` folder
  of several GB: a folder with a `CACHEDIR.TAG` file or cargo's
  `.rustc_info.json`, whatever its name. Only object files, libraries, Rust
  metadata, dependency lists, debug information and files with no extension
  are left out there; the editor lists none of them. An image or a JSON
  file in such a folder is copied, since an export of all resources packs
  it.

A file in one of those folders is still copied if a `.gdextension` file
lists it (the library the editor loads and the one the export ships), if a
preset's `include_filter` matches it, or if its `res://` path, or a folder's
above it, is written in `project.godot`, `export_presets.cfg`, another
`.cfg` file or a script. `.godot` and the root's `android` folder are always
copied whole (but a Gradle preset's `android/build`, which gdslim replaces
with the official build template, is not). `-copy-all` copies everything,
for a project whose export plugin reads such a file by a path it puts
together at run time.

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

### Build for Android

```sh
./gdslim build -platform android -preset safe -o out path/to/project
```

The same three exports as for Web, as APKs (`out/official/game.apk`,
`out/baseline/game.apk`, `out/slim/game.apk`), with the same analysis,
template cache, source tree lock and `build.json`. Release only, so far.

What gdslim compiles for Android is the engine library,
`libgodot_android.so`: the baseline with every class and module, and the
slim one from the profile, each with the NDK that Godot's source tree names
(29.0.14206865 for 4.8), from `-android-sdk` (or `ANDROID_HOME`). Everything
else in the APK is the official template's: the Java side, the manifest,
`libc++_shared.so`. The cache holds the two libraries, keyed like the Web
templates, with the NDK version in place of Emscripten's.

It exports with the project's own Android preset (the one the editor runs,
or `-export-preset <name>`; a project without one is refused), and
`build.json` lists what it changes: encryption is off, and
`-android-package` replaces the application id in all three exports, so they
install beside the game instead of over it.

**ABIs.** The export is for the architectures the preset turns on
(`architectures/arm64-v8a` and so on; arm64-v8a if it turns on none), or
for those `-android-abi` names: `arm64-v8a`, `armeabi-v7a`, `x86_64`, `x86`,
comma-separated. Each ABI takes two engine builds, the slim one and the
baseline, from the one profile; `build.json`'s `android.abis` lists them,
and `android.others` has the engines and libraries of every ABI after the
first. The analysis reads a GDExtension's library for each ABI. The module
rules are those of arm64-v8a, which builds every module any Android ABI
does (the 32-bit ones build no `raycast`).

**AAB.** A preset that exports an Android App Bundle
(`gradle_build/export_format=1`) is exported as one, `game.aab` in each
folder; `-android-format apk` or `aab` overrides the preset. A bundle needs
a Gradle preset, as in the editor. A bundle is what a store takes, not what
a phone downloads: the store makes each device an APK with its own ABI's
libraries, so `sizes` of a bundle compare the bundles, and a download is
smaller. `bundletool build-apks` and `get-size total` give a device's
download; [benchmarks/README.md](benchmarks/README.md#aab-and-a-second-abi)
has both for one project.

- A preset that exports with the **prebuilt APK template** gets a copy of
  the official `android_release.apk` with the engine library replaced, and
  no other ABI's libraries, as its custom template (`out/templates/`).
- A preset that exports with **Gradle** (`gradle_build/use_gradle_build`)
  ignores custom templates and builds the project's `android/build`. gdslim
  installs the official build template (`android_source.zip`) in the copy,
  replacing whatever the project had there, and puts its engine library
  into the template's release AAR before the baseline and the slim export.
  Android plugins (AARs) are built in as in any Gradle export. It needs the
  editor's Android SDK and Java SDK settings.

A signed release export needs the keystore in the environment
(`GODOT_ANDROID_KEYSTORE_RELEASE_PATH`, `_USER`, `_PASSWORD`); a debug
keystore will do for an APK that is only measured or tried on a phone.

`build.json`'s `sizes` compare the three APKs, raw, gzip and brotli (an app
store compresses what it delivers). An APK is one file, so the profile's
part is read from the engine library's entry in the baseline and the slim
APK (every ABI's, added up), and the rest of the difference goes to
`-exclude`. Its `android` section has each APK's engine library (size and
SHA-256) and its other native libraries, for each ABI. An APK that lacks a
native library the official APK has for the same ABI is an error, as is,
without Gradle, an engine that is not byte for byte the one built; Gradle
strips the library again, so there only its size is checked. A bundle holds
its libraries deflated, so there the engine's part is its deflated entry.

#### Projects with a GDExtension

On Android a GDExtension is an ordinary shared library in the APK, loaded by
the same engine library as any other export, so gdslim builds for it (on the
Web it needs another kind of template, which gdslim refuses). The project
builds its own library first; gdslim never does.

Native code can call any engine class, and no scan of scenes and scripts
sees which. So with `-platform android`, `analyze` (and `build`) also reads
the library the `.gdextension` file lists for the export (`android`,
`arm64`, `release`, and the preset's custom features, picked as the engine
picks it) and the files under `[dependencies]`, and **keeps every engine
class whose name is anywhere in them**. A binding reaches the engine by
name: it asks for a class's method, or makes an object, with the class's
name as text, so the name is in the library. The report lists the classes
under `extensions`; the build options and modules follow from them as from
any kept class. A library the file lists but the project lacks is an error:
build it first.

The rule keeps too much rather than too little. A name inside a longer word
counts, so does a word in a message, and a binding that names every class it
knows keeps every class, which is what it needs. Short names pay for this:
`IP` is kept for "GRIP" (and for two bytes of machine code that happen to
spell it), `Tree` for `SceneTree`, `Curve` for a game's own word. A stricter
rule (the name as a whole word, or as a whole string with a NUL after it)
would drop classes the game uses: a Rust binding stores its class names end
to end, with nothing between them
(`...LabelNode2DPerformanceRenderingServer...`). In the two benchmark games'
libraries, 22 and 23 of the 53 and 49 classes found stand as a whole word
anywhere, and 11 as a whole string; `Label`, `Button` and
`AudioStreamPlayer` are not among them. Of an ELF library, only the sections
loaded as code and data are read; symbol tables are not, since a Rust or C++
symbol spells out every type linked in, used or not.

What it can miss, and `gdslim.keep` is for:

- a class the library names only at run time: a name it puts together, or
  reads from a file or the network;
- a library whose text is packed or encrypted, or not ASCII or UTF-8;
- a library the extension loads itself that `[dependencies]` doesn't list;
- an Android plugin's own native code (gdslim reads no AAR);
- an object the library only receives from the engine and passes on: that
  needs no class by name, but a script that then asks for the class would
  not find it.

Two things an extension has to do itself, because the slim engine has fewer
classes than its binding was generated for: not look up every class when it
loads (godot-rust's `lazy-function-tables` feature; godot-cpp looks a class
up when it is first used), and fail clearly if a class it needs is gone,
since a missing class otherwise shows up only when the call is made.

There is no `gdslim verify` for Android yet.
[benchmarks/android-check.sh](benchmarks/android-check.sh) is the check as a
script: it installs the baseline and the slim APK on a phone under a scratch
application id, starts each, taps through a short session, and refuses the
slim one if it does not start, dies, or logs a crash or an error the
baseline does not. It does not compare what is drawn.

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

- Project checks in `gdslim analyze`.
- Tips: savings for the modules gdslim decides (SVG, audio codecs,
  networking, ...), and for targets other than Web and Android.
- `gdslim serve`: a sandbox per job, retention, webhooks and resuming a job
  from its last finished stage.
- Android: `gdslim verify` on a phone or an emulator, the other ABIs, AAB
  and debug exports.
- Targets after Android: desktop, retro handhelds.

## License

MIT. See [LICENSE](LICENSE). Not affiliated with the Godot Foundation.
