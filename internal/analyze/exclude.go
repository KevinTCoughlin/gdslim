package analyze

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Excludes are the files an export leaves out, in the editor's own syntax:
// the patterns of an export preset's exclude_filter. Match tests a path the
// way the 4.8 editor does when it exports
// (EditorExportPlatform::_edit_files_with_filter).
type Excludes []string

// SplitFilter splits an export filter, such as an export preset's
// exclude_filter, into its patterns as the editor does: at each comma, with
// the white space (and control characters) around each pattern removed and
// empty patterns dropped. It never fails: the editor takes any text.
func SplitFilter(filter string) Excludes {
	var out Excludes
	for p := range strings.SplitSeq(filter, ",") {
		if p = stripEdges(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ParseExcludes reads -exclude flag values, each an export filter such as
// "tests/*, addons/gut/*". It refuses a pattern that is plainly a regular
// expression, such as 'tests/.*' (the syntax -exclude once took): as a
// filter it would match only hidden files, which the editor never exports,
// so it would silently leave out nothing.
func ParseExcludes(filters ...string) (Excludes, error) {
	var out Excludes
	for _, f := range filters {
		for _, p := range SplitFilter(f) {
			if strings.ContainsRune(p, 0) {
				// Neither a command line nor a Godot config string can
				// carry one: the editor would read no preset at all.
				return nil, fmt.Errorf("%q has a NUL character", p)
			}
			if !utf8.ValidString(p) {
				// The editor would read U+FFFD where the analysis reads
				// the bytes: they would leave out different files.
				return nil, fmt.Errorf("%q is not UTF-8", p)
			}
			if strings.HasPrefix(p, "^") || strings.HasPrefix(p, ".*") || strings.Contains(p, "/.*") {
				return nil, fmt.Errorf("%q looks like a regular expression: patterns are the editor's export filter globs, where * matches any text, slashes included ('tests/*', '*.md'), not 'tests/.*'", p)
			}
			out = append(out, p)
		}
	}
	return out, nil
}

// Filter returns the patterns as one export filter, for export_presets.cfg.
func (e Excludes) Filter() string { return strings.Join(e, ", ") }

// Match reports whether the export leaves out the file at p, a
// slash-separated path from the project root such as "tests/a.gd": whether
// some pattern matches "res://"+p or p, as String::matchn does (* matches
// any text, slashes included; ? matches one character but a '.'; letters
// match in either case).
func (e Excludes) Match(p string) bool {
	for _, pattern := range e {
		if matchn(pattern, "res://"+p) || matchn(pattern, p) {
			return true
		}
	}
	return false
}

func isExcluded(p string, excluded Excludes) bool { return excluded.Match(p) }

// matchn is Godot's String::matchn: a wildcard match of all of s, ignoring
// case. Godot's recursive _wildcard_match takes exponential time on some
// patterns; this is the usual linear backtracking over the last '*', which
// gives the same answer since '*' and '?' are its only wildcards.
func matchn(pattern, s string) bool {
	if pattern == "" || s == "" {
		return false
	}
	p, t := []rune(pattern), []rune(s)
	pi, ti := 0, 0
	star, from := -1, 0
	for ti < len(t) {
		switch {
		case pi < len(p) && p[pi] == '*':
			star, from = pi, ti
			pi++
		case pi < len(p) && (p[pi] == '?' && t[ti] != '.' || p[pi] != '?' && sameLetter(p[pi], t[ti])):
			pi++
			ti++
		case star >= 0:
			// Let the last '*' take one more character and try again.
			from++
			pi, ti = star+1, from
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}

// sameLetter compares as Godot's _find_upper does: by upper case.
func sameLetter(a, b rune) bool {
	return a == b || unicode.ToUpper(a) == unicode.ToUpper(b)
}

// stripEdges is String::strip_edges: it removes characters up to ' '
// (control characters and space) from both ends.
func stripEdges(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return r <= ' ' })
}
