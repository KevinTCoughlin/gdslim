# Spike: slimming a Godot Web build (2026-12-13)

Can a tool turn a Godot project into a much smaller Web build automatically,
and prove that the build still works? This spike measures it on
`magic-square`, a Godot 4.8 UI puzzle game, before any product code exists.

Run 2026-12-13 on an Apple M5 laptop (10 cores). Godot 4.8-stable, Emscripten
6.0.12 (the version Godot's own CI uses), headless Chrome (set `CHROME` to its executable).

## Results

Sizes are for the whole export (`index.wasm` + `index.pck` + `index.js` + the
small files). "Ready" is the time until the game's first frame, served with
brotli over a throttled 10 Mbit/s, 40 ms connection.

| Build | Raw | gzip | brotli | Ready @10 Mbit/s | Renders like stock |
|---|---:|---:|---:|---:|---|
| Stock (official template, all files) | 33.87 MB | 11.06 MB | 8.18 MB | 7.26 s | — |
| + export filter (drop tests, test addon) | 32.39 MB | 9.66 MB | 6.80 MB | 6.16 s | yes |
| + build profile (classes, 3D, physics…) | 18.21 MB | 5.63 MB | 4.08 MB | 3.90 s | text differs* |
| + only needed modules, full LTO, -Oz: **Safe** | 15.16 MB | 4.98 MB | 3.65 MB | 3.50 s | **pixel-identical** |
| Same, simple font engine: **Smallest** | 13.66 MB | 4.42 MB | 3.23 MB | 3.15 s | text differs* |

\* The fallback text server has no kerning or shaping. With a fixed seed,
1.36 % of pixels differ, all inside text. Keeping the advanced text server
costs 0.42 MB brotli and gives a pixel-identical frame.

Each custom template took 65–108 s to compile (the first, from a clean tree,
108 s). No build had console errors. The dropdown (a PopupMenu, an "advanced
GUI" class) and starting a seeded game were exercised in every build.

**Caveat:** magic-square is a best case: UI only, no 3D, physics, audio or
complex scripts. A 2D action game keeps more of the engine. Measure one next.

### What-if: dropping the advanced GUI classes

The game's one `OptionButton` is the only thing keeping Godot's advanced GUI
classes (PopupMenu, Tree, RichTextLabel, TextEdit, ...). The Safe template
rebuilt with `disable_advanced_gui=yes` (112 s) has a smaller engine file:

| Engine file | Raw | brotli |
|---|---:|---:|
| Safe | 14.82 MB | 3.53 MB |
| Safe without advanced GUI | 13.77 MB | 3.31 MB |

That build is for measuring only: the game as written needs `OptionButton`.
It is the kind of number gdslim's tips will report.

### Checks the spike turned up

- `addons/gut/` and `tests/` were exported into the `.pck` by default:
  1.4 MB of the 1.5 MB pack.
- The project enables 2D MSAA, which the Web (GLES3) renderer doesn't
  support. It logs a warning on every start.
- The editor detects a build profile only from its GUI. There is no
  command-line option, so CI can't do it today.

## How it works

1. `scripts/dump_classdb.gd`: dump the engine's class tree from a headless editor.
2. `scripts/gen_build_profile.py`: scan the project (scene and resource
   types, binary resources, class names in scripts) and apply the editor's
   rules from `EditorBuildProfileManager::_detect_from_project`, including the
   `ADD_CLASS_DEPENDENCY` table read from the Godot source. It over-detects
   rather than under-detects.
3. `scripts/build_template.sh`: build the template with scons and emsdk.
4. `scripts/measure.py`: sizes raw, gzip and brotli.
5. `scripts/loadtest.mjs`: load in headless Chrome on a throttled connection.
6. `scripts/interact.mjs`: open the dropdown, start a seeded game, and screenshot.

## Reproduce

```sh
git clone --depth 1 --branch 4.8-stable https://github.com/godotengine/godot.git godot-src
git clone --depth 1 https://github.com/emscripten-core/emsdk.git && emsdk/emsdk install 6.0.12 && emsdk/emsdk activate 6.0.12
npm ci
rsync -a --exclude .git /path/to/magic-square/ project/   # https://github.com/KevinTCoughlin/magic-square
cat export_presets.web.cfg >> project/export_presets.cfg   # Web (stock), Web (slim), Web (filtered)
godot --headless --script scripts/dump_classdb.gd -- $PWD/results/classdb-4.8.json
python3 -I scripts/gen_build_profile.py project results/classdb-4.8.json godot-src results/magic-square.gdbuild 'tests/.*' 'addons/gut/.*'
./scripts/build_template.sh profile build_profile=$PWD/results/magic-square.gdbuild
```

The build options in `results/*.gdbuild` were set by hand for this project.
The measured profiles in `results/*.gdbuild` predate a fix to how
`ADD_CLASS_DEPENDENCY` calls are attributed (Tree's went to TreeItem, the
first class in `tree.h`): they disable `Slider`, which the corrected rules keep
because `FileDialog` needs `Tree` and `Tree` needs `HSlider`. Same count, 187.
The editor's option rules (`get_build_option_classes`/`_settings`) are not
implemented yet.
