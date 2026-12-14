"""Generate a Godot feature build profile (.gdbuild) for a project, headlessly.

Mirrors EditorBuildProfileManager::_detect_from_project (Godot 4.8):
used classes -> add hardcoded classes and their inheriters -> add each used
class's declared dependencies and ancestors -> disable every core Node or
Resource class whose parent is still enabled.

Differences from the editor: classes are found by scanning text (scene and
resource type= declarations, .import remaps, and any class-name identifier in
a GDScript file), which over-detects for scripts. Over-detecting only keeps
more of the engine; it never disables something the project names.
"""
import json, pathlib, re, sys

HARDCODED = ["Font", "InputEvent", "ShaderInclude", "StyleBox", "Window"]
TYPE_RE = re.compile(r'\btype="([A-Za-z_][A-Za-z0-9_]*)"')
IDENT_RE = re.compile(r"\b[A-Z][A-Za-z0-9_]*\b")
DEP_RE = re.compile(r'ADD_CLASS_DEPENDENCY\("([A-Za-z0-9_]+)"\)')
CLASS_DECL_RE = re.compile(r"GDCLASS\((\w+),\s*\w+\)")
BIND_RE = re.compile(r"([A-Za-z_][A-Za-z0-9_]*)::_bind_methods\(")

def class_dependencies(godot_src):
    """ADD_CLASS_DEPENDENCY calls, keyed by the class that makes them.

    The macro passes the enclosing class's get_class_static(), and the calls sit
    in Class::_bind_methods, so a call belongs to the nearest
    Class::_bind_methods( before it. A file can declare several classes
    (dialogs.cpp, tree.cpp), so the header's first class is only the fallback.
    """
    deps = {}
    for cpp in pathlib.Path(godot_src).rglob("*.cpp"):
        text = cpp.read_text(errors="ignore")
        calls = list(DEP_RE.finditer(text))
        if not calls:
            continue
        header = cpp.with_suffix(".h")
        decls = CLASS_DECL_RE.findall(header.read_text(errors="ignore") if header.exists() else text)
        for call in calls:
            owners = [b.group(1) for b in BIND_RE.finditer(text, 0, call.start())]
            cls = owners[-1] if owners else (decls[0] if decls else None)
            if cls:
                deps.setdefault(cls, set()).add(call.group(1))
    return deps

def used_classes(project, excluded, classdb):
    used = set()
    # Binary resources (imported files in .godot/imported, and importer output
    # such as .translation files next to their source) store class names as
    # plain ASCII after the RSRC magic, so any token that names a class is kept.
    for p in pathlib.Path(project).rglob("*"):
        rel = p.relative_to(project).as_posix()
        if any(re.fullmatch(x, rel) for x in excluded):
            continue
        if p.is_file() and p.open("rb").read(4) == b"RSRC":
            tokens = (m.decode() for m in re.findall(rb"[A-Z][A-Za-z0-9_]{2,}", p.read_bytes()))
            used.update(t for t in tokens if t in classdb)
    for p in pathlib.Path(project).rglob("*"):
        rel = p.relative_to(project).as_posix()
        if not p.is_file() or rel.startswith(".godot/") or any(re.fullmatch(x, rel) for x in excluded):
            continue
        # Each file's own resource type counts too, as in the editor.
        if p.suffix == ".tscn":
            used.add("PackedScene")
        if p.suffix in (".tscn", ".tres", ".import", ".godot"):
            used.update(TYPE_RE.findall(p.read_text(errors="ignore")))
        elif p.suffix == ".gd":
            used.add("GDScript")
            used.update(i for i in IDENT_RE.findall(p.read_text(errors="ignore")) if i in classdb)
    return used

def main(project, classdb_path, godot_src, out_path, *excluded):
    classdb = json.loads(pathlib.Path(classdb_path).read_text())
    children = {}
    for c, info in classdb.items():
        children.setdefault(info["parent"], []).append(c)

    def descendants(c):
        stack, out = [c], set()
        while stack:
            for k in children.get(stack.pop(), []):
                if k not in out:
                    out.add(k); stack.append(k)
        return out

    def is_a(c, base):
        while c:
            if c == base:
                return True
            c = classdb.get(c, {}).get("parent", "")
        return False

    used = used_classes(project, excluded, classdb)
    for h in HARDCODED:
        used.add(h); used.update(descendants(h))
    deps = class_dependencies(godot_src)

    keep, todo = set(), [c for c in used if c in classdb]
    while todo:  # dependencies of dependencies too: safer than the editor's single pass
        c = todo.pop()
        while c and c not in keep:
            keep.add(c)
            todo.extend(d for d in deps.get(c, ()) if d not in keep)
            c = classdb[c]["parent"]

    disabled = sorted(
        c for c, info in classdb.items()
        if info["core"] and (is_a(c, "Node") or is_a(c, "Resource"))
        and c not in keep and (not info["parent"] or info["parent"] in keep)
    )
    profile = {"type": "build_profile", "disabled_classes": disabled, "disabled_build_options": {}}
    pathlib.Path(out_path).write_text(json.dumps(profile, indent="\t"))
    print(f"used (scanned): {len(used)}  kept: {len(keep)}  disabled roots: {len(disabled)}")
    print("project classes:", " ".join(sorted(used & set(classdb) - set().union(*(descendants(h) | {h} for h in HARDCODED)))))

if __name__ == "__main__":
    main(*sys.argv[1:])
