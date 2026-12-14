package analyze

import (
	"maps"
	"strings"
	"testing"
)

// Each case's answer is what Godot 4.8's ConfigFile reads from the same text.
func TestConfigValues(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		want       map[string]string
	}{
		{"empty", "", map[string]string{}},
		{"before any section", "config_version=5\n", map[string]string{"config_version": "5"}},
		{"section prefix", "[rendering]\nrenderer/rendering_method=\"gl_compatibility\"\n",
			map[string]string{"rendering/renderer/rendering_method": `"gl_compatibility"`}},
		{"a # line is not a comment: it starts the next key", "; Engine configuration file.\n\n[a]\n# a note\nb=true ; trailing\n",
			map[string]string{"a/#anoteb": "true"}},
		{"a line without = too", "[a]\njunk\nb=1\n", map[string]string{"a/junkb": "1"}},
		{"text after a value starts the next key", "[a]\nb=1 junk\nc=2\n", map[string]string{"a/b": "1", "a/junkc": "2"}},
		{"value over several lines", "[input]\nui_accept={\n\"deadzone\": 0.5,\n\"events\": [Object(InputEventKey,\n\"keycode\": 1\n)]\n}\n[a]\nb=1\n",
			map[string]string{"input/ui_accept": "{\n\"deadzone\": 0.5,\n\"events\": [Object(InputEventKey,\n\"keycode\": 1\n)]\n}", "a/b": "1"}},
		{"value on a later line", "[a]\nb=\n  ; c\n  true\n", map[string]string{"a/b": "true"}},
		{"brackets and = inside strings", "[a]\nb=\"x = ( [\"\nc=\"q\\\"]\"\nd=&\"mobile\"\n",
			map[string]string{"a/b": `"x = ( ["`, "a/c": `"q\"]"`, "a/d": `&"mobile"`}},
		{"quoted key", "[a]\n\"my key\"=1\n", map[string]string{"a/my key": "1"}},
		{"typed array", "[a]\nb=Array[int]([1, 2])\n", map[string]string{"a/b": "Array[int]([1, 2])"}},
		{"later assignment wins, null erases", "[a]\nb=1\nb=2\nc=1\nc=null\n", map[string]string{"a/b": "2"}},
		{"CRLF", "[a]\r\nb=true\r\n", map[string]string{"a/b": "true"}},
		{"stops at an unterminated string", "[a]\nb=1\nc=\"x\nd=1\n", map[string]string{"a/b": "1"}},
		{"stops at an unknown bare word", "[a]\nb=1\nc=hello\nd=2\n", map[string]string{"a/b": "1"}},
	} {
		if got := ConfigValues([]byte(tc.text)); !maps.Equal(got, tc.want) {
			t.Errorf("%s: ConfigValues = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSettingValue(t *testing.T) {
	for _, tc := range []struct {
		text string
		want any
	}{
		{"true", true},
		{"false", false},
		{`"mobile"`, "mobile"},
		{`&"mobile"`, "mobile"},
		{`"a\"b\\c\t"`, "a\"b\\c\t"},
		{`@"mobile"`, "mobile"},
		{`&&"mobile"`, rawValue(`&&"mobile"`)},
		{`"a" "b"`, rawValue(`"a" "b"`)},
		{`"Jolt Physics"`, "Jolt Physics"},
		{"1", rawValue("1")},
		{`"unterminated`, rawValue(`"unterminated`)},
	} {
		if got := settingValue(tc.text); got != tc.want {
			t.Errorf("settingValue(%q) = %#v, want %#v", tc.text, got, tc.want)
		}
	}
}

func FuzzConfigValues(f *testing.F) {
	f.Add([]byte("config_version=5\n[application]\nconfig/name=\"Magic Square\"\n"))
	f.Add([]byte("[input]\nui_accept={\n\"events\": [Object(InputEventKey,\n\"x\": 1\n)]\n}\n"))
	f.Add([]byte("[remap]\nimporter=\"font_data_dynamic\"\n[params]\nmultichannel_signed_distance_field=true ; x\n"))
	f.Fuzz(func(t *testing.T, text []byte) {
		values := ConfigValues(text)
		s := decodeLossy(text)
		for name, value := range values {
			// Every value is a non-empty, trimmed piece of the input, never
			// null, and every name has a key.
			if value == "" || !strings.Contains(s, value) || value != strings.TrimSpace(value) {
				t.Fatalf("value %q of %q is not a trimmed piece of the input", value, name)
			}
			if value == "null" || name == "" {
				t.Fatalf("name %q = %q", name, value)
			}
			_ = settingValue(value)
		}
	})
}
