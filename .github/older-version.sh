#!/usr/bin/env bash
#
# The previous release must run on a database that this one has changed: that
# is how a failed update goes back.
#
#   older-version.sh NAME=OLD_IMAGE -- NAME=NEW_IMAGE
#
# The old version makes a database with sample data, the new one takes it
# over, then the old one has to start on it again, sign someone in, show the
# paper and save a change.
set -euo pipefail

old="${1#*=}" new="${3#*=}"
[[ $# == 3 && "$2" == -- ]] || { echo "usage: older-version.sh NAME=OLD -- NAME=NEW" >&2; exit 1; }
id="paper-older-version-$$"
port="${PORT:-18099}"
url="http://127.0.0.1:$port/paper"
jar="$(mktemp)"
trap 'docker rm -f "$id" >/dev/null 2>&1; docker volume rm "$id" >/dev/null 2>&1; rm -f "$jar"' EXIT
docker volume create "$id" >/dev/null

# try IMAGE: run it on the database and use it.
try() {
    local page
    docker rm -f "$id" >/dev/null 2>&1 || true
    docker run -d --name "$id" -p "127.0.0.1:$port:8080" -v "$id:/var/lib/paper" \
        -e PAPER_DEMO=true -e PAPER_SECURE_COOKIES=false "$1" >/dev/null
    if ! curl -fsS --retry 30 --retry-delay 1 --retry-all-errors "$url/healthz" >/dev/null 2>&1; then
        echo "::error::$1 doesn't start on this database" >&2
        docker logs "$id" >&2
        return 1
    fi
    curl -fsS -o /dev/null -c "$jar" --data "username=demo&password=demo-password" "$url/login"
    for page in / /settings/interests /settings/sources /settings/preferences /settings/google /settings/ai; do
        [[ "$(curl -sS -o /dev/null -w '%{http_code}' -b "$jar" "$url$page")" == 200 ]] ||
            { echo "::error::$1 fails on $page with this database" >&2; docker logs "$id" >&2; return 1; }
    done
    [[ "$(curl -sS -o /dev/null -w '%{redirect_url}' -b "$jar" --data-urlencode "name=Check $RANDOM" --data weight=1 "$url/settings/topics/add")" == *saved=* ]] ||
        { echo "::error::$1 can't save with this database" >&2; docker logs "$id" >&2; return 1; }
    echo "ok: $1"
}
try "$old"
try "$new"
try "$old"
