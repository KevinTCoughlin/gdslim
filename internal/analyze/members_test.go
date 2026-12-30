package analyze

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

func TestTypeClasses(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"Node", []string{"Node"}},
		{"int", []string{"int"}}, // not checked to be a class
		{"typedarray::Node", []string{"Node"}},
		{"typedarray::24/17:InputEvent,-InputEventShortcut", []string{"InputEvent"}},
		{"typeddictionary::StringName;Node3D", []string{"StringName", "Node3D"}},
		{"BaseMaterial3D,ShaderMaterial", []string{"BaseMaterial3D", "ShaderMaterial"}},
		{"Texture2D,-AnimatedTexture", []string{"Texture2D"}},
		{"enum::Node.ProcessMode", nil},
		{"bitfield::Control.SizeFlags", nil},
		{"const uint8_t*", nil},
		{"void*", nil},
		{"", nil},
		{"a b,9x", nil},
	}
	for _, tc := range tests {
		if got := TypeClasses(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("TypeClasses(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func FuzzTypeClasses(f *testing.F) {
	for _, s := range []string{"typedarray::24/17:InputEvent,-InputEventShortcut", "typeddictionary::int;Node", "A,B,-C", "enum::X", "x*"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, typ string) {
		for _, name := range TypeClasses(typ) {
			if !isIdentifier(name) || !strings.Contains(typ, name) {
				t.Fatalf("TypeClasses(%q) has %q", typ, name)
			}
		}
	})
}

// toyAPI is a dump with the shapes MemberClassesFromAPI reads.
const toyAPI = `{"header": {}, "classes": [
 {"name": "Node", "inherits": "Object", "api_type": "core", "methods": [
   {"name": "get_viewport", "return_value": {"type": "Window"}},
   {"name": "add_child", "arguments": [{"name": "node", "type": "Node"}, {"name": "force", "type": "bool"}]},
   {"name": "get_children", "return_value": {"type": "typedarray::Node"}},
   {"name": "get_name", "return_value": {"type": "StringName"}},
   {"name": "set_process_mode", "arguments": [{"type": "enum::Node.ProcessMode"}]},
   {"name": "get_child", "return_value": {"type": "Node"}, "arguments": [{"type": "int"}, {"type": "Node"}]}
 ], "properties": [
   {"name": "name", "type": "StringName", "getter": "get_name"}
 ]},
 {"name": "Node3D", "inherits": "Node", "api_type": "core", "methods": [
   {"name": "get_mesh", "return_value": {"type": "Mesh"}}
 ], "properties": [
   {"name": "mesh", "type": "Mesh,-Texture", "getter": "get_mesh"},
   {"name": "viewport", "type": "Node", "getter": "get_viewport"},
   {"name": "texture", "type": "Texture,Mesh", "getter": "_get_texture"},
   {"name": "hidden", "type": "Thread", "getter": ""}
 ]},
 {"name": "Camera3D", "inherits": "Node3D", "api_type": "core"},
 {"name": "EditorThing", "inherits": "Node", "api_type": "editor", "methods": [
   {"name": "get_mesh", "return_value": {"type": "Mesh"}}
 ]},
 {"name": "NotInDB", "inherits": "Node", "api_type": "core", "methods": [
   {"name": "get_mesh", "return_value": {"type": "Mesh"}}
 ]}
]}`

func TestMemberClassesFromAPI(t *testing.T) {
	got, err := MemberClassesFromAPI([]byte(toyAPI), toyDB)
	if err != nil {
		t.Fatal(err)
	}
	want := MemberClasses{
		"Node": {
			"get_viewport": {"Window"},
			"add_child":    {"Node"},
			"get_children": {"Node"},
			"get_child":    {"Node"},
		},
		"Node3D": {
			"get_mesh": {"Mesh"},
			// A property is its getter's return value, also an inherited
			// getter's; the hint type only when the dump has no getter.
			"mesh":     {"Mesh"},
			"viewport": {"Window"},
			"texture":  {"Mesh", "Texture"},
			"hidden":   {"Thread"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MemberClassesFromAPI =\n%v\nwant\n%v", got, want)
	}
	for _, bad := range []string{"", "{}", `{"classes": []}`, `{"classes": 3}`} {
		if _, err := MemberClassesFromAPI([]byte(bad), toyDB); err == nil {
			t.Errorf("MemberClassesFromAPI(%q) succeeded", bad)
		}
	}
}

func FuzzMemberClassesFromAPI(f *testing.F) {
	f.Add([]byte(toyAPI))
	f.Add([]byte(`{"classes": [{"name": "Node", "inherits": "Node", "api_type": "core", "properties": [{"name": "x", "getter": "g"}]}]}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		table, err := MemberClassesFromAPI(data, toyDB)
		if err != nil {
			return
		}
		for class, members := range table {
			if _, ok := toyDB[class]; !ok || len(members) == 0 {
				t.Fatalf("class %q with %v", class, members)
			}
			for m, classes := range members {
				if len(classes) == 0 || !slices.IsSorted(classes) || len(slices.Compact(slices.Clone(classes))) != len(classes) {
					t.Fatalf("%s.%s: %q", class, m, classes)
				}
				for _, c := range classes {
					if _, ok := toyDB[c]; !ok {
						t.Fatalf("%s.%s: %q is no class", class, m, c)
					}
				}
			}
		}
		data, err = MarshalMemberClasses(table)
		if err != nil {
			t.Fatal(err)
		}
		back, err := LoadMemberClasses(data)
		if err != nil || !reflect.DeepEqual(back, table) {
			t.Fatalf("round trip: %v, %v != %v", err, back, table)
		}
	})
}

func loadMembers(t *testing.T) MemberClasses {
	t.Helper()
	data, err := godotdata.MemberClasses("4.8")
	if err != nil {
		t.Fatal(err)
	}
	table, err := LoadMemberClasses(data)
	if err != nil {
		t.Fatal(err)
	}
	return table
}

// The committed 4.8 table: the members #31's 3d-platformer needs, and only
// class names from the 4.8 class tree.
func TestMemberClasses48(t *testing.T) {
	db, _ := loadGodot(t, "4.8")
	table := loadMembers(t)
	for _, tc := range []struct{ class, member, want string }{
		{"Node3D", "get_world_3d", "World3D"},
		{"Viewport", "world_3d", "World3D"},
		{"Node", "get_tree", "SceneTree"},
		{"PhysicsServer3D", "space_get_direct_state", "PhysicsDirectSpaceState3D"},
		{"Node", "get_children", "Node"},
		{"MeshInstance3D", "mesh", "Mesh"},
		{"RigidBody3D", "_integrate_forces", "PhysicsDirectBodyState3D"},
	} {
		if !slices.Contains(table[tc.class][tc.member], tc.want) {
			t.Errorf("%s.%s = %q, want %s in it", tc.class, tc.member, table[tc.class][tc.member], tc.want)
		}
	}
	for class, members := range table {
		if _, ok := db[class]; !ok {
			t.Errorf("%s is not in the class tree", class)
		}
		for m, classes := range members {
			for _, c := range classes {
				if _, ok := db[c]; !ok {
					t.Errorf("%s.%s: %s is not in the class tree", class, m, c)
				}
			}
		}
	}
	data, err := godotdata.MemberClasses("4.8")
	if err != nil {
		t.Fatal(err)
	}
	again, err := MarshalMemberClasses(table)
	if err != nil || !bytes.Equal(again, data) {
		t.Errorf("member_classes.json is not as MarshalMemberClasses writes it (%v)", err)
	}
}

// TestMemberClassesMatchGodot dumps the extension API with the editor in
// GDSLIM_GODOT and checks the committed table is what it gives.
func TestMemberClassesMatchGodot(t *testing.T) {
	godot := os.Getenv("GDSLIM_GODOT")
	if godot == "" {
		t.Skip("set GDSLIM_GODOT to a Godot 4.8 editor to check the table")
	}
	dir := t.TempDir()
	cmd := exec.Command(godot, "--headless", "--dump-extension-api")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	api, err := os.ReadFile(filepath.Join(dir, "extension_api.json"))
	if err != nil {
		t.Fatal(err)
	}
	db, _ := loadGodot(t, "4.8")
	got, err := MemberClassesFromAPI(api, db)
	if err != nil {
		t.Fatal(err)
	}
	if want := loadMembers(t); !reflect.DeepEqual(got, want) {
		t.Errorf("the editor's extension API gives another table; run genmodules -editor")
	}
}

func TestKeepReasonsReach(t *testing.T) {
	members := MemberClasses{
		"Node":       {"get_viewport": {"Window"}, "get_mesh": {"Mesh"}},
		"Node3D":     {"get_camera": {"Camera3D"}},
		"Camera3D":   {"get_texture": {"Texture"}},
		"Thread":     {"get_node3d": {"Node3D"}},
		"Label":      {"get_thread": {"Thread"}},
		"NotKeptYet": {"get_mesh": {"Mesh"}},
	}
	used := map[string]struct{}{"Label": {}}
	named := func(words ...string) func(string) bool {
		return func(m string) bool { return slices.Contains(words, m) }
	}
	tests := []struct {
		name  string
		named func(string) bool
		want  []string // kept besides what Reach{} keeps
	}{
		{"no member named", named(), nil},
		// A reached class keeps its ancestors (Resource) too.
		{"one level", named("get_mesh"), []string{"Mesh", "Resource"}},
		// Label -> Thread -> Node3D -> Camera3D -> Texture, to a fixed point.
		{"chain", named("get_thread", "get_node3d", "get_camera", "get_texture"), []string{"Camera3D", "Node3D", "Resource", "Texture", "Thread"}},
		{"chain cut", named("get_thread", "get_camera", "get_texture"), []string{"Thread"}},
		{"every member", nil, []string{"Camera3D", "Mesh", "Node3D", "Resource", "Texture", "Thread"}},
	}
	base := KeepReasons(used, toyDB, nil, Reach{})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reasons := KeepReasons(used, toyDB, nil, Reach{Members: members, Named: tc.named})
			var added []string
			for name := range reasons {
				if _, ok := base[name]; !ok {
					added = append(added, name)
				}
			}
			slices.Sort(added)
			if !slices.Equal(added, tc.want) {
				t.Errorf("added %q, want %q", added, tc.want)
			}
			for name, why := range reasons {
				if why.How == "member" && !slices.Contains(members[why.Of][why.Member], name) {
					t.Errorf("%s kept as %+v", name, why)
				}
			}
		})
	}
	reasons := KeepReasons(used, toyDB, nil, Reach{Members: members, Named: named("get_thread", "get_node3d")})
	if got, want := reasons["Node3D"], (Why{How: "member", Of: "Thread", Member: "get_node3d"}); got != want {
		t.Errorf("Node3D kept as %+v, want %+v", got, want)
	}
	if got := reached(reasons, base); !maps.Equal(got, map[string]string{"Thread": "Label.get_thread", "Node3D": "Thread.get_node3d"}) {
		t.Errorf("reached = %v", got)
	}
}

func TestScriptWords(t *testing.T) {
	project := fstest.MapFS{
		"project.godot": {Data: []byte("")},
		"player.gd":     {Data: []byte("extends Camera3D\nfunc _physics_process(delta):\n\tvar s := PhysicsServer3D.space_get_direct_state(get_world_3d().get_space())\n\tvar é_x = 2x3 # nö: get_viewport\n\tcall(\"get_window\") # not get_parent\n\tprint(\"# get_index\")\n")},
		"level.tscn":    {Data: []byte("[sub_resource type=\"GDScript\" id=1]\nscript/source = \"extends Node\nfunc _ready():\n\tget_tree().create_timer(1) # get_child\n\"\n[node name=\"A\" type=\"Node\"]\nposition = 3\n")},
		"tests/t.gd":    {Data: []byte("func excluded_call(): pass")},
		"notes.txt":     {Data: []byte("get_viewport")},
	}
	excluded, err := ParseExcludes("tests/*")
	if err != nil {
		t.Fatal(err)
	}
	words, err := ScriptWords(project, excluded)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"extends", "Camera3D", "_physics_process", "space_get_direct_state", "get_world_3d", "get_space", "get_tree", "create_timer", "_ready", "get_window", "get_index"} {
		if !words[w] {
			t.Errorf("%q not found", w)
		}
	}
	// Scene properties are not script text; excluded and non-script files,
	// words with other letters, numbers and comments are left out.
	for _, w := range []string{"position", "excluded_call", "get_viewport", "é_x", "_x", "2x3", "x3", "nö", "1", "get_parent", "get_child"} {
		if words[w] {
			t.Errorf("%q found", w)
		}
	}
}

func TestScriptWordsUppercaseSuffixes(t *testing.T) {
	project := fstest.MapFS{
		"project.godot": {Data: []byte("")},
		"player.GD":     {Data: []byte("func _ready(): get_world_3d()\n")},
		"level.TSCN":    {Data: []byte("[sub_resource type=\"GDScript\" id=1]\nscript/source = \"func _ready(): get_tree()\"\n")},
		"item.TRES":     {Data: []byte("[sub_resource type=\"GDScript\" id=1]\nscript/source = \"func _ready(): get_window()\"\n")},
	}
	words, err := ScriptWords(project, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"get_world_3d", "get_tree", "get_window"} {
		if !words[w] {
			t.Errorf("%q not found", w)
		}
	}
}

func FuzzScriptWords(f *testing.F) {
	for _, s := range []string{"get_world_3d().get_space()", "é_x 2x3 _a", "a\xffb", "x.y(z)"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		text = strings.ToValidUTF8(text, "")
		for _, w := range scriptWords(text) {
			if !isIdentifier(w) || !strings.Contains(text, w) {
				t.Fatalf("scriptWords(%q) has %q", text, w)
			}
		}
	})
}

// followCamera is player/follow_camera.gd's line 50 in the corpus's
// 3d-platformer, which #31 found failing to parse without World3D.
const followCamera = "extends Camera3D\n\nfunc _physics_process(_delta: float) -> void:\n\tvar ds := PhysicsServer3D.space_get_direct_state(get_world_3d().get_space())\n"

func TestAnalyzeKeepsReachedClasses(t *testing.T) {
	project := func(script string) fstest.MapFS {
		return fstest.MapFS{
			"project.godot": {Data: []byte(`config/features=PackedStringArray("4.8")`)},
			"main.tscn":     {Data: []byte(`[node name="Camera" type="Camera3D"]`)},
			"camera.gd":     {Data: []byte(script)},
		}
	}
	got, err := Analyze(project(followCamera), "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(got.DisabledClasses, "World3D") || got.Reached["World3D"] != "Node3D.get_world_3d" {
		t.Errorf("World3D: disabled %v, reached %v", slices.Contains(got.DisabledClasses, "World3D"), got.Reached)
	}
	// Without the call, World3D stays disabled.
	without, err := Analyze(project("extends Camera3D\n"), "4.8", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(without.DisabledClasses, "World3D") || len(without.Reached) != 0 {
		t.Errorf("without the call: disabled %v, reached %v", slices.Contains(without.DisabledClasses, "World3D"), without.Reached)
	}
	// AllMembers keeps it, and much more, without the call.
	all, err := AnalyzeWith(project("extends Camera3D\n"), "4.8", nil, Options{AllMembers: true})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(all.DisabledClasses, "World3D") || len(all.Reached) <= len(got.Reached) {
		t.Errorf("AllMembers: disabled World3D %v, reached %d", slices.Contains(all.DisabledClasses, "World3D"), len(all.Reached))
	}
}
