#!/usr/bin/env bash
# Dump every MTD partition of the clock over adb and verify each dump against an on-device checksum.
# The stock adbd has no exec-out and adb shell uses a pty, so each dump is staged in /dev/shm and pulled.
set -euo pipefail

out="${1:-dumps/flash-$(date +%Y%m%d-%H%M%S)}"
stage=/dev/shm/mtd.bin
mkdir -p "$out"

adb shell cat /proc/mtd < /dev/null | tr -d '\r' > "$out/proc_mtd.txt"
adb shell cat /proc/cmdline < /dev/null | tr -d '\r' > "$out/cmdline.txt"
: > "$out/md5sums.txt"

grep -oE '^mtd[0-9]+: [0-9a-f]+ [0-9a-f]+ "[^"]+"' "$out/proc_mtd.txt" | while read -r dev size _ name; do
    dev="${dev%:}"
    name="${name//\"/}"
    file="$out/$dev-$name.bin"

    echo "== $dev ($name, $((16#$size / 1024)) KiB)"
    adb shell "dd if=/dev/mtd/${dev}ro of=$stage bs=4096 2>&1 | grep -v records" < /dev/null | tr -d '\r' | sed 's/^/   /'
    remote=$(adb shell "md5sum $stage" < /dev/null | cut -d' ' -f1)
    adb pull "$stage" "$file" < /dev/null > /dev/null
    adb shell "rm -f $stage" < /dev/null
    local_sum=$(md5sum "$file" | cut -d' ' -f1)

    if [[ "$remote" == "$local_sum" && $(stat -c %s "$file") -eq $((16#$size)) ]]; then
        echo "   ok $local_sum ($(stat -c %s "$file") bytes)"
    else
        echo "   MISMATCH remote=$remote local=$local_sum size=$(stat -c %s "$file") expected=$((16#$size))"
    fi
    echo "$local_sum  $dev-$name.bin" >> "$out/md5sums.txt"
done
