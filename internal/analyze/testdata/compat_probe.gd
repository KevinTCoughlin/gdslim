extends SceneTree
# Prints, as JSON, the class of every object testdata/compat's main scene
# makes, and of what its script spawns. TestCompatMatchesGodot runs it.
func _init() -> void:
	var seen := {}
	var root: Node = load("res://old.tscn").instantiate()
	var stack: Array = [root]
	while not stack.is_empty():
		var o: Object = stack.pop_back()
		if o == null or seen.has(o.get_instance_id()):
			continue
		seen[o.get_instance_id()] = o.get_class()
		if o is Node:
			stack.append_array(o.get_children())
		for p in o.get_property_list():
			if p.type == TYPE_OBJECT and p.usage & PROPERTY_USAGE_STORAGE:
				stack.append(o.get(p.name))
	var spawned: Object = root.spawn()
	seen[spawned.get_instance_id()] = spawned.get_class()
	var classes := seen.values()
	classes.sort()
	print("GDSLIM_CLASSES ", JSON.stringify(classes))
	quit()
