#!/usr/bin/env bash
# Runs the Plex exporter against a fake Plex Media Server on loopback and
# checks what /metrics serves, for a local build or for an image:
#
#   go build -o bin/ ./cmd/plex-exporter
#   scripts/smoke/plex-exporter.sh bin/plex-exporter
#   scripts/smoke/plex-exporter.sh --image plex-exporter:ci
#
# A command gets PLEX_TOKEN, PLEX_URL and PLEX_EXPORTER_LISTEN_ADDRESS in its
# environment. An image runs on the host's network with a read-only root
# filesystem and no capabilities, as the Helm chart runs it. The fake server
# answers with internal/plex/testdata/ only when the token arrives in the
# X-Plex-Token header and in no URL: it takes no query but timespan=6 on
# /statistics/bandwidth, so a token sent any other way fails the check.
# Working files go in a temporary directory that is removed on exit.
set -euo pipefail

if [ "$#" -eq 0 ] || { [ "$1" = --image ] && [ "$#" -ne 2 ]; }; then
  echo "usage: $0 <command that runs the exporter> | --image <image>" >&2
  exit 2
fi
if [ "$1" = --image ]; then
  set -- docker run --rm --network host --read-only --cap-drop ALL \
    -e PLEX_TOKEN -e PLEX_URL -e PLEX_EXPORTER_LISTEN_ADDRESS "$2"
fi

repo="$(cd "$(dirname "$0")/../.." && pwd)"
tmp="$(mktemp -d)"
stub_pid=''
exporter_pid=''
cleanup() {
  for pid in "$exporter_pid" "$stub_pid"; do
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$tmp"
}
trap cleanup EXIT

cat > "$tmp/stub.py" <<'EOF'
import http.server, os, sys, urllib.parse

testdata, token, port_file = sys.argv[1:4]
answers = {
    "/": "root.json",
    "/status/sessions": "sessions.json",
    "/library/sections/all": "sections.json",
    "/library/sections/1/all": "section_1_all.json",
    "/library/sections/2/all": "section_2_all.json",
    "/library/sections/3/all": "section_3_all.json",
    "/statistics/bandwidth": "statistics_bandwidth.json",
}
queries = {"/statistics/bandwidth": "timespan=6"}

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        url = urllib.parse.urlsplit(self.path)
        if url.query != queries.get(url.path, "") or self.headers.get("X-Plex-Token") != token:
            self.send_error(401)
            return
        name = answers.get(url.path)
        if name is None:
            self.send_error(404)
            return
        with open(os.path.join(testdata, name), "rb") as f:
            body = f.read()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass

server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(port_file + ".tmp", "w") as f:
    f.write(str(server.server_address[1]))
os.rename(port_file + ".tmp", port_file)
server.serve_forever()
EOF

token='smoke-test-token'
python3 -I "$tmp/stub.py" "$repo/internal/plex/testdata" "$token" "$tmp/stub.port" &
stub_pid=$!
for _ in $(seq 1 50); do
  [ -s "$tmp/stub.port" ] && break
  kill -0 "$stub_pid" 2>/dev/null || { echo "the fake Plex server exited" >&2; exit 1; }
  sleep 0.1
done
[ -s "$tmp/stub.port" ] || { echo "the fake Plex server never started" >&2; exit 1; }

exporter_port="$(python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')"
base="http://127.0.0.1:$exporter_port"

PLEX_TOKEN="$token" \
PLEX_URL="http://127.0.0.1:$(cat "$tmp/stub.port")" \
PLEX_EXPORTER_LISTEN_ADDRESS="127.0.0.1:$exporter_port" \
  "$@" &
exporter_pid=$!

health=''
for _ in $(seq 1 60); do
  if health="$(curl --fail --silent --max-time 2 "$base/healthz")"; then
    break
  fi
  kill -0 "$exporter_pid" 2>/dev/null || { echo "the exporter exited before answering /healthz" >&2; exit 1; }
  sleep 0.5
done
if [ "$health" != 'ok' ]; then
  echo "/healthz answered '$health', expected ok" >&2
  exit 1
fi

curl --fail --silent --show-error "$base/metrics" > "$tmp/metrics"
failed=0
for line in \
  'plex_up 1' \
  'plex_server_info{version="1.40.2.8395-c67dce28e"} 1' \
  'plex_sessions{kind="directplay",state="playing"} 2' \
  'plex_sessions{kind="transcode",state="buffering"} 1' \
  'plex_sessions_bandwidth_bytes_per_second{location="wan"} 1.375e+06' \
  'plex_library_items{section="Movies",type="movie"} 1234' \
  'plex_sent_bytes_total{location="wan"} 0'; do
  if ! grep --quiet --line-regexp --fixed-strings -e "$line" "$tmp/metrics"; then
    echo "/metrics lacks the line: $line" >&2
    failed=1
  fi
done
if grep --quiet --fixed-strings -e "$token" "$tmp/metrics"; then
  echo "/metrics holds the token" >&2
  failed=1
fi
grep -e '^plex_' "$tmp/metrics"
if [ "$failed" -ne 0 ]; then
  exit 1
fi
echo "smoke check passed"
