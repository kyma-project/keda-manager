#!/usr/bin/env bash
#
# update-addon-manifests.sh - vendor the KEDA HTTP add-on manifests for a given
# version into pkg/addon/manifests/ and (re)generate the SHA256SUMS checksum
# file. These files are compiled into the keda-manager binary via go:embed
# (see pkg/addon/addon.go), so the operator installs the add-on fully offline
# instead of fetching from GitHub at reconcile time (issue #1010).
#
# Usage:
#   hack/update-addon-manifests.sh <version>      # e.g. 0.16.0 (no leading v)
#
# After running, review the diff, bump the version pins listed in
# docs/contributor/, and commit the manifests + SHA256SUMS together.
set -euo pipefail

VERSION="${1:?usage: update-addon-manifests.sh <version>  (e.g. 0.16.0)}"
VERSION="${VERSION#v}"

if ! printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$'; then
  echo "ERROR: version '$VERSION' is not semver (expected MAJOR.MINOR.PATCH)" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MANIFEST_DIR="${SCRIPT_DIR}/../pkg/addon/manifests"
BASE_URL="https://github.com/kedacore/http-add-on/releases/download/v${VERSION}"
CRDS_FILE="keda-add-ons-http-${VERSION}-crds.yaml"
MANIFEST_FILE="keda-add-ons-http-${VERSION}.yaml"

# sha256 helper: Linux has sha256sum, macOS has shasum -a 256.
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

download_and_check() {
  local name="$1" url="${BASE_URL}/$1"
  echo "downloading ${url}"
  # --proto/--tlsv1.2: refuse plaintext/old TLS; -f: fail on HTTP error so a
  # 404 HTML page is never mistaken for a manifest.
  curl -fsSL --proto '=https' --tlsv1.2 "$url" -o "${TMP}/${name}"
  # Prove it parses as YAML (and is non-empty) before we vendor it.
  if ! grep -q '^kind:' "${TMP}/${name}"; then
    echo "ERROR: ${name} does not look like a Kubernetes manifest (no 'kind:')" >&2
    exit 1
  fi
}

download_and_check "$CRDS_FILE"
download_and_check "$MANIFEST_FILE"

mkdir -p "$MANIFEST_DIR"
cp "${TMP}/${CRDS_FILE}" "${MANIFEST_DIR}/${CRDS_FILE}"
cp "${TMP}/${MANIFEST_FILE}" "${MANIFEST_DIR}/${MANIFEST_FILE}"

# Regenerate SHA256SUMS. Header records provenance so a reviewer can compare the
# recorded digests against kedacore's published release checksums. The file is
# intentionally NOT named *.yaml so the go:embed "manifests/*.yaml" glob never
# compiles it in as a manifest.
SUMS="${MANIFEST_DIR}/SHA256SUMS"
# Compute digests into variables first so set -e aborts on a checksum failure;
# a failed command substitution inside echo would otherwise be swallowed and
# write a blank/partial digest.
crds_sum="$(sha256_of "${MANIFEST_DIR}/${CRDS_FILE}")"
manifest_sum="$(sha256_of "${MANIFEST_DIR}/${MANIFEST_FILE}")"
{
  echo "# KEDA HTTP add-on vendored manifests - sha256 (issue #1010)"
  echo "# version: ${VERSION}"
  echo "# source:  ${BASE_URL}/${CRDS_FILE}"
  echo "# source:  ${BASE_URL}/${MANIFEST_FILE}"
  echo "# regenerate with: make update-addon-manifests ADDON_VERSION=${VERSION}"
  echo "${crds_sum}  ${CRDS_FILE}"
  echo "${manifest_sum}  ${MANIFEST_FILE}"
} > "$SUMS"

echo "vendored into ${MANIFEST_DIR}:"
echo "  ${CRDS_FILE}"
echo "  ${MANIFEST_FILE}"
echo "  SHA256SUMS"
echo "Review the diff, then bump the version pins (see docs/contributor)."
# Deliberately NOT removing any previous version's *.yaml: the uninstall
# constraint (docs/contributor/04-40-bump-http-addon-manifests.md) keeps an
# older version vendored until every CR migrates off it. Any old *.yaml left
# here is flagged UNLISTED by verify-addon-manifests.sh, so CI reminds you to
# `git rm` it in a later change once no cluster references it.
leftover=""
for f in "$MANIFEST_DIR"/*.yaml; do
  [ -e "$f" ] || continue
  base="$(basename "$f")"
  if [ "$base" != "$CRDS_FILE" ] && [ "$base" != "$MANIFEST_FILE" ]; then
    leftover="${leftover}  ${base}
"
  fi
done
if [ -n "$leftover" ]; then
  echo ""
  echo "NOTE: other vendored versions are still present:"
  printf '%s' "$leftover"
  echo "Keep them only while a cluster still runs that version; otherwise git rm them."
fi
