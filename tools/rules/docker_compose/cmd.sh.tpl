#! /usr/bin/env bash

set -euo pipefail

docker_binary=$(command -v docker) || {
    echo "Docker binary not found"
    exit 1
}

# Load pre-built images into Docker (comma-separated list of tarball paths)
IFS=',' read -ra IMAGE_FILES <<< "%{image_files}"
for img in "${IMAGE_FILES[@]}"; do
    if [ -n "$img" ]; then
        "$docker_binary" load --input "$img"
    fi
done

export BUILD_WORKSPACE_DIRECTORY="${BUILD_WORKSPACE_DIRECTORY:-$(pwd)}"
RUNFILES="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)/$(basename "${BASH_SOURCE[0]}").runfiles"
COMPOSE_BINARY_SHORT="%{compose_binary}"
case "$COMPOSE_BINARY_SHORT" in
  ../*) COMPOSE_BINARY="$RUNFILES/${COMPOSE_BINARY_SHORT#../}" ;;
  *)    COMPOSE_BINARY="$RUNFILES/_main/$COMPOSE_BINARY_SHORT" ;;
esac

"$COMPOSE_BINARY" %{compose_args} %{command}