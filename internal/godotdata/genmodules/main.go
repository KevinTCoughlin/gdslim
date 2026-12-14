// Command genmodules writes a Godot version's module table, <version>/modules.json,
// from that version's source tree and the class tree already in godotdata:
//
//	go run ./internal/godotdata/genmodules -src ~/godot-4.8-stable -version 4.8
//
// It reads each module's classes (GDCLASS) and its dependencies
// (module_add_dependencies in config.py); see analyze.ModuleTable. What a
// project needs each module for is in the hand-written <version>/module_rules.json.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/godotdata"
)

func main() {
	src := flag.String("src", os.Getenv("GODOT_SRC"), "the Godot source tree (env GODOT_SRC)")
	version := flag.String("version", "4.8", "the Godot version, as godotdata names it")
	out := flag.String("o", "", "where to write the table (default: internal/godotdata/<version>/modules.json)")
	flag.Parse()
	if err := run(*src, *version, *out); err != nil {
		fmt.Fprintf(os.Stderr, "genmodules: %v\n", err)
		os.Exit(1)
	}
}

func run(src, version, out string) error {
	if src == "" {
		return fmt.Errorf("pass -src or set GODOT_SRC to a Godot source tree")
	}
	classes, err := godotdata.ClassDB(version)
	if err != nil {
		return err
	}
	db, err := analyze.LoadClassDB(classes)
	if err != nil {
		return err
	}
	table, err := analyze.ModuleTable(os.DirFS(src), db)
	if err != nil {
		return err
	}
	data, err := analyze.MarshalModuleTable(table)
	if err != nil {
		return err
	}
	if out == "" {
		out = filepath.Join("internal", "godotdata", version, "modules.json")
	}
	return os.WriteFile(out, data, 0o644)
}
