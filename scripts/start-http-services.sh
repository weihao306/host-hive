#!/usr/bin/env bash
# Start a set of simple HTTP services with python3 on a test machine.
#
# Usage:
#   ./start-http-services.sh [port_start] [count]
#   ./start-http-services.sh stop
#
# Defaults: 3 services starting at port 8001, bound to 0.0.0.0.
# Each service serves a distinct index.html from ~/http-services/webN,
# logs to server.log, and writes its PID to server.pid.
#
# Requirements: bash, python3, curl (for verification).

set -euo pipefail

BASE_DIR="$HOME/http-services"
PORT_START=8001
COUNT=3

action="${1:-start}"
if [ "$action" = "stop" ]; then
  stopped=0
  for pidfile in "$BASE_DIR"/web*/server.pid; do
    [ -f "$pidfile" ] || continue
    pid="$(cat "$pidfile")"
    if kill "$pid" 2>/dev/null; then
      echo "stopped PID $pid ($pidfile)"
      stopped=1
    fi
    rm -f "$pidfile"
  done
  [ "$stopped" = 1 ] || echo "no running services found"
  exit 0
fi

if [ "$#" -ge 2 ]; then
  PORT_START="$1"
  COUNT="$2"
elif [ "$#" -ge 1 ]; then
  PORT_START="$1"
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "ERROR: python3 is required but not installed" >&2
  exit 1
fi

hostname="$(hostname)"

for i in $(seq 1 "$COUNT"); do
  port=$((PORT_START + i - 1))
  dir="$BASE_DIR/web$i"

  # Stop previous instance on this slot if the PID file is still valid.
  if [ -f "$dir/server.pid" ]; then
    old_pid="$(cat "$dir/server.pid")"
    kill "$old_pid" 2>/dev/null || true
    sleep 0.2
  fi

  mkdir -p "$dir"
  echo "hello from web$i ($hostname, port $port)" > "$dir/index.html"

  nohup python3 -m http.server "$port" --bind 0.0.0.0 --directory "$dir" \
    > "$dir/server.log" 2>&1 &
  echo $! > "$dir/server.pid"
  echo "started web$i on 0.0.0.0:$port (PID $(cat "$dir/server.pid"))"
done

sleep 1
fail=0
for i in $(seq 1 "$COUNT"); do
  port=$((PORT_START + i - 1))
  if body="$(curl -sf --max-time 3 "http://127.0.0.1:$port/")"; then
    echo "verify $port OK: $body"
  else
    echo "verify $port FAILED" >&2
    fail=1
  fi
done
exit "$fail"
