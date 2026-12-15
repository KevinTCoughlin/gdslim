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

## gdslim: safe and smallest

`benchmarks/slim.sh` with Godot 4.8 stable, Emscripten 6.0.12 and the 4.8
stable source tree, on Fedora (16 cores), headless Chromium 159 with
SwiftShader. Every project played its scenario from [scenarios/](scenarios/).
The rows are in [results.tsv](results.tsv).

Sizes are in MB for the whole export, raw / `brotli -q 11`: the official
template's export (as in the table above), the baseline (gdslim's own build
of the template with the same toolchain and no profile) and the slim one.
Smaller is the slim export against the official one, brotli. Verified is
`gdslim verify`'s verdict against the baseline (its default), with the most
pixels any screenshot has differing; smallest's are text drawn by the
fallback text server. First frame is the median of three loads, in seconds,
at 10 Mbit/s with 40 ms latency, every file served with brotli, as `ttff.sh`
loads them (official here is within 0.9 s of the table above: these runs
shared the machine with other template builds).

| Project | Preset | Official | Baseline | Slim | Smaller | Verified | First frame: official | baseline | slim |
|---|---|---:|---:|---:|---:|---|---:|---:|---:|
| magic-square | safe | 33.87 / 8.18 | 29.17 / 7.83 | 14.79 / 3.58 | 56 % | accepted, 0 px | 7.50 | 7.20 | 3.62 |
| magic-square | smallest | 33.87 / 8.18 | 29.17 / 7.83 | 13.22 / 3.13 | 62 % | accepted (9,248 px) | 7.91 | 7.42 | 3.51 |
| physics-platformer | safe | 34.34 / 8.35 | 29.65 / 8.00 | 18.39 / 5.48 | 34 % | accepted, 0 px | 7.80 | 7.48 | 5.37 |
| physics-platformer | smallest | 34.34 / 8.35 | 29.65 / 8.00 | 16.82 / 5.03 | 40 % | accepted, 0 px | 7.84 | 7.56 | 5.05 |
| isometric | safe | 36.27 / 10.57 | 31.57 / 10.22 | 19.78 / 7.56 | 28 % | accepted, 0 px | 9.78 | 9.40 | 7.13 |
| isometric | smallest | 36.27 / 10.57 | 31.57 / 10.22 | 18.21 / 7.11 | 33 % | accepted, 0 px | 10.18 | 9.69 | 7.07 |
| screen-space-shaders | safe | 34.98 / 9.29 | 30.29 / 8.94 | 17.92 / 6.28 | 32 % | accepted, 0 px | 8.30 | 7.99 | 5.76 |
| screen-space-shaders | smallest | 34.98 / 9.29 | 30.29 / 8.94 | 16.35 / 5.83 | 37 % | accepted (11,330 px) | 8.30 | 7.97 | 5.38 |
| 3d-platformer | safe | 33.49 / 7.70 | 28.79 / 7.35 | 20.35 / 5.42 | 30 % | accepted, 0 px | 9.37 | 8.78 | 7.09 |
| 3d-platformer | smallest | 33.49 / 7.70 | 28.79 / 7.35 | 18.77 / 4.98 | 35 % | accepted, 0 px | 8.76 | 8.51 | 6.42 |
| starter-kit-3d-platformer | safe | 41.25 / 8.60 | 36.55 / 8.25 | 27.62 / 6.26 | 27 % | accepted, 0 px | 8.72 | 8.30 | 6.78 |
| starter-kit-3d-platformer | smallest | 41.25 / 8.60 | 36.55 / 8.25 | 26.05 / 5.83 | 32 % | accepted, 0 px | 8.71 | 8.34 | 6.30 |

The slim build starts 1.9 to 4.4 s sooner than the official one: at 10
Mbit/s, each MB less is about 0.8 s.

3d-platformer was refused with either preset until analyze kept the classes
scripts reach through engine members: `player/follow_camera.gd` calls
`PhysicsServer3D.space_get_direct_state(get_world_3d().get_space())`, which
names no class but `PhysicsServer3D`, and GDScript needs `get_world_3d()`'s
`World3D` to type the call (`Parser Bug: Could not make datatype from class
'World3D'`). analyze now keeps it, and its report lists it under `reached`.
Its profile changes by that one class (220 bytes raw); the other five
projects' profiles are byte-identical, so their sizes are unchanged.

Next: the Android and GDExtension benchmarks (#17),
cascadiacollections/saltline and racer.
