package analyze

import (
	"fmt"
	"strings"
)

// KeepFile is the project file that lists what the game uses only by name at
// run time, which no scan can see: a class it instantiates from a name it
// builds or reads (ClassDB.instantiate(kind)), or a module it needs for data
// it fetches, such as JPEG images it downloads and decodes.
//
// One entry to a line: a class name, or "module" and a module name. '#'
// starts a comment. An old class name (Spatial) keeps the class it stands
// for. For example:
//
//	# Spawned by name from level data.
//	Sprite2D
//	module jpg  # Image.load_jpg_from_buffer on downloads
const KeepFile = "gdslim.keep"

// KeepList is what a keep file lists.
type KeepList struct {
	// Classes and Modules, each with the line it is on.
	Classes []KeepEntry
	Modules []KeepEntry
}

// KeepEntry is a name in a keep file.
type KeepEntry struct {
	Name string
	Line int
}

// ParseKeepList reads a keep file. isClass and isModule report whether a name
// is a class (or an old class name) and a module. A name that is neither is
// an error, so a typo never leaves a class out.
func ParseKeepList(text []byte, isClass, isModule func(string) bool) (KeepList, error) {
	var list KeepList
	for i, line := range strings.Split(decodeLossy(text), "\n") {
		n := i + 1
		line, _, _ = strings.Cut(line, "#")
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
		case len(fields) == 1 && isClass(fields[0]):
			list.Classes = append(list.Classes, KeepEntry{fields[0], n})
		case len(fields) == 1:
			return list, fmt.Errorf("%s:%d: %q is not an engine class", KeepFile, n, fields[0])
		case len(fields) == 2 && fields[0] == "module" && isModule(fields[1]):
			list.Modules = append(list.Modules, KeepEntry{fields[1], n})
		case len(fields) == 2 && fields[0] == "module":
			return list, fmt.Errorf("%s:%d: %q is not an engine module", KeepFile, n, fields[1])
		default:
			return list, fmt.Errorf("%s:%d: want a class name or \"module <name>\", not %q", KeepFile, n, strings.TrimSpace(line))
		}
	}
	return list, nil
}
