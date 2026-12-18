package analyze

import (
	"strings"
	"testing"
)

func TestCheckProfile(t *testing.T) {
	good, err := NewBuildProfile([]string{"Node3D", "OptionButton"},
		map[string]bool{"disable_3d": true, "module_text_server_adv_enabled": false, "module_text_server_fb_enabled": true}).Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckProfile("4.8", good); err != nil {
		t.Fatalf("a profile analyze writes: %v", err)
	}
	// A class group's option, added by hand as the tips say.
	if err := CheckProfile("4.8", []byte(`{"type": "build_profile", "disabled_classes": [], "disabled_build_options": {"disable_advanced_gui": true}}`)); err != nil {
		t.Errorf("a profile with a class group's option: %v", err)
	}
	for _, c := range []struct{ name, data, want string }{
		{"not json", `{`, "build profile"},
		{"wrong type", `{"type": "feature_profile", "disabled_classes": [], "disabled_build_options": {}}`, "type"},
		{"unknown field", `{"type": "build_profile", "disabled_classes": [], "disabled_build_options": {}, "enabled_classes": []}`, "unknown field"},
		{"trailing data", `{"type": "build_profile", "disabled_classes": [], "disabled_build_options": {}} {}`, "after the profile"},
		{"unknown class", `{"type": "build_profile", "disabled_classes": ["NoSuchClass"], "disabled_build_options": {}}`, "NoSuchClass"},
		{"scons setting", `{"type": "build_profile", "disabled_classes": [], "disabled_build_options": {"custom_modules": true}}`, "custom_modules"},
		{"unknown module", `{"type": "build_profile", "disabled_classes": [], "disabled_build_options": {"module_evil_enabled": true}}`, "module_evil_enabled"},
		{"string value", `{"type": "build_profile", "disabled_classes": [], "disabled_build_options": {"disable_3d": "yes"}}`, "build profile"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := CheckProfile("4.8", []byte(c.data))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("CheckProfile = %v, want an error with %q", err, c.want)
			}
		})
	}
	if err := CheckProfile("3.0", good); err == nil {
		t.Error("CheckProfile accepted a version gdslim has no data for")
	}
}
