#!/usr/bin/env bash
set -euo pipefail
package=$1
version=$2
smoke=$(mktemp -d)
pid=
cleanup() {
    if [[ -n $pid ]]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    rm -rf -- "$smoke"
}
trap cleanup EXIT
tar -xzf "$package" -C "$smoke"
app="$smoke/OPCUAAIStudio-$version-linux-amd64/opcua-ai-studio"
test "$("$app" -version)" = "$version"
"$app" -no-browser -port 0 -record-dir "$smoke/records" > "$smoke/startup.log" 2>&1 &
pid=$!
url=
for attempt in {1..50}; do
    url=$(sed -n 's/.*\(http:\/\/127\.0\.0\.1:[0-9]*\/\).*/\1/p' "$smoke/startup.log")
    [[ -z $url ]] || break
    sleep 0.1
done
test -n "$url" || { cat "$smoke/startup.log"; exit 1; }
curl -fsS --max-time 15 "$url" > "$smoke/index.html"
grep -q 'OPC UA AI Studio' "$smoke/index.html"
curl -fsS --max-time 30 -H 'Content-Type: application/json' -d '{}' "${url}api/demo/start" > "$smoke/demo.json"
grep -q '"integer":"42"' "$smoke/demo.json"
kill -TERM "$pid"
wait "$pid"
pid=
