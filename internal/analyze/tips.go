package analyze

// Tip is a build option whose feature the build keeps, or a class group it
// keeps part of, and what in the project keeps it. Any one of KeptBy is
// enough to keep it: to drop the feature, a project would have to do without
// all of them.
type Tip struct {
	// Option is the build option. For a class group it is the SCons option
	// that leaves the group out, which no profile gdslim writes sets.
	Option string `json:"option"`
	// Group is the class group (see ClassGroup); empty for a build option
	// of the editor's.
	Group  string   `json:"group,omitempty"`
	KeptBy []Keeper `json:"kept_by"`
	// Kept are the classes of Group the build keeps, sorted.
	Kept []string `json:"kept,omitempty"`
	// ByProject, for a group, says whether a class the project names keeps
	// one of the group's. When false, only classes the editor always keeps
	// do, and the group's option can go in the profile as the project is.
	ByProject *bool `json:"by_project,omitempty"`
	// Saving is what a reference build measured for turning Option off
	// (see Savings); nil when the table has no entry.
	Saving *Saving `json:"saving,omitempty"`
	// Unmeasured says why there is no Saving.
	Unmeasured string `json:"unmeasured,omitempty"`
}

// Keeper is one thing that keeps an option's feature: a kept class from the
// option's list, a project setting, an imported file, or an option it
// requires.
type Keeper struct {
	Class string `json:"class,omitempty"`
	// Chain runs from Class to what keeps it: each link is kept as the
	// ancestor or a dependency of the next, or by a member of the next that
	// scripts name, and the last is used by the project or always kept by
	// the editor.
	Chain []Link `json:"chain,omitempty"`
	// Source is where the project names the last class of Chain.
	Source *Source `json:"source,omitempty"`

	Setting string `json:"setting,omitempty"`
	Value   any    `json:"value,omitempty"`
	// Default is true when project.godot leaves Setting out, so it has the
	// editor's default value.
	Default bool `json:"default,omitempty"`

	// Import is the .import file that asks for the option.
	Import string `json:"import,omitempty"`

	// Option is a build option this one requires that the build keeps. It
	// keeps an option no rule of its own decides, such as
	// module_freetype_enabled, which goes with module_text_server_adv_enabled.
	// With Needs, it is the option or module whose code does not compile
	// without this one (OptionNeed.With).
	Option string `json:"option,omitempty"`
	// Needs says why the engine does not compile with Option and without
	// this one (OptionNeed.Why).
	Needs string `json:"needs,omitempty"`
}

// Link is one class in a Keeper's chain and how the build keeps it, as in
// Why: "used", "always", "ancestor", "dependency" or "member" (with Member).
type Link struct {
	Class  string `json:"class"`
	How    string `json:"how"`
	Member string `json:"member,omitempty"`
}

// Tips explains, in table order, each build option the build keeps because
// of the project: one of its classes, a setting or an imported file asks for
// it, or it goes with an option it requires that the build keeps. Options
// the profile turns off have no tip, and neither have those no rule decides,
// such as the platform's audio drivers. reasons are from KeepReasons,
// sources from ClassSources, settings from ConfigValues and buildDeps from
// BuildDependencies, and needed the options the engine does not compile
// without (Result.Needed).
func (b BuildOptions) Tips(reasons map[string]Why, sources map[string]Source, settings map[string]string, buildDeps map[string]string, needed map[string]OptionNeed) []Tip {
	kept := map[string]bool{}
	for name := range reasons {
		kept[name] = true
	}
	off := b.off(kept, settings, buildDeps, needed)
	tips := []Tip{}
	for _, o := range b.Options {
		if off[o.ID] {
			continue
		}
		var by []Keeper
		for _, class := range o.Classes {
			if _, ok := reasons[class]; ok {
				by = append(by, keeperOf(class, reasons, sources))
			}
		}
		by = append(by, b.wantingSettings(o, settings)...)
		if p := buildDeps[o.ID]; p != "" {
			by = append(by, Keeper{Import: p})
		}
		if need, ok := needed[o.ID]; ok {
			by = append(by, Keeper{Option: need.With, Needs: need.Why})
		}
		if !o.decided() {
			for _, r := range o.Requires {
				if !off[r] {
					by = append(by, Keeper{Option: r})
				}
			}
		}
		if len(by) > 0 {
			tips = append(tips, Tip{Option: o.ID, KeptBy: by})
		}
	}
	return tips
}

// keeperOf follows reasons from a kept class back to the class the project
// uses, or the editor always keeps.
func keeperOf(class string, reasons map[string]Why, sources map[string]Source) Keeper {
	k := Keeper{Class: class}
	at := class
	// reasons is a breadth-first tree, so the chain ends; the bound only
	// guards a malformed one.
	for range len(reasons) + 1 {
		why := reasons[at]
		k.Chain = append(k.Chain, Link{at, why.How, why.Member})
		if why.Of == "" {
			break
		}
		at = why.Of
	}
	last := k.Chain[len(k.Chain)-1]
	if s, ok := sources[last.Class]; ok && last.How == "used" {
		k.Source = &s
	}
	return k
}
