#!/usr/bin/env bash
# Build clockd, install it as /data/cfw/clockd and restart it in the background, logging to /data/cfw/clockd.log.
# Usage: scripts/clockd_push.sh [extra clockd arguments, e.g. -debug]
set -euo pipefail

cd "$(dirname "$0")/.."

clock() {
    adb shell "$1" < /dev/null | tr -d '\r'
}
fail() {
    echo "$*" >&2
    exit 1
}

serial=$(adb get-serialno 2>/dev/null || true)
if [[ $serial == *:* ]] && ! clock 'grep -Eq "\"developer_access\":[[:space:]]*true" /data/cfw/settings.json 2>/dev/null && echo yes' | grep -q yes; then
    fail "adb is connected over the network and developer access is off on the clock, so this build would close adb over the network: use USB, or switch developer access on in the web UI (Settings) first"
fi

mkdir -p build
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath \
    -ldflags="-s -w -X main.buildDate=$(date -u +%F)" -o build/clockd ./cmd/clockd

clock 'mkdir -p /data/cfw'
adb push build/clockd /data/cfw/clockd.new >/dev/null
clock 'chmod 755 /data/cfw/clockd.new && mv /data/cfw/clockd.new /data/cfw/clockd
    if pidof clockd >/dev/null; then
        killall clockd
        for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done
    fi'
# The new clockd restarts adbd when developer access is off, which ends this adb session, so the restart runs detached on the clock.
clock "setsid nohup sh -c 'if grep -q clockd /system/bin/ota; then stop ota_service; fi
    killall -9 clockd 2>/dev/null
    sleep 1
    cd /data/cfw && setsid nohup ./clockd $* >>clockd.log 2>&1 </dev/null &
    sleep 2
    if grep -q clockd /system/bin/ota; then start ota_service; fi' >/dev/null 2>&1 </dev/null & sleep 1"
sleep 6
adb wait-for-device
clock 'pidof clockd >/dev/null && echo "clockd running, pid $(pidof clockd)" || { echo "clockd is not running"; tail -n 20 /data/cfw/clockd.log; exit 1; }'
