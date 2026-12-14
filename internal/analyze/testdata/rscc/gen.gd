# Writes the compressed files rscc_test.go reads, with Godot 4.8:
#   mkdir /tmp/p && touch /tmp/p/project.godot
#   godot --headless --path /tmp/p --script gen.gd -- "$PWD"
# fastlz2.bin is not Godot's (it never writes FastLZ level 2): see fastlz2.c.
extends SceneTree


func _init() -> void:
	var out: String = OS.get_cmdline_user_args()[0]
	var lib := AnimationLibrary.new()
	var anim := Animation.new()
	var track := anim.add_track(Animation.TYPE_VALUE)
	anim.track_set_path(track, "Character:position")
	for i in 400:
		anim.track_insert_key(track, i * 0.01, Vector2(i, i * i % 97))
	lib.add_animation("walk", anim)
	# The same path both times, so the resource's ids match.
	var path := out + "/library.res"
	ResourceSaver.save(lib, path)
	var plain := FileAccess.get_file_as_bytes(path)
	ResourceSaver.save(lib, path, ResourceSaver.FLAG_COMPRESS)

	# Each mode Godot writes, as FileAccess.open_compressed does: the same
	# container with the magic GCPF. A resource (several blocks), exactly two
	# blocks (the last one empty) and a block shorter than FastLZ's 16 bytes.
	var two := PackedByteArray()
	for i in 8192:
		two.append((i * 7 + i / 64) % 251)
	var inputs := {"resource": plain, "two": two, "short": "Character".to_utf8_buffer()}
	var modes := {
		"fastlz": FileAccess.COMPRESSION_FASTLZ,
		"deflate": FileAccess.COMPRESSION_DEFLATE,
		"zstd": FileAccess.COMPRESSION_ZSTD,
		"gzip": FileAccess.COMPRESSION_GZIP,
	}
	for input in inputs:
		var data: PackedByteArray = inputs[input]
		var f := FileAccess.open(out + "/%s.plain" % input, FileAccess.WRITE)
		f.store_buffer(data)
		f.close()
		for mode in modes:
			f = FileAccess.open_compressed(out + "/%s.%s" % [input, mode], FileAccess.WRITE, modes[mode])
			f.store_buffer(data)
			f.close()
	quit()
