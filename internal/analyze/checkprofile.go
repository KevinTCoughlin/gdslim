package analyze

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// CheckProfile checks that data is a build profile analyze could have
// written for Godot version (major.minor): a build_profile whose disabled
// classes are all in that version's class tree, and whose build options
// are all in its build option table, turn one of its modules on or off
// (module_<name>_enabled), or are a class group's option
// (disable_advanced_gui), which analyze's tips say how to add by hand.
// Nothing else may be in it.
//
// gdslim serve checks the profile a sandboxed job wrote before it builds a
// template from it outside the sandbox: Godot's SConstruct applies a
// profile's options to the build's own settings, so an option analyze
// never writes must not reach it.
func CheckProfile(version string, data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p BuildProfile
	if err := dec.Decode(&p); err != nil {
		return fmt.Errorf("build profile: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("build profile: data after the profile")
	}
	if p.Type != "build_profile" {
		return fmt.Errorf("build profile: type is %q, want \"build_profile\"", p.Type)
	}
	db, _, err := loadVersion(version)
	if err != nil {
		return err
	}
	for _, c := range p.DisabledClasses {
		if _, ok := db[c]; !ok {
			return fmt.Errorf("build profile: disables %q, which is not a Godot %s class", c, version)
		}
	}
	options, err := loadBuildOptions(version)
	if err != nil {
		return err
	}
	modules, _, err := loadModules(version, "")
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, o := range options.Options {
		known[o.ID] = true
	}
	for name := range modules {
		known["module_"+name+"_enabled"] = true
	}
	groups, err := loadClassGroups(version)
	if err != nil {
		return err
	}
	for _, g := range groups {
		known[g.Option] = true
	}
	for o := range p.DisabledBuildOptions {
		if !known[o] {
			return fmt.Errorf("build profile: sets %q, which is not a Godot %s build option or module", o, version)
		}
	}
	return nil
}
