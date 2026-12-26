#!/usr/bin/env bash
# Publishes the output of scripts/release.py to the rolling prerelease.
#
# Clients may read at any moment: binaries carry the build number in their name
# and go up first, manifest.json last. The previous build's files stay for
# clients that already hold the previous manifest.
set -euo pipefail

dist=$1
tag=latest-build
field() { python3 -c 'import json, sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"; }
build=$(field build <"$dist/manifest.json")
commit=$(field commit <"$dist/manifest.json")

if ! gh release view "$tag" >/dev/null 2>&1; then
  gh release create "$tag" --prerelease --target "$commit" --title "$tag" \
    --notes "Otomatik derleme; ctx kendini buradan günceller."
fi

assets=$(gh release view "$tag" --json assets --jq '.assets[].name')
previous=0
published=
if grep -qx manifest.json <<<"$assets"; then
  manifest=$(gh release download "$tag" --pattern manifest.json --output -)
  previous=$(field build <<<"$manifest")
  published=$(field commit <<<"$manifest")
fi
if [ "$published" != "$commit" ] && [ "$previous" -ge "$build" ]; then
  if git merge-base --is-ancestor "$commit" "$published"; then
    echo "build $previous zaten yayında, eski $build atlandı"
    exit 0
  fi
  # Clients only move to a higher number, so a green run would hide this.
  echo "::error::build $build ($commit) yayındaki $previous ($published) numarasını geçmiyor; geçmiş yeniden yazılmış olabilir. İstemciler bu build'e geçmez." >&2
  exit 1
fi

gh release upload "$tag" "$dist/ctx-$build-"* --clobber
gh release upload "$tag" "$dist/manifest.json" --clobber
gh release edit "$tag" --title "$tag: build $build (${commit:0:7})"

# A rerun of the same build cannot tell which older build came before it.
if [ "$published" = "$commit" ]; then
  exit 0
fi
while IFS= read -r name; do
  case "$name" in
    "" | manifest.json | "ctx-$build-"* | "ctx-$previous-"*) ;;
    *) gh release delete-asset "$tag" "$name" --yes ;;
  esac
done <<<"$assets"
