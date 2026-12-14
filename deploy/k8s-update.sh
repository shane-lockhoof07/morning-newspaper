#!/usr/bin/env bash
#
# Apply the paper's manifests on a single-node k3s cluster and run a released
# version of it. Nothing is built here: the images come from ghcr.io.
#
#   deploy/k8s-update.sh --version v1.2.0         install or move to a release
#   deploy/k8s-update.sh                          apply the manifests, keep the
#                                                 version that runs now
#   deploy/k8s-update.sh --overlay ../my/overlay  your hostname, storage and AI computer
#
# Check out the same version of this repo first (git checkout v1.2.0), so that
# the manifests fit. Moving to another version does not back up: see README.
#
# First time? Create the Secret (deploy/k8s/secrets.example.yaml).
#
set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NS="paper"
OVERLAY="$REPO/deploy/k8s/base"
IMAGE="ghcr.io/shane-lockhoof07/morning-newspaper"
VERSION=""

KUBECTL="${KUBECTL:-}"
if [[ -z "$KUBECTL" ]]; then
    KUBECTL="kubectl"
    [[ -r /etc/rancher/k3s/k3s.yaml ]] || KUBECTL="sudo kubectl"
fi

usage() { sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'; }

while [[ $# -gt 0 ]]; do
    case "$1" in
        --overlay) OVERLAY="$(cd "$2" && pwd)"; shift 2 ;;
        --version) VERSION="$2"; shift 2 ;;
        -h|--help) usage; exit 0 ;;
        *) echo "Unknown argument: $1" >&2; usage; exit 1 ;;
    esac
done

if ! $KUBECTL get secret paper-secrets -n "$NS" >/dev/null 2>&1; then
    echo "Secret paper-secrets is missing in namespace $NS: see deploy/k8s/secrets.example.yaml" >&2
    exit 1
fi

# What runs now, with its digest if it has one (an Update button puts it there).
running="$($KUBECTL get deployment paper -n "$NS" --ignore-not-found \
    -o 'jsonpath={.spec.template.spec.containers[?(@.name=="paper")].image}')"
if [[ -n "$VERSION" ]]; then
    [[ "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] ||
        { echo "--version is like v1.2.0" >&2; exit 1; }
    image="$IMAGE:$VERSION"
    [[ "$running" != "$image@"* ]] || image="$running"
elif [[ "$running" == "$IMAGE:v"* ]]; then
    image="$running"
else
    echo "No released version runs here yet (${running:-nothing does}): pass --version." >&2
    echo "Releases: https://github.com/shane-lockhoof07/morning-newspaper/releases" >&2
    exit 1
fi

echo "Applying $OVERLAY with $image"
manifests="$($KUBECTL kustomize --load-restrictor=LoadRestrictionsNone "$OVERLAY")"
manifests="${manifests//"$IMAGE:latest"/$image}"
# Every one of them, or the containers would run different versions.
if [[ -n "$(grep -F "$IMAGE" <<<"$manifests" | grep -vF "image: $image")" ]]; then
    echo "The manifests name another version of $IMAGE; leave it at :latest there." >&2
    exit 1
fi
$KUBECTL apply -f - <<<"$manifests"

# The same image doesn't restart by itself, but a Secret may have changed.
[[ "$image" != "$running" ]] || $KUBECTL rollout restart deployment/paper -n "$NS"
$KUBECTL rollout status deployment/paper -n "$NS" --timeout=300s
echo "Deployed $image"
