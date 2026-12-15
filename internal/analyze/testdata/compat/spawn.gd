extends Node3D

# The viewport this node renders to, if any. Naming Viewport as a type
# instantiates nothing.
var target: Viewport


# Spawns a marker by its Godot 3 name, which the runtime still resolves.
func spawn() -> Object:
	return ClassDB.instantiate("Position2D")
