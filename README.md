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
./gdslim analyze -exclude 'tests/.*' path/to/project > report.json
```

`gdslim analyze` scans the project and writes `gdslim.gdbuild`, a build
profile that disables the engine classes the project does not use and turns
off the build options it does not need, such as 3D, physics or XR, by the
editor's own rules. Godot 4.8 is supported. `-exclude` takes the paths your
export leaves out; the JSON report lists the classes used and disabled and the
build options set. Like the editor, the scan skips hidden files and folders,
folders with a `.gdignore` file and nested projects, and reads only the
imported files in `.godot`, so the profile is the same whether or not the
project was exported before.

## Planned

- Project checks and **tips** in `gdslim analyze`: which of your nodes keep a
  whole engine feature in the build, and what removing them would save. For
  magic-square: one `OptionButton` keeps the advanced GUI classes; replacing it
  would save 0.22 MB more.
- `gdslim build --target web --preset safe|smallest`
- `gdslim verify`: load, play a script, compare screenshots with the official build.
- `gdslim serve`: the same engine behind a web interface and a job queue.
- Targets after Web: Android, desktop, retro handhelds.

## License

MIT. See [LICENSE](LICENSE). Not affiliated with the Godot Foundation.
