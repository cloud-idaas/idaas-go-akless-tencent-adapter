#!/bin/sh
set -eu
LC_ALL=C
export LC_ALL

# Emit validated release metadata for GITHUB_OUTPUT.
if [ "$#" -ne 1 ]; then
  echo 'usage: release-version.sh vMAJOR.MINOR.PATCH[-prerelease][+build]' >&2
  exit 1
fi
tag=$1
case "$tag" in
  *[!0-9A-Za-z.+-]*) echo 'invalid release tag' >&2; exit 1 ;;
esac
if ! printf '%s\n' "$tag" | grep -Eq '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?(\+([0-9A-Za-z-]+)(\.[0-9A-Za-z-]+)*)?$'; then
  echo 'release tag must be canonical SemVer prefixed with v' >&2
  exit 1
fi
case "${tag#v}" in
  0.*|1.*) ;;
  *) echo 'major versions above 1 require a versioned Go module path' >&2; exit 1 ;;
esac
case "${tag%%+*}" in
  *-*) prerelease=true ;;
  *) prerelease=false ;;
esac
printf 'version=%s\nprerelease=%s\n' "$tag" "$prerelease"
