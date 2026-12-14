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

## Planned

- `gdslim analyze`: what the project uses, project checks, and **tips**: which
  of your nodes keep a whole engine feature in the build, and what removing
  them would save. For magic-square: one `OptionButton` keeps the advanced GUI
  classes; replacing it would save 0.22 MB more.
- `gdslim build --target web --preset safe|smallest`
- `gdslim verify`: load, play a script, compare screenshots with the official build.
- `gdslim serve`: the same engine behind a web interface and a job queue.
- Targets after Web: Android, desktop, retro handhelds.

## License

MIT. See [LICENSE](LICENSE). Not affiliated with the Godot Foundation.
