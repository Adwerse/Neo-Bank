#!/usr/bin/env bash
# Puts money on an account without Stripe: the OpenShift counterpart of the
# devtopup command in the README. It port-forwards Postgres and ledger-svc
# to this machine for the duration of the run and calls the same
# services/ledger-svc/cmd/devtopup tool, with credentials from secrets.env.
#
#   deploy/openshift/scripts/topup.sh <account-id> <amount-in-cents>
#
# The account id is the "id" field of GET /api/accounts/me.
#
# Port-forwarding goes through the API server and the kubelet into the pod
# itself, so it works even though the network policies keep everything else
# outside the namespace away from these two services.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
secrets="$root/deploy/openshift/overlays/local/secrets.env"
namespace="${NEOBANK_NAMESPACE:-neobank}"
pg_port="${PG_LOCAL_PORT:-15432}"
ledger_port="${LEDGER_LOCAL_PORT:-18083}"

die() { echo "topup: $*" >&2; exit 1; }

[[ $# -eq 2 ]] || die "usage: $0 <account-id> <amount-in-cents>"
command -v oc >/dev/null || die "oc not found (run: eval \$(crc oc-env))"
[[ -f "$secrets" ]] || die "$secrets not found; run gen-secrets.sh and deploy.sh first"

postgres_password="$(sed -n 's/^POSTGRES_PASSWORD=//p' "$secrets" | tr -d '\r')"
internal_token="$(sed -n 's/^INTERNAL_SERVICE_TOKEN=//p' "$secrets" | tr -d '\r')"

oc -n "$namespace" port-forward svc/postgres "$pg_port:5432" >/dev/null &
pf_pg=$!
oc -n "$namespace" port-forward svc/ledger-svc "$ledger_port:8083" >/dev/null &
pf_ledger=$!
trap 'kill "$pf_pg" "$pf_ledger" 2>/dev/null || true' EXIT

wait_for_port() {
  for _ in $(seq 1 30); do
    if (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; then return 0; fi
    sleep 0.5
  done
  die "port-forward to local port $1 did not come up"
}
wait_for_port "$pg_port"
wait_for_port "$ledger_port"

cd "$root"
DATABASE_URL="postgres://neobank:${postgres_password}@127.0.0.1:${pg_port}/neobank?sslmode=disable" \
LEDGER_GRPC_ADDR="127.0.0.1:${ledger_port}" \
INTERNAL_SERVICE_TOKEN="$internal_token" \
  go run ./services/ledger-svc/cmd/devtopup --account-id "$1" --amount "$2"
