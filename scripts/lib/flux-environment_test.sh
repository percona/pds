#!/usr/bin/env bash
#
# Unit tests for scripts/lib/flux-environment.sh. Nothing is started.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=flux-environment.sh
source "${REPO_ROOT}/scripts/lib/flux-environment.sh"

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "ok $*"; }

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

# The rendered chart source, as the adapter writes it.
cat >"${tmp}/helmrepository.yaml" <<'YAML'
apiVersion: source.toolkit.fluxcd.io/v1
kind: HelmRepository
metadata:
  name: pds-charts
  namespace: flux-system
spec:
  interval: 1h
  type: oci
  url: oci://ghcr.io/percona/charts
YAML

flux_environment_chart_source "${tmp}/helmrepository.yaml" "oci://lab-charts:5000/charts" \
  || fail "the chart source was refused"
grep -qx '  url: oci://lab-charts:5000/charts' "${tmp}/helmrepository.yaml" || fail "url not replaced"
grep -qx '  insecure: true' "${tmp}/helmrepository.yaml" || fail "plain HTTP not allowed"
grep -q 'ghcr.io' "${tmp}/helmrepository.yaml" && fail "the published address is still there"
pass chart-source-points-at-the-lab-registry

flux_environment_chart_source "${tmp}/helmrepository.yaml" "oci://lab-charts:5000/charts" \
  || fail "second run was refused"
[[ "$(grep -c 'insecure: true' "${tmp}/helmrepository.yaml")" == 1 ]] || fail "insecure written twice"
pass chart-source-is-idempotent

printf 'kind: HelmRepository\nspec:\n  interval: 1h\n' >"${tmp}/nourl.yaml"
if flux_environment_chart_source "${tmp}/nourl.yaml" "oci://x/y" 2>/dev/null; then
  fail "a file with no url was accepted"
fi
pass chart-source-refuses-a-file-with-no-url

[[ "$(flux_environment_chart_version "${REPO_ROOT}/charts/pds")" =~ ^[0-9]+\.[0-9]+\.[0-9]+ ]] \
  || fail "chart version not read from Chart.yaml"
pass chart-version

# Normal copy writes clusters/<spoke>/platform/pds beside an existing pmm dir.
release_ok="${tmp}/release-ok"
git_ok="${tmp}/git-ok"
mkdir -p "${release_ok}/clusters/spoke-a/platform/pds" "${git_ok}/clusters/spoke-a/platform/pmm"
printf 'kind: HelmRelease\n' >"${release_ok}/clusters/spoke-a/platform/pds/helmrelease.yaml"
printf 'kind: ConfigMap\n' >"${git_ok}/clusters/spoke-a/platform/pmm/existing.yaml"
flux_environment_copy_release "${release_ok}" "${git_ok}" "spoke-a" \
  || fail "copy into writable platform failed"
grep -qx 'kind: HelmRelease' "${git_ok}/clusters/spoke-a/platform/pds/helmrelease.yaml" \
  || fail "release file was not copied"
grep -qx 'kind: ConfigMap' "${git_ok}/clusters/spoke-a/platform/pmm/existing.yaml" \
  || fail "existing sibling pmm file was modified"
pass copy-release-into-writable-platform

# On Linux, the hub adapter container (UID 65532) creates clusters/<spoke>/platform
# with mode 0755 when writing monitoring manifests. When the host user cannot write
# or chmod platform, copy must fall back to sudo chmod under set -e and still succeed.
if ! bash -c '
set -euo pipefail
# shellcheck source=flux-environment.sh
source "$1"
release_dir="$2/release-locked"
git_dir="$2/git-locked"
sudo_log="$2/sudo-platform"
mkdir -p "${release_dir}/clusters/spoke-a/platform/pds" "${git_dir}/clusters/spoke-a/platform/pmm"
printf "kind: HelmRelease\n" >"${release_dir}/clusters/spoke-a/platform/pds/helmrelease.yaml"
command chmod 0555 "${git_dir}/clusters/spoke-a/platform"
trap '\''command chmod -R u+w "${git_dir}" 2>/dev/null || true'\'' EXIT
chmod() { return 1; }
sudo() {
  printf "%s\n" "$*" >>"${sudo_log}"
  if [[ "$1" == "chmod" ]]; then
    shift
    command chmod "$@"
  fi
}
flux_environment_copy_release "${release_dir}" "${git_dir}" "spoke-a"
grep -qx "chmod -- a+rwX ${git_dir}/clusters/spoke-a/platform" "${sudo_log}"
grep -qx "kind: HelmRelease" "${git_dir}/clusters/spoke-a/platform/pds/helmrelease.yaml"
' _ "${REPO_ROOT}/scripts/lib/flux-environment.sh" "${tmp}"; then
  fail "unwritable platform directory aborted the release copy"
fi
pass copy-release-into-unwritable-platform-uses-sudo-chmod

# An earlier run or adapter write can leave clusters/<spoke>/platform/pds read-only.
if ! bash -c '
set -euo pipefail
# shellcheck source=flux-environment.sh
source "$1"
release_dir="$2/release-rerun"
git_dir="$2/git-rerun"
sudo_log="$2/sudo-pds"
mkdir -p "${release_dir}/clusters/spoke-a/platform/pds" "${git_dir}/clusters/spoke-a/platform/pds"
printf "kind: HelmRelease\n# new\n" >"${release_dir}/clusters/spoke-a/platform/pds/helmrelease.yaml"
printf "kind: HelmRelease\n# old\n" >"${git_dir}/clusters/spoke-a/platform/pds/helmrelease.yaml"
command chmod 0444 "${git_dir}/clusters/spoke-a/platform/pds/helmrelease.yaml"
command chmod 0555 "${git_dir}/clusters/spoke-a/platform/pds"
trap '\''command chmod -R u+w "${git_dir}" 2>/dev/null || true'\'' EXIT
chmod() { return 1; }
sudo() {
  printf "%s\n" "$*" >>"${sudo_log}"
  if [[ "$1" == "chmod" ]]; then
    shift
    command chmod "$@"
  fi
}
flux_environment_copy_release "${release_dir}" "${git_dir}" "spoke-a"
grep -qx "chmod -R -- a+rwX ${git_dir}/clusters/spoke-a/platform/pds" "${sudo_log}"
grep -qx "# new" "${git_dir}/clusters/spoke-a/platform/pds/helmrelease.yaml"
' _ "${REPO_ROOT}/scripts/lib/flux-environment.sh" "${tmp}"; then
  fail "unwritable pds directory aborted the release copy"
fi
pass copy-release-over-unwritable-pds-uses-sudo-chmod

if flux_environment_copy_release "${release_ok}" "${git_ok}" "../escape" 2>/dev/null; then
  fail "path traversal environment name was accepted"
fi
pass copy-release-refuses-unsafe-environment-name

# The managed release enables the S3 BackupStorage hook, which requires Secret
# pds-s3 in everest-system with AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY.
if ! bash -c '
set -euo pipefail
# shellcheck source=flux-environment.sh
source "$1"
calls="$2/kubectl-calls"
applied="$2/kubectl-applied"
kubectl() {
  printf "%s\n" "$*" >>"${calls}"
  if [[ "$*" == *"create secret generic pds-s3"* ]]; then
    printf "apiVersion: v1\nkind: Secret\nmetadata:\n  name: pds-s3\n"
  elif [[ "$*" == *"apply -f -"* ]]; then
    cat >"${applied}"
  fi
}
flux_environment_seed_backup_secret "kind-spoke-a"
grep -q -- "--context kind-spoke-a -n everest-system create secret generic pds-s3" "${calls}"
grep -q -- "--from-literal=AWS_ACCESS_KEY_ID=" "${calls}"
grep -q -- "--from-literal=AWS_SECRET_ACCESS_KEY=" "${calls}"
grep -q -- "--dry-run=client -o yaml" "${calls}"
grep -q -- "--context kind-spoke-a apply -f -" "${calls}"
grep -qx "kind: Secret" "${applied}"
' _ "${REPO_ROOT}/scripts/lib/flux-environment.sh" "${tmp}"; then
  fail "seed backup secret did not apply pds-s3 in everest-system"
fi
pass seed-backup-secret-applies-pds-s3

echo "flux-environment checks passed"
