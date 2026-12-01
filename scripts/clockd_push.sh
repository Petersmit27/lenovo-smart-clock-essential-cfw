#!/usr/bin/env bash
# Build clockd, install it as /data/cfw/clockd and restart it in the background, logging to /data/cfw/clockd.log.
# Usage: scripts/clockd_push.sh [extra clockd arguments, e.g. -debug]
set -euo pipefail

cd "$(dirname "$0")/.."
mkdir -p build
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath \
    -ldflags="-s -w -X main.buildDate=$(date -u +%F)" -o build/clockd ./cmd/clockd

clock() {
    adb shell "$1" < /dev/null | tr -d '\r'
}

clock 'mkdir -p /data/cfw'
adb push -q build/clockd /data/cfw/clockd.new
clock 'chmod 755 /data/cfw/clockd.new && mv /data/cfw/clockd.new /data/cfw/clockd
    if pidof clockd >/dev/null; then
        killall clockd
        for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done
    fi'
clock "pidof clockd >/dev/null || { cd /data/cfw && setsid nohup ./clockd $* >>clockd.log 2>&1 </dev/null & sleep 2; }"
clock 'pidof clockd >/dev/null && echo "clockd running, pid $(pidof clockd)" || { echo "clockd is not running"; tail -n 20 /data/cfw/clockd.log; exit 1; }'
