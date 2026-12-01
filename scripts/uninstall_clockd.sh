#!/usr/bin/env bash
# Undo scripts/install_clockd.sh: stop clockd, put the original /system/bin/ota and /system/etc/dnsmasq.conf back and remove the clockd binaries. Settings and log stay in /data/cfw.
# Usage: scripts/uninstall_clockd.sh
set -euo pipefail

clock() {
    adb shell "$1" < /dev/null | tr -d '\r'
}
fail() {
    echo "$*" >&2
    exit 1
}

clock 'test -f /system/bin/ota.orig && echo yes' | grep -q yes || fail "/system/bin/ota.orig is missing, nothing to undo"
dnsmasq=false
if clock 'test -f /system/etc/dnsmasq.conf.orig && echo yes' | grep -q yes; then
    dnsmasq=true
elif clock 'grep -q "^address=" /system/etc/dnsmasq.conf && echo yes' | grep -q yes; then
    fail "/system/etc/dnsmasq.conf is the captive portal configuration, but dnsmasq.conf.orig is missing, nothing changed"
fi
trap "clock 'rm -f /system/bin/ota.new /system/etc/dnsmasq.conf.new'" EXIT
clock 'cp -p /system/bin/ota.orig /system/bin/ota.new'
[[ $(clock 'md5sum /system/bin/ota.new | cut -d" " -f1') == $(clock 'md5sum /system/bin/ota.orig | cut -d" " -f1') ]] ||
    fail "the copy of ota.orig differs, nothing changed"
restore_dnsmasq=true
if $dnsmasq; then
    clock 'cp -p /system/etc/dnsmasq.conf.orig /system/etc/dnsmasq.conf.new'
    [[ $(clock 'md5sum /system/etc/dnsmasq.conf.new | cut -d" " -f1') == $(clock 'md5sum /system/etc/dnsmasq.conf.orig | cut -d" " -f1') ]] ||
        fail "the copy of dnsmasq.conf.orig differs, nothing changed"
    restore_dnsmasq='mv /system/etc/dnsmasq.conf.new /system/etc/dnsmasq.conf && rm /system/etc/dnsmasq.conf.orig'
fi
clock "killall clockd 2>/dev/null
    for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done
    stop ota_service
    mv /system/bin/ota.new /system/bin/ota
    rm /system/bin/ota.orig /system/bin/clockd
    rm -f /data/cfw/clockd /data/cfw/clockd.prev /data/cfw/clockd.failed
    $restore_dnsmasq
    start ota_service
    md5sum /system/bin/ota
    df /system"
echo "the stock ota is back; reboot the clock to start the other stock services again"
