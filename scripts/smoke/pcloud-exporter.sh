#!/usr/bin/env bash
# Runs the pCloud exporter against a fake pCloud API on loopback and checks
# what /metrics serves, for a local build or for an image:
#
#   go build -o bin/ ./cmd/pcloud-exporter
#   scripts/smoke/pcloud-exporter.sh bin/pcloud-exporter
#   scripts/smoke/pcloud-exporter.sh --image pcloud-exporter:ci
#
# A command gets PCLOUD_ACCESS_TOKEN, PCLOUD_API_URL and
# PCLOUD_EXPORTER_LISTEN_ADDRESS in its environment. An image runs on the
# host's network with a read-only root filesystem and no capabilities, as the
# Helm chart runs it. The fake API answers with
# internal/pcloud/testdata/userinfo_ok.json only when it receives that token,
# so a token that doesn't arrive fails the check. Working files go in a
# temporary directory that is removed on exit.
set -euo pipefail

if [ "$#" -eq 0 ] || { [ "$1" = --image ] && [ "$#" -ne 2 ]; }; then
  echo "usage: $0 <command that runs the exporter> | --image <image>" >&2
  exit 2
fi
if [ "$1" = --image ]; then
  set -- docker run --rm --network host --read-only --cap-drop ALL \
    -e PCLOUD_ACCESS_TOKEN -e PCLOUD_API_URL -e PCLOUD_EXPORTER_LISTEN_ADDRESS "$2"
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
import http.server, sys, urllib.parse

ok_path, failed_path, token, port_file = sys.argv[1:5]

class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        length = int(self.headers.get("Content-Length", 0))
        form = urllib.parse.parse_qs(self.rfile.read(length).decode())
        if self.path != "/userinfo":
            self.send_error(404)
            return
        good = form.get("access_token") == [token]
        with open(ok_path if good else failed_path, "rb") as f:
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
__import__("os").rename(port_file + ".tmp", port_file)
server.serve_forever()
EOF

token='smoke-test-token'
python3 -I "$tmp/stub.py" \
  "$repo/internal/pcloud/testdata/userinfo_ok.json" \
  "$repo/internal/pcloud/testdata/userinfo_login_failed.json" \
  "$token" "$tmp/stub.port" &
stub_pid=$!
for _ in $(seq 1 50); do
  [ -s "$tmp/stub.port" ] && break
  kill -0 "$stub_pid" 2>/dev/null || { echo "the fake pCloud API exited" >&2; exit 1; }
  sleep 0.1
done
[ -s "$tmp/stub.port" ] || { echo "the fake pCloud API never started" >&2; exit 1; }

exporter_port="$(python3 -I -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')"
base="http://127.0.0.1:$exporter_port"

PCLOUD_ACCESS_TOKEN="$token" \
PCLOUD_API_URL="http://127.0.0.1:$(cat "$tmp/stub.port")" \
PCLOUD_EXPORTER_LISTEN_ADDRESS="127.0.0.1:$exporter_port" \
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
for line in 'pcloud_up 1' 'pcloud_quota_bytes 2.199023255552e+12' 'pcloud_used_bytes 1.234567890123e+12'; do
  if ! grep --quiet --line-regexp --fixed-strings -e "$line" "$tmp/metrics"; then
    echo "/metrics lacks the line: $line" >&2
    failed=1
  fi
done
if grep --quiet --fixed-strings -e "$token" "$tmp/metrics"; then
  echo "/metrics holds the access token" >&2
  failed=1
fi
grep -e '^pcloud_' "$tmp/metrics"
if [ "$failed" -ne 0 ]; then
  exit 1
fi
echo "smoke check passed"
