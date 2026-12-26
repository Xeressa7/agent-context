#!/usr/bin/env python3
"""Yayın derlemesi: her platform için damgalı binary + manifest.json üretir.

Kullanım (repo kökünden): python scripts/release.py [--out dist]

CI (.github/workflows/build.yml) çağırır; yayınlama işi orada. Manifesti ve
dosya adlarını okuyan taraf go/internal/update/manifest.go'dur.
"""
import argparse
import hashlib
import json
import os
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
TARGETS = [("windows", "amd64"), ("linux", "amd64"), ("linux", "arm64"), ("darwin", "arm64")]
PACKAGE = "github.com/Xeressa7/agent-context/go"


def git(*args: str) -> str:
    env = {**os.environ, "TZ": "UTC"}
    return subprocess.run(["git", *args], cwd=ROOT, env=env, check=True,
                          capture_output=True, text=True).stdout.strip()


def main() -> int:
    parser = argparse.ArgumentParser(description="ctx yayın derlemesi")
    parser.add_argument("--out", default="dist", help="çıktı dizini")
    out = Path(parser.parse_args().out).resolve()
    out.mkdir(parents=True, exist_ok=True)

    # A shallow clone would count too few commits and break the ordering.
    if git("rev-parse", "--is-shallow-repository") == "true":
        raise SystemExit("HATA: sığ klon; build numarası için tam geçmiş gerekir")
    build = int(git("rev-list", "--count", "HEAD"))
    commit = git("rev-parse", "HEAD")
    time = git("show", "-s", "--date=format-local:%Y-%m-%dT%H:%M:%SZ", "--format=%cd", "HEAD")

    stamp = f"{PACKAGE}/internal/update.stamp"
    ldflags = f"-s -w -X {stamp}Build={build} -X {stamp}Commit={commit} -X {stamp}Time={time}"
    files = {}
    for goos, goarch in TARGETS:
        name = f"ctx-{build}-{goos}-{goarch}" + (".exe" if goos == "windows" else "")
        subprocess.run(["go", "build", "-trimpath", "-ldflags", ldflags, "-o", str(out / name),
                        "./go/cmd/ctx"], cwd=ROOT, check=True,
                       env={**os.environ, "GOOS": goos, "GOARCH": goarch, "CGO_ENABLED": "0"})
        data = (out / name).read_bytes()
        files[f"{goos}-{goarch}"] = {
            "name": name, "sha256": hashlib.sha256(data).hexdigest(), "size": len(data)}
    manifest = {"build": build, "commit": commit, "time": time, "files": files}
    (out / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    print(f"build {build} ({commit[:7]}): {len(files)} dosya, {out}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
