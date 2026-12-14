# Dumps every core class with its parent, so a build profile can be computed
# outside the editor. Run: godot --headless --script dump_classdb.gd -- out.json
extends SceneTree

func _init() -> void:
	var out_path: String = OS.get_cmdline_user_args()[0]
	var classes := {}
	for c: String in ClassDB.get_class_list():
		classes[c] = {
			"parent": String(ClassDB.get_parent_class(c)),
			"core": ClassDB.class_get_api_type(c) == ClassDB.API_CORE,
		}
	var f := FileAccess.open(out_path, FileAccess.WRITE)
	f.store_string(JSON.stringify(classes))
	f.close()
	quit()
