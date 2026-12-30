package analyze

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// MemberClasses are the engine classes each class's own members use, by
// class, then member name: for a method, the classes of its return value and
// arguments; for a property, the class its getter returns. Members that use
// no class are left out, and so are classes with none. Inherited members are
// listed under the class that declares them.
//
// GDScript needs these classes to exist even though a script never names
// them. When it types a call to an engine method or a read of an engine
// property, its analyzer turns each class in the signature into a type
// (GDScriptAnalyzer::type_from_property). A class the build disabled fails
// the script with "Parser Bug: Could not make datatype from class". For
// example, get_world_3d().get_space() needs World3D. Signals don't count: the
// analyzer types a signal as a whole (make_signal_type) and the result of
// awaiting one as Variant.
type MemberClasses map[string]map[string][]string

// extensionAPI is the part of the editor's --dump-extension-api output
// MemberClassesFromAPI reads.
type extensionAPI struct {
	Classes []struct {
		Name     string `json:"name"`
		Inherits string `json:"inherits"`
		APIType  string `json:"api_type"`
		Methods  []struct {
			Name        string `json:"name"`
			ReturnValue *struct {
				Type string `json:"type"`
			} `json:"return_value"`
			Arguments []struct {
				Type string `json:"type"`
			} `json:"arguments"`
		} `json:"methods"`
		Properties []struct {
			Name   string `json:"name"`
			Type   string `json:"type"`
			Getter string `json:"getter"`
		} `json:"properties"`
	} `json:"classes"`
}

// MemberClassesFromAPI reads the member class table from the extension API a
// Godot editor dumps (godot --headless --dump-extension-api). It reads the
// classes the runtime has (api_type "core"), and keeps only class names in
// db.
//
// A property is typed by its getter's return value, as the analyzer types it,
// found in the class or its ancestors; the property's own type, which may be
// an inspector hint ("BaseMaterial3D,ShaderMaterial"), is used only for a
// property whose getter the dump doesn't list.
func MemberClassesFromAPI(data []byte, db ClassDB) (MemberClasses, error) {
	var api extensionAPI
	if err := json.Unmarshal(data, &api); err != nil {
		return nil, fmt.Errorf("extension API: %w", err)
	}
	if len(api.Classes) == 0 {
		return nil, fmt.Errorf("extension API lists no classes")
	}
	// returns[class][method] is the method's return type.
	returns := map[string]map[string]string{}
	parents := map[string]string{}
	for _, c := range api.Classes {
		parents[c.Name] = c.Inherits
		r := map[string]string{}
		for _, m := range c.Methods {
			if m.ReturnValue != nil {
				r[m.Name] = m.ReturnValue.Type
			}
		}
		returns[c.Name] = r
	}
	getterType := func(class, getter string) (string, bool) {
		for seen := 0; class != "" && seen <= len(parents); seen++ {
			if t, ok := returns[class][getter]; ok {
				return t, true
			}
			class = parents[class]
		}
		return "", false
	}
	table := MemberClasses{}
	for _, c := range api.Classes {
		if c.APIType != "core" {
			continue
		}
		if _, ok := db[c.Name]; !ok {
			continue
		}
		members := map[string][]string{}
		add := func(member, typ string) {
			for _, name := range TypeClasses(typ) {
				if _, ok := db[name]; ok {
					members[member] = append(members[member], name)
				}
			}
		}
		for _, m := range c.Methods {
			if m.ReturnValue != nil {
				add(m.Name, m.ReturnValue.Type)
			}
			for _, a := range m.Arguments {
				add(m.Name, a.Type)
			}
		}
		for _, p := range c.Properties {
			if t, ok := getterType(c.Name, p.Getter); ok && p.Getter != "" {
				add(p.Name, t)
			} else {
				add(p.Name, p.Type)
			}
		}
		for member, classes := range members {
			slices.Sort(classes)
			members[member] = slices.Compact(classes)
		}
		if len(members) > 0 {
			table[c.Name] = members
		}
	}
	return table, nil
}

// TypeClasses returns the names a type in the extension API can be a class
// by: "Node"; a typed array's element, "typedarray::Node" or
// "typedarray::24/17:InputEvent,-InputEventShortcut"; a typed dictionary's
// key and value, "typeddictionary::StringName;Node"; or an inspector hint's
// list, "Texture2D,Texture3D" (names after a '-' are left out). Enums,
// bitfields and pointers name no class. The names are not checked to be
// classes.
func TypeClasses(typ string) []string {
	if strings.HasPrefix(typ, "enum::") || strings.HasPrefix(typ, "bitfield::") || strings.HasSuffix(typ, "*") {
		return nil
	}
	typ = strings.TrimPrefix(typ, "typedarray::")
	typ = strings.TrimPrefix(typ, "typeddictionary::")
	var names []string
	for _, part := range strings.FieldsFunc(typ, func(r rune) bool { return r == ';' || r == ',' }) {
		// A hint string's element: "24/17:InputEvent" is an object (24)
		// with a resource type hint (17).
		if i := strings.LastIndexByte(part, ':'); i >= 0 {
			part = part[i+1:]
		}
		part = strings.TrimSpace(part)
		if part == "" || strings.HasPrefix(part, "-") || !isIdentifier(part) {
			continue
		}
		names = append(names, part)
	}
	return names
}

func isIdentifier(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isIdentByte(s[i], i == 0) {
			return false
		}
	}
	return s != ""
}

// MarshalMemberClasses encodes the table one class to a line, sorted, as
// godotdata stores it.
func MarshalMemberClasses(table MemberClasses) ([]byte, error) {
	var b strings.Builder
	b.WriteString("{\n")
	for i, class := range slices.Sorted(maps.Keys(table)) {
		name, err := json.Marshal(class)
		if err != nil {
			return nil, err
		}
		members, err := json.Marshal(table[class])
		if err != nil {
			return nil, err
		}
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, " %s: %s", name, members)
	}
	b.WriteString("\n}\n")
	return []byte(b.String()), nil
}

// LoadMemberClasses parses a member class table.
func LoadMemberClasses(data []byte) (MemberClasses, error) {
	var table MemberClasses
	if err := json.Unmarshal(data, &table); err != nil {
		return nil, err
	}
	return table, nil
}

// Reach is what scripts can reach from the classes a build keeps: through
// engine members, the classes MemberClasses lists.
type Reach struct {
	Members MemberClasses
	// Named reports whether the project's scripts name a member. nil counts
	// every member: the closure over all members of every kept class.
	Named func(member string) bool
}

// ScriptWords returns every identifier in the project's scripts: the .gd
// files and the built-in scripts of text scenes and resources the export
// ships (see walkProject). They are the engine members the scripts may call
// or read, by name; words in strings count too, which only keeps more.
// Words in comments don't (see blankComments).
func ScriptWords(project fs.FS, excluded Excludes) (map[string]bool, error) {
	words := map[string]bool{}
	add := func(text string) {
		for _, w := range scriptWords(blankComments(text)) {
			words[w] = true
		}
	}
	err := walkProject(project, projectDataDir(project), excluded, func(p string) error {
		s := strings.ToLower(suffix(p))
		if s != ".gd" && s != ".tscn" && s != ".tres" {
			return nil
		}
		data, err := fs.ReadFile(project, p)
		if err != nil {
			return err
		}
		text := decodeLossy(data)
		if s == ".gd" {
			add(text)
			return nil
		}
		for _, b := range builtinScripts(text) {
			add(b.source)
		}
		return nil
	})
	return words, err
}

// scriptWords returns the identifiers in GDScript source that could name an
// engine member: ASCII letters, digits and underscores, not starting with a
// digit. As in scriptIdentifiers, a word with other letters is skipped whole.
func scriptWords(s string) []string {
	var found []string
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r) {
			i += n
			continue
		}
		start, ascii := i, true
		for i < len(s) {
			r, n = utf8.DecodeRuneInString(s[i:])
			if !isWordRune(r) {
				break
			}
			ascii = ascii && r < utf8.RuneSelf
			i += n
		}
		if c := s[start]; ascii && (c < '0' || c > '9') {
			found = append(found, s[start:i])
		}
	}
	return found
}
