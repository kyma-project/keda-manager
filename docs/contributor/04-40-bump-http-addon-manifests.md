# Bump the KEDA HTTP Add-On Manifests

Keda Manager installs the KEDA HTTP add-on from manifests that are vendored in this repository under `pkg/addon/manifests` and compiled into the manager binary with `go:embed`. The manager applies them directly, so it installs the add-on fully offline instead of fetching the release files from GitHub at reconcile time (see issue #1010).

Because the manifests are a build input, bumping the add-on version is a reviewable change to the repository, not a runtime download. Follow this procedure whenever you move the HTTP add-on to a new upstream version.

## Vendored Files

The `pkg/addon/manifests` directory holds three files per bundled version:

- `keda-add-ons-http-{VERSION}-crds.yaml`: the add-on `CustomResourceDefinition` resources.
- `keda-add-ons-http-{VERSION}.yaml`: the add-on component manifest.
- `SHA256SUMS`: the SHA-256 digests of the two files above, with a header that records the upstream source URLs. This file is intentionally not named `*.yaml`, so the `go:embed` glob never compiles it in as a manifest.

The `go:embed` glob in `pkg/addon/addon.go` matches every `*.yaml` file in that directory. The CI gate (see [Verification](#verification)) rejects any `*.yaml` file that is not listed in `SHA256SUMS`, so you cannot ship an embedded manifest without a recorded digest.

## Procedure

1. Vendor the new version and regenerate the checksums:

   ```sh
   make update-addon-manifests ADDON_VERSION={VERSION}
   ```

   The script downloads both files over HTTPS, checks that each parses as a Kubernetes manifest, copies them into `pkg/addon/manifests`, and rewrites `SHA256SUMS`.

2. Verify the vendored bytes against the digests:

   ```sh
   make verify-addon-manifests
   ```

3. Update the version pin in the code. Set `DefaultAddonVersion` in `api/v1alpha1/keda_types.go` to the new version.

4. Update the image pins so the add-on images are mirrored. Change the `http-add-on-scaler`, `http-add-on-interceptor`, and `http-add-on-operator` tags in both `external-images.yaml` and `component-config.yaml`.

5. Update the local development default. Set `ADDON_VERSION` in `hack/common/Makefile`.

6. Run the tests and build:

   ```sh
   make test
   go build ./...
   ```

7. Commit the vendored manifests, `SHA256SUMS`, and all the version pins together in one change, so review sees the bytes and the pins as a single unit.

> ### Caution:
> Compare the digests in `SHA256SUMS` against the checksums that kedacore publishes for the release before you merge. CI proves that the committed bytes match the committed digests; it does not prove that those bytes are the authentic upstream release. That check happens in review.

## The Uninstall Constraint

The manager loads manifests by version. On the delete path it reads the version recorded in the `keda-manager.kyma-project.io/addon-installed-version` annotation and loads the matching vendored files to compute what to remove. If that version is no longer vendored, `LoadResources` returns an explicit error instead of silently removing nothing.

Keep the currently installed version vendored until every Keda custom resource has migrated off it. If you remove a version's files while a cluster still has the add-on installed from that version, the manager cannot clean up the old resources. In practice, add the new version's files and pins in one change, and remove the old version's files only in a later change, after all clusters have reconciled onto the new version.

## Scope

Vendoring removes the network fetch of the two add-on manifests. It does not make the whole install path offline. The `NetworkPolicies` function in `pkg/addon/networkpolicies.go` still opens `keda-addon-networkpolicies.yaml` from the working directory, and `keda.yaml` and `keda-networkpolicies.yaml` remain loose files that are copied into the image without a digest check. Only the two HTTP add-on manifests are both embedded and checksum-verified.
