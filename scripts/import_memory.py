#!/usr/bin/env python3
"""Move one project's memory repository into the shared memory.

    python import_memory.py <source .memory> --shared ~/.memory --project-dir <project>

Every commit is kept with its author, dates and message; only the paths move
under projects/<id>/. Raw session digests (sessions/.pending/) are left out of
every commit; the rest is verified commit by commit against the source, which
is never written to. The whole history is scanned for secrets and personal data
first, and each finding has to be accepted by name. Nothing is pushed.
"""
from __future__ import annotations

import argparse
import contextlib
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from collections import Counter
from pathlib import Path
from urllib.parse import urlsplit

APPROVED = "refs/ctx/approved/"  # scanned here, so the sync gate does not judge it again


class ImportFailed(Exception):
    pass


def git(repo: Path, *args: str, stdin: bytes | None = None, env: dict | None = None, check: bool = True) -> bytes:
    full = {k: v for k, v in os.environ.items()
            if k not in ("GIT_DIR", "GIT_INDEX_FILE", "GIT_WORK_TREE", "GIT_PREFIX")}
    # Optional locks off: even `git status` would otherwise refresh the source's index.
    # Line endings as stored, except when asking the source about its own state.
    raw = [] if args[0] == "status" else ["-c", "core.autocrlf=false"]
    full.update(GIT_OPTIONAL_LOCKS="0", GIT_TERMINAL_PROMPT="0", LC_ALL="C", **(env or {}))
    done = subprocess.run(["git", "-C", str(repo), "-c", "core.quotepath=off", "-c", "gc.auto=0",
                           *raw, *args], input=stdin or b"", stdout=subprocess.PIPE,
                          stderr=subprocess.PIPE, env=full)
    if check and done.returncode:
        raise ImportFailed(f"git {args[0]}: {done.stderr.decode('utf-8', 'replace').strip()}")
    return done.stdout if done.returncode == 0 else b""


def line(repo: Path, *args: str) -> str:
    return git(repo, *args, check=False).decode("utf-8", "replace").strip()


# ---------------------------------------------------------------- identity

def normalize_remote(raw: str) -> str:
    """Same rule as the tool: host/owner/repo, no credentials; '' for a local path."""
    raw = raw.strip()
    if "://" in raw:
        parts = urlsplit(raw)
        if parts.scheme.lower() not in ("http", "https", "ssh", "git", "git+ssh", "ssh+git"):
            return ""
        host, path = parts.hostname or "", parts.path
    else:
        m = re.match(r"^(?:[^@/\\\s]+@)?([^:/\\\s]{2,}):(.+)$", raw)
        if not m:
            return ""
        host, path = m.groups()
    host = host.lower()
    path = path.lower().strip("/").removesuffix(".git")
    if not re.fullmatch(r"[a-z0-9.\-]+", host) or not re.fullmatch(r"[a-z0-9._~+\-]+(/[a-z0-9._~+\-]+)+", path):
        return ""
    return f"{host}/{path}"


def project_origin(project: Path) -> list[str]:
    """Only `origin` says whose project this is; parts are named with --remote."""
    r = normalize_remote(line(project, "config", "--get", "remote.origin.url"))
    host = r.split("/")[0]
    # An address names one machine, not a repository every computer knows.
    return [r] if r and "." in host and not re.fullmatch(r"[\d.]+", host) else []


# ---------------------------------------------------------------- secrets

def find_ctx(given: str | None) -> str:
    data = Path(os.environ.get("XDG_DATA_HOME") or Path.home() / ".local/share")
    live = data / "agent-memory/bin" / ("ctx.exe" if os.name == "nt" else "ctx")
    found = given or (str(live) if live.is_file() else shutil.which("ctx"))
    if not found:
        raise ImportFailed("the ctx binary is needed to scan the history; pass --ctx")
    return found


def scan(ctx: str, source: Path) -> list[dict]:
    """Every value in every revision that the sync gate would refuse."""
    done = subprocess.run([ctx, "scan-history", "--memory", str(source)], stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if done.returncode:
        raise ImportFailed("scan failed: " + (done.stdout + done.stderr).decode("utf-8", "replace").strip()[-300:])
    return [json.loads(row) for row in done.stdout.decode("utf-8").splitlines()]


# ---------------------------------------------------------------- rewriting

def prefix_path(path: bytes, prefix: bytes) -> bytes:
    """Paths with special bytes arrive C-quoted; the prefix goes inside the quotes."""
    if path.startswith(b'"'):
        return b'"' + prefix + path[1:]
    return prefix + path


# Raw session transcripts. Some memories committed them before the ignore rule
# existed; they are left out of every commit.
RAW_DIGESTS = b"sessions/.pending/"


def is_raw(path: bytes) -> bool:
    return path.removeprefix(b'"').startswith(RAW_DIGESTS)


def rewrite(stream, out, ref: bytes, prefix: bytes) -> None:
    """Copy a fast-export stream, moving every path under prefix."""
    while True:
        row = stream.readline()
        if not row:
            return
        cmd, _, rest = row.rstrip(b"\n").partition(b" ")
        if cmd == b"data":
            out.write(row)
            left = int(rest)
            while left:
                chunk = stream.read(min(left, 1 << 20))
                if not chunk:
                    raise ImportFailed("fast-export: truncated stream")
                out.write(chunk)
                left -= len(chunk)
        elif cmd in (b"commit", b"reset"):
            out.write(cmd + b" " + ref + b"\n")
        elif cmd == b"M":
            mode, oid, path = rest.split(b" ", 2)
            if is_raw(path):
                continue
            out.write(b"M " + mode + b" " + oid + b" " + prefix_path(path, prefix) + b"\n")
        elif cmd == b"D" and is_raw(rest):
            continue
        elif cmd == b"D":
            out.write(b"D " + prefix_path(rest, prefix) + b"\n")
        elif cmd in (b"mark", b"author", b"committer", b"encoding", b"from", b"merge", b"feature", b"done", b""):
            out.write(row)
        elif cmd == b"original-oid":
            continue
        else:
            raise ImportFailed(f"fast-export: unexpected command {cmd!r}")


def transplant(shared: Path, source_ref: str, target_ref: str, prefix: str, tmp: Path) -> dict[str, str]:
    """Replay the history under prefix; returns old commit -> new commit."""
    old_marks, new_marks = tmp / "old.marks", tmp / "new.marks"
    base = ["git", "-C", str(shared), "-c", "core.quotepath=off"]
    with (tmp / "log").open("wb") as log:
        exporter = subprocess.Popen([*base, "fast-export", "--no-data", "--reencode=no",
                                     f"--export-marks={old_marks}", source_ref], stdout=subprocess.PIPE, stderr=log)
        importer = subprocess.Popen([*base, "fast-import", "--quiet", "--date-format=raw-permissive",
                                     f"--export-marks={new_marks}"], stdin=subprocess.PIPE, stderr=log)
        try:
            rewrite(exporter.stdout, importer.stdin, target_ref.encode(), prefix.encode())
        finally:
            importer.stdin.close()
            exporter.stdout.close()
            codes = importer.wait(), exporter.wait()
    if any(codes):
        raise ImportFailed("history could not be replayed: " + (tmp / "log").read_text("utf-8", "replace")[-500:])

    def marks(p: Path) -> dict[str, str]:
        return dict(row.split() for row in p.read_text().splitlines())
    old, new = marks(old_marks), marks(new_marks)
    return {old[m]: new[m] for m in old if m in new}


# ---------------------------------------------------------------- verification

def read_commits(repo: Path, oids: list[str]) -> dict[str, dict]:
    raw = git(repo, "cat-file", "--batch", stdin="".join(o + "\n" for o in oids).encode())
    out, pos = {}, 0
    for oid in oids:
        end = raw.index(b"\n", pos)
        size = int(raw[pos:end].split()[2])
        body = raw[end + 1:end + 1 + size]
        pos = end + 1 + size + 1
        head, _, message = body.partition(b"\n\n")
        c = {"message": message, "parents": [], "author": b"", "committer": b"", "encoding": b""}
        for row in head.split(b"\n"):
            key, _, value = row.partition(b" ")
            if key == b"parent":
                c["parents"].append(value.decode())
            elif key.decode("latin-1") in ("tree", "author", "committer", "encoding"):
                c[key.decode()] = value
        out[oid] = c
    return out


class Stripper:
    """Ids of trees as they would be without the raw digests, computed from the
    tree objects themselves. Everything else must stay exactly as it was."""

    def __init__(self, repo: Path):
        self.repo, self.cache = repo, {}

    def entries(self, oids: list[str]) -> dict[str, list[tuple[bytes, bytes, bytes]]]:
        raw = git(self.repo, "cat-file", "--batch", stdin="".join(o + "\n" for o in oids).encode()) if oids else b""
        out, pos = {}, 0
        for oid in oids:
            end = raw.index(b"\n", pos)
            size = int(raw[pos:end].split()[2])
            body, at, rows = raw[end + 1:end + 1 + size], 0, []
            pos = end + 1 + size + 1
            while at < size:
                space, nul = body.index(b" ", at), body.index(b"\0", at)
                stop = nul + 1 + len(oid) // 2
                rows.append((body[at:space], body[space + 1:nul], body[nul + 1:stop]))
                at = stop
            out[oid] = rows
        return out

    @staticmethod
    def tree_id(rows: list[tuple[bytes, bytes, bytes]], like: str) -> str:
        body = b"".join(mode + b" " + name + b"\0" + oid for mode, name, oid in rows)
        algo = hashlib.sha256 if len(like) == 64 else hashlib.sha1
        return algo(b"tree %d\0" % len(body) + body).hexdigest()

    def strip(self, trees: list[str]) -> dict[str, str]:
        roots = self.entries(sorted(set(trees)))
        sessions = {oid.hex() for rows in roots.values() for mode, name, oid in rows
                    if name == b"sessions" and mode == b"40000"}
        for oid, rows in self.entries(sorted(sessions)).items():
            kept = [r for r in rows if r[1] != b".pending"]
            self.cache[oid] = self.tree_id(kept, oid) if kept else ""
        out = {}
        for root, rows in roots.items():
            new = []
            for mode, name, oid in rows:
                if name == b"sessions" and mode == b"40000":
                    if not self.cache[oid.hex()]:
                        continue  # git keeps no empty folders
                    oid = bytes.fromhex(self.cache[oid.hex()])
                new.append((mode, name, oid))
            out[root] = self.tree_id(new, root)
        return out


def verify_history(shared: Path, source: str, mapping: dict[str, str], new_tip: str, prefix: str) -> int:
    """Every commit must have its twin: same people, dates, message, parents and files."""
    old = line(shared, "rev-list", source).split()
    new = line(shared, "rev-list", new_tip).split()
    if len(old) != len(new) or set(old) != set(mapping) or {mapping[o] for o in old} != set(new):
        raise ImportFailed(f"commit count differs: {len(old)} -> {len(new)}")
    a, b = read_commits(shared, old), read_commits(shared, new)
    asked = "".join(f"{mapping[o]}:{prefix.rstrip('/')}\n" for o in old).encode()
    trees = git(shared, "cat-file", "--batch-check=%(objectname)", stdin=asked).decode().splitlines()
    empty = line(shared, "hash-object", "-t", "tree", "--stdin")
    stripped = Stripper(shared).strip([a[o]["tree"].decode() for o in old])
    for o, tree in zip(old, trees):
        x, y = a[o], b[mapping[o]]
        want = stripped[x["tree"].decode()]
        if tree != want and not (want == empty and tree.endswith("missing")):
            raise ImportFailed(f"files differ in commit {o[:10]}")
        for key in ("author", "committer", "encoding", "message"):
            if x[key] != y[key]:
                raise ImportFailed(f"{key} differs in commit {o[:10]}")
        if [mapping[p] for p in x["parents"]] != y["parents"]:
            raise ImportFailed(f"parents differ in commit {o[:10]}")
    return len(old)


# ---------------------------------------------------------------- the shared side

@contextlib.contextmanager
def sync_lock(shared: Path):
    """The background sync's own lock, so it does not run in the middle."""
    work = shared / ".git" / "ctx-sync"
    work.mkdir(parents=True, exist_ok=True)
    deadline = time.monotonic() + 60
    while True:
        try:
            handle = open(work / "lock", "a+b")  # Windows: an open file excludes the other side
            try:
                if os.name != "nt":
                    import fcntl
                    fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
                break
            except OSError:
                handle.close()
                raise
        except OSError:
            if time.monotonic() > deadline:
                raise ImportFailed("a sync is running and does not end")
            time.sleep(0.1)
    try:
        yield
    finally:
        handle.close()


def attach(shared: Path, tip: str, pid: str, prefix: str, identity: str, count: int, source_tree: str, tmp: Path) -> str:
    """Merge the replayed history and put its files on disk. No existing file is touched."""
    head = line(shared, "rev-parse", "-q", "--verify", "HEAD")
    branch = line(shared, "symbolic-ref", "-q", "HEAD")
    if not branch:
        raise ImportFailed("the shared memory is not on a branch")
    index = {"GIT_INDEX_FILE": str(tmp / "index")}
    git(shared, "read-tree", *([head] if head else ["--empty"]), env=index)
    git(shared, "read-tree", f"--prefix={prefix}", f"{tip}:{prefix.rstrip('/')}", env=index)
    tree = git(shared, "write-tree", env=index).decode().strip()
    parents = [x for p in (head, tip) if p for x in ("-p", p)]
    merge = git(shared, "commit-tree", tree, *parents, "-m", f"import: {pid} ({count} commits)").decode().strip()
    if line(shared, "rev-parse", f"{merge}:{prefix.rstrip('/')}") != source_tree:
        raise ImportFailed("the merged folder is not identical to the source")

    blob = git(shared, "hash-object", "-w", "--no-filters", "--stdin", stdin=identity.encode()).decode().strip()
    entry = f"100644 {blob}\t{prefix}project.yaml\n".encode()
    git(shared, "update-index", "--index-info", stdin=entry, env=index)
    tree = git(shared, "write-tree", env=index).decode().strip()
    final = git(shared, "commit-tree", tree, "-p", merge, "-m", f"import: {pid} identity").decode().strip()

    # Files, then index, then branch: the branch never runs ahead of the files.
    part = {"GIT_INDEX_FILE": str(tmp / "part")}
    sub = f"{final}:{prefix.rstrip('/')}"
    git(shared, "read-tree", "--empty", env=part)
    git(shared, "read-tree", f"--prefix={prefix}", sub, env=part)
    git(shared, "checkout-index", "-a", env=part)
    git(shared, "read-tree", f"--prefix={prefix}", sub)
    git(shared, "update-ref", "-m", f"import {pid}", branch, final, head or "0" * len(final))
    git(shared, "update-index", "-q", "--refresh", check=False)
    return final


def verify_files(shared: Path, prefix: str) -> int:
    """The files on disk must be the committed bytes."""
    rows = [r for r in git(shared, "ls-tree", "-r", "-z", "HEAD", "--", prefix).split(b"\0") if r]
    oids = [r.split(b"\t")[0].split()[2].decode() for r in rows]
    blobs = git(shared, "cat-file", "--batch", stdin="".join(o + "\n" for o in oids).encode())
    pos = 0
    for row, oid in zip(rows, oids):
        end = blobs.index(b"\n", pos)
        size = int(blobs[pos:end].split()[2])
        data = blobs[end + 1:end + 1 + size]
        pos = end + 1 + size + 1
        path = shared / os.fsdecode(row.split(b"\t", 1)[1])
        if not path.is_symlink() and path.read_bytes() != data:
            raise ImportFailed(f"file on disk differs: {path.relative_to(shared)}")
    return len(rows)


def run(args) -> dict:
    source, shared = Path(args.source).expanduser().resolve(), Path(args.shared).expanduser().resolve()
    started = time.monotonic()
    if not (source / ".git").exists():
        raise ImportFailed(f"not a repository of its own: {source}")
    if not (shared / ".git").is_dir():
        raise ImportFailed(f"not a repository: {shared}")
    dirty = git(source, "status", "--porcelain", "--untracked-files=all").decode("utf-8", "replace").splitlines()
    dirty = [d for d in dirty if "sessions/.pending/" not in d]  # raw digests stay on their machine
    if dirty and not args.allow_dirty:
        raise ImportFailed(f"{len(dirty)} uncommitted change(s) in the source; commit them, or pass "
                           "--allow-dirty to leave them out")
    head = line(source, "rev-parse", "HEAD")
    if not head:
        raise ImportFailed("the source has no commits")
    project = Path(args.project_dir).expanduser() if args.project_dir else source.parent
    remotes = project_origin(project) + [normalize_remote(r) for r in args.remote]
    if not all(remotes):
        raise ImportFailed("a remote could not be understood")
    pid = args.id or re.sub(r"[^a-z0-9_]+", "-", (remotes[0].split("/")[-1] if remotes else project.resolve().name).lower()).strip("-")
    if not re.fullmatch(r"[a-z0-9_][a-z0-9_-]*", pid):
        raise ImportFailed(f"bad id: {pid!r}")
    prefix = f"projects/{pid}/"
    identity = f"name: {args.name or pid}\nremotes: [{', '.join(sorted(remotes))}]\n"
    elsewhere = int(line(source, "rev-list", "--count", "--branches", "--not", head) or 0)
    result = {"id": pid, "commits": int(line(source, "rev-list", "--count", head)), "left_out_dirty": len(dirty),
              "commits_on_other_branches": elsewhere, "remotes": remotes,
              "left_out_raw_digests": len(line(source, "ls-tree", "-r", "--name-only", "HEAD", "--", "sessions/.pending").splitlines())}
    left = []
    behind = line(source, "rev-list", "--count", "HEAD..@{upstream}")
    if behind not in ("", "0"):
        left.append(f"{behind} commit(s) of its upstream are not in this copy; pull first")
    left += [f"stash: {s}" for s in line(source, "stash", "list").splitlines()]
    left += [f"branch: {b}" for b in line(source, "branch", "--no-merged", "HEAD", "--format=%(refname:short)").splitlines()]
    left += [f"ignored file: {f}" for f in line(source, "ls-files", "--others", "--ignored", "--exclude-standard").splitlines()
             if "sessions/.pending/" not in f]
    result["not_carried"] = left
    for item in left:
        print(f"UYARI: {item}", file=sys.stderr)
    findings = scan(find_ctx(args.ctx), source)
    accepted = set(args.accept)
    if args.accept_file:
        accepted |= {r.strip() for r in Path(args.accept_file).read_text("utf-8").splitlines() if r.strip()}
    open_ones = [f for f in findings if f["ref"] not in accepted]
    result["findings"] = dict(Counter(f["kind"] for f in findings))
    result["accepted_findings"] = len(findings) - len(open_ones)
    if args.dry_run:
        result["open_findings"] = [f["ref"] for f in open_ones]
        return result
    if open_ones:
        raise ImportFailed(f"{len(open_ones)} value(s) in the history look secret or personal; publishing them cannot be "
                           "undone. Review each and pass it with --accept (or --accept-file):\n" + "\n".join(
                               f"  {f['ref']}   ({f['revisions']} revision(s), "
                               f"{'also today' if f['in_head'] else 'only in the past'})" for f in open_ones))
    with sync_lock(shared), tempfile.TemporaryDirectory(prefix="import-memory-") as tmpname:
        tmp = Path(tmpname)
        if (shared / ".git" / "MERGE_HEAD").exists():
            raise ImportFailed("the shared memory has an unfinished merge")
        if (shared / prefix).exists() or line(shared, "rev-parse", "-q", "--verify", f"HEAD:{prefix.rstrip('/')}"):
            raise ImportFailed(f"{prefix} already exists in the shared memory")
        fetched, target = f"refs/ctx/import/{pid}", APPROVED + pid
        git(shared, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", str(source), f"+HEAD:{fetched}")
        try:
            if line(shared, "rev-parse", fetched) != head:
                raise ImportFailed("the source changed while it was read")
            git(shared, "update-ref", "-d", target, check=False)
            mapping = transplant(shared, fetched, target, prefix, tmp)
            tip = line(shared, "rev-parse", target)
            result["verified_commits"] = verify_history(shared, fetched, mapping, tip, prefix)
            result["replay_seconds"] = round(time.monotonic() - started, 1)
            whole = line(source, "rev-parse", "HEAD^{tree}")
            source_tree = Stripper(shared).strip([whole])[whole]
            result["head"] = attach(shared, tip, pid, prefix, identity, len(mapping), source_tree, tmp)
        except ImportFailed:
            git(shared, "update-ref", "-d", target, check=False)
            raise
        finally:
            git(shared, "update-ref", "-d", fetched, check=False)
        result["files"] = verify_files(shared, prefix) - 1  # project.yaml is ours
    if line(source, "rev-parse", "HEAD") != head:
        raise ImportFailed("the source got new commits meanwhile; they are not included")
    result["seconds"] = round(time.monotonic() - started, 1)
    return result


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("source", help="the memory repository to import")
    ap.add_argument("--shared", default="~/.memory", help="the shared memory (default ~/.memory)")
    ap.add_argument("--project-dir", help="the project checkout, for its origin (default: the source's parent)")
    ap.add_argument("--remote", action="append", default=[], help="another repository that is part of the project (repeatable)")
    ap.add_argument("--accept", action="append", default=[], metavar="REF", help="import although this finding exists (repeatable)")
    ap.add_argument("--accept-file", help="file with one accepted finding per line")
    ap.add_argument("--ctx", help="the ctx binary that scans the history")
    ap.add_argument("--id", help="folder name (default: the repository name)")
    ap.add_argument("--name", help="display name (default: the id)")
    ap.add_argument("--allow-dirty", action="store_true", help="import HEAD although uncommitted changes exist")
    ap.add_argument("--dry-run", action="store_true", help="only show what would be imported")
    args = ap.parse_args(argv)
    try:
        for key, value in run(args).items():
            print(f"{key}: {value}")
    except ImportFailed as exc:
        print(f"HATA: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
