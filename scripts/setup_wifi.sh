#!/usr/bin/env bash
# Configure the clock's Wi-Fi over adb, without the Google Home app.
# Usage: scripts/setup_wifi.sh <ssid> <password or 64-digit hex PSK> [country code]
set -euo pipefail

if [[ $# -lt 2 || $# -gt 3 ]]; then
    echo "usage: $0 <ssid> <password> [country code, default NL]" >&2
    exit 2
fi

ssid=$1
password=$2
country=${3:-NL}

if [[ $password =~ ^[0-9a-fA-F]{64}$ ]]; then
    psk=$password
elif [[ ${#password} -ge 8 && ${#password} -le 63 ]]; then
    psk="\"$password\""
else
    echo "the password must be 8 to 63 characters, or a 64-digit hex PSK" >&2
    exit 2
fi
if [[ $ssid == *'"'* || $password == *'"'* ]]; then
    echo "double quotes in the SSID or password are not supported" >&2
    exit 2
fi

conf=$(mktemp)
trap 'rm -f "$conf"' EXIT
cat > "$conf" <<EOF
ctrl_interface=/data/wifi
update_config=1
country=$country

network={
	ssid="$ssid"
	scan_ssid=1
	psk=$psk
	key_mgmt=WPA-PSK
}
EOF

adb push -q "$conf" /data/wifi/wpa_supplicant.conf.new
adb shell 'cd /data/wifi &&
    if test -f wpa_supplicant.conf; then cp wpa_supplicant.conf wpa_supplicant.conf.bak; fi &&
    chown wifi:wifi wpa_supplicant.conf.new && chmod 600 wpa_supplicant.conf.new &&
    mv wpa_supplicant.conf.new wpa_supplicant.conf &&
    wpa_cli -p /data/wifi -i wlan0 reconfigure' < /dev/null | tr -d '\r'

for _ in $(seq 1 30); do
    state=$(adb shell 'wpa_cli -p /data/wifi -i wlan0 status' < /dev/null | tr -d '\r' | grep '^wpa_state=' || true)
    if [[ $state == wpa_state=COMPLETED ]]; then
        ip=$(adb shell 'ifconfig wlan0' < /dev/null | tr -d '\r' | grep -oE 'inet addr:[0-9.]+' | cut -d: -f2 || true)
        echo "connected${ip:+, address $ip}"
        exit 0
    fi
    sleep 1
done
echo "not connected after 30 s (${state:-no state}); the previous config is in /data/wifi/wpa_supplicant.conf.bak" >&2
exit 1
