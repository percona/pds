# shellcheck shell=bash
#
# Scratch spike, not for main. Sourced by scripts/hub-smoke.sh
# --spike-mongodb-pmm after the lab is up and signed in. It reuses the smoke's
# helpers (api_call, wait_ready, wait_scaled, wait_alert, spoke_kube).
#
# It creates two MongoDB databases whose names share a prefix, scales the
# first to three members, then prints what the environment's monitoring holds
# for them: metric names, label sets, every console query and every MongoDB and
# node alert rule expression, evaluated against VictoriaMetrics. It then
# provokes service_down on the first database and waits for the hub to list it,
# and finally sets a monitor password with reserved characters on the second
# database through its users Secret. Nothing here fails the job on a missing
# series: it records what it saw. No Secret value is printed.

SPIKE_START="$(date +%s)"
spike_t() { printf '+%ss' "$(( $(date +%s) - SPIKE_START ))"; }

# One instant query against the environment's VictoriaMetrics, printed as a
# count of series and each series' labels and value.
spike_query() {
  local title="$1" query="$2" limit="${3:-12}"
  local body
  body="$(spoke_kube -n "${HUB_NS}" exec pmm-0 -- curl -sS -G --max-time 30 \
    --data-urlencode "query=${query}" http://127.0.0.1:9090/prometheus/api/v1/query 2>&1 || true)"
  printf '%s' "${body}" | python3 -c '
import json, sys
title, query, limit = sys.argv[1], sys.argv[2], int(sys.argv[3])
raw = sys.stdin.read()
print("--- %s" % title)
print("    query: %s" % query)
try:
    data = json.loads(raw)
except ValueError:
    print("    not JSON: %s" % raw[:300])
    sys.exit(0)
if data.get("status") != "success":
    print("    error: %s %s" % (data.get("errorType"), data.get("error")))
    sys.exit(0)
result = data["data"]["result"]
print("    series: %d" % len(result))
for item in result[:limit]:
    labels = item.get("metric", {})
    value = item.get("value", [None, None])[1]
    print("    %s = %s" % (json.dumps(labels, sort_keys=True), value))
if len(result) > limit:
    print("    ... %d more" % (len(result) - limit))
' "${title}" "${query}" "${limit}"
}

# The label keys and every distinct value of the identity labels across all
# series of one metric, over the last 15 minutes.
spike_labels() {
  local metric="$1"
  local body
  body="$(spoke_kube -n "${HUB_NS}" exec pmm-0 -- curl -sS -G --max-time 30 \
    --data-urlencode "match[]=${metric}" --data-urlencode "start=$(( $(date +%s) - 900 ))" \
    http://127.0.0.1:9090/prometheus/api/v1/series 2>&1 || true)"
  printf '%s' "${body}" | python3 -c '
import json, sys
metric = sys.argv[1]
raw = sys.stdin.read()
print("--- labels of %s" % metric)
try:
    data = json.loads(raw)
except ValueError:
    print("    not JSON: %s" % raw[:300])
    sys.exit(0)
series = data.get("data") or []
print("    series: %d" % len(series))
keys = sorted({k for s in series for k in s})
print("    label keys: %s" % ", ".join(keys))
for key in ("cluster", "namespace", "service_name", "node_name", "replication_set", "rs_nm", "set", "name", "state", "rs_state", "cl_role", "member_state", "self", "service_type", "agent_type", "job", "environment", "pod_name", "mountpoint"):
    values = sorted({s[key] for s in series if key in s})
    if values:
        print("    %s: %s" % (key, ", ".join(values[:15]) + (" ..." if len(values) > 15 else "")))
' "${metric}"
}

# The member pattern the console uses for node_name, as metrics.go builds it.
spike_members() {
  printf '^%s-%s-(?:pxc-[0-9]+|instance[0-9]*-[a-z0-9]{4}-[0-9]+|rs0-[0-9]+)$' "$1" "$2"
}

# The console queries, expanded the way service.expand does for the 1h window.
spike_console_queries() {
  local ns="$1" name="$2"
  local members
  members="$(spike_members "${ns}" "${name}")"
  local c="cluster=\"${name}\"" m="node_name=~\"${members}\"" d="/data/db"
  echo "probe|mongodb_up{${c}} or node_uname_info{${c}}"
  echo "cpu|avg(100 * (1 - avg by (node_name) (rate(node_cpu_seconds_total{${c},mode=\"idle\"}[5m]) or rate(node_cpu_seconds_total{${m},mode=\"idle\"}[5m]))))"
  echo "memory|avg(100 * (1 - (node_memory_MemAvailable_bytes{${c}} or node_memory_MemAvailable_bytes{${m}}) / (node_memory_MemTotal_bytes{${c}} or node_memory_MemTotal_bytes{${m}})))"
  echo "connections|sum(mongodb_connections{${c},state=\"current\"})"
  echo "replication-lag|max(mongodb_mongod_replset_member_replication_lag{${c}})"
  echo "disk|max(100 * (1 - (node_filesystem_avail_bytes{${c},mountpoint=\"${d}\"} or node_filesystem_avail_bytes{${m},mountpoint=\"${d}\"}) / (node_filesystem_size_bytes{${c},mountpoint=\"${d}\"} or node_filesystem_size_bytes{${m},mountpoint=\"${d}\"})))"
}

# The metrics route the console reads, summarized per chart.
spike_api_metrics() {
  local db_id="$1"
  api_call GET "/api/databases/${db_id}/metrics?window=1h"
  echo "--- GET /api/databases/${db_id}/metrics answered ${API_CODE}"
  api_json | python3 -c '
import json, sys
try:
    data = json.loads(sys.stdin.read())
except ValueError:
    print("    not JSON")
    sys.exit(0)
print("    pending: %s %s" % (data.get("pending"), data.get("pendingReason") or ""))
for m in data.get("metrics") or []:
    points = m.get("points") or []
    last = points[-1].get("v") if points else None
    print("    %-16s pending=%s points=%d current=%s" % (m.get("kind"), m.get("pending"), len(points), last))
'
}

# The PMM admin password goes to curl on stdin, never on a command line.
spike_grafana() {
  local path="$1" pass
  pass="$(spoke_kube -n "${HUB_NS}" get secret "${PMM_ADMIN_SECRET}" \
    -o jsonpath='{.data.PMM_ADMIN_PASSWORD}' | base64 -d)"
  printf 'user = "admin:%s"\n' "${pass}" | spoke_kube -n "${HUB_NS}" exec -i pmm-0 -- \
    curl -sS --max-time 30 -K - "http://127.0.0.1:3000/graph${path}" 2>&1 || true
}

# Every PDS rule as Grafana loaded it: uid, group and the query expression.
spike_rule_exprs() {
  spike_grafana /api/v1/provisioning/alert-rules | python3 -c '
import json, sys
try:
    rules = json.loads(sys.stdin.read())
except ValueError:
    sys.exit(0)
for r in rules:
    if "pds_rule" not in (r.get("labels") or {}):
        continue
    for d in r.get("data") or []:
        expr = (d.get("model") or {}).get("expr")
        if expr:
            print("%s|%s|%s" % (r.get("uid"), r.get("ruleGroup"), expr))
'
}

# Grafana's view of the PDS rules: health, state and the labels of any alert.
spike_rule_states() {
  spike_grafana /api/prometheus/grafana/api/v1/rules | python3 -c '
import json, sys
try:
    data = json.loads(sys.stdin.read())
except ValueError:
    print("    rules not JSON")
    sys.exit(0)
count = 0
for g in (data.get("data") or {}).get("groups") or []:
    for r in g.get("rules") or []:
        if "pds_rule" not in (r.get("labels") or {}):
            continue
        count += 1
        alerts = r.get("alerts") or []
        print("    %-10s %-45s health=%s state=%s alerts=%d %s" % (g.get("name"), r.get("name"), r.get("health"), r.get("state"), len(alerts), r.get("lastError") or ""))
        for a in alerts[:6]:
            l = a.get("labels") or {}
            print("        %s cluster=%s namespace=%s service_name=%s node_name=%s value=%s" % (a.get("state"), l.get("cluster"), l.get("namespace"), l.get("service_name"), l.get("node_name"), a.get("value")))
print("    PDS rules: %d" % count)
'
}

spike_pods() {
  local name="$1"
  spoke_kube -n "${NAMESPACE}" get pods -l "app.kubernetes.io/instance=${name}" \
    -o custom-columns='NAME:.metadata.name,NODE:.spec.nodeName,CONTAINERS:.spec.containers[*].name,RESTARTS:.status.containerStatuses[*].restartCount,PHASE:.status.phase' 2>&1 || true
}

# Runs a mongosh script on whichever member of the database is primary. The
# script reaches mongosh on stdin with the user admin's credentials in it, so
# no credential sits on a command line or in the log.
spike_mongosh_primary() {
  local name="$1" script="$2" pod out
  for pod in $(spoke_kube -n "${NAMESPACE}" get pods -l "app.kubernetes.io/instance=${name}" \
    -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' | grep -E -- '-rs0-[0-9]+$'); do
    out="$(printf '%s' "${script}" | spoke_kube -n "${NAMESPACE}" exec -i "${pod}" -c mongod -- \
      mongosh --quiet --nodb 2>&1 || true)"
    if grep -q 'SPIKE_OK' <<<"${out}"; then
      echo "  ran on ${pod}: $(grep -o 'SPIKE_OK.*' <<<"${out}" | head -n 1)"
      return 0
    fi
    echo "  ${pod}: $(lifecycle_redact "$(tail -n 3 <<<"${out}")" | tr '\n' ' ')"
  done
  return 1
}

secret_key() {
  spoke_kube -n "${NAMESPACE}" get secret "$1" -o jsonpath="{.data.$2}" | base64 -d
}

# Sets the monitor user's password in the database itself, behind the
# operator's back, on the primary.
spike_set_monitor_password() {
  local name="$1" new="$2"
  local admin_user admin_pass mon_user script
  admin_user="$(secret_key "everest-secrets-${name}" MONGODB_USER_ADMIN_USER)"
  admin_pass="$(secret_key "everest-secrets-${name}" MONGODB_USER_ADMIN_PASSWORD)"
  mon_user="$(secret_key "everest-secrets-${name}" MONGODB_CLUSTER_MONITOR_USER)"
  script="$(cat <<EOF
const c = new Mongo("mongodb://127.0.0.1:27017/?directConnection=true");
const a = c.getDB("admin");
if (!a.runCommand({hello: 1}).isWritablePrimary) { print("not primary"); quit(3); }
a.auth(${admin_user@Q}, ${admin_pass@Q});
a.updateUser(${mon_user@Q}, {pwd: ${new@Q}});
print("SPIKE_OK monitor password updated");
EOF
)"
  spike_mongosh_primary "${name}" "${script}"
}

spike_monitor_sessions() {
  local name="$1" pod="$2"
  echo "--- exporter on ${pod}"
  spoke_kube -n "${NAMESPACE}" exec "${pod}" -c pmm-client -- sh -c '
    for p in /proc/[0-9]*; do
      if tr "\0" " " < "$p/cmdline" 2>/dev/null | grep -q "mongodb_exporter"; then
        echo "    pid ${p#/proc/} flags:"
        tr "\0" "\n" < "$p/cmdline" | grep -E "^--(collector|compatible|discovering|mongodb\.|web\.listen|no-)" | sed "s/^/      /"
      fi
    done' 2>&1 | lifecycle_redact_stream || true
  spoke_kube -n "${NAMESPACE}" exec "${pod}" -c pmm-client -- pmm-admin list 2>&1 | lifecycle_redact_stream || true
}

spike_kill_exporter() {
  local pod="$1"
  spoke_kube -n "${NAMESPACE}" exec "${pod}" -c pmm-client -- sh -c '
    for p in /proc/[0-9]*; do
      if tr "\0" " " < "$p/cmdline" 2>/dev/null | grep -q "mongodb_exporter"; then
        kill "${p#/proc/}" && echo "    killed exporter pid ${p#/proc/}"
      fi
    done' 2>&1 || true
}

spike_report() {
  local label="$1"
  step "spike: report (${label}) $(spike_t)"
  echo "=== pods"
  spike_pods "${a_name}"
  spike_pods "${b_name}"

  echo "=== MongoDB metric names in monitoring"
  spoke_kube -n "${HUB_NS}" exec pmm-0 -- curl -sS --max-time 30 \
    http://127.0.0.1:9090/prometheus/api/v1/label/__name__/values 2>/dev/null | python3 -c '
import json, re, sys
names = json.loads(sys.stdin.read()).get("data") or []
mongo = [n for n in names if n.startswith("mongodb_")]
print("    mongodb_* names: %d" % len(mongo))
for n in mongo:
    if re.search(r"(^mongodb_up$|connections|lag|repl.*(health|state|optime)|members_health|rs_|_up$)", n):
        print("    %s" % n)
' || true

  echo "=== identity labels"
  for metric in mongodb_up 'mongodb_connections{state="current"}' mongodb_mongod_replset_member_replication_lag \
    mongodb_rs_members_health 'up{job=~"mongodb.*"}' 'up{job=~"node_exporter.*"}' node_uname_info \
    'node_filesystem_size_bytes{mountpoint="/data/db"}'; do
    spike_labels "${metric}"
  done

  echo "=== raw series"
  spike_query "mongodb_up" 'mongodb_up' 20
  spike_query "connections by state, summed per service" 'sum by (service_name, state) (mongodb_connections)' 40
  spike_query "replication lag" 'mongodb_mongod_replset_member_replication_lag' 20
  spike_query "replication lag, any name" '{__name__=~"mongodb_.*(lag|replication_lag).*"}' 20
  spike_query "member health" 'mongodb_rs_members_health' 20
  spike_query "exporter targets" 'up{job=~"mongodb.*"}' 20
  spike_query "mongodb_up series without cluster" 'mongodb_up unless mongodb_up{cluster=~".+"}' 20
  spike_query "data volume mountpoints of members" 'group by (node_name, mountpoint) (node_filesystem_size_bytes{node_name=~".*-rs0-[0-9]+"})' 30

  local ns="${NAMESPACE}" pair name kind expr
  for name in "${a_name}" "${b_name}"; do
    echo "=== console queries for ${name}"
    while IFS='|' read -r kind expr; do
      spike_query "console ${kind} for ${name}" "${expr}" 6
    done < <(spike_console_queries "${ns}" "${name}")
    spike_query "node_name matched by the member pattern of ${name}" \
      "group by (node_name) (node_uname_info{node_name=~\"$(spike_members "${ns}" "${name}")\"})" 10
  done
  for pair in "${a_id}" "${b_id}"; do
    spike_api_metrics "${pair}"
  done

  echo "=== alert rule expressions, as Grafana loaded them"
  local uid group
  while IFS='|' read -r uid group expr; do
    case "${group}" in
      MongoDB | Nodes) spike_query "rule ${uid} (${group})" "${expr}" 12 ;;
      *) echo "--- rule ${uid} (${group}) loaded" ;;
    esac
  done < <(spike_rule_exprs)
  echo "=== Grafana rule states"
  spike_rule_states
  echo "=== hub alerts"
  api_call GET /api/alerts
  api_json | python3 -c '
import json, sys
data = json.loads(sys.stdin.read())
for env in data.get("environments") or []:
    print("    environment %s state %s" % (env.get("name"), env.get("state")))
for a in data.get("alerts") or []:
    print("    %s %s %s %s" % (a.get("rule"), a.get("severity"), a.get("databaseId"), a.get("summary")))
print("    alerts: %d" % len(data.get("alerts") or []))
' || true
}

# Polls the metrics route until the probe leaves pending and the connections
# chart has a point, and says how long after Ready each happened.
spike_wait_scraped() {
  local db_id="$1" ready_at="$2" left_pending="" connections="" deadline
  deadline=$(( $(date +%s) + 900 ))
  while (( $(date +%s) < deadline )); do
    api_call GET "/api/databases/${db_id}/metrics?metrics=connections"
    if [[ -z "${left_pending}" ]] && api_json | python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin).get("pending") is False else 1)' 2>/dev/null; then
      left_pending="$(( $(date +%s) - ready_at ))"
      echo "  ${db_id}: probe left pending ${left_pending}s after Ready"
    fi
    if lifecycle_metrics_flowing "$(api_json)"; then
      connections="$(( $(date +%s) - ready_at ))"
      echo "  ${db_id}: connections chart has data ${connections}s after Ready"
      return 0
    fi
    sleep 15
  done
  echo "  ${db_id}: after 900s pending-left=${left_pending:-never} connections=never"
  api_json | head -c 600
  echo
  return 0
}

# wait_alert without the exit: returns 1 when the wait runs out.
spike_wait_alert() {
  local rule="$1" db_id="$2" want="$3" limit="$4"
  local deadline=$(( $(date +%s) + limit )) state firing
  while :; do
    api_call GET /api/alerts
    state="$(lifecycle_environment_state "$(api_json)" "${SPOKE_CLUSTER}" 2>/dev/null || true)"
    firing=false
    if lifecycle_alert_firing "$(api_json)" "${rule}" "${db_id}"; then firing=true; fi
    echo "  $(spike_t) alerts ${state:-missing}; ${rule} firing for ${db_id}: ${firing}"
    if [[ "${state}" == live ]]; then
      case "${want}:${firing}" in firing:true | clear:false) return 0 ;; esac
    fi
    (( $(date +%s) < deadline )) || return 1
    sleep 15
  done
}

# ---------------------------------------------------------------------------

step "spike: create two MongoDB databases $(spike_t)"
wait_environment_monitored "${SPOKE_CLUSTER}"
stamp="$(date +%s)"
a_name="mdb-${stamp}"
b_name="${a_name}-b"
db_name="${a_name}"
api_call POST /api/databases "$(lifecycle_create_body "${a_name}" "${SPOKE_CLUSTER}" mongodb)"
require_code "${API_CODE}" 201 "POST /api/databases ${a_name}"
a_id="$(lifecycle_string_field "$(api_json)" id)"
NAMESPACE="$(lifecycle_string_field "$(api_json)" namespace)"
api_call POST /api/databases "$(lifecycle_create_body "${b_name}" "${SPOKE_CLUSTER}" mongodb)"
require_code "${API_CODE}" 201 "POST /api/databases ${b_name}"
b_id="$(lifecycle_string_field "$(api_json)" id)"
echo "created ${a_id} and ${b_id} in ${NAMESPACE}"
wait_instance "${a_name}"
wait_instance "${b_name}"

step "spike: wait for Ready $(spike_t)"
wait_ready "${a_id}"
a_ready="$(date +%s)"
wait_ready "${b_id}"
b_ready="$(date +%s)"
echo "both Ready $(spike_t)"
read_instance "${a_name}" | python3 -c 'import json,sys; s=json.load(sys.stdin)["spec"]; print("  Instance spec keys:", sorted(s)); print("  monitoring:", json.dumps(s.get("monitoring") or (s.get("components") or {}).get("monitoring")))' || true

step "spike: wait for scrape $(spike_t)"
spike_wait_scraped "${b_id}" "${b_ready}"
spike_wait_scraped "${a_id}" "${a_ready}"

step "spike: scale ${a_name} to three members $(spike_t)"
api_call POST "/api/databases/${a_id}/scale" "$(lifecycle_scale_body 1 3)"
require_code "${API_CODE}" 200 "POST scale"
wait_scaled "${a_id}" "${a_name}" 1 3
echo "scaled $(spike_t); letting monitoring scrape the new members for 3 minutes"
sleep 180

step "spike: exporter flags $(spike_t)"
spike_monitor_sessions "${a_name}" "${a_name}-rs0-0"

spike_report "healthy"

step "spike: fire service_down on ${a_name} $(spike_t)"
spike_wait_alert service_down "${a_id}" clear 300 || echo "  service_down not clear before the change"
orig_monitor_pass="$(secret_key "everest-secrets-${a_name}" MONGODB_CLUSTER_MONITOR_PASSWORD)"
wrong_pass="spike$(date +%s)x"
fire_started="$(date +%s)"
spike_set_monitor_password "${a_name}" "${wrong_pass}" || echo "  could not change the monitor password"
spike_query "mongodb_up for ${a_name} right after the change" "mongodb_up{node_name=~\".*${a_name}-rs0-.*\"}" 6
sleep 60
spike_query "mongodb_up for ${a_name} 60s after the change" "mongodb_up{node_name=~\".*${a_name}-rs0-.*\"}" 6
# If the exporter keeps an authenticated connection, a new one is what reads
# the new password. Restart it in every member's sidecar.
if ! spoke_kube -n "${HUB_NS}" exec pmm-0 -- curl -sS -G --data-urlencode "query=min(mongodb_up{node_name=~\".*${a_name}-rs0-.*\"}) < 1" \
  http://127.0.0.1:9090/prometheus/api/v1/query | grep -q '"value"'; then
  echo "  mongodb_up still 1 after 60s: restarting the exporters"
  for i in 0 1 2; do spike_kill_exporter "${a_name}-rs0-${i}"; done
  sleep 60
  spike_query "mongodb_up for ${a_name} after the exporter restart" "mongodb_up{node_name=~\".*${a_name}-rs0-.*\"}" 6
fi
spike_pods "${a_name}"
fire_rc=0
spike_wait_alert service_down "${a_id}" firing 720 || fire_rc=$?
echo "service_down wait rc=${fire_rc} at the hub $(( $(date +%s) - fire_started ))s after the change"
spike_report "service_down provoked"

step "spike: clear service_down on ${a_name} $(spike_t)"
clear_started="$(date +%s)"
for _ in $(seq 1 30); do
  if spike_set_monitor_password "${a_name}" "${orig_monitor_pass}"; then break; fi
  sleep 10
done
unset orig_monitor_pass wrong_pass
for i in 0 1 2; do spike_kill_exporter "${a_name}-rs0-${i}"; done
clear_rc=0
spike_wait_alert service_down "${a_id}" clear 720 || clear_rc=$?
echo "service_down clear wait rc=${clear_rc} at the hub $(( $(date +%s) - clear_started ))s after the restore"
spike_pods "${a_name}"

step "spike: monitor password with reserved characters on ${b_name} $(spike_t)"
reserved="$(python3 -c 'import secrets,string; a=string.ascii_letters+string.digits; print("".join(secrets.choice(a) for _ in range(12)) + "@:/%#-" + "".join(secrets.choice(a) for _ in range(4)))')"
b64="$(printf '%s' "${reserved}" | base64 | tr -d '\n')"
unset reserved
spoke_kube -n "${NAMESPACE}" patch secret "everest-secrets-${b_name}" --type merge \
  -p "{\"data\":{\"MONGODB_CLUSTER_MONITOR_PASSWORD\":\"${b64}\"}}" >/dev/null && echo "  patched everest-secrets-${b_name}"
unset b64
reserved_at="$(date +%s)"
for _ in $(seq 1 24); do
  sleep 15
  same="$(spoke_kube -n "${NAMESPACE}" get secret "everest-secrets-${b_name}" -o jsonpath='{.data.MONGODB_CLUSTER_MONITOR_PASSWORD}' | sha256sum)"
  internal="$(spoke_kube -n "${NAMESPACE}" get secret "internal-${b_name}-users" -o jsonpath='{.data.MONGODB_CLUSTER_MONITOR_PASSWORD}' | sha256sum)"
  [[ "${same}" == "${internal}" ]] && echo "  internal users Secret follows $(( $(date +%s) - reserved_at ))s after the patch" && break
done
sleep 120
spike_pods "${b_name}"
spike_query "mongodb_up for ${b_name} after the reserved password" "mongodb_up{node_name=~\".*${b_name}-rs0-.*\"}" 6
spike_query "mongodb_up for ${b_name} min over 2m" "min_over_time(mongodb_up{node_name=~\".*${b_name}-rs0-.*\"}[2m])" 6
spike_monitor_sessions "${b_name}" "${b_name}-rs0-0"
spoke_kube -n "${NAMESPACE}" logs "${b_name}-rs0-0" -c pmm-client --tail=60 2>&1 | grep -iE 'auth|mongodb_exporter|error|fail' | lifecycle_redact_stream | tail -n 20 || true

spike_report "final"

step "spike: delete $(spike_t)"
api_call DELETE "/api/databases/${a_id}"
api_call DELETE "/api/databases/${b_id}"
echo "spike done $(spike_t); service_down wait rc=${fire_rc}"
