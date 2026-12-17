#!/usr/bin/env bash
#
# verify-addon-manifests.sh - fail if the vendored KEDA HTTP add-on manifests in
# pkg/addon/manifests/ do not match the committed SHA256SUMS. Run in CI so an
# edit to the vendored bytes that bypassed update-addon-manifests.sh is caught
# at PR time (issue #1010). This is an integrity check over what is committed;
# authenticity is enforced by PR review of any SHA256SUMS change.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MANIFEST_DIR="${SCRIPT_DIR}/../pkg/addon/manifests"
SUMS="${MANIFEST_DIR}/SHA256SUMS"

if [ ! -f "$SUMS" ]; then
  echo "ERROR: ${SUMS} not found" >&2
  exit 1
fi

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

rc=0
# Each non-comment line is "<sha256>  <filename>". Collect the listed files so
# we can also detect *.yaml files present in the dir but absent from SHA256SUMS.
listed=""
while read -r expected file; do
  case "$expected" in
    ''|\#*) continue ;;
  esac
  path="${MANIFEST_DIR}/${file}"
  if [ ! -f "$path" ]; then
    echo "MISSING: ${file} listed in SHA256SUMS but not present" >&2
    rc=1
    continue
  fi
  listed="${listed} ${file}"
  actual="$(sha256_of "$path")"
  if [ "$actual" != "$expected" ]; then
    echo "MISMATCH: ${file}" >&2
    echo "  expected ${expected}" >&2
    echo "  actual   ${actual}" >&2
    rc=1
  fi
done < "$SUMS"

# Every *.yaml in the dir is compiled into the binary by the go:embed glob
# (pkg/addon/addon.go). An unlisted *.yaml would ship unverified - a way to
# smuggle in a manifest without touching SHA256SUMS. Reject any such file.
for path in "${MANIFEST_DIR}"/*.yaml; do
  [ -e "$path" ] || continue
  name="$(basename "$path")"
  case " ${listed} " in
    *" ${name} "*) ;;
    *)
      echo "UNLISTED: ${name} is embedded (*.yaml) but not in SHA256SUMS" >&2
      rc=1
      ;;
  esac
done

if [ "$rc" -ne 0 ]; then
  echo "" >&2
  echo "Vendored add-on manifests do not match SHA256SUMS." >&2
  echo "If this was an intentional bump, run: make update-addon-manifests ADDON_VERSION=<version>" >&2
  exit 1
fi

echo "addon manifests match SHA256SUMS"
