# Benchmarks

Godot 4 projects that gdslim is measured against. Each one must be
MIT-licensed (checked in the project's own LICENSE file at the pinned commit),
open the current Godot version without errors, and export to Web. Together
they cover 2D physics, audio, particles, shaders, tilemaps and 3D.

The projects are listed in [projects.tsv](projects.tsv) and fetched at run
time; none of their files are committed here.

```sh
benchmarks/fetch.sh      # each project at its commit, after checking its license is MIT
benchmarks/baseline.sh   # import, open without errors, export to Web, measure
benchmarks/ttff.sh       # time to first frame in headless Chrome (npm ci in spike/ first)
benchmarks/slim.sh       # gdslim analyze, build and verify, safe and smallest
```

`fetch.sh` makes one shallow, sparse checkout per repository and copies each
project into `.cache/benchmarks/projects/`. `baseline.sh` imports each project,
fails if opening it then logs an error, exports it with the spike's stock
preset (every resource, the official no-threads template) and measures every
file of the export. `ttff.sh` loads each export three times with the spike's
`loadtest.mjs` and keeps the median: headless Chrome on a 10 Mbit/s connection
with 40 ms latency, every file served with brotli, ready when Godot's loading
screen is gone. `slim.sh` runs gdslim on each project, plays
[scenarios/](scenarios/)`<name>.txt` in `gdslim verify` and writes one row
per project and preset, as in [results.tsv](results.tsv).

## Baseline: official template

Godot 4.8 stable, `benchmarks/fetch.sh && benchmarks/baseline.sh && benchmarks/ttff.sh`.
Sizes are in MB for the whole export: raw, `gzip -9` and `brotli -q 11`.
Ready is the median time to the first frame, in seconds; every project loaded
with no console errors.

| Project | Covers | Commit | License | Raw | gzip | brotli | Ready |
|---|---|---|---|---:|---:|---:|---:|
| [magic-square](https://github.com/KevinTCoughlin/magic-square) | UI puzzle | `9ebd85e07f12` | MIT | 33.87 | 11.06 | 8.18 | 7.61 |
| [physics_platformer](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/physics_platformer) | 2D physics, tilemaps, particles, audio | `64e8cd6dd149` | MIT | 34.34 | 11.47 | 8.35 | 8.11 |
| [isometric](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/isometric) | 2D tilemaps, particles | `64e8cd6dd149` | MIT | 36.27 | 13.45 | 10.57 | 9.78 |
| [screen_space_shaders](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/screen_space_shaders) | 2D shaders | `64e8cd6dd149` | MIT | 34.98 | 12.17 | 9.28 | 8.45 |
| [3d/platformer](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/3d/platformer) | 3D physics, particles, audio | `64e8cd6dd149` | MIT | 33.49 | 10.59 | 7.70 | 8.48 |
| [Starter Kit 3D Platformer](https://github.com/KenneyNL/Starter-Kit-3D-Platformer/tree/3fa8a04b1c01) | 3D game, Forward+, audio | `3fa8a04b1c01` | MIT | 41.25 | 11.87 | 8.60 | 8.60 |

The engine is most of every export: the template's `index.wasm` is 32.01 MB
raw, byte for byte the same file in all six. magic-square's row matches the
spike's stock measurement in [spike/README.md](../spike/README.md); the spike
timed 7.26 s for it.

At 10 Mbit/s the download is most of the wait: magic-square's 8.31 MB takes
about 6.65 s of its 7.61. Less the download, the projects start in about 1 s
(magic-square, screen_space_shaders) to 2.2 s (3d/platformer, the smallest
download).

Next: the Android and GDExtension benchmarks (#17),
cascadiacollections/saltline and racer.
