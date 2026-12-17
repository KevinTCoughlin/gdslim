package analyze

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ConfigValues reads a file in Godot's config format (project.godot, *.import)
// as Godot's VariantParser::parse_tag_assign_eof does, and returns each
// value's text by its full name: "section/key", or "key" before the first
// section. A later assignment of a name wins, and null erases it.
//
// Godot's rules, which hand-edited files trip over:
//   - a key is every character above space up to '=', across lines, so a
//     line "# note" is not a comment: it starts the next key;
//   - ';' starts a comment anywhere outside strings;
//   - a value is one token structure: a string, a bracketed group, a call
//     such as Vector2(1, 2), or a bare word such as true; text after it on
//     the line starts the next key.
//
// Reading stops where Godot's would fail, keeping what came before, as
// project settings do; it does not check what is inside brackets, so in a
// file Godot rejects it can read further than Godot. Names with non-ASCII
// characters keep their UTF-8, where Godot 4.8 reads key bytes as Latin-1.
func ConfigValues(text []byte) map[string]string {
	values, _ := ParseConfig(text)
	return values
}

// ParseConfig is ConfigValues that also says where reading stopped: a
// *ConfigError if Godot's parser would fail there, nil if it reads the whole
// file. Where Godot fails, ConfigFile.load fails as a whole: the editor
// loads no export preset at all from an export_presets.cfg it cannot parse,
// though project settings keep what came before.
func ParseConfig(text []byte) (map[string]string, error) {
	s := decodeLossy(text)
	values := map[string]string{}
	section := ""
	var key strings.Builder
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == ';':
			i = skipComment(s, i)
		case c == '[' && key.Len() == 0:
			end := tagEnd(s, i+1)
			if end < 0 {
				return values, configError(s, i, "a section tag with no ']'")
			}
			// As ConfigFile reads a tag: trimmed, with \] for ], and an
			// empty one leaves the section as it was.
			name := strings.TrimFunc(s[i+1:end-1], func(r rune) bool { return r <= ' ' })
			if name != "" {
				section = strings.ReplaceAll(name, `\]`, "]")
			}
			i = end
		case c == '"':
			k, end, ok := unquote(s, i)
			if !ok {
				return values, configError(s, i, "a key with an unterminated string")
			}
			key.Reset()
			key.WriteString(k)
			i = end
		case c == '=':
			start := skipSpace(s, i+1)
			end := valueEnd(s, start)
			if end < 0 {
				return values, configError(s, start, "a value Godot cannot read")
			}
			if name := key.String(); name != "" {
				if section != "" {
					name = section + "/" + name
				}
				if v := s[start:end]; v == "null" || v == "nil" {
					delete(values, name) // null erases a setting
				} else {
					values[name] = v
				}
			}
			key.Reset()
			i = end
		case c > ' ':
			key.WriteByte(c)
			i++
		default:
			i++
		}
	}
	return values, nil
}

// ConfigError is where ParseConfig stopped, as Godot's parser would.
type ConfigError struct {
	Line int // from 1
	Why  string
}

func (e *ConfigError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Why) }

func configError(s string, i int, why string) error {
	return &ConfigError{Line: 1 + strings.Count(s[:min(i, len(s))], "\n"), Why: why}
}

// skipComment returns the index after the comment at s[i]: past its newline.
func skipComment(s string, i int) int {
	if end := strings.IndexByte(s[i:], '\n'); end >= 0 {
		return i + end + 1
	}
	return len(s)
}

// skipSpace returns the index of the next token at or after s[i].
func skipSpace(s string, i int) int {
	for i < len(s) && s[i] != 0 && (s[i] <= ' ' || s[i] == ';') {
		if s[i] == ';' {
			i = skipComment(s, i)
		} else {
			i++
		}
	}
	return i
}

// tagEnd returns the index after the ']' that closes a section tag whose name
// starts at s[i], or -1. A backslash escapes a ']'.
func tagEnd(s string, i int) int {
	for ; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 < len(s) && s[i+1] == ']' {
				i++
			}
		case ']':
			return i + 1
		}
	}
	return -1
}

// valueEnd returns the index after the value that starts at s[i], or -1
// where Godot's parser would fail.
func valueEnd(s string, i int) int {
	if i >= len(s) {
		return -1
	}
	switch c := s[i]; {
	case c == '"', (c == '&' || c == '@') && i+1 < len(s) && s[i+1] == '"':
		if c != '"' {
			i++
		}
		if _, end, ok := unquote(s, i); ok {
			return end
		}
		return -1
	case c == '{' || c == '[':
		return groupEnd(s, i)
	case c == '#': // a color
		for i++; i < len(s) && strings.IndexByte("0123456789abcdefABCDEF", s[i]) >= 0; i++ {
		}
		return i
	case c == '-' && i+1 < len(s) && isDigit(s[i+1]), isDigit(c):
		return numberEnd(s, i+1)
	case c == '-' || c == '_' || isLetter(c):
		j := i + 1
		for j < len(s) && (s[j] == '_' || isLetter(s[j]) || isDigit(s[j])) {
			j++
		}
		switch s[i:j] {
		case "true", "false", "null", "nil", "inf", "-inf", "inf_neg", "nan":
			return j
		}
		k := skipSpace(s, j)
		if k < len(s) && s[k] == '[' { // a typed Array[...] or Dictionary[...]
			if j = groupEnd(s, k); j < 0 {
				return -1
			}
			k = skipSpace(s, j)
		}
		if k < len(s) && s[k] == '(' {
			return groupEnd(s, k)
		}
		return -1
	}
	return -1
}

// numberEnd returns the index after the number whose first digit or sign is
// at s[i-1]: digits, then an optional fraction and exponent.
func numberEnd(s string, i int) int {
	digits := func() {
		for i < len(s) && isDigit(s[i]) {
			i++
		}
	}
	digits()
	if i < len(s) && s[i] == '.' {
		i++
		digits()
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		digits()
	}
	return i
}

// groupEnd returns the index after the bracket that closes the one at s[i],
// or -1, skipping strings and comments.
func groupEnd(s string, i int) int {
	depth := 0
	for i < len(s) {
		switch s[i] {
		case '"':
			_, end, ok := unquote(s, i)
			if !ok {
				return -1
			}
			i = end
			continue
		case ';':
			i = skipComment(s, i)
			continue
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth--; depth == 0 {
				return i + 1
			}
		}
		i++
	}
	return -1
}

// unquote reads the string token at s[i], a '"', with Godot's escapes, and
// returns its value and the index after it; ok is false where Godot's parser
// would fail.
func unquote(s string, i int) (value string, end int, ok bool) {
	return unquoteAt(s, i, nil)
}

// unquoteAt is unquote that also appends, to at when it is not nil, the
// index in s of the character each byte of value comes from.
//
// Godot reads a file's bytes as Latin-1 characters, adds each escape's code
// point, and decodes the result as UTF-8 (VariantParser::get_token). So an
// escape up to \u00ff adds that byte (\u00c3\u00a9 is "é", \u00e9 alone is
// not UTF-8 and reads as U+FFFD), and any larger code point, a surrogate
// pair included, reads as a space. A surrogate escape without its pair is an
// error.
func unquoteAt(s string, i int, at *[]int) (value string, end int, ok bool) {
	var b []byte
	var from []int
	put := func(c byte, src int) {
		b = append(b, c)
		from = append(from, src)
	}
	var lead uint64 // a UTF-16 lead surrogate escape, waiting for its trail
	for i++; i < len(s); i++ {
		c := s[i]
		src := i
		switch {
		case c == 0:
			return "", len(s), false
		case c == '"':
			if lead != 0 {
				return "", len(s), false
			}
			value, from = godotUTF8(b, from)
			if at != nil {
				*at = append(*at, from...)
			}
			return value, i + 1, true
		case c == '\\' && i+1 < len(s):
			i++
			var r uint64
			n := strings.IndexByte("btnfr", s[i])
			switch {
			case n >= 0:
				r = uint64("\b\t\n\f\r"[n])
			case s[i] == 'u' || s[i] == 'U':
				digits := 4
				if s[i] == 'U' {
					digits = 6
				}
				if i+digits >= len(s) {
					return "", len(s), false
				}
				var err error
				if r, err = strconv.ParseUint(s[i+1:i+1+digits], 16, 32); err != nil {
					return "", len(s), false
				}
				i += digits
			default:
				r = uint64(s[i])
			}
			switch {
			case r&^0x3ff == 0xd800:
				if lead != 0 {
					return "", len(s), false
				}
				lead = r
				continue
			case r&^0x3ff == 0xdc00:
				if lead == 0 {
					return "", len(s), false
				}
				r, lead = (lead-0xd800)<<10+(r-0xdc00)+0x10000, 0
			case lead != 0:
				return "", len(s), false
			}
			if r > 0xff {
				r = ' '
			}
			put(byte(r), src)
		default:
			if lead != 0 {
				return "", len(s), false
			}
			put(c, src)
		}
	}
	return "", len(s), false
}

// godotUTF8 decodes b as Godot decodes a string's bytes: each byte that
// starts no valid UTF-8 sequence becomes U+FFFD. from, the source index of
// each byte, is mapped along.
func godotUTF8(b []byte, from []int) (string, []int) {
	if utf8.Valid(b) {
		return string(b), from
	}
	var out []byte
	var at []int
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && n <= 1 {
			out = utf8.AppendRune(out, utf8.RuneError)
			for range utf8.RuneLen(utf8.RuneError) {
				at = append(at, from[i])
			}
			i++
			continue
		}
		out = append(out, b[i:i+n]...)
		at = append(at, from[i:i+n]...)
		i += n
	}
	return string(out), at
}

func isDigit(c byte) bool  { return '0' <= c && c <= '9' }
func isLetter(c byte) bool { return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' }

// rawValue is a setting's text that is neither a bool nor a string: it equals
// none of the values in the build option table.
type rawValue string

// settingValue converts a value's text to what the editor compares with the
// build option table: true and false as bools, strings (also &"..."
// StringNames, which equal Strings in Godot) as strings.
func settingValue(text string) any {
	switch text {
	case "true":
		return true
	case "false":
		return false
	}
	q := strings.TrimLeft(text, "&@")
	if len(text)-len(q) <= 1 && strings.HasPrefix(q, `"`) {
		if v, end, ok := unquote(q, 0); ok && end == len(q) {
			return v
		}
	}
	return rawValue(text)
}

// ConfigString reads a value's text, as ConfigValues returns it, as a
// string: "..." or a &"..." StringName, with Godot's escapes.
func ConfigString(text string) (string, bool) {
	v, ok := settingValue(text).(string)
	return v, ok
}
