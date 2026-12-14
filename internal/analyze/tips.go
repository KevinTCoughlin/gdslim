package analyze

// Tip is a build option whose feature the build keeps, and what in the
// project keeps it.
type Tip struct {
	Option string   `json:"option"`
	KeptBy []Keeper `json:"kept_by"`
}

// Keeper is one thing that keeps an option's feature: a kept class from the
// option's list, a project setting, or an imported file.
type Keeper struct {
	Class string `json:"class,omitempty"`
	// Chain runs from Class to the class that keeps it: each link is kept as
	// an ancestor or a dependency of the next, and the last is used by the
	// project or always kept by the editor.
	Chain []Link `json:"chain,omitempty"`
	// Source is where the project names the last class of Chain.
	Source *Source `json:"source,omitempty"`

	Setting string `json:"setting,omitempty"`
	Value   any    `json:"value,omitempty"`
	// Default is true when project.godot leaves Setting out.
	Default bool `json:"default,omitempty"`

	Import string `json:"import,omitempty"`
}

// Link is one class in a Keeper's chain and how the build keeps it, as in Why.
type Link struct {
	Class string `json:"class"`
	How   string `json:"how"`
}

// Tips explains, in table order, each option the editor's rules keep because
// of the project: by one of its classes, a setting or an imported file.
// Options no rule decides, and options the profile turns off, have no tip.
// reasons are from KeepReasons, sources from ClassSources.
func (b BuildOptions) Tips(reasons map[string]Why, sources map[string]Source, settings map[string]string, buildDeps map[string]string) []Tip {
	kept := map[string]bool{}
	for name := range reasons {
		kept[name] = true
	}
	off := b.off(kept, settings, buildDeps)
	var tips []Tip
	for _, o := range b.Options {
		if off[o.ID] {
			continue
		}
		var by []Keeper
		for _, class := range o.Classes {
			if _, ok := reasons[class]; !ok {
				continue
			}
			k := Keeper{Class: class}
			for at := class; at != ""; at = reasons[at].Of {
				k.Chain = append(k.Chain, Link{at, reasons[at].How})
			}
			if s, ok := sources[k.Chain[len(k.Chain)-1].Class]; ok {
				k.Source = &s
			}
			by = append(by, k)
		}
		by = append(by, b.wantingSettings(o, settings)...)
		if p := buildDeps[o.ID]; p != "" {
			by = append(by, Keeper{Import: p})
		}
		if len(by) > 0 {
			tips = append(tips, Tip{o.ID, by})
		}
	}
	return tips
}
