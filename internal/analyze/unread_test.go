package analyze

import (
	"slices"
	"testing"
	"testing/fstest"
)

// TestProjectUnread: what a copy leaves out is only what the editor never
// reads and nothing names.
func TestProjectUnread(t *testing.T) {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	project := fstest.MapFS{
		"project.godot":      file("config_version=5\n[application]\nconfig/icon=\"res://art/source/icon.png\"\n"),
		"export_presets.cfg": file("[preset.0]\nname=\"Android\"\ninclude_filter=\"*.dat, target/debug/deps/packed.so\"\n"),
		"game.gdextension": file("[libraries]\nlinux.debug.x86_64 = \"res://target/debug/libgame.so\"\n" +
			"android.release.arm64 = \"target/aarch64-linux-android/release/libgame.so\"\n" +
			"[dependencies]\nandroid.release.arm64 = {\"res://target/aarch64-linux-android/release/deps/libdep.so\": \"\"}\n"),
		"main.gd":                                             file("var plugin := \"res://addons/x/bin/x.aar\"\nvar all := \"res://\" + name\nvar d := \"res://data/raw/\"\n"),
		"scenes/main.tscn":                                    file("[gd_scene]\n"),
		".godot/imported/a.ctex":                              file("x"),
		".godot/.gdignore":                                    file(""),
		"android/.gdignore":                                   file(""),
		"android/plugins/old.gdap":                            file("x"),
		"art/source/.gdignore":                                file(""),
		"art/source/icon.png":                                 file("named by project.godot"),
		"art/source/sprite.aseprite":                          file("0123456789"),
		"addons/x/bin/.gdignore":                              file(""),
		"addons/x/bin/x.aar":                                  file("named by main.gd"),
		"addons/x/bin/unused.aar":                             file("12345"),
		"data/raw/.gdignore":                                  file(""),
		"data/raw/deep/table.bin":                             file("under a named folder"),
		".venv/lib/site.py":                                   file("123"),
		"old/project.godot":                                   file("config_version=5\n"),
		"old/main.tscn":                                       file("12"),
		"target/.rustc_info.json":                             file("{}"),
		"target/debug/libgame.so":                             file("named"),
		"target/debug/libgame.d":                              file("1234"),
		"target/debug/deps/libgame-1a2b.so":                   file("1234567"),
		"target/debug/deps/libserde-3c4d.rlib":                file("12345678"),
		"target/debug/deps/libserde-3c4d.rmeta":               file("1"),
		"target/debug/deps/packed.so":                         file("an include_filter packs it"),
		"target/debug/deps/tests-5e6f":                        file("12"),
		"target/debug/build/x/out/generated.json":             file("{}"),
		"target/debug/build/x/out/atlas.png":                  file("png"),
		"target/debug/build/x/out/blob.dat":                   file("dat"),
		"target/debug/incremental/a/dep-graph.bin":            file("bin"),
		"target/debug/.fingerprint/x/lib-x.json":              file("123456"),
		"target/aarch64-linux-android/CACHEDIR.TAG":           file(cacheTag + "\n# cargo\n"),
		"target/aarch64-linux-android/release/libgame.so":     file("named, relative to the file"),
		"target/aarch64-linux-android/release/deps/libdep.so": file("a dependency"),
		"target/aarch64-linux-android/release/deps/other.o":   file("123"),
		"target/runs/.gdignore":                               file(""),
		"target/runs/run.txt":                                 file("1"),
		"assets/target/CACHEDIR.TAG":                          file("not the signature"),
		"assets/target/model.o":                               file("an asset folder named target, no cache"),
		"vendor/cache/CACHEDIR.TAG":                           file(cacheTag),
		"vendor/cache/lib.a":                                  file("1234"),
		"vendor/cache/tex.png":                                file("listed"),
	}
	u, err := ProjectUnread(project)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for p := range u.Files {
		got = append(got, p)
	}
	slices.Sort(got)
	want := []string{
		".venv/lib/site.py",
		"addons/x/bin/unused.aar",
		"art/source/sprite.aseprite",
		"old/main.tscn",
		"target/aarch64-linux-android/release/deps/other.o",
		"target/debug/.fingerprint/x/lib-x.json",
		"target/debug/deps/libgame-1a2b.so",
		"target/debug/deps/libserde-3c4d.rlib",
		"target/debug/deps/libserde-3c4d.rmeta",
		"target/debug/deps/tests-5e6f",
		"target/debug/libgame.d",
		"target/runs/run.txt",
		"vendor/cache/lib.a",
	}
	if !slices.Equal(got, want) {
		t.Errorf("left out:\n%q\nwant:\n%q", got, want)
	}
	if u.Bytes != 3+5+10+2+3+6+7+8+1+2+4+1+4 {
		t.Errorf("bytes = %d", u.Bytes)
	}
	var folders []string
	for _, f := range u.Folders {
		folders = append(folders, f.Path)
		if f.Why == "" || f.Files == 0 {
			t.Errorf("folder %+v", f)
		}
	}
	if want := []string{".venv/", "addons/x/bin/", "art/source/", "old/", "target/", "vendor/cache/"}; !slices.Equal(folders, want) {
		t.Errorf("folders = %q, want %q", folders, want)
	}
	for dir, want := range map[string]bool{"target": true, "target/debug/deps": true, "art/source": true, "scenes": false, "android": false, ".godot": false, "assets/target": false} {
		if u.Sparse(dir) != want {
			t.Errorf("Sparse(%s) = %v", dir, !want)
		}
	}
}

// TestProjectUnreadBrokenPresets: with presets the editor cannot parse,
// nothing is left out.
func TestProjectUnreadBrokenPresets(t *testing.T) {
	u, err := ProjectUnread(fstest.MapFS{
		"project.godot":      {Data: []byte("config_version=5\n")},
		"export_presets.cfg": {Data: []byte("[preset.0]\nname=\"x\n<<<<<<< HEAD\n")},
		"tools/.gdignore":    {},
		"tools/a.bin":        {Data: []byte("x")},
	})
	if err != nil || len(u.Files) != 0 {
		t.Errorf("left out %v, %v", u.Files, err)
	}
}

// TestProjectUnreadUppercaseGDExtension: namingFile matches .gdextension
// case-insensitively, so addNamed must also parse libraries and dependencies
// from an uppercase .GDEXTENSION file rather than dropping them.
func TestProjectUnreadUppercaseGDExtension(t *testing.T) {
	u, err := ProjectUnread(fstest.MapFS{
		"project.godot": {Data: []byte("config_version=5\n")},
		"game.GDEXTENSION": {Data: []byte(
			"[libraries]\n" +
				"android.release.arm64 = \"target/aarch64-linux-android/release/libgame.so\"\n" +
				"[dependencies]\n" +
				"android.release.arm64 = {\"target/aarch64-linux-android/release/deps/libdep.so\": \"\"}\n",
		)},
		"target/CACHEDIR.TAG":                                 {Data: []byte(cacheTag)},
		"target/aarch64-linux-android/release/libgame.so":     {Data: []byte("lib")},
		"target/aarch64-linux-android/release/deps/libdep.so": {Data: []byte("dep")},
		"target/aarch64-linux-android/release/deps/other.o":   {Data: []byte("obj")},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, keep := range []string{
		"target/aarch64-linux-android/release/libgame.so",
		"target/aarch64-linux-android/release/deps/libdep.so",
	} {
		if u.LeftOut(keep) {
			t.Errorf("left out %s named by game.GDEXTENSION", keep)
		}
	}
	if !u.LeftOut("target/aarch64-linux-android/release/deps/other.o") {
		t.Errorf("expected unreferenced other.o to be left out")
	}
}

// FuzzProjectUnread: no file text makes it fail or leave out a file the
// editor lists.
func FuzzProjectUnread(f *testing.F) {
	f.Add("[libraries]\na=\"res://target/x.so\"\n", "include_filter=\"*.so\"", "res://bin/")
	f.Fuzz(func(t *testing.T, ext, presets, script string) {
		u, err := ProjectUnread(fstest.MapFS{
			"project.godot":        {Data: []byte("config_version=5\n")},
			"export_presets.cfg":   {Data: []byte(presets)},
			"x.gdextension":        {Data: []byte(ext)},
			"main.gd":              {Data: []byte(script)},
			"scenes/a.tscn":        {Data: []byte("x")},
			"bin/.gdignore":        {},
			"bin/a.aar":            {Data: []byte("x")},
			"target/CACHEDIR.TAG":  {Data: []byte(cacheTag)},
			"target/x.so":          {Data: []byte("x")},
			"target/out/atlas.png": {Data: []byte("x")},
		})
		if err != nil {
			t.Fatal(err)
		}
		for p := range u.Files {
			if p != "bin/a.aar" && p != "target/x.so" {
				t.Errorf("left out %s", p)
			}
		}
	})
}
