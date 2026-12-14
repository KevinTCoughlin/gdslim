package analyze

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestBoundDependencies(t *testing.T) {
	tests := []struct {
		name, in string
		want     map[string][]string
	}{
		{"calls", `void OptionButton::_bind_methods() { ADD_CLASS_DEPENDENCY("PopupMenu"); ADD_CLASS_DEPENDENCY("Tree"); }`,
			map[string][]string{"OptionButton": {"PopupMenu", "Tree"}}},
		// dialogs.cpp: one file, two classes, each with its own calls.
		{"nearest bind wins", `void AcceptDialog::_bind_methods() { ADD_CLASS_DEPENDENCY("Button"); }
void AcceptDialog::other() {}
void ConfirmationDialog::_bind_methods() { ADD_CLASS_DEPENDENCY("LineEdit"); }`,
			map[string][]string{"AcceptDialog": {"Button"}, "ConfirmationDialog": {"LineEdit"}}},
		{"no bind before the call", `ADD_CLASS_DEPENDENCY("Tree"); void Tree::_bind_methods() {}`, map[string][]string{"": {"Tree"}}},
		{"space inside", `ADD_CLASS_DEPENDENCY( "Tree" )`, map[string][]string{}},
		{"no quotes", `ADD_CLASS_DEPENDENCY(Tree)`, map[string][]string{}},
		{"invalid bytes are dropped", "X::_bind_methods() { ADD_CLASS_DEPENDENCY(\"Tr\xffee\")", map[string][]string{"X": {"Tree"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := BoundDependencies([]byte(tc.in)); !maps.EqualFunc(got, tc.want, slices.Equal[[]string]) {
				t.Errorf("BoundDependencies(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFirstClassDecl(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"first wins", "class A { GDCLASS(OptionButton, Button); };\nGDCLASS(Other, Node)", "OptionButton"},
		{"newline after comma", "GDCLASS(Tree,\n\tControl)", "Tree"},
		{"Unicode whitespace, as Python's \\s", "GDCLASS(Tree, Control)", "Tree"},
		{"space before comma", "GDCLASS(Tree , Control)", ""},
		{"none", "class Tree : public Control {}", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := FirstClassDecl([]byte(tc.in))
			if got != tc.want || ok != (tc.want != "") {
				t.Errorf("FirstClassDecl(%q) = %q, %v, want %q", tc.in, got, ok, tc.want)
			}
		})
	}
}

func TestClassDependencies(t *testing.T) {
	src := fstest.MapFS{
		// tree.h declares TreeItem first; the calls are Tree's, from its
		// _bind_methods. Calls are merged, sorted and deduplicated.
		"scene/gui/tree.h":   {Data: []byte("GDCLASS(TreeItem, Object); GDCLASS(Tree, Control);")},
		"scene/gui/tree.cpp": {Data: []byte(`void Tree::_bind_methods() { ADD_CLASS_DEPENDENCY("VScrollBar"); ADD_CLASS_DEPENDENCY("HScrollBar"); ADD_CLASS_DEPENDENCY("VScrollBar"); }`)},
		// Outside any _bind_methods: the header's first class, else the .cpp's.
		"scene/gui/solo.cpp": {Data: []byte(`GDCLASS(Solo, Control); ADD_CLASS_DEPENDENCY("Label");`)},
		"scene/gui/pair.h":   {Data: []byte("GDCLASS(Pair, Control);")},
		"scene/gui/pair.cpp": {Data: []byte(`ADD_CLASS_DEPENDENCY("Label");`)},
		// No class to give it to.
		"scene/gui/odd.h":   {Data: []byte("// nothing")},
		"scene/gui/odd.cpp": {Data: []byte(`GDCLASS(Odd, Control); ADD_CLASS_DEPENDENCY("Label");`)},
		// Not C++ source.
		"doc/notes.md": {Data: []byte(`void Doc::_bind_methods() { ADD_CLASS_DEPENDENCY("Label"); }`)},
	}
	got, err := ClassDependencies(src)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"Tree": {"HScrollBar", "VScrollBar"}, "Solo": {"Label"}, "Pair": {"Label"}}
	if !maps.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Errorf("ClassDependencies = %v, want %v", got, want)
	}
}

func TestHeaderFor(t *testing.T) {
	for in, want := range map[string]string{"a/tree.cpp": "a/tree.h", "a/.cpp": "a/.cpp.h"} {
		if got := headerFor(in); got != want {
			t.Errorf("headerFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func FuzzBoundDependencies(f *testing.F) {
	for _, s := range []string{`A::_bind_methods() { ADD_CLASS_DEPENDENCY("Tree") } B::_bind_methods(`, "ADD_CLASS_DEPENDENCY(\"T\xffree\")", `ADD_CLASS_DEPENDENCY("")`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		text := strings.ToValidUTF8(string(data), "")
		total := 0
		for owner, names := range BoundDependencies(data) {
			if owner != "" && !strings.Contains(text, owner+"::_bind_methods(") {
				t.Fatalf("owner %q has no _bind_methods in %q", owner, text)
			}
			for _, name := range names {
				if !identifier.MatchString("_"+name) || !strings.Contains(text, `ADD_CLASS_DEPENDENCY("`+name+`")`) {
					t.Fatalf("%q is not a call in %q", name, text)
				}
			}
			total += len(names)
		}
		if want := strings.Count(text, `ADD_CLASS_DEPENDENCY("`); total > want {
			t.Fatalf("%d calls from %d call sites", total, want)
		}
	})
}

func FuzzFirstClassDecl(f *testing.F) {
	for _, s := range []string{"GDCLASS(Tree, Control)", "GDCLASS(Tree, Control)", "GDCLASS(É,x)", "GDCLASS(,X)"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		name, ok := FirstClassDecl(data)
		if ok != (name != "") {
			t.Fatalf("FirstClassDecl = %q, %v", name, ok)
		}
		if ok && !strings.Contains(strings.ToValidUTF8(string(data), ""), "GDCLASS("+name+",") {
			t.Fatalf("%q is not declared in %q", name, data)
		}
	})
}
