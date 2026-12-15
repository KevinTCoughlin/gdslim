package analyze

import (
	"strconv"
	"strings"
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
				return values
			}
			if name := s[i+1 : end-1]; name != "" {
				section = name
			}
			i = end
		case c == '"':
			k, end, ok := unquote(s, i)
			if !ok {
				return values
			}
			key.Reset()
			key.WriteString(k)
			i = end
		case c == '=':
			start := skipSpace(s, i+1)
			end := valueEnd(s, start)
			if end < 0 {
				return values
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
	return values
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
func unquoteAt(s string, i int, at *[]int) (value string, end int, ok bool) {
	var b strings.Builder
	mark := func(from int) {
		if at != nil {
			for len(*at) < b.Len() {
				*at = append(*at, from)
			}
		}
	}
	for i++; i < len(s); i++ {
		c := s[i]
		from := i
		switch {
		case c == 0:
			return "", len(s), false
		case c == '"':
			return b.String(), i + 1, true
		case c == '\\' && i+1 < len(s):
			i++
			n := strings.IndexByte("btnfr", s[i])
			switch {
			case n >= 0:
				b.WriteByte("\b\t\n\f\r"[n])
			case s[i] == 'u' || s[i] == 'U':
				digits := 4
				if s[i] == 'U' {
					digits = 6
				}
				r, err := strconv.ParseUint(s[i+1:min(i+1+digits, len(s))], 16, 32)
				if err != nil || i+digits >= len(s) {
					return "", len(s), false
				}
				b.WriteRune(rune(r))
				i += digits
			default:
				b.WriteByte(s[i])
			}
		default:
			b.WriteByte(c)
		}
		mark(from)
	}
	return "", len(s), false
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
