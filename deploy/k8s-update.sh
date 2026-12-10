#!/usr/bin/env bash
#
# Build, push and roll out the paper on a single-node k3s cluster.
#
# Runs ON the node: the image is built locally and pushed to a local
# registry, then the manifests are rendered with kustomize and applied.
#
#   deploy/k8s-update.sh                          base manifests (paper.example.com)
#   deploy/k8s-update.sh --overlay ../my/overlay  your hostname and AI computer
#   deploy/k8s-update.sh --skip-build             apply manifests and restart only
#   deploy/k8s-update.sh --rebuild                build without the Docker cache
#
# First time? Create the Secret: deploy/k8s/secrets.example.yaml.
#
set -euo pipefail

GREEN='\033[0;32m'; BLUE='\033[0;34m'; RED='\033[0;31m'; NC='\033[0m'
info() { echo -e "${BLUE}$*${NC}"; }
ok()   { echo -e "${GREEN}$*${NC}"; }
err()  { echo -e "${RED}$*${NC}" >&2; }

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NS="paper"
OVERLAY="$REPO/deploy/k8s/base"
REGISTRY="localhost:32000"
REBUILD=false
SKIP_BUILD=false

# k3s keeps its kubeconfig root-readable only.
KUBECTL="kubectl"
[[ -r /etc/rancher/k3s/k3s.yaml ]] || KUBECTL="sudo kubectl"

usage() { sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --overlay) OVERLAY="$(cd "$2" && pwd)"; shift 2 ;;
        --registry) REGISTRY="$2"; shift 2 ;;
        --rebuild) REBUILD=true; shift ;;
        --skip-build) SKIP_BUILD=true; shift ;;
        -h|--help) usage; exit 0 ;;
        *) err "Unknown argument: $1"; usage; exit 1 ;;
    esac
done

if ! $KUBECTL get secret paper-secrets -n "$NS" >/dev/null 2>&1; then
    err "Secret paper-secrets is missing in namespace $NS."
    err "Create it first: deploy/k8s/secrets.example.yaml"
    exit 1
fi

if ! $SKIP_BUILD; then
    IMAGE="$REGISTRY/paper:latest"
    args=()
    $REBUILD && args+=(--no-cache)
    info "Building $IMAGE"
    docker build "${args[@]+"${args[@]}"}" \
        --label "org.opencontainers.image.revision=$(git -C "$REPO" rev-parse --short HEAD 2>/dev/null || echo unknown)" \
        -t "$IMAGE" "$REPO"
    docker push "$IMAGE"
fi

# An overlay usually lives outside this repo (it holds your hostnames), so
# kustomize must be allowed to load the base from here.
info "Applying $OVERLAY"
$KUBECTL kustomize --load-restrictor=LoadRestrictionsNone "$OVERLAY" | $KUBECTL apply -f -

# The tag is always :latest, so the manifests do not change between builds:
# a restart is what makes the pod pull the new image.
info "Restarting"
$KUBECTL rollout restart deployment/paper -n "$NS"
$KUBECTL rollout status deployment/paper -n "$NS" --timeout=180s

ok "Deployed."
