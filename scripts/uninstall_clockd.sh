#!/usr/bin/env bash
# Undo scripts/install_clockd.sh: stop clockd, put the original /system/bin/ota back and remove the clockd binaries. Settings and log stay in /data/cfw.
# Usage: scripts/uninstall_clockd.sh
set -euo pipefail

clock() {
    adb shell "$1" < /dev/null | tr -d '\r'
}

clock 'test -f /system/bin/ota.orig && echo yes' | grep -q yes || { echo "/system/bin/ota.orig is missing, nothing to undo" >&2; exit 1; }
clock 'killall clockd 2>/dev/null
    for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done
    stop ota_service
    cp -p /system/bin/ota.orig /system/bin/ota.new'
[[ $(clock 'md5sum /system/bin/ota.new | cut -d" " -f1') == $(clock 'md5sum /system/bin/ota.orig | cut -d" " -f1') ]] ||
    { echo "the copy of ota.orig differs, nothing changed" >&2; exit 1; }
clock 'mv /system/bin/ota.new /system/bin/ota
    rm /system/bin/ota.orig /system/bin/clockd
    rm -f /data/cfw/clockd /data/cfw/clockd.prev /data/cfw/clockd.failed
    start ota_service
    md5sum /system/bin/ota
    df /system'
echo "the stock ota is back; reboot the clock to start the other stock services again"
