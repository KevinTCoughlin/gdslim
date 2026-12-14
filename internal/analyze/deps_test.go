package analyze

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestDependencyCalls(t *testing.T) {
	tests := []struct {
		name, in string
		want     []string
	}{
		{"calls", `ADD_CLASS_DEPENDENCY("PopupMenu");` + "\n" + `ADD_CLASS_DEPENDENCY("Tree");`, []string{"PopupMenu", "Tree"}},
		{"space inside", `ADD_CLASS_DEPENDENCY( "Tree" )`, nil},
		{"no quotes", `ADD_CLASS_DEPENDENCY(Tree)`, nil},
		{"invalid bytes are dropped", "ADD_CLASS_DEPENDENCY(\"Tr\xffee\")", []string{"Tree"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DependencyCalls([]byte(tc.in)); !slices.Equal(got, tc.want) {
				t.Errorf("DependencyCalls(%q) = %q, want %q", tc.in, got, tc.want)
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
		// The header names the class; calls are merged, sorted and deduplicated.
		"scene/gui/tree.h":   {Data: []byte("GDCLASS(Tree, Control);")},
		"scene/gui/tree.cpp": {Data: []byte(`ADD_CLASS_DEPENDENCY("VScrollBar"); ADD_CLASS_DEPENDENCY("HScrollBar"); ADD_CLASS_DEPENDENCY("VScrollBar");`)},
		// No header: the .cpp names the class itself.
		"scene/gui/solo.cpp": {Data: []byte(`GDCLASS(Solo, Control); ADD_CLASS_DEPENDENCY("Label");`)},
		// A header without GDCLASS hides the .cpp's own declaration, as in the spike.
		"scene/gui/odd.h":   {Data: []byte("// nothing")},
		"scene/gui/odd.cpp": {Data: []byte(`GDCLASS(Odd, Control); ADD_CLASS_DEPENDENCY("Label");`)},
		// Not C++ source.
		"doc/notes.md": {Data: []byte(`GDCLASS(Doc, Node); ADD_CLASS_DEPENDENCY("Label");`)},
	}
	got, err := ClassDependencies(src)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"Tree": {"HScrollBar", "VScrollBar"}, "Solo": {"Label"}}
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

func FuzzDependencyCalls(f *testing.F) {
	for _, s := range []string{`ADD_CLASS_DEPENDENCY("Tree")`, "ADD_CLASS_DEPENDENCY(\"T\xffree\")", `ADD_CLASS_DEPENDENCY("")`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		text := strings.ToValidUTF8(string(data), "")
		for _, name := range DependencyCalls(data) {
			if name == "" || strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") != "" {
				t.Fatalf("%q is not a class name", name)
			}
			if !strings.Contains(text, `ADD_CLASS_DEPENDENCY("`+name+`")`) {
				t.Fatalf("%q is not a call in %q", name, text)
			}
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
