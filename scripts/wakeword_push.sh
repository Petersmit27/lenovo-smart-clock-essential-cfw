#!/usr/bin/env bash
# Install the wake word helper and its models on the clock: /data/cfw/bin/wakeword and /data/cfw/bin/wakeword-models. clockd picks them up within a few seconds.
# Usage: scripts/wakeword_push.sh [clockd-wakeword.tar.gz, default build/clockd-wakeword.tar.gz from scripts/build_wakeword.sh]
set -euo pipefail

cd "$(dirname "$0")/.."

archive=${1:-build/clockd-wakeword.tar.gz}
[[ -f $archive ]] || { echo "$archive does not exist: build it with scripts/build_wakeword.sh" >&2; exit 1; }
tar -tzf "$archive" | grep -x wakeword >/dev/null || { echo "$archive holds no wakeword helper" >&2; exit 1; }

clock() {
    adb shell "$1" < /dev/null | tr -d '\r'
}

adb push "$archive" /data/cfw/wakeword.tar.gz >/dev/null
clock 'set -e
    mkdir -p /data/cfw/bin
    cd /data/cfw/bin
    rm -rf wakeword.new
    mkdir wakeword.new
    unpacked=yes
    busybox tar -xzf /data/cfw/wakeword.tar.gz -C wakeword.new || unpacked=no
    rm /data/cfw/wakeword.tar.gz
    if test $unpacked = no || ! test -f wakeword.new/wakeword || ! test -d wakeword.new/wakeword-models; then rm -rf wakeword.new; exit 1; fi
    rm -rf wakeword-models.prev
    if test -d wakeword-models; then mv wakeword-models wakeword-models.prev; fi
    mv wakeword.new/wakeword-models wakeword-models
    mv wakeword.new/wakeword wakeword
    rm -rf wakeword.new wakeword-models.prev
    sync
    echo installed' | grep -x installed >/dev/null || { echo "installing on the clock failed" >&2; exit 1; }
clock 'ls -l /data/cfw/bin/wakeword /data/cfw/bin/wakeword-models'
