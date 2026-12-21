#!/usr/bin/env bash
#
# Checks for scripts/aws-prices.sh against a fake `aws` that answers like the
# Pricing API from a small price table. It needs no AWS credentials.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCRIPT="${REPO_ROOT}/scripts/aws-prices.sh"

fail() { echo "FAIL: $*" >&2; exit 1; }
pass() { echo "ok $*"; }

[[ -x "${SCRIPT}" ]] || fail "scripts/aws-prices.sh must exist and be executable"

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT
mkdir -p "${WORK}/bin"
PRICES="${WORK}/prices.txt"
OUT="${WORK}/aws-prices.ts"
LOG="${WORK}/run.log"

regions=(us-east-1 us-east-2 us-west-1 us-west-2 sa-east-1 eu-west-1 eu-central-1 ap-southeast-1)
nodes=(m6i.large m6i.xlarge m6i.2xlarge t3.xlarge t3.2xlarge m7i-flex.xlarge m7i-flex.2xlarge r7i.xlarge)

# The fake answers the way the API does: only to the us-east-1 endpoint, only
# to the filters the script is expected to send, and with the neighbours the
# real data has next to each price (another unit, another tier).
cat >"${WORK}/bin/aws" <<'FAKE'
#!/usr/bin/env bash
[[ "${1:-} ${2:-}" == "pricing get-products" ]] || exit 64
shift 2
endpoint="" service="" filters="|"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --region) endpoint="$2"; shift 2 ;;
    --service-code) service="$2"; shift 2 ;;
    --output) shift 2 ;;
    --filters)
      shift
      while [[ $# -gt 0 && "$1" == Type=TERM_MATCH,* ]]; do
        spec="${1#Type=TERM_MATCH,Field=}"
        filters+="${spec%%,Value=*}=${spec#*,Value=}|"
        shift
      done
      ;;
    *) exit 64 ;;
  esac
done
[[ "${FAKE_AWS_FAIL:-}" != 1 ]] || { echo "Unable to locate credentials" >&2; exit 255; }
[[ "${endpoint}" == us-east-1 ]] || { echo "the Pricing API is only served from us-east-1" >&2; exit 65; }
has() { [[ "${filters}" == *"|$1="* ]]; }
want() { [[ "${filters}" == *"|$1|"* ]]; }
region="${filters#*|regionCode=}"
region="${region%%|*}"

key="" unit="" decoy=""
case "${service}" in
  AmazonEC2)
    if has instanceType; then
      type="${filters#*|instanceType=}"
      type="${type%%|*}"
      for f in operatingSystem=Linux tenancy=Shared preInstalledSw=NA capacitystatus=Used operation=RunInstances; do
        want "${f}" || { echo '{"PriceList":[]}'; exit 0; }
      done
      key="${region} node ${type}" unit=Hrs
    elif want "productFamily=NAT Gateway" && want operation=NatGateway; then
      key="${region} nat" unit=Hrs
    elif want volumeApiName=gp3 && want ebsAzConfiguration=single-az; then
      key="${region} gp3" unit=GB-Mo
    fi
    ;;
  AmazonEKS)
    want operation=CreateOperation && key="${region} eks" unit=Hours
    decoy="hours 9"
    ;;
  AmazonVPC)
    want group=VPCPublicIPv4Address && key="${region} ipv4" unit=Hrs
    ;;
  AWSELB)
    want "productFamily=Load Balancer" && want group=ELB:Balancing && key="${region} lb" unit=Hrs
    decoy="GB 0.008"
    ;;
  AmazonS3)
    want productFamily=Storage && want volumeType=Standard && key="${region} s3" unit=GB-Mo
    decoy="GB-Mo 0.021 512000"
    ;;
esac

price="$(awk -v k="${key}" 'index($0, k " ") == 1 { print substr($0, length(k) + 2) }' "${FAKE_PRICES}")"
if [[ -z "${key}" || -z "${price}" ]]; then
  echo '{"PriceList":[]}'
  exit 0
fi
jq -n --arg unit "${unit}" --arg price "${price}" --arg decoy "${decoy}" '
  def product($unit; $begin; $usd):
    {terms: {OnDemand: {t: {priceDimensions: {d: {unit: $unit, beginRange: $begin, pricePerUnit: {USD: $usd}}}}}}};
  {PriceList: (
    [product($unit; "0"; $price)]
    + (if $decoy == "" then [] else
        ($decoy | split(" ")) as $d
        | [product($d[0]; ($d[2] // "0"); $d[1])] end)
    | map(tojson))}'
FAKE
chmod +x "${WORK}/bin/aws"

# One price per region and item, in the form the API sends: ten decimals.
write_prices() {
  local i=0 region node
  : >"${PRICES}"
  for region in "${regions[@]}"; do
    i=$((i + 1))
    for node in "${nodes[@]}"; do
      echo "${region} node ${node} 0.${i}00000000" >>"${PRICES}"
    done
    {
      echo "${region} eks 0.1000000000"
      echo "${region} nat 0.0450000000"
      echo "${region} gp3 0.0800000000"
      echo "${region} ipv4 0.0050000000"
      echo "${region} lb 0.0250000000"
      echo "${region} s3 0.0230000000"
    } >>"${PRICES}"
  done
  # sa-east-1 does not sell this type.
  grep -v '^sa-east-1 node m7i-flex.xlarge ' "${PRICES}" >"${PRICES}.tmp"
  mv "${PRICES}.tmp" "${PRICES}"
  # The us-west-2 prices checked against the AWS bill.
  grep -v '^us-west-2 node t3.x\|^us-west-2 node t3.2x' "${PRICES}" >"${PRICES}.tmp"
  {
    cat "${PRICES}.tmp"
    echo "us-west-2 node t3.xlarge 0.1664000000"
    echo "us-west-2 node t3.2xlarge 0.3328000000"
  } >"${PRICES}"
  rm -f "${PRICES}.tmp"
}

run() {
  PATH="${WORK}/bin:${PATH}" FAKE_PRICES="${PRICES}" "${SCRIPT}" "$@" >"${LOG}" 2>&1
}

block() {
  awk -v r="  \"$1\": {" '$0 == r { on = 1 } on { print } on && $0 == "  },"  { exit }' "${OUT}"
}

write_prices
run "${OUT}" || { cat "${LOG}" >&2; fail "the script failed against the fake API"; }
pass "writes the file"

grep -qx "export const awsPricesGeneratedOn = \"$(date -u +%F)\";" "${OUT}" || fail "the file does not carry today's date"
pass "carries the date it was generated"

got="$(grep -o '^  "[a-z0-9-]*": {' "${OUT}" | tr -d ' {:"' | tr '\n' ' ')"
[[ "${got}" == "${regions[*]} " ]] || fail "regions are '${got}'"
pass "prices the eight regions in order"

west="$(block us-west-2)"
for line in '"t3.xlarge": 0.1664,' '"t3.2xlarge": 0.3328,' 'eksControlPlaneHour: 0.1,' \
  'natGatewayHour: 0.045,' 'gp3GbMonth: 0.08,' 'publicIpv4Hour: 0.005,'; do
  grep -qF "${line}" <<<"${west}" || fail "us-west-2 lacks ${line}"
done
pass "reads the us-west-2 prices checked against the bill, without trailing zeros"

grep -qF 'loadBalancerHour: 0.025,' <<<"${west}" || fail "the load balancer hour is not the hourly price"
grep -qF 's3StandardGbMonth: 0.023,' <<<"${west}" || fail "S3 is not the first tier"
pass "skips the prices next to the wanted one, another unit and another tier"

east="$(block sa-east-1)"
grep -qF '"m7i-flex.2xlarge"' <<<"${east}" || fail "sa-east-1 lost a type AWS sells"
if grep -qF '"m7i-flex.xlarge"' <<<"${east}"; then fail "sa-east-1 has a type AWS does not sell"; fi
pass "leaves out a node type a region does not sell"

cp "${OUT}" "${WORK}/first.ts"
run "${OUT}" || fail "the second run failed"
cmp -s "${OUT}" "${WORK}/first.ts" || fail "a second run changed the file"
pass "a rerun with the same prices writes the same file"

sed 's/^us-east-2 nat .*/us-east-2 nat 0.0500000000/' "${PRICES}" >"${PRICES}.tmp"
mv "${PRICES}.tmp" "${PRICES}"
run "${OUT}" || fail "the run after a price change failed"
delta="$(diff "${WORK}/first.ts" "${OUT}" || true)"
changes="$(grep -c '^[<>]' <<<"${delta}" || true)"
[[ "${changes}" == 2 ]] || { echo "${delta}" >&2; fail "expected one price to change, got ${changes} changed lines"; }
grep -qF 'natGatewayHour: 0.05,' <<<"${delta}" || fail "the changed price is not the one AWS changed"
pass "a rerun after AWS changed one price changes that line only"

echo "sentinel" >"${OUT}"
grep -v '^us-east-1 nat ' "${PRICES}" >"${PRICES}.tmp"
mv "${PRICES}.tmp" "${PRICES}"
if run "${OUT}"; then fail "a missing price did not stop the run"; fi
grep -qF 'no price for the NAT gateway hour in us-east-1' "${LOG}" || { cat "${LOG}" >&2; fail "the missing price is not named"; }
[[ "$(cat "${OUT}")" == sentinel ]] || fail "a failed run overwrote the file"
pass "a missing price stops the run and leaves the file alone"

write_prices
if FAKE_AWS_FAIL=1 run "${OUT}"; then fail "an AWS failure did not stop the run"; fi
grep -qF 'Check your AWS credentials' "${LOG}" || fail "the credentials hint is missing"
[[ "$(cat "${OUT}")" == sentinel ]] || fail "a failed run overwrote the file"
pass "an AWS failure points at credentials and leaves the file alone"

"${SCRIPT}" --help >"${LOG}" 2>&1 || fail "--help failed"
grep -qi 'free' "${LOG}" && grep -qi 'credentials' "${LOG}" || fail "the usage does not say the API is free and needs credentials"
pass "the usage says the Pricing API is free and needs credentials"

rc=0
"${SCRIPT}" --bogus >/dev/null 2>&1 || rc=$?
[[ "${rc}" -eq 2 ]] || fail "an unknown flag exited ${rc}, want 2"
pass "an unknown flag is refused"

echo "aws-prices checks passed"
