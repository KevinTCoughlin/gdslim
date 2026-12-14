"""Size of a Godot web export as served: raw, gzip -9 and brotli -q 11 per file."""
import gzip, json, pathlib, subprocess, sys

def brotli_size(path):
    return len(subprocess.run(["brotli", "-c", "-q", "11", str(path)], check=True, capture_output=True).stdout)

def measure(directory):
    rows = []
    for p in sorted(pathlib.Path(directory).iterdir()):
        if p.is_file() and not p.name.endswith((".gz", ".br")):
            data = p.read_bytes()
            rows.append({"file": p.name, "raw": len(data), "gzip": len(gzip.compress(data, 9)), "brotli": brotli_size(p)})
    total = {k: sum(r[k] for r in rows) for k in ("raw", "gzip", "brotli")}
    return {"files": rows, "total": total}

if __name__ == "__main__":
    out = {d: measure(d) for d in sys.argv[1:]}
    mb = lambda n: f"{n / 1e6:6.2f}"
    for d, m in out.items():
        print(f"== {d}")
        for r in m["files"]:
            if r["raw"] > 50_000:
                print(f"  {r['file']:<20} raw {mb(r['raw'])}  gzip {mb(r['gzip'])}  br {mb(r['brotli'])}")
        t = m["total"]
        print(f"  {'TOTAL':<20} raw {mb(t['raw'])}  gzip {mb(t['gzip'])}  br {mb(t['brotli'])}  (MB)")
    pathlib.Path("results/sizes.json").write_text(json.dumps(out, indent=2))
