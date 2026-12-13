#!/usr/bin/env bash
set -euo pipefail

# The independent acceptance jobs and the coverage job exercise the same
# native scenarios. Only the latter builds instrumented binaries.
: "${RUNNER_TEMP:?missing runner temporary directory}"
binary="$RUNNER_TEMP/incus-storage.test"
product="$RUNNER_TEMP/snapshot-cli"
controller="$RUNNER_TEMP/import-controller"
assets="$RUNNER_TEMP/oci-runtime-assets"

prepare_oci() {
  python3 tools/prepare-oci-runtime-fixture.py "$assets"
  CGO_ENABLED=0 go build -o "$assets/oci-transfer-probe" ./internal/adapters/incus/testdata/oci-transfer-probe
  CGO_ENABLED=0 go build -o "$assets/oci-probe" ./internal/adapters/incus/testdata/oci-probe
}

run_native() {
  local names="$1" timeout="$2"
  shift 2
  local -a environment=() options=() build_options=()
  if [[ -n "${GOCOVERDIR:-}" ]]; then
    build_options+=(-cover -covermode=atomic -coverpkg=./...)
    environment+=("GOCOVERDIR=$GOCOVERDIR")
    options+=("-test.gocoverdir=$GOCOVERDIR")
  fi
  go test -c "${build_options[@]}" -o "$binary" ./internal/adapters/incus
  python3 tools/ci_required_tests.py --expect "$names" -- sudo env "${environment[@]}" "$@" \
    "$binary" "${options[@]}" "-test.run=^(${names//,/|})$" -test.v "-test.timeout=$timeout"
}

snapshots() {
  local image
  image="$(incus image list --project hacocoon --format=json | python3 -c 'import json,sys; images=json.load(sys.stdin); print(sorted(i["fingerprint"] for i in images if i.get("type") == "container")[0])')"
  go build -o "$product" ./cmd/haco
  go build -o "$controller" ./cmd/haco-controller
  run_native TestRealIncusBaseAssetE2E,TestRealIncusSnapshotAggregateE2E,TestRealIncusSnapshotBaseE2E,TestRealIncusSnapshotRootfsE2E,TestRealIncusSnapshotVolumesE2E,TestRealIncusSourceDeletionE2E,TestRealIncusWorkspaceDeletionE2E 55m \
    HACO_E2E_BASE_ASSET=1 HACO_E2E_SNAPSHOT_VOLUME=1 HACO_E2E_SNAPSHOT_ROOTFS=1 HACO_E2E_SNAPSHOT_BASE=1 HACO_E2E_SNAPSHOT_AGGREGATE=1 HACO_E2E_WORKSPACE_DELETE=1 \
    HACO_E2E_SNAPSHOT_CLI="$product" HACO_E2E_IMPORT_CONTROLLER="$controller" GITHUB_ACTIONS=true HACO_CI_RUNNER_ENVIRONMENT=github-hosted \
    HACO_E2E_WORKSPACE_STORAGE_BYTES="${HACO_E2E_WORKSPACE_STORAGE_BYTES:-8388608}" \
    HACO_E2E_TRANSFER_OCI=1 HACO_E2E_OCI_RUNTIME_ASSETS="$assets" HACO_E2E_INCUS_RESUME_IMAGE="$image" HACO_E2E_INCUS_RESUME_POOL=haco-local-default
}

transfer() {
  local names="$1"
  run_native "$names" 22m HACO_E2E_INCUS_PERSISTENT_COPY=1 HACO_E2E_INCUS_HOST_AREA_COPY=1 HACO_E2E_INCUS_VOLUME_TRANSFER=1 \
    HACO_E2E_READABLE_DATA_EVACUATION=1 HACO_E2E_SAVED_READABLE_DATA_EVACUATION=1 HACO_E2E_FAILED_DELETE_EVACUATION=1 \
    HACO_E2E_INCUS_ROOTFS_TRANSFER=1 HACO_E2E_SAVED_ROOTFS_EVACUATION=1 HACO_E2E_OCI_RUNTIME_ASSETS="$assets"
}

maintenance() {
  local image
  go build -o "$product" ./cmd/haco
  go build -o "$controller" ./cmd/haco-controller
  incus image copy images:ubuntu/26.04 haco-ci: --target-project hacocoon --alias haco-maintenance-fixture-base
  image="$(incus image list --project hacocoon --format=json | python3 -c 'import json,sys; rows=[i for i in json.load(sys.stdin) if i.get("type") == "container" and any(a.get("name") == "haco-maintenance-fixture-base" for a in i.get("aliases", []))]; assert len(rows) == 1; print(rows[0]["fingerprint"])')"
  run_native TestRealIncusResourceMaintenancePreparationE2E 22m HACO_E2E_RESOURCE_MAINTENANCE=1 GITHUB_ACTIONS=true HACO_CI_RUNNER_ENVIRONMENT=github-hosted \
    HACO_E2E_MAINTENANCE_CONTROLLER="$controller" HACO_E2E_MAINTENANCE_CLI="$product" HACO_E2E_OCI_RUNTIME_ASSETS="$assets" \
    HACO_E2E_INCUS_RESUME_IMAGE="$image" HACO_E2E_INCUS_RESUME_POOL=haco-local-default
}

case "${1:-}" in
  prepare-oci) prepare_oci ;;
  snapshots) snapshots ;;
  transfer) transfer TestRealIncusHostAreaCopyE2E,TestRealIncusOwnedVolumeExportE2E,TestRealIncusPersistentCopyE2E,TestRealIncusRootfsTransferE2E,TestRealIncusSnapshotRootfsExportE2E,TestRealIncusVolumeTransferE2E ;;
  recovery) transfer TestRealIncusCompletedHostCopyRecoveryE2E,TestRealIncusFailedDeleteReadableDataEvacuationE2E,TestRealIncusReadableDataEvacuationE2E,TestRealIncusSavedReadableDataEvacuationE2E,TestRealIncusSavedRootfsEvacuationE2E ;;
  maintenance) maintenance ;;
  *) echo "usage: $0 {prepare-oci|snapshots|transfer|recovery|maintenance}" >&2; exit 2 ;;
esac
