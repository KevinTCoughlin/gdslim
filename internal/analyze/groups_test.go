package analyze

import (
	"reflect"
	"regexp"
	"slices"
	"testing"
	"testing/fstest"
)

const groupSConstruct = `opts.Add(BoolVariable("disable_3d", "Disable 3D nodes", False))
if env["disable_3d"]:
    env.Append(CPPDEFINES=["_3D_DISABLED"])
    env["disable_xr"] = True
if env["disable_advanced_gui"]:
    env.Append(CPPDEFINES=["ADVANCED_GUI_DISABLED"])
if env["disable_fancy"]:
    env.Append(CPPDEFINES=["FANCY_DISABLED"])
if env["minizip"]:
    env.Append(CPPDEFINES=["MINIZIP_ENABLED"])
`

const groupRegistrationsSrc = `void register_scene_types() {
	GDREGISTER_CLASS(LineEdit);
#ifndef ADVANCED_GUI_DISABLED
	GDREGISTER_CLASS(PopupMenu);
	GDREGISTER_ABSTRACT_CLASS( TreeItem ); GDREGISTER_CLASS(Tree);
	GDREGISTER_CLASS(NotInTheTree);
#ifndef _3D_DISABLED
	GDREGISTER_CLASS(SubViewportContainer);
#endif // _3D_DISABLED
	GDREGISTER_VIRTUAL_CLASS(RichTextEffect);
#else
	GDREGISTER_CLASS(Button);
#endif // ADVANCED_GUI_DISABLED
#ifndef _3D_DISABLED
	GDREGISTER_CLASS(Node3D);
#ifndef ADVANCED_GUI_DISABLED
	GDREGISTER_CLASS(Label3D);
#endif
#endif
#  ifndef ADVANCED_GUI_DISABLED // again
	GDREGISTER_CLASS(SpinBox);
#  endif
}
`

func TestClassGroups(t *testing.T) {
	db := ClassDB{}
	for _, name := range []string{"LineEdit", "PopupMenu", "TreeItem", "Tree", "SubViewportContainer", "RichTextEffect", "Button", "Node3D", "Label3D", "SpinBox"} {
		db[name] = Class{}
	}
	src := fstest.MapFS{
		"SConstruct":       {Data: []byte(groupSConstruct)},
		groupRegistrations: {Data: []byte(groupRegistrationsSrc)},
	}
	options := BuildOptions{Options: []BuildOption{{ID: "disable_3d", DisableValue: true}}}
	got, err := ClassGroups(src, options, db)
	if err != nil {
		t.Fatal(err)
	}
	// disable_3d is the editor's own option, disable_fancy guards no
	// registration, and minizip is no disable_ option. Button is in the
	// #else branch, and NotInTheTree is no class. Label3D and
	// SubViewportContainer need 3D too, and go with the group all the same.
	want := map[string]ClassGroup{"advanced_gui": {
		Option: "disable_advanced_gui", Define: "ADVANCED_GUI_DISABLED",
		Classes: []string{"Label3D", "PopupMenu", "RichTextEffect", "SpinBox", "SubViewportContainer", "Tree", "TreeItem"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ClassGroups = %+v\nwant %+v", got, want)
	}
	data, err := MarshalClassGroups(got)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := LoadClassGroups(data); err != nil || !reflect.DeepEqual(back, want) {
		t.Errorf("round trip: %+v, %v\n%s", back, err, data)
	}
	if _, err := ClassGroups(fstest.MapFS{"SConstruct": src["SConstruct"]}, options, db); err == nil {
		t.Error("no error for a tree without " + groupRegistrations)
	}
}

// The embedded 4.8 table is the block of scene/register_scene_types.cpp
// that disable_advanced_gui leaves out.
func TestClassGroupsForGodot48(t *testing.T) {
	groups, err := loadClassGroups("4.8")
	if err != nil {
		t.Fatal(err)
	}
	g, ok := groups["advanced_gui"]
	if !ok || len(groups) != 1 || g.Option != "disable_advanced_gui" || g.Define != "ADVANCED_GUI_DISABLED" {
		t.Fatalf("groups = %+v", groups)
	}
	for _, class := range []string{"OptionButton", "PopupMenu", "RichTextLabel", "TextEdit", "Tree", "FileDialog", "SpinBox"} {
		if !slices.Contains(g.Classes, class) {
			t.Errorf("advanced_gui lacks %s", class)
		}
	}
	for _, class := range []string{"LineEdit", "Button", "Label", "ItemList"} {
		if slices.Contains(g.Classes, class) {
			t.Errorf("advanced_gui has %s", class)
		}
	}
}

func TestGroupTips(t *testing.T) {
	groups := map[string]ClassGroup{"advanced_gui": {Option: "disable_advanced_gui",
		Classes: []string{"AcceptDialog", "FileDialog", "OptionButton", "PopupMenu", "RichTextLabel", "Tree"}}}
	sources := map[string]Source{"OptionButton": {Path: "game.gd", Line: 40}, "LineEdit": {Path: "name.tscn", Line: 5}}
	yes, no := true, false
	for _, tc := range []struct {
		name    string
		reasons map[string]Why
		want    []Tip
	}{
		{"nothing of the group kept", map[string]Why{"Button": {How: "used"}}, []Tip{}},
		{"only what the editor always keeps, and what that depends on",
			map[string]Why{"Window": {How: "always"}, "AcceptDialog": {How: "always"}, "FileDialog": {How: "always"},
				"Tree": {How: "dependency", Of: "FileDialog"}, "OptionButton": {How: "dependency", Of: "FileDialog"},
				"PopupMenu": {How: "dependency", Of: "OptionButton"}},
			[]Tip{{Option: "disable_advanced_gui", Group: "advanced_gui", ByProject: &no,
				Kept: []string{"AcceptDialog", "FileDialog", "OptionButton", "PopupMenu", "Tree"},
				KeptBy: []Keeper{
					{Class: "AcceptDialog", Chain: []Link{{Class: "AcceptDialog", How: "always"}}},
					{Class: "FileDialog", Chain: []Link{{Class: "FileDialog", How: "always"}}},
				}}}},
		{"a class the project names, and one a class outside the group keeps",
			map[string]Why{"FileDialog": {How: "always"}, "OptionButton": {How: "used"},
				"LineEdit": {How: "used"}, "PopupMenu": {How: "dependency", Of: "LineEdit"}},
			[]Tip{{Option: "disable_advanced_gui", Group: "advanced_gui", ByProject: &yes,
				Kept: []string{"FileDialog", "OptionButton", "PopupMenu"},
				KeptBy: []Keeper{
					{Class: "FileDialog", Chain: []Link{{Class: "FileDialog", How: "always"}}},
					{Class: "OptionButton", Source: &Source{"game.gd", 40}, Chain: []Link{{Class: "OptionButton", How: "used"}}},
					{Class: "PopupMenu", Source: &Source{"name.tscn", 5}, Chain: []Link{
						{Class: "PopupMenu", How: "dependency"}, {Class: "LineEdit", How: "used"}}},
				}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := GroupTips(groups, tc.reasons, sources); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GroupTips = %s\nwant %s", mustMarshal(t, got), mustMarshal(t, tc.want))
			}
		})
	}
}

func TestGuardedRegistrations(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"space", "#ifndef X\nGDREGISTER_CLASS(A)\n#endif\nGDREGISTER_CLASS(B)\n", []string{"A"}},
		{"tab after ifndef", "#ifndef\tX\nGDREGISTER_CLASS(A)\n#endif\n", []string{"A"}},
		{"vertical tab and form feed", "#\vifndef\fX\nGDREGISTER_CLASS(A)\n#endif\n", []string{"A"}},
		{"comment against the name", "#ifndef X// why\nGDREGISTER_CLASS(A)\n#endif\n", []string{"A"}},
		{"comment against endif", "#ifndef X\n#endif// X\nGDREGISTER_CLASS(B)\n", nil},
		{"comment against else", "#ifndef X\n#else/* X */\nGDREGISTER_CLASS(B)\n#endif\n", nil},
		{"tab inside a nested if", "#ifndef X\n#if\t1\n#endif\nGDREGISTER_CLASS(A)\n#endif\n", []string{"A"}},
		{"parenthesis against if", "#ifndef X\n#if(1)\n#endif\nGDREGISTER_CLASS(A)\n#endif\n", []string{"A"}},
		{"not a class name", "#ifndef X\nGDREGISTER_CLASS(0)\nGDREGISTER_CLASS(3D)\nGDREGISTER_CLASS(_A3)\n", []string{"_A3"}},
		{"a space C does not have", "#ifndef \u00a0X\nGDREGISTER_CLASS(A)\n#endif\n", nil},
		{"another define", "#ifndef XY\nGDREGISTER_CLASS(A)\n#endif\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := guardedRegistrations([]byte(tc.src), "X"); !slices.Equal(got, tc.want) {
				t.Errorf("guardedRegistrations(%q) = %q, want %q", tc.src, got, tc.want)
			}
		})
	}
}

func FuzzGuardedRegistrations(f *testing.F) {
	f.Add([]byte(groupRegistrationsSrc), "ADVANCED_GUI_DISABLED")
	f.Add([]byte("#ifndef X\nGDREGISTER_CLASS(A);\n#else\n#endif\n#endif\n#else\n"), "X")
	f.Add([]byte("#ifndef X\r\n#if 1\r\nGDREGISTER_CLASS(A)\r\n"), "X")
	f.Add([]byte("#ifndef\tX\nGDREGISTER_CLASS(A)\n#endif// X\n"), "X")
	f.Fuzz(func(t *testing.T, src []byte, define string) {
		names := guardedRegistrations(src, define)
		for _, name := range names {
			if !identifier.MatchString(name) || name == "" {
				t.Errorf("registered name %q", name)
			}
		}
		// Without the group's #ifndef, nothing is in it.
		if len(names) > 0 && define != "" && !regexp.MustCompile(`#[ \t\v\f]*ifndef[ \t\v\f]+`+regexp.QuoteMeta(define)).Match(src) {
			t.Errorf("%q from a source without #ifndef %s", names, define)
		}
	})
}
