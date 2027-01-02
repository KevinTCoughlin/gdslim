# Benchmarks

Godot 4 projects that gdslim is measured against. Each one must be
MIT-licensed (checked in the project's own LICENSE file at the pinned commit),
open the current Godot version without errors, and export to Web. Together
they cover 2D physics, audio, particles, shaders, tilemaps, GUI controls,
navigation, 3D, CSG, visual shaders, noise generated at run time, files loaded
at run time, right-to-left and complex-script text, translations,
WebRTC, interactive music, video playback, regular expressions, 3D text, a
GUI on a 3D surface, animation state machines, ragdoll physics, GridMap
levels, the multiplayer API played offline and a game with ENet online play.
Two more, with a native
extension, are measured [for Android](#android-with-a-gdextension).

The projects are listed in [projects.tsv](projects.tsv) and fetched at run
time; none of their files are committed here. A project that needs a change
to be a benchmark has a script for it in [setup/](setup/), which `fetch.sh`
runs on its copy.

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
Ready is the median time to the first frame, in seconds; every project but
webrtc_minimal, which logs errors on purpose ([below](#gdslim-safe-and-smallest)),
loaded with no console errors.

| Project | Covers | Commit | License | Raw | gzip | brotli | Ready |
|---|---|---|---|---:|---:|---:|---:|
| [magic-square](https://github.com/KevinTCoughlin/magic-square) | UI puzzle | `9ebd85e07f12` | MIT | 33.87 | 11.06 | 8.18 | 7.61 |
| [physics_platformer](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/physics_platformer) | 2D physics, tilemaps, particles, audio | `64e8cd6dd149` | MIT | 34.34 | 11.47 | 8.35 | 8.11 |
| [isometric](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/isometric) | 2D tilemaps, particles | `64e8cd6dd149` | MIT | 36.27 | 13.45 | 10.57 | 9.78 |
| [screen_space_shaders](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/screen_space_shaders) | 2D shaders | `64e8cd6dd149` | MIT | 34.98 | 12.17 | 9.28 | 8.45 |
| [3d/platformer](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/3d/platformer) | 3D physics, particles, audio | `64e8cd6dd149` | MIT | 33.49 | 10.59 | 7.70 | 8.48 |
| [Starter Kit 3D Platformer](https://github.com/KenneyNL/Starter-Kit-3D-Platformer/tree/3fa8a04b1c01) | 3D game, Forward+, audio | `3fa8a04b1c01` | MIT | 41.25 | 11.87 | 8.60 | 8.60 |
| [control_gallery](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/gui/control_gallery) | advanced GUI controls, popups | `64e8cd6dd149` | MIT | 32.36 | 9.66 | 6.77 | 7.36 |
| [navigation](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/navigation) | 2D navigation | `64e8cd6dd149` | MIT | 32.66 | 9.96 | 7.08 | 7.26 |
| [csg](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/3d/csg) | CSG geometry built at run time | `64e8cd6dd149` | MIT | 32.38 | 9.68 | 6.79 | 9.99 |
| [runtime_save_load](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/loading/runtime_save_load) | images, audio, glTF, fonts and ZIP loaded at run time | `64e8cd6dd149` | MIT | 36.87 | 12.40 | 9.37 | 9.24 |
| [bidi_and_font_features](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/gui/bidi_and_font_features) | Arabic, Hebrew and Thai text, font features | `64e8cd6dd149` | MIT | 33.48 | 10.77 | 7.89 | 8.13 |
| [noise_viewer](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/misc/noise_viewer) | noise textures generated at run time | `64e8cd6dd149` | MIT | 32.45 | 9.76 | 6.87 | 7.39 |
| [translation](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/gui/translation) | CSV and PO translations, locale switching, remapped images and audio | `64e8cd6dd149` | MIT | 35.45 | 12.71 | 9.80 | 9.55 |
| [webrtc_minimal](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/networking/webrtc_minimal) | WebRTC data channels between peers in one page | `64e8cd6dd149` | MIT | 32.36 | 9.67 | 6.78 | 7.28 |
| [GodotAudioStreamInteractiveSample](https://github.com/Philmist/GodotAudioStreamInteractiveSample/tree/edf883621163) | interactive music switching between clips, Ogg Vorbis | `edf883621163` | MIT | 33.15 | 9.85 | 6.94 | 7.27 |
| [shaders-godot](https://github.com/daniel-ilett/shaders-godot/tree/4bb780eefa4e) | visual shaders with custom GDScript nodes, on 3D meshes | `4bb780eefa4e` | MIT | 38.84 | 15.10 | 11.51 | 12.80 |
| [CISC-2540_Labs, lab-2](https://github.com/R4Y3D/CISC-2540_Labs/tree/5ba1c7e39b52/lab-2) | Ogg Theora video playback, autoplay and loop | `5ba1c7e39b52` | MIT | 36.17 | 13.40 | 10.43 | 10.07 |
| [3d/navigation](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/3d/navigation) | 3D navigation mesh pathfinding | `64e8cd6dd149` | MIT | 32.50 | 9.76 | 6.86 | 8.49 |
| [gui/regex](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/gui/regex) | regular expressions matched against typed text | `64e8cd6dd149` | MIT | 32.35 | 9.66 | 6.78 | 7.34 |
| [3d/labels_and_texts](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/3d/labels_and_texts) | 3D text: Label3D, TextMesh, MSDF and WOFF2 fonts | `64e8cd6dd149` | MIT | 32.90 | 10.16 | 6.99 | 13.56 |
| [viewport/gui_in_3d](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/viewport/gui_in_3d) | GUI in a SubViewport on a 3D quad, clicked through physics picking | `64e8cd6dd149` | MIT | 32.40 | 9.70 | 6.81 | 8.37 |
| [2d/role_playing_game](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/2d/role_playing_game) | animation state machines driven by scripts, JSON dialogue, turn-based combat | `64e8cd6dd149` | MIT | 32.90 | 10.07 | 7.17 | 8.02 |
| [3d/ragdoll_physics](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/3d/ragdoll_physics) | skeletal ragdolls: physical bones and joints on skinned meshes, Jolt, baked lightmaps | `64e8cd6dd149` | MIT | 37.91 | 11.05 | 7.96 | 9.89 |
| [3d/kinematic_character](https://github.com/godotengine/godot-demo-projects/tree/64e8cd6dd149/3d/kinematic_character) | a GridMap level from a mesh library, a CharacterBody3D that walks and jumps on it, Jolt | `64e8cd6dd149` | MIT | 32.64 | 9.87 | 6.96 | 8.89 |
| [grand-strategy-maker](https://github.com/SamTheBlow/grand-strategy-maker/tree/121e04650940/project) | turn-based strategy with AI players, sent through `rpc` on the offline multiplayer peer | `121e04650940` | MIT | 34.03 | 10.78 | 7.83 | 9.38 |
| [Pong3DMultiplayer](https://github.com/GuaraProductions/Pong3DMultiplayer/tree/f0795ef75109) | 3D game with local two-player and ENet online play, `MultiplayerSpawner` | `f0795ef75109` | MIT | 83.15 | 59.82 | 52.80 | 45.80 |

The engine is most of every export: the template's `index.wasm` is 32.01 MB
raw, byte for byte the same file in all twenty-six. magic-square's row matches the
spike's stock measurement in [spike/README.md](../spike/README.md); the spike
timed 7.26 s for it.

At 10 Mbit/s the download is most of the wait: magic-square's 8.31 MB takes
about 6.65 s of its 7.61. Less the download, the projects start in about 1 s
(magic-square, screen_space_shaders) to 2.2 s (3d/platformer, the smallest
download), 2.8 s for viewport/gui_in_3d, 3.5 s for shaders-godot and Pong3DMultiplayer, about 3 s for grand-strategy-maker and about 8 s for 3d/labels_and_texts
(why it takes so long was not looked into).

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
| 3d-platformer | safe | 33.49 / 7.70 | 28.79 / 7.35 | 20.32 / 5.42 | 30 % | accepted, 0 px | 8.72 | 8.43 | 6.77 |
| 3d-platformer | smallest | 33.49 / 7.70 | 28.79 / 7.35 | 18.74 / 4.98 | 35 % | accepted, 0 px | 8.70 | 8.37 | 6.33 |
| starter-kit-3d-platformer | safe | 41.25 / 8.60 | 36.55 / 8.25 | 27.62 / 6.26 | 27 % | accepted, 0 px | 8.72 | 8.30 | 6.78 |
| starter-kit-3d-platformer | smallest | 41.25 / 8.60 | 36.55 / 8.25 | 26.05 / 5.83 | 32 % | accepted, 0 px | 8.71 | 8.34 | 6.30 |
| control-gallery | safe | 32.36 / 6.77 | 27.66 / 6.42 | 16.84 / 4.08 | 40 % | accepted, 0 px | 7.88 | 7.47 | 5.33 |
| control-gallery | smallest | 32.36 / 6.77 | 27.66 / 6.42 | 15.27 / 3.64 | 46 % | **refused** (41,786 px) | 7.80 | 7.43 | 4.91 |
| navigation-2d | safe | 32.66 / 7.08 | 27.96 / 6.72 | 15.96 / 4.03 | 43 % | accepted, 0 px | 7.93 | 7.40 | 5.03 |
| navigation-2d | smallest | 32.66 / 7.08 | 27.96 / 6.72 | 14.38 / 3.57 | 50 % | accepted, 0 px | 8.19 | 7.60 | 4.52 |
| csg | safe | 32.38 / 6.79 | 27.69 / 6.44 | 16.47 / 3.94 | 42 % | accepted, 0 px | 9.33 | 8.83 | 6.58 |
| csg | smallest | 32.38 / 6.79 | 27.69 / 6.44 | 14.90 / 3.48 | 49 % | accepted (3,034 px) | 9.04 | 8.86 | 5.88 |
| runtime-load | safe | 36.87 / 9.37 | 32.18 / 9.02 | 23.64 / 7.20 | 23 % | accepted, 0 px | 9.40 | 9.02 | 7.57 |
| runtime-load | smallest | 36.87 / 9.37 | 32.18 / 9.02 | 22.08 / 6.76 | 28 % | **refused** (33,553 px) | 9.46 | 9.21 | 6.97 |
| bidi-font-features | safe | 33.48 / 7.89 | 28.78 / 7.54 | 16.74 / 4.84 | 39 % | accepted, 0 px | 8.45 | 8.00 | 5.61 |
| bidi-font-features | smallest | 33.48 / 7.89 | 28.78 / 7.54 | 15.17 / 4.38 | 44 % | **refused** (33,299 px) | 8.65 | 8.20 | 5.25 |
| noise-viewer | safe | 32.45 / 6.87 | 27.75 / 6.52 | 14.87 / 3.66 | 47 % | accepted, 0 px | 7.87 | 7.50 | 4.76 |
| noise-viewer | smallest | 32.45 / 6.87 | 27.75 / 6.52 | 13.30 / 3.21 | 53 % | accepted (6,046 px) | 7.75 | 7.54 | 4.35 |
| translation | safe | 35.45 / 9.80 | 30.75 / 9.45 | 18.25 / 6.66 | 32 % | accepted, 0 px | 9.63 | 9.22 | 6.87 |
| translation | smallest | 35.45 / 9.80 | 30.75 / 9.45 | 16.68 / 6.20 | 37 % | **refused** (35,335 px) | 9.90 | 9.50 | 6.46 |
| webrtc | safe | 32.36 / 6.78 | 27.66 / 6.43 | 14.73 / 3.55 | 48 % | accepted, 0 px | 7.79 | 7.31 | 4.73 |
| webrtc | smallest | 32.36 / 6.78 | 27.66 / 6.43 | 13.16 / 3.11 | 54 % | accepted (7,690 px) | 7.61 | 7.39 | 4.26 |
| interactive-music | safe | 33.15 / 6.94 | 28.46 / 6.58 | 15.62 / 3.77 | 46 % | accepted, 0 px | 7.89 | 7.52 | 4.70 |
| interactive-music | smallest | 33.15 / 6.94 | 28.46 / 6.58 | 14.05 / 3.31 | 52 % | accepted (289 px) | 7.81 | 7.44 | 4.36 |
| visual-shaders | safe | 38.84 / 11.51 | 34.14 / 11.16 | 22.46 / 8.64 | 25 % | accepted, 0 px | 12.34 | 11.91 | 9.76 |
| visual-shaders | smallest | 38.84 / 11.51 | 34.14 / 11.16 | 20.89 / 8.19 | 29 % | accepted, 0 px | 12.24 | 11.81 | 9.36 |
| video-playback | safe | 36.17 / 10.43 | 31.47 / 10.08 | 19.30 / 7.38 | 29 % | accepted, 0 px | 10.13 | 9.88 | 7.39 |
| video-playback | smallest | 36.17 / 10.43 | 31.47 / 10.08 | 17.73 / 6.93 | 34 % | accepted, 0 px | 10.62 | 10.00 | 7.00 |
| navigation-3d | safe | 32.50 / 6.86 | 27.80 / 6.51 | 16.18 / 4.03 | 41 % | accepted, 0 px | 8.13 | 7.80 | 5.36 |
| navigation-3d | smallest | 32.50 / 6.86 | 27.80 / 6.51 | 14.61 / 3.58 | 48 % | accepted, 0 px | 8.30 | 7.80 | 5.10 |
| regex | safe | 32.35 / 6.78 | 27.66 / 6.43 | 14.87 / 3.59 | 47 % | accepted, 0 px | 8.01 | 7.33 | 4.67 |
| regex | smallest | 32.35 / 6.78 | 27.66 / 6.43 | 13.30 / 3.13 | 54 % | **refused** (14,901 px) | 7.88 | 7.45 | 4.36 |
| labels-3d | safe | 32.90 / 6.99 | 28.20 / 6.64 | 16.51 / 4.01 | 43 % | accepted, 0 px | 11.86 | 11.48 | 9.28 |
| labels-3d | smallest | 32.90 / 6.99 | 28.20 / 6.64 | 14.94 / 3.56 | 49 % | **refused** (16,856 px) | 11.96 | 11.37 | 8.59 |
| gui-in-3d | safe | 32.40 / 6.81 | 27.70 / 6.46 | 16.58 / 3.96 | 42 % | accepted, 0 px | 8.30 | 7.97 | 5.49 |
| gui-in-3d | smallest | 32.40 / 6.81 | 27.70 / 6.46 | 15.01 / 3.51 | 48 % | accepted (8,040 px) | 8.51 | 8.11 | 5.24 |
| rpg | safe | 32.90 / 7.17 | 28.20 / 6.82 | 16.76 / 4.24 | 41 % | accepted, 0 px | 8.23 | 7.75 | 5.41 |
| rpg | smallest | 32.90 / 7.17 | 28.20 / 6.82 | 15.19 / 3.78 | 47 % | accepted (6,359 px) | 8.28 | 7.77 | 5.02 |
| ragdoll | safe | 37.91 / 7.96 | 33.21 / 7.61 | 24.01 / 5.57 | 30 % | accepted, 0 px | 9.91 | 9.89 | 7.83 |
| ragdoll | smallest | 37.91 / 7.96 | 33.21 / 7.61 | 22.44 / 5.14 | 35 % | accepted (8,843 px) | 9.90 | 9.48 | 7.13 |
| gridmap | safe | 32.64 / 6.96 | 27.94 / 6.61 | 18.91 / 4.58 | 34 % | accepted, 0 px | 8.42 | 8.04 | 6.08 |
| gridmap | smallest | 32.64 / 6.96 | 27.94 / 6.61 | 17.33 / 4.15 | 40 % | accepted, 0 px | 8.48 | 8.01 | 5.79 |
| strategy | safe | 34.03 / 7.83 | 29.33 / 7.48 | 20.61 / 5.51 | 30 % | accepted, 0 px | 9.72 | 9.30 | 7.44 |
| strategy | smallest | 34.03 / 7.83 | 29.33 / 7.48 | 19.04 / 5.07 | 35 % | **refused** (16,727 px) | 9.63 | 9.33 | 7.10 |
| pong-enet | safe | 83.15 / 52.80 | 78.45 / 52.45 | 67.28 / 49.94 | 5 % | accepted, 0 px | 46.04 | 49.23 | 44.04 |
| pong-enet | smallest | 83.15 / 52.80 | 78.45 / 52.45 | 65.71 / 49.49 | 6 % | accepted (3,165 px) | 46.11 | 45.50 | 43.06 |

The slim build starts 1.8 to 4.4 s sooner than the official one: at 10
Mbit/s, each MB less is about 0.8 s.

The control-gallery and navigation-2d rows, here and in the baseline table,
were measured on 2026-12-30, with the official templates of gdslim's cache
passed as `-official-template`. control-gallery's `smallest` is refused: all
six screenshots differ in more than the 2 % the preset allows, in the text the
fallback text server draws and in the 1 px widths of containers sized by it
([#100](https://github.com/KevinTCoughlin/gdslim/issues/100)).

The csg rows, here and in the baseline table, were measured on 2026-12-31,
with the same `-official-template`. Its scenario walks the demo's twelve
testers, one screenshot each. `smallest` changes at most 0.49 % of one, which
verify puts down to the fallback text server's text.

The runtime-load rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. The demo's sample files sit
in a folder the editor ignores, so [setup/runtime-load.sh](setup/runtime-load.sh)
packs them as they are. Its scenario opens 20 of them by typing their paths,
plays the three sounds and opens one entry of the ZIP: `safe` differs in 0
pixels in all 22 screenshots. It saves the least here (23 %) because the demo
loads files of many kinds, and the loaders stay. `smallest` is refused: 2.82 %
to 5.46 % of each screenshot differs where the preset allows 2 %, in the text
the fallback text server draws
([#100](https://github.com/KevinTCoughlin/gdslim/issues/100)). The demo's EXR
sample is left out, because opening it stops the engine in the official,
baseline and `safe` builds alike.

The bidi-font-features rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. Its scenario takes one
screenshot of each of the five tabs, and `safe` differs in 0 pixels in all of
them. `smallest` is refused: the engine logs `Right-to-left layout is not
supported by this text server`, and four tabs differ by 2.76 to 5.42 %. That
is the right verdict, since the fallback text server draws Arabic backwards
with its letters unjoined. The demo's fonts have their own licenses, in the
project's folder; like every benchmark file they are fetched, not committed.

The refusal does not reach a game with only a little such text: a scratch
project with one Arabic label differs in 0.24 % of its pixels, and `smallest`
is accepted
([#104](https://github.com/KevinTCoughlin/gdslim/issues/104)).

The noise-viewer rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. Its scenario changes every
parameter of the demo's `FastNoiseLite` with the spin boxes' arrows and takes
seven screenshots; the noise module is kept, and `safe` differs in 0 pixels in
all of them. `smallest` changes at most 0.98 % of one, which verify puts down
to the fallback text server's text.

The translation rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. Its scenario picks each
locale of the CSV demo (English, Spanish, Japanese, Russian) and, after the
scene change, of the PO one, and `safe` differs in 0 pixels in all seven
screenshots. `smallest` is refused: 3.86 % to 5.75 % of each differs where
the preset allows 2 %, on screens that are mostly text
([#100](https://github.com/KevinTCoughlin/gdslim/issues/100)). The demo's
fonts have their own license, in the project's folder.

3d-platformer was refused with either preset until analyze kept the classes
scripts reach through engine members: `player/follow_camera.gd` calls
`PhysicsServer3D.space_get_direct_state(get_world_3d().get_space())`, which
names no class but `PhysicsServer3D`, and GDScript needs `get_world_3d()`'s
`World3D` to type the call (`Parser Bug: Could not make datatype from class
'World3D'`). analyze now keeps it, and its report lists it under `reached`.
Its profile changes by that one class (220 bytes raw); the other five
projects' profiles are byte-identical, so their sizes are unchanged.

Its two rows were measured again after analyze stopped reading script
comments (#46): a comment in `player/player.gd` ("instead of the more
limited TextMesh") was all that kept `TextMesh`, so the profile now
disables it, the export is 0.03 MB smaller, and `gdslim verify` accepts both
presets with 0 pixels differing. The other five profiles are byte-identical
with and without the change, and their rows are from the earlier run.

The webrtc rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. The demo only prints what its
peers receive, so [setup/webrtc.sh](setup/webrtc.sh) draws the four messages
on screen. `safe` differs in 0 pixels and `smallest` changes 1.25 %, which
verify puts down to the fallback text server's text. As a control, the `safe`
profile with `module_webrtc_enabled` turned off by hand is refused: the
scripts no longer parse. The demo logs errors on purpose (a second channel
with the same id) and sends before its chat channel is open, so every build
logs them, the official one too; they are the only console errors in the
corpus. The peers need a network interface besides loopback, which the job
sandbox of `gdslim serve` does not have.

The interactive-music rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. Which clip plays can only be
heard, so [setup/interactive-music.sh](setup/interactive-music.sh) shows its
number on the Switch button. The scenario plays the first clip, switches to
the second and back, and takes four screenshots; analyze keeps the
`interactive_music` and Vorbis modules, and `safe` differs in 0 pixels in all
four. `smallest` changes 289 pixels, which verify puts down to the fallback
text server's text. The switch waits for the next beat of the audio, not of
the game's time, so verify was repeated three more times on each preset, with
the same result.

The visual-shaders rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`.
[setup/visual-shaders.sh](setup/visual-shaders.sh) changes the project in
three ways. Its custom shader nodes do not parse in Godot 4.8, so their
`match` statements get a fallback. One scene names a script the repository
does not have, so the reference is removed. The camera frames only part of
the row of five demos, so it is moved back to show them all. The scenario
takes two screenshots two seconds apart, and `safe` and `smallest` differ in
0 pixels in both.

The video-playback rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. The lab's video plays by
itself and loops, and the scenario takes three screenshots of it at different
times; `safe` and `smallest` differ in 0 pixels in all of them. analyze keeps
the `theora` module, and `ogg` and `vorbis`, which it needs. To check that the
scenario catches a lost decoder, `safe`'s profile was built with those three
modules off: `gdslim verify` refused it, with 93.18 % of the pixels differing
in every screenshot and `Cannot get class 'VideoStreamTheora'` in the log.

The navigation-3d rows, here and in the baseline table, were measured on
2026-12-31, with the same `-official-template`. The scenario clicks a point
for the agent to walk to, then another, and takes five screenshots on the
way; `safe` and `smallest` differ in 0 pixels in all of them. The project
sets Jolt Physics but has no physics bodies, so analyze leaves physics out.
To check that the scenario catches lost navigation, `safe`'s profile was
built with `disable_navigation_3d` on: `gdslim verify` refused it, with
script parse errors for `NavigationServer3D` and 0.54 to 0.78 % of the
pixels differing in the four screenshots after the first click.

The regex rows, here and in the baseline table, were measured on 2026-12-31,
with the same `-official-template`. The scenario types five patterns into the
demo's field, one of which does not compile, edits the searched text and takes
six screenshots; `safe` differs in 0 pixels in all of them. `smallest` is
refused: 2.11 to 2.43 % of five of the six screenshots differs where the preset
allows 2 %, in the text the fallback text server draws
([#100](https://github.com/KevinTCoughlin/gdslim/issues/100)). In Godot 4.8
`RegEx` is part of the core, not a module, so no build option removes it; a
profile can still disable the class. To check that the scenario catches that,
`safe`'s profile was built with `RegEx` and `RegExMatch` disabled: `gdslim
verify` refused it, with `Identifier "RegEx" not declared` in the log and 0.72
to 5.25 % of the pixels differing in every screenshot.

The labels-3d rows, here and in the baseline table, were measured on
2027-01-01, with the same `-official-template`. Its scenario walks the demo's
twelve testers with the right arrow, one screenshot each, and `safe` differs
in 0 pixels in all of them; the profile keeps msdfgen and brotli (the demo
has MSDF and WOFF2 fonts). `smallest` is refused: four screenshots
differ by 2.14 to 2.74 % where the preset allows 2 %, in the text the
fallback text server draws
([#100](https://github.com/KevinTCoughlin/gdslim/issues/100)).

The gui-in-3d rows, here and in the baseline table, were measured on
2027-01-01, with the same `-official-template`. Its scenario clicks controls
that a moving camera sees on a 3D quad: it types into the field, sets both
sliders and picks from the option button's popup, and takes four screenshots.
`safe` differs in 0 pixels in all of them, and `smallest` changes at most
1.31 %, which verify puts down to the fallback text server's text. To check
that the scenario catches lost picking, `safe`'s profile was built with
`module_godot_physics_3d_enabled` off: the scripts still run and no error is
logged, and the first screenshot is identical, but no click reaches the GUI.
`gdslim verify` refused it, with 1.83 to 5.72 % of the pixels differing in the
three screenshots after the first click.

The rpg rows, here and in the baseline table, were measured on 2027-01-01,
with the same `-official-template`. Its scenario walks the player to the
opponent, reads the dialogue, wins the fight and returns to the map, with
seven screenshots; `safe` differs in 0 pixels in all of them, and `smallest`
changes at most 1.03 %, which verify puts down to the fallback text server's
text. To check that the scenario catches lost state machines, `safe`'s profile
was built with `AnimationNodeStateMachine`,
`AnimationNodeStateMachinePlayback` and `AnimationNodeStateMachineTransition`
disabled: `gdslim verify` refused it, with script parse errors in the log and
87 % or more of the pixels differing in every screenshot.

The ragdoll rows, here and in the baseline table, were measured on
2027-01-01, with the same `-official-template`. Its scenario lets the two
ragdolls fall, drops two more at clicked points and resets the scene, with
five screenshots; `safe` differs in 0 pixels in all of them, and `smallest`
changes 1.44 % of each, in the help text the fallback text server draws. To
check that the scenario catches lost ragdolls, `safe`'s profile was built with
`PhysicalBone3D` and `PhysicalBoneSimulator3D` disabled: `gdslim verify`
refused it, with script parse errors in the log and 0.41 to 1.85 % of the
pixels differing. The project's code is MIT; its character model is CC BY 4.0
(`characters/mannequiny.LICENSE.md`).

The gridmap rows, here and in the baseline table, were measured on
2027-01-01, with the same `-official-template`. Its scenario jumps, walks the
cube across the level and resets it, with six screenshots; `safe` and
`smallest` both differ in 0 pixels in all of them. To check that the scenario
catches a lost level, `safe`'s profile was built with the GridMap module
disabled: `gdslim verify` refused it, with `Cannot get class 'GridMap'` in the
log. The level's moving platforms are not ridden. The scenario jumps first,
from rest: a jump held after the walk did not lift the cube (why was not
looked into).

The strategy rows, here and in the baseline table, were measured on
2027-01-01, with the same `-official-template`. Its scenario starts a game
with a seed, ends two turns so the AI players move and asks the chat for
help, with six screenshots. `safe` differs in 0 pixels in all of them;
`smallest` is refused, with up to 2.72 % of the pixels differing where its
limit is 2 %, which verify puts down to the fallback text server's text. To
check that the scenario catches a lost multiplayer API, `safe`'s profile was
built with the multiplayer module disabled: `gdslim verify` refused it, with
script parse errors in the log and 48 % or more of the pixels differing in
every screenshot after the menu. The game plays its AI turns on a thread,
which a Web export without thread support does not start, so
[setup/strategy.sh](setup/strategy.sh) runs them on the main thread.
Hosting and joining a game are not exercised. The project's code is MIT; its
OpenMoji icons are CC BY-SA 4.0 (`assets/openmoji/LICENSE.txt`).

The pong-enet rows, here and in the baseline table, were measured on
2027-01-01, with the same `-official-template`. Its scenario opens the online
login screen, goes back and plays a local match to its first point, with five
screenshots; [setup/pong-enet.sh](setup/pong-enet.sh) seeds the ball and the
power-ups. `safe` differs in 0 pixels in all of them, and `smallest` changes at
most 0.52 %, which verify puts down to the fallback text server's text. It
saves the least of the corpus (5 %) because the music is most of the export:
48 MB of files in the project, which gdslim leaves as they are. The scripts
name `ENetMultiplayerPeer`, so analyze keeps the `enet` module. To check that
the scenario catches losing it, `safe`'s profile was built with
`module_enet_enabled` off: `gdslim verify` refused it, with `Identifier
"ENetMultiplayerPeer" not declared` in the log and 19.8 % or more of the
pixels differing in every screenshot but the login screen's (0.38 %). Hosting and joining a game are not
exercised.

## Android, with a GDExtension

Two Godot 4.8 Compatibility games with a Rust GDExtension and a Kotlin
plugin, listed in [android.tsv](android.tsv): both MIT-licensed, checked in
each repository's own LICENSE file at the pinned commit. Neither has a Web
preset; both export for Android with Godot's Gradle build template.

```sh
benchmarks/android.sh         # fetch, check the license, build the extension, gdslim build -platform android
benchmarks/android-check.sh   # run a build's baseline and slim APK on a phone
```

`android.sh` builds each project's extension with cargo (for this machine,
which the editor's import loads, and for Android arm64), then runs `gdslim
build -platform android` with the project's own "Android" preset under a
scratch application id, and writes one row per project, as in
[android-results.tsv](android-results.tsv). The APKs hold one ABI,
arm64-v8a, and are signed with a debug key.

Measured on 2026-12-18 with Godot 4.8-stable, NDK 29.0.14206865, preset
`safe`. Sizes in MB (10^6 bytes) of the APK, raw and compressed with brotli
(a Gradle export stores the native libraries uncompressed in the APK, so
brotli is the better guide to a download):

| Project  | Official raw | brotli | Baseline raw | brotli | Slim raw | brotli | Slim against official (brotli) |
|----------|-------------:|-------:|-------------:|-------:|---------:|-------:|-------------------------------:|
| saltline | 85.02 | 24.72 | 68.82 | 21.88 | 47.42 | 16.70 | 32.5 % smaller |
| racer    | 74.76 | 18.91 | 58.56 | 16.08 | 37.24 | 10.88 | 42.5 % smaller |

The engine library alone (`lib/arm64-v8a/libgodot_android.so`, as the APK
holds it) and how `build.json` splits each saving (brotli):

| Project  | Official engine | Baseline engine | Slim engine | Saved | Toolchain and flags | Profile | Rest |
|----------|----------------:|----------------:|------------:|------:|--------------------:|--------:|-----:|
| saltline | 65.17 | 48.96 | 27.57 | 8.03 | 2.84 | 5.21 | -0.02 |
| racer    | 65.17 | 48.96 | 27.64 | 8.04 | 2.84 | 5.19 | 0.01 |

Two things changed since the rows of 2026-12-17 (84.98 / 24.70, 68.77 /
21.85 and 48.46 / 16.93 for saltline; 74.72 / 18.89, 58.51 / 16.05 and
38.26 / 11.12 for racer):

- **The whole project is exported.** `android.sh` used to copy each project
  by hand, with only the two libraries of cargo's `target` folder, because
  `gdslim build` copied all of it. Build now leaves cargo's compiler output
  out of its own copy (#50), so the script passes the project as it is, and
  every APK grew by 0.045 MB (saltline) and 0.044 MB (racer): cargo 1.100
  keeps its fingerprints in `target/<profile>/build/<crate>/<hash>/fingerprint/*.json`,
  no longer in a hidden folder, both presets export all resources, and so
  69 and 67 of those JSON files (39 and 38 KB) are in the games' real APKs.
  The hand-made copy had hidden them. That is for the games' presets to
  exclude, not for gdslim to drop.
- **Android module rules.** Which modules a platform builds is now a
  generated table, and for Android analyze also decides the two that only
  Android templates build and no build option covers: both games' profiles
  now set `module_camera_enabled=false` (neither names `CameraServer`,
  `CameraFeed` or `CameraTexture`) and `module_raycast_enabled=false` (3D
  occlusion culling with the Embree library, unused with `disable_3d`).
  Slim, before and after, on the whole project:

  | Project  | Slim APK raw | gzip | brotli | Slim engine |
  |----------|-------------:|-----:|-------:|------------:|
  | saltline | 48.50 → 47.42 | 23.11 → 22.65 | 16.96 → 16.70 | 28.65 → 27.57 |
  | racer    | 38.31 → 37.24 | 15.82 → 15.36 | 11.15 → 10.88 | 28.72 → 27.64 |

  That is 1.08 MB less engine in each, 0.27 MB of download (brotli). The
  official and baseline APKs are the same to the byte count with and
  without the change.

The official template holds everything; the baseline is the same engine
built with gdslim's flags (`production=yes lto=full optimize=size_extra`,
no Swappy) and no profile; the slim one adds the project's build profile.
"Rest" is what the engine library's entry does not account for: a few
kilobytes elsewhere in the APK, either way.

How the extension is handled: analyze reads the library the `.gdextension`
file lists for Android arm64 and keeps every engine class named in its
loaded code and data. For racer that is 49 classes and for saltline
53, of which the scenes and scripts name only some. Both profiles set
`disable_3d`, `disable_physics_2d`, `disable_physics_3d`,
`disable_navigation_2d`, `disable_navigation_3d` and `disable_xr`.

`disable_3d` came with #49, before the camera and raycast modules went. Until #46 each game kept one 3D class
for a word in a documentation comment of an addon ("Light throttling" kept
`Light3D` in racer, "Portal-specific" kept `Node3D` in saltline: both are
Godot 3 names the engine still loads), and one kept 3D class keeps the
option. With comments no longer read, the slim engine library went from
28.91 to 28.65 MB (saltline) and from 28.96 to 28.72 MB (racer), and the
APK by 0.26 and 0.25 MB raw, 0.06 and 0.07 MB with brotli. That is far less
than the 5.79 MB a Web template loses with the option: these profiles
already disabled nearly every 3D class one by one,
so the option only took out what no class list reaches. The official and
baseline APKs were exported again for these rows and differ from the first
run's by under 100 bytes raw.

What has been checked, and what has not:

- Each APK holds the engine built for it (size within 1 % after Gradle
  strips it), the extension's library and `libc++_shared.so`.
- On 2026-12-18, `android-check.sh` accepted both games on an unlocked
  Pixel 10 (API 37). The baseline and slim APKs were rebuilt from the
  pinned commits for arm64-v8a, with 3D, camera and raycast disabled in
  the slim profiles. All four runs stayed in focus for the 20-second
  check, initialized DevicePowerAndroid and logged no Godot errors or
  crashes. The screenshots showed saltline at the aiming screen and
  racer at its title screen on both builds. This checks startup and a
  short interaction. It does not cover driving a race or compare pixels.
- Off the phone, each game's pack ran 900 frames headless on a Linux engine
  built with the same profile (`platform=linuxbsd`, the extension built for
  Linux): the extension initialised, and the log was the same, line for
  line, as on the same engine built without the profile. That shows the
  profile keeps what the extension asks the engine for at start-up; it
  draws nothing. Run again with the `disable_3d` profiles: the same, for
  both games. With `--verbose` the slim engine's log lacks five lines, each
  from something the profile leaves out: `SceneTreeFTI: traversal method`
  (3D), `Loaded system CA certificates` (the mbedTLS module) and three `XR:`
  lines at exit. saltline warns of two objects leaked at exit in about five
  runs of six, on either engine.
- The same check for the profiles without the camera and raycast modules
  (2026-12-18; both modules are in a Linux engine too, so a Linux build
  with the profile really lacks them): each game's pack, 900 frames
  headless, on a Linux engine built with its profile and on one built
  without. The logs are the same line for line (9 lines for saltline, 5
  for racer). With `--verbose`, the slim engine's log lacks the same five
  lines as before and no other; in saltline's, the two leaked objects have
  other instance ids and the leak warning lands in another place between
  the same lines (two output streams in one file). Neither module prints
  anything, so no line of theirs is in either log: what this run shows is
  that both games start, load everything and run 900 frames without them.

Run `benchmarks/android-check.sh <build folder>` with adb, apkanalyzer
(from the Android SDK command-line tools) and jq. Keep the phone unlocked
with the game in front. The script checks both APKs against the report's
`.gdslim` application id, refuses replacement and uninstalls each successful
installation after its run. It uses the current display size for the taps,
including when the game rotates to landscape. It saves the screenshot and
filtered logs under `android-check/{baseline,slim}/`. Inspect the screenshots
manually. The check does not compare pixels.

Exit codes are 0 for accepted, 3 for refused, 4 for an incomplete session
(such as a locked phone, lost focus or failed capture) and 1 if the check
could not run. Run `bash benchmarks/android-check-test.sh` for the simulated
device tests without a phone or SDK.

## AAB and a second ABI

Both games ship one thing for Android: an APK for arm64-v8a. Their three
Android presets turn on that ABI alone and none sets
`gradle_build/export_format`, racer's CI fails a build whose APK holds
another ABI's library, and saltline's RELEASING.md calls a bundle "required
only to publish on Google Play, which is not planned". So the rows above are
what they ship. `gdslim build` also exports what a preset for a store asks
for, an Android App Bundle and more than one ABI, and this is what those
cost and save.

**The unit matters.** An AAB is what a store takes, not what a phone
downloads: the store makes each device split APKs with its own ABI's
libraries. Two sizes are given, both in MB (10^6 bytes):

- **AAB**: the bundle file. It holds the native libraries deflated, so
  compressing it again saves next to nothing, and it is no smaller a
  download than an APK through gzip.
- **Download**: what [bundle-size.sh](bundle-size.sh) prints, which is
  bundletool 1.18.3's `build-apks` and `get-size total` for a device of
  that ABI (the largest of its range, which spans under 1 KB here): the
  split APKs that device gets, as bundletool estimates a store serves them
  (each APK through gzip). bundletool came from the jars Gradle's Android
  plugin keeps in `~/.gradle/caches`, with aapt2 from the SDK's
  build-tools 37.0.0; nothing was installed on a device.

The games' own presets, exported as a bundle instead
(`BUILD_FLAGS='-android-format aab' benchmarks/android.sh`), arm64-v8a:

| Project  | | Official | Baseline | Slim | Slim against official |
|----------|---|---------:|---------:|-----:|----------------------:|
| saltline | APK, raw | 85.02 | 68.82 | 47.42 | 44.2 % smaller |
| saltline | APK, gzip | 35.93 | 31.02 | 22.65 | 37.0 % smaller |
| saltline | AAB | 34.86 | 30.15 | 22.20 | 36.3 % smaller |
| saltline | Download, arm64-v8a | 34.73 | 30.02 | 22.07 | 36.5 % smaller |
| racer    | APK, raw | 74.76 | 58.56 | 37.24 | 50.2 % smaller |
| racer    | AAB | 27.49 | 22.78 | 14.85 | 46.0 % smaller |
| racer    | Download, arm64-v8a | 27.33 | 22.62 | 14.69 | 46.2 % smaller |

A bundle's download is 12.66 MB smaller with the slim engine for saltline
and 12.64 MB for racer. saltline's APK was exported again in the same run
and is within 200 bytes of its row above; racer's APK row is the one above.
The engine libraries in each bundle are the same builds as in the APKs
(65.17, 48.96 and 27.57 or 27.64 MB unpacked), from the cache.

**Two ABIs.** Neither game has a library for a second ABI, so this is
magic-square (GDScript only, at its commit in [projects.tsv](projects.tsv))
with an Android preset added in a scratch copy: Gradle, an AAB, arm64-v8a
and x86_64. The upstream project has no Android preset, so the preset is
the benchmark's, not the project's. One profile, four engine builds (slim
and baseline for each ABI: 328 and 310 s for the slim ones, 554 s for the
x86_64 baseline, on 6 cores while another build ran):

| | Official | Baseline | Slim | Slim against official |
|---|---------:|---------:|-----:|----------------------:|
| AAB, both ABIs | 50.99 | 41.54 | 24.06 | 52.8 % smaller |
| Download, arm64-v8a | 25.90 | 21.19 | 12.70 | 51.0 % smaller |
| Download, x86_64 | 27.06 | 22.32 | 13.33 | 50.7 % smaller |
| APK, both ABIs, raw (`-android-format apk`) | 137.91 | 104.02 | 58.29 | 57.7 % smaller |
| APK, both ABIs, gzip | 52.71 | 43.04 | 24.81 | 52.9 % smaller |
| Engine, arm64-v8a, unpacked | 65.17 | 48.96 | 26.45 | |
| Engine, x86_64, unpacked | 67.99 | 50.30 | 27.08 | |

A phone gets half of what the bundle holds: the bundle's 26.93 MB saving is
13.20 MB of an arm64-v8a download and 13.73 MB of an x86_64 one. An APK
with two ABIs is what every phone downloads whole, which is why a store
wants the bundle. These exports were built and measured, not run: there is
no `verify` for Android yet, and no x86_64 or 32-bit engine has been
started on a device or an emulator. Of the 32-bit ABIs, the slim engine of
this profile was compiled for armeabi-v7a (`gdslim template -platform
android -android-abi armeabi-v7a`: 26.71 MB, 266 s) and not exported; x86
is tested with a stand-in compiler only.

## Tips on Android: the savings table of the engine library

With `-platform android`, `gdslim analyze`'s tips quote
[savings_android.json](../internal/godotdata/4.8/savings_android.json),
measured like the Web table (`go run ./internal/godotdata/gensavings
-platform android`) but of another thing, so the two are not to be
compared entry for entry as sizes of the same file:

- **The unit is the engine library**, `libgodot_android.so` for arm64-v8a,
  release, built with gdslim's `safe` flags and NDK 29.0.14206865: the bytes
  of the `.so` SCons links (**raw**), and that file through `brotli -q 11`
  (**brotli**). A Gradle export stores the library uncompressed in the APK,
  so raw is what the APK and the installed app lose; brotli is a guide to
  the download. Gradle strips the library once more, which changes it by a
  few hundred bytes. Nothing else of the APK is in the numbers.
- The reference, with everything in, is 48.96 MB raw,
  12.93 MB brotli (the engine of the "baseline" APKs above).
  The Web reference is the template zip's files: 27.61 / 6.39.

Measured on 2026-12-18, each with only that option off, largest first, in
MB (10^6 bytes), beside the Web entry (raw / brotli):

| Option | Android raw | brotli | Web |
|---|---:|---:|---:|
| `disable_3d` | 9.82 | 2.44 | 5.79 / 1.20 |
| `rendering_device` | 5.06 | 1.72 | not built |
| `disable_physics_3d` (with `module_csg_enabled` off) | 3.66 | 0.98 | 2.89 / 0.59 |
| `disable_2d` | 3.00 | 0.60 | 1.72 / 0.28 |
| `disable_advanced_gui` | 2.67 | 0.61 | 1.53 / 0.33 |
| `disable_xr` | 1.95 | 0.41 | 0.23 / 0.05 |
| `module_text_server_adv_enabled` (with `module_text_server_fb_enabled` on) | 1.83 | 0.61 | 1.57 / 0.45 |
| `module_openxr_enabled` | 1.57 | 0.33 | not built |
| `disable_physics_2d` | 1.40 | 0.26 | 0.81 / 0.12 |
| `module_jolt_physics_enabled` | 1.24 | 0.40 | 1.35 / 0.28 |
| `disable_advanced_gui`, keeping the seven classes below | 1.19 | 0.26 | 0.69 / 0.15 |
| `module_raycast_enabled` | 1.05 | 0.27 | not built |
| `module_freetype_enabled` | 1.00 | 0.41 | 0.84 / 0.29 |
| `opengl3` | 0.79 | 0.26 | not measured (its only renderer) |
| `forward_plus_renderer` | 0.77 | 0.40 | not built |
| `disable_navigation_3d` | 0.52 | 0.12 | 0.32 / 0.07 |
| `disable_navigation_2d` | 0.52 | 0.10 | 0.29 / 0.04 |
| `module_godot_physics_3d_enabled` | 0.44 | 0.14 | 0.35 / 0.08 |
| `module_godot_physics_2d_enabled` | 0.39 | 0.08 | 0.27 / 0.05 |
| `brotli` | 0.24 | 0.13 | 0.24 / 0.12 |
| `forward_mobile_renderer` | 0.18 | 0.08 | not built |
| `graphite` | 0.08 | 0.03 | 0.07 / 0.03 |
| `module_msdfgen_enabled` | 0.04 | 0.01 | 0.04 / 0.01 |
| `module_camera_enabled` | 0.02 | 0.01 | not built |

Measured as zero, in one build with all of them off, because Android
builds none of them: `accesskit`, `alsa`, `d3d12`, `metal`, `pulseaudio`, `sdl`, `wayland`, `x11`.

The second `disable_advanced_gui` row is the option with `AcceptDialog`,
`ConfirmationDialog`, `FileDialog`, `OptionButton`, `PopupMenu`, `TextEdit`
and `Tree` kept: the classes of the group that the editor's build profile
always keeps, and what they need. So 1.19 MB raw of the 2.67 MB is what a
project that names none of the group can get. Both games' tips quoted the
2.67 until this entry was measured, and quote 1.19 / 0.26 now.

The last ten entries (2D and 3D navigation, 2D physics, the two built-in
physics modules, FreeType, msdfgen, brotli, graphite and the keeping build)
were measured in a second run the same day, while other builds ran on the
machine; the reference build was the cache's, so they are differences from
the same file as the rest. With them the table has every entry the Web
table has, except one.

Not measured: `vulkan` alone, because Godot 4.8 does not compile for
Android with it off and RenderingDevice on
(`platform/android/display_server_android.cpp` calls
`free_vulkan_global_context` either way; analyze keeps it for that reason
since #53); the fallback text server, as on Web; and the modules gdslim
decides by its own rules, as on Web (`gensavings -platform android -list`
says which). Each build took 4.5 to 9 minutes on 6 cores.

**Against a real build.** Both games keep RenderingDevice (neither sets
`rendering/renderer/rendering_method.mobile`, whose default is the Mobile
renderer), so their tips quote `rendering_device`: 5.06 MB raw, 1.72 MB
brotli. saltline's profile was built once more with `"rendering_device":
false` added by hand: its engine library went from 27,569,712 to 22,588,224
bytes in the APK, and from 7,721,372 to 6,021,979 with brotli, so
**4,981,488 / 1,699,393 saved**, where the table says
5,055,936 / 1,722,060: the table is 1.5 % and 1.3 % high. The slim APK
went from 47.42 to 42.44 MB raw and from 16.70 to 14.97 MB with brotli.
That APK was only exported and measured: the game still asks for the Mobile
renderer, so it is not a build to ship as it is, and it was not run.

`module_raycast_enabled` and `module_camera_enabled` say what the module
rules above took out of both games: 1.05 and 0.02 MB raw in the
table, 1.08 MB together in each game's engine.

## Tips: the savings table against real builds

`gdslim analyze`'s tips quote
[savings_web.json](../internal/godotdata/4.8/savings_web.json): what a
reference template (everything in) loses with one option off. A project's
own build keeps less than the reference, so the table was checked against
builds of the corpus. Sizes are the engine's `.wasm`, raw / `brotli -q 11`,
in bytes.

**The advanced text server** (`module_text_server_adv_enabled`, measured
with the fallback one in its place): the table says 1,566,795 / 452,697.
The smallest preset makes exactly that change to the safe build, so the
results above already hold the answer for each project:

| Project | Safe to smallest saves | Table is off by |
|---|---:|---:|
| magic-square | 1,570,194 / 447,048 | -0.2 % / +1.3 % |
| physics-platformer | 1,572,154 / 452,681 | -0.3 % / 0.0 % |
| isometric | 1,571,370 / 451,763 | -0.3 % / +0.2 % |
| screen-space-shaders | 1,569,878 / 447,804 | -0.2 % / +1.1 % |
| 3d-platformer | 1,574,841 / 442,649 | -0.5 % / +2.3 % |
| starter-kit-3d-platformer | 1,572,686 / 429,635 | -0.4 % / +5.4 % |

**The advanced GUI classes** (`disable_advanced_gui`, a class group): the
tip was followed on a copy of magic-square. Its `OptionButton` (the only
advanced GUI class the project names) became a plain `Button` that cycles
through the difficulties, with its seed `LineEdit` left as it is.

- **Taking the `OptionButton` out changes nothing by itself.** The profile
  `gdslim analyze` writes for the copy is byte-identical to the original's:
  the editor's rules keep `Window` and what inherits from it, so
  `FileDialog` and `PopupMenu` stay, and `FileDialog` needs an
  `OptionButton`, a `Tree` and a `TextEdit`. Both builds keep the same 7 of
  the group's 30 classes.
- **With `"disable_advanced_gui": true` added to that profile**, as the tip
  says, the copy's `.wasm` went from 14,446,665 / 3,460,453 to 13,641,695 /
  3,290,665: **804,970 / 169,788 saved**. `gdslim verify` accepted it
  against its own baseline with 0 pixels differing in three screenshots
  (seed typed into the `LineEdit`, the button pressed twice).
- **The table says 689,695 / 150,973** for a build that keeps those 7
  classes (the `keeping` entry), which is what the tip quotes for
  magic-square: 14 % (raw) and 11 % (brotli) less than the copy saved. The
  reference has every other feature in, and some of what the advanced GUI
  classes use stays for those; magic-square's build has dropped them.
- Against a build with all 30 classes in, the option saves 1,533,253 /
  326,339. No profile gdslim writes is that build.
- The spike measured 1.05 MB / 0.22 MB for the same option on its own safe
  template for magic-square (a hand-made profile, 14.82 MB of engine). That
  figure is not reproduced: today's safe build saves the 0.80 MB / 0.17 MB
  above. Why the two differ was not looked into.

**What isn't in the Web template saves nothing.** A build with the twelve
desktop and RenderingDevice options off at once (`wayland`, `x11`,
`vulkan`, `d3d12`, `metal`, ...) is the reference byte for byte, and so is
one with `module_openxr_enabled` off. Two builds of one configuration give
the same `.wasm`, so the raw figures have no noise; the reference itself is
4,153 bytes smaller than the baseline template in the cache, built three
days earlier from the same key with no build profile. Whether that is the
missing profile or a build that doesn't reproduce was not looked into.

Next: `gdslim verify -platform android` (#44), and on #17 the other
ABIs and AAB exports.
