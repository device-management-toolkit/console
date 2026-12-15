#!/bin/bash

# Push the release images built by build.sh to the given registries.
# Usage: docker-push.sh <version> <image> [<image>...]
# Prereleases push only their version tags.
# Stable releases from main also own the :latest and :latest-headless tags.

set -euo pipefail

if [[ $# -lt 2 ]]; then
  echo "Usage: $0 <version> <image> [<image>...]" >&2
  exit 1
fi

version=$1
shift
images=("$@")

attempts=${DOCKER_PUSH_ATTEMPTS:-3}
retry_delay=${DOCKER_PUSH_RETRY_DELAY:-15}

# Retry each push so a transient registry error does not fail the release.
push() {
  local attempt=1

  until docker push "$1"; do
    if (( attempt >= attempts )); then
      echo "Failed to push $1 after $attempts attempts." >&2
      return 1
    fi

    echo "Push of $1 failed (attempt $attempt of $attempts); retrying in ${retry_delay}s." >&2
    sleep "$retry_delay"
    attempt=$((attempt + 1))
  done
}

if [[ "$version" == *-* ]]; then
  tags=("v$version" "v$version-headless")
elif [[ "${GITHUB_REF_NAME:-}" == main ]]; then
  tags=("v$version" latest "v$version-headless" latest-headless)
else
  echo "Only main may publish stable images and the latest tags." >&2
  exit 1
fi

for image in "${images[@]}"; do
  for tag in "${tags[@]}"; do
    push "$image:$tag"
  done
done
