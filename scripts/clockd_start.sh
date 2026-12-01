#!/system/bin/sh
# Starts clockd and keeps it running; installed as /system/bin/ota by scripts/install_clockd.sh, run by init as ota_service.
dir=/data/cfw
fallback=/system/bin/clockd

say() {
    echo "$(date -u '+%Y/%m/%d %H:%M:%S') start: $*" >> $log
}
uptime_s() {
    cut -d. -f1 /proc/uptime
}

quick_exits=0
while true; do
    mkdir -p $dir 2> /dev/null
    log=$dir/clockd.log
    touch $log 2> /dev/null || log=/dev/null
    while pidof clockd > /dev/null; do
        sleep 5
    done
    if test $quick_exits -ge 3 && test -f $dir/clockd.prev; then
        say "$dir/clockd failed 3 times in a row within 60 s of starting, going back to clockd.prev"
        mv $dir/clockd $dir/clockd.failed
        mv $dir/clockd.prev $dir/clockd
        quick_exits=0
    fi
    bin=$dir/clockd
    if test $quick_exits -ge 3 || ! test -x $bin; then
        bin=$fallback
    fi
    if test "$(cat $log 2> /dev/null | wc -c)" -gt 1000000; then
        mv $log $log.old
    fi
    started=$(uptime_s)
    say "starting $bin, $started s after boot"
    $bin >> $log 2>&1
    status=$?
    ran=$(($(uptime_s) - started))
    say "$bin exited with status $status after $ran s"
    if test $status -ne 0 && test $ran -lt 60; then
        quick_exits=$((quick_exits + 1))
    else
        quick_exits=0
    fi
    if test $quick_exits -ge 6; then
        sleep 60
    else
        sleep 5
    fi
done
