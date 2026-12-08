#!/usr/bin/env bash
# Build clockd and install it to start at boot: /data/cfw/clockd, a fallback copy in /system/bin/clockd, scripts/clockd_start.sh in place of /system/bin/ota (the original is kept as ota.orig) and scripts/dnsmasq.conf in place of /system/etc/dnsmasq.conf (kept as dnsmasq.conf.orig).
# Usage: scripts/install_clockd.sh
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

need_kb=$(( $(stat -c %s build/clockd) / 1024 + 4096 ))
free_kb=$(clock 'df /system' | awk 'NR == 2 { print $4 }')
(( free_kb >= need_kb )) || fail "/system has $free_kb KB free, $need_kb KB are needed"

if clock 'test -f /system/bin/ota.orig && echo yes' | grep -q yes; then
    echo "/system/bin/ota.orig exists, keeping it"
elif clock 'grep -q clockd /system/bin/ota && echo yes' | grep -q yes; then
    fail "/system/bin/ota is already the start script, but ota.orig is missing"
else
    clock 'cp -p /system/bin/ota /system/bin/ota.orig'
    [[ $(clock 'md5sum /system/bin/ota | cut -d" " -f1') == $(clock 'md5sum /system/bin/ota.orig | cut -d" " -f1') ]] ||
        fail "the copy /system/bin/ota.orig differs from /system/bin/ota"
    echo "kept the original as /system/bin/ota.orig"
fi

if clock 'test -f /system/etc/dnsmasq.conf.orig && echo yes' | grep -q yes; then
    echo "/system/etc/dnsmasq.conf.orig exists, keeping it"
elif clock 'grep -q "^address=" /system/etc/dnsmasq.conf && echo yes' | grep -q yes; then
    fail "/system/etc/dnsmasq.conf is already the captive portal configuration, but dnsmasq.conf.orig is missing"
else
    clock 'cp -p /system/etc/dnsmasq.conf /system/etc/dnsmasq.conf.orig'
    [[ $(clock 'md5sum /system/etc/dnsmasq.conf | cut -d" " -f1') == $(clock 'md5sum /system/etc/dnsmasq.conf.orig | cut -d" " -f1') ]] ||
        fail "the copy /system/etc/dnsmasq.conf.orig differs from /system/etc/dnsmasq.conf"
    echo "kept the original as /system/etc/dnsmasq.conf.orig"
fi

clock 'mkdir -p /data/cfw'
trap "clock 'rm -f /system/bin/ota.new /system/bin/clockd.new /system/etc/dnsmasq.conf.new /data/cfw/clockd.new'" EXIT
adb push build/clockd /data/cfw/clockd.new >/dev/null
adb push scripts/clockd_start.sh /system/bin/ota.new >/dev/null
adb push scripts/dnsmasq.conf /system/etc/dnsmasq.conf.new >/dev/null
clock 'chmod 755 /data/cfw/clockd.new /system/bin/ota.new
    chmod 644 /system/etc/dnsmasq.conf.new
    cp /data/cfw/clockd.new /system/bin/clockd.new && chmod 755 /system/bin/clockd.new'
[[ $(clock 'md5sum /system/bin/clockd.new | cut -d" " -f1') == $(md5sum build/clockd | cut -d" " -f1) ]] ||
    fail "the copy /system/bin/clockd.new differs from build/clockd"
clock 'mv /system/bin/clockd.new /system/bin/clockd
    mv /data/cfw/clockd.new /data/cfw/clockd
    mv /system/bin/ota.new /system/bin/ota
    mv /system/etc/dnsmasq.conf.new /system/etc/dnsmasq.conf
    killall clockd 2>/dev/null
    for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done'
# The new clockd restarts adbd when developer access is off, which ends this adb session, so the service restart runs detached on the clock.
clock "setsid nohup sh -c 'stop ota_service; start ota_service' >/dev/null 2>&1 </dev/null & sleep 1"
sleep 6
adb wait-for-device
clock 'df /system'
clock 'pidof clockd >/dev/null && echo "clockd running, pid $(pidof clockd)" || { echo "clockd is not running"; tail -n 20 /data/cfw/clockd.log; exit 1; }'
