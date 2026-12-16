#!/usr/bin/env bash
# Keep the inspected image and its provenance together in one CI artifact.
set -euo pipefail

image=${1:?expected the inspected image path}
dest=${2:?expected a new artifact directory}
ref=${GITHUB_REF_NAME:?missing workflow reference}
base="logfalcon-${ref//\//-}-arm6"
[[ "$base" =~ ^[a-zA-Z0-9._+-]+$ ]] || { echo 'Invalid artifact name' >&2; exit 1; }
[[ "$image" = *.img.xz && -f "$image" ]] || exit 1
source_dir=$(dirname "$image")
info="${image%.img.xz}.info"
(
    cd "$source_dir"
    grep -Fxq "Application commit: ${GITHUB_SHA:?missing workflow commit}" build-info.txt
    if [[ ${GITHUB_REF:-} == refs/tags/v* ]]; then
        grep -Fxq "Version: $ref" build-info.txt
        grep -Fxq 'Working tree: clean' build-info.txt
    fi
    # Check that the original record covers all four inputs, including the
    # exact image requested by this run, before generating renamed checksums.
    sha256sum "${image##*/}" "${info##*/}" build-info.txt source-files.sha256 | cmp - checksums.txt
)
mkdir "$dest"
cp "$image" "$dest/$base.img.xz"
cp "$info" "$dest/logfalcon-image.info"
cp "$source_dir/build-info.txt" "$dest/logfalcon-image-build.txt"
cp "$source_dir/source-files.sha256" "$dest/logfalcon-image-source.sha256"
cd "$dest"
sha256sum "$base.img.xz" logfalcon-image.info logfalcon-image-build.txt logfalcon-image-source.sha256 > logfalcon-image-checksums.txt
sha256sum --check --strict logfalcon-image-checksums.txt
