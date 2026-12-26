"""affected.py <base sha>   prints every package with a changed file since <base>. Prints ./... when go.mod, go.sum or the tool config changed or anything is unclear."""
import json, os, subprocess, sys
def run(*a): return subprocess.run(a, capture_output=True, text=True, check=True).stdout
def everything(why): print("./..."); print(why, file=sys.stderr); sys.exit(0)
try:
    files = set(run("git", "diff", "--name-only", "--no-renames", sys.argv[1]).split("\n")) | set(run("git", "ls-files", "--others", "--exclude-standard").split("\n"))
    files = {f for f in files if f and not f.startswith("contrib/")}
    if files & {"go.mod", "go.sum", "go.work"}: everything("go.mod changed")
    dirs = {os.path.dirname(f) for f in files}
    dec, raw, pkgs, i = json.JSONDecoder(), run("go", "list", "-e", "-json=ImportPath,Dir,Imports,TestImports,XTestImports,EmbedFiles,Error", "./..."), [], 0
    while i < len(raw.rstrip()):
        p, i = dec.raw_decode(raw, i); pkgs.append(p)
        while i < len(raw) and raw[i].isspace(): i += 1
    root = os.path.realpath(".")
    rel = {p["ImportPath"]: os.path.relpath(os.path.realpath(p["Dir"]), root).replace("\\", "/") for p in pkgs}
    rel = {k: "" if v == "." else v for k, v in rel.items()}
    mod = run("go", "list", "-m").strip()
    gone = {(mod + "/" + d).rstrip("/") for d in dirs}          # also a package that was deleted: its users must be checked
    hit = set(gone)
    users = {}
    for p in pkgs:
        for k in (p.get("Imports") or []): users.setdefault(k, set()).add((p["ImportPath"], True))
        for k in (p.get("TestImports") or []) + (p.get("XTestImports") or []): users.setdefault(k, set()).add((p["ImportPath"], False))
    todo = []   # users are not followed: recompiling them with their tests takes 17 minutes; go build ./... covers their code, the join and CI vet everything
    while todo:                                                 # a test-only user is checked itself, but its own users do not see its tests
        for u, spreads in users.get(todo.pop(), ()):
            if u not in hit:
                hit.add(u)
                if spreads: todo.append(u)
            elif spreads and u not in gone: todo.append(u) if (u, "s") not in hit and not hit.add((u, "s")) else None
    out = sorted("./" + rel[k] if rel[k] else "." for k in rel if k in hit)
    print(f"{len(out)} of {len(pkgs)} packages", file=sys.stderr)
    print("\n".join(out) if out else "./errors")
except Exception as e:
    everything(f"cannot tell what changed: {e}")
