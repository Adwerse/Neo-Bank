#!/usr/bin/env bash
# Builds Neo-Bank's images inside OpenShift Local from your working copy and
# deploys the whole stack into the "neobank" project.
#
#   deploy/openshift/scripts/deploy.sh                    # build everything, deploy
#   deploy/openshift/scripts/deploy.sh gateway auth-svc   # rebuild only these, deploy
#   SKIP_BUILD=1 deploy/openshift/scripts/deploy.sh       # re-apply manifests only
#
# Needs: oc logged in to the cluster, and secrets.env from gen-secrets.sh.
# Builds run in the cluster (BuildConfigs), so no local Docker or registry
# login is involved; the source is uploaded as one archive.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
namespace="neobank"
# Must match the Route hosts in overlays/local/kustomization.yaml.
apps_domain="${APPS_DOMAIN:-apps-crc.testing}"
all_images=(gateway auth-svc accounts-svc ledger-svc transfers-svc fraud-svc notifications-svc frontend)

die() { echo "deploy: $*" >&2; exit 1; }
step() { echo; echo "==> $*"; }

command -v oc >/dev/null || die "oc not found. With OpenShift Local: eval \$(crc oc-env)"
oc whoami >/dev/null 2>&1 || die "not logged in. With OpenShift Local: oc login -u developer https://api.crc.testing:6443"
[[ -f "$root/deploy/openshift/overlays/local/secrets.env" ]] \
  || die "deploy/openshift/overlays/local/secrets.env is missing; run deploy/openshift/scripts/gen-secrets.sh first"

cd "$root"

step "Project $namespace"
if ! oc get project "$namespace" >/dev/null 2>&1; then
  oc new-project "$namespace" >/dev/null
fi
oc project "$namespace" >/dev/null
existing_deployments="$(oc get deployments -o name 2>/dev/null || true)"

step "ImageStreams and BuildConfigs"
oc apply -k deploy/openshift/build

images=()
if [[ "${SKIP_BUILD:-}" != "1" ]]; then
  if [[ $# -gt 0 ]]; then images=("$@"); else images=("${all_images[@]}"); fi

  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  archive="$work/source.tar.gz"
  # Only what the Dockerfiles copy. node_modules, build output and local
  # .env files stay behind; the latter would otherwise end up in an image.
  tar -czf "$archive" --exclude=node_modules --exclude=dist --exclude=.env --exclude='.env.*' \
    proto pkg services gateway frontend
  # oc is a native Windows binary under Git Bash and needs a Windows path.
  if command -v cygpath >/dev/null; then archive="$(cygpath -w "$archive")"; fi

  # The web app bakes these in at build time (see frontend/Dockerfile).
  stripe_pk="${VITE_STRIPE_PUBLISHABLE_KEY:-}"
  if [[ -z "$stripe_pk" && -f frontend/.env ]]; then
    stripe_pk="$(sed -n 's/^VITE_STRIPE_PUBLISHABLE_KEY=//p' frontend/.env | tail -n 1 | tr -d '\r')"
  fi
  [[ "$stripe_pk" != "pk_test_..." ]] || stripe_pk=""

  for image in "${images[@]}"; do
    step "Building $image (logs follow)"
    build_args=()
    if [[ "$image" == "frontend" ]]; then
      build_args+=(--build-arg "VITE_AVATAR_ORIGIN=https://neobank-minio.$apps_domain")
      build_args+=(--build-arg "VITE_STRIPE_PUBLISHABLE_KEY=$stripe_pk")
    fi
    oc start-build "$image" --from-archive "$archive" --follow --wait "${build_args[@]}"
  done
fi

step "Application"
oc apply -k deploy/openshift/overlays/local

# A Deployment refers to "<image>:latest", which is resolved to a digest
# when a pod is created. Pods that already exist keep the old image until
# they are replaced, so restart whatever was rebuilt. Deployments created
# just now are skipped: their first pods already get the new image.
for image in "${images[@]}"; do
  if grep -qx "deployment.apps/$image" <<<"$existing_deployments"; then
    oc rollout restart "deployment/$image" >/dev/null
  fi
done

step "Waiting for everything to become ready (first start pulls images; allow a few minutes)"
failed=0
for workload in statefulset/postgres statefulset/kafka statefulset/minio \
  deployment/redis deployment/mailpit deployment/jaeger \
  deployment/ledger-svc deployment/fraud-svc deployment/accounts-svc deployment/auth-svc \
  deployment/transfers-svc deployment/notifications-svc deployment/gateway deployment/frontend; do
  if ! oc rollout status "$workload" --timeout=10m; then
    failed=1
    echo "deploy: $workload is not ready" >&2
  fi
done
oc wait --for=condition=complete job/kafka-topics --timeout=5m >/dev/null 2>&1 \
  || echo "deploy: job/kafka-topics has not completed yet (oc logs job/kafka-topics)" >&2

if [[ "$failed" == "1" ]]; then
  echo
  oc get pods
  die "some workloads are not ready; inspect them with: oc describe pod <name> / oc logs <name>"
fi

cat <<EOF

Neo-Bank is running in project "$namespace":
  App       https://neobank.$apps_domain
  Mailpit   https://neobank-mail.$apps_domain          (verification and reset codes)
  Jaeger    https://neobank-jaeger.$apps_domain
  MinIO     https://neobank-minio-console.$apps_domain (user neobank, password in secrets.env)

The certificates are OpenShift Local's self-signed ones: accept the browser
warning once for the app and once for https://neobank-minio.$apps_domain,
or avatars will not load.
EOF
