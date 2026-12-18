package template

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEnabledModules(t *testing.T) {
	header := "/* THIS FILE IS GENERATED. EDITS WILL BE LOST. */\n\n#pragma once\n\n" +
		"#define MODULE_WEBP_ENABLED\n#define MODULE_GODOT_PHYSICS_2D_ENABLED\n  #define\tMODULE_ASTCENC_ENABLED\n" +
		"// #define MODULE_MONO_ENABLED\n#define MODULE_WEBP_ENABLED\n#define MODULE__ENABLED\n#define OTHER_ENABLED\n#define MODULE_X_ENABLEDNOT\n"
	if got, want := EnabledModules([]byte(header)), []string{"astcenc", "godot_physics_2d", "webp"}; !slices.Equal(got, want) {
		t.Errorf("EnabledModules = %q, want %q", got, want)
	}
	if got := EnabledModules(nil); len(got) != 0 {
		t.Errorf("of nothing: %q", got)
	}
}

func FuzzEnabledModules(f *testing.F) {
	f.Add([]byte("#define MODULE_WEBP_ENABLED\n"))
	f.Fuzz(func(t *testing.T, header []byte) {
		got := EnabledModules(header)
		if !slices.IsSorted(got) {
			t.Errorf("not sorted: %q", got)
		}
		for _, name := range got {
			if name == "" {
				t.Error("an empty name")
			}
		}
	})
}

// TestBuiltModules: the modules are the ones SCons writes in the header
// for the variant's flags, and no template is built.
func TestBuiltModules(t *testing.T) {
	tc, args := fakeToolchainWith(t, `#!/bin/sh
[ "$1" = --version ] && exit 0
echo "$@" >>"$FAKE_LOG"
mkdir -p modules
for a; do last=$a; done
[ "$last" = modules/modules_enabled.gen.h ] || exit 3
printf '#pragma once\n\n#define MODULE_WEBP_ENABLED\n#define MODULE_GDSCRIPT_ENABLED\n' >"$last"
`)
	// A header left by another build is not read.
	stale := filepath.Join(tc.GodotSrc, "modules", "modules_enabled.gen.h")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("#define MODULE_CAMERA_ENABLED\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := tc.BuiltModules(context.Background(), Presets["safe"], Variant{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"gdscript", "webp"}; !slices.Equal(got, want) {
		t.Errorf("BuiltModules = %q, want %q", got, want)
	}
	logged, err := os.ReadFile(args)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Join(append(Flags(Presets["safe"], Variant{}), "modules/modules_enabled.gen.h"), " ") + "\n"; string(logged) != want {
		t.Errorf("scons ran with %q, want %q", logged, want)
	}
	// A header with no module is an error, not an empty table.
	tc, _ = fakeToolchainWith(t, "#!/bin/sh\n[ \"$1\" = --version ] && exit 0\nmkdir -p modules && echo '#pragma once' >modules/modules_enabled.gen.h\n")
	if _, err := tc.BuiltModules(context.Background(), Presets["safe"], Variant{}); err == nil {
		t.Error("no error for a header that enables nothing")
	}
}
