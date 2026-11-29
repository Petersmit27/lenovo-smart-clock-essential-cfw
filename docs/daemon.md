# clockd

`clockd` (`cmd/clockd`) is a replacement for the stock clock face. It stops the stock services that drive the display, then shows the time and weekday, keeps the time synced with its own SNTP client and dims the display with the light sensor. It works without Cast, Google's setup or an internet connection beyond a time server.

It does not start at boot. It runs when started by hand over adb, and a reboot brings back every stock service.

## Building and running

`scripts/clockd_push.sh` builds the binary, copies it to `/data/cfw/clockd`, stops a running `clockd` and starts the new one in the background:

```
scripts/clockd_push.sh            # normal logging
scripts/clockd_push.sh -debug     # also log every display write, light reading and key event
```

By hand, the same steps are:

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath \
    -ldflags="-s -w -X main.buildDate=$(date -u +%F)" -o build/clockd ./cmd/clockd
adb push build/clockd /data/cfw/clockd
adb shell 'cd /data/cfw && setsid nohup ./clockd >>clockd.log 2>&1 </dev/null & sleep 2'
```

The build date is used to recognise a clock that lost its time (see [Time](#time)). Without `-X main.buildDate` it is 2026-01-01.

`clockd` runs in the foreground and logs to standard error, with timestamps in UTC. Started as above, the log is `/data/cfw/clockd.log`. Without `-debug` it gets a few lines per hour; with `-debug` about three lines per second. `killall clockd` stops it.

| Option | Default | Meaning |
|--------|---------|---------|
| `-debug` | off | log every display write, light reading and key event |

It uses about 8 MB of memory and less than 1 % of one CPU core, see [Resource use](#resource-use).

## Settings

`/data/cfw/settings.json` is a flat JSON object. When the file does not exist, `clockd` writes it with the defaults, so every key is there to edit. Keys missing from the file keep their default; an invalid value is logged and replaced by its default. A value of the wrong JSON type (for example `"1"` for `brightness_offset`) rejects the whole file, and the previous settings stay in use. Unknown keys are ignored.

| Key | Type | Default | Meaning |
|-----|------|---------|---------|
| `time_format` | string | `"24h"` | `"24h"`, or `"12h"` with AM/PM |
| `time_zone` | string | `""` | IANA zone name, for example `"Europe/Amsterdam"`. Empty uses the system zone, `/etc/localtime` |
| `time_server` | string | `""` | host name or address of an NTP server. Empty uses the server from DHCP if there is one, otherwise `pool.ntp.org` |
| `brightness_offset` | integer | `0` | shifts the brightness curve by this many steps, -9 to 9 |
| `display_off_below_lux` | number | `0` | turns the display off below this light level in lux; 0 never does |

To change a setting:

```
adb pull /data/cfw/settings.json
# edit settings.json
adb push settings.json /data/cfw/settings.json
```

`clockd` checks the file's modification time and size every second and reloads it when either changes; no restart is needed. A file that is not valid JSON is logged and the previous settings stay in use. `clockd` writes the file atomically (a temporary file in the same directory, `fsync`, rename).

The system zone is what Cast's setup chose, and `America/Los_Angeles` after a factory reset (see [stock-firmware.md](stock-firmware.md#time)). A named zone comes from the clock's `/usr/share/zoneinfo` (2022 data) when it is there, and from the time zone database embedded in `clockd` otherwise, so any IANA name works.

## Display

The display is driven through the two TM1652 chips on `/dev/ttyS2` and `/dev/ttyS3` (protocol and bit map in [hardware.md](hardware.md#clock-display-tm1652)). `clockd` sets both ports to 19200 baud, 8 data bits, odd parity, 1 stop bit, raw, and reads the settings back, so it does not depend on `lenovo_alarm` having configured them.

| Part | Shown |
|------|-------|
| time digits | hours and minutes. In 24-hour format with a leading zero (`07:05`), in 12-hour format without (` 7:05`) |
| colon | lit for the first half of every second |
| AM, PM | in 12-hour format |
| weekday | the icon of the current day |
| mic muted | while the mute switch is on |
| temperature, weather, alarm | blank |

Until the time is valid, the digits show `--:--` with a steady colon, and no weekday or AM/PM.

Both chips are written at least once per second, like the stock firmware, and at once when anything on the display or the brightness changes; with the blinking colon that is every half second. A write is a data frame to each chip, then the brightness byte to each chip, with 5 ms of silence on the line after each, because the TM1652 takes a frame after more than 3 ms of silence.

The `internal/display` package can set every icon of the bit map by name, digits, spaces and dashes on the time digits, the temperature digits (-199 to 199) and the brightness, independently of the clock face.

## Time

### Validity

There is no battery-backed RTC, so after a power cut the clock starts at 2015-01-01 (see [stock-firmware.md](stock-firmware.md#time)).

- At startup, the system time is trusted if it is not before the build date. After a reboot without power loss the time comes from the virtual RTC and is trusted; after a power cut it is 2015 and is not.
- A time that is not trusted becomes valid with the first successful sync.
- A time before the build date is never valid, even after a sync.

### Server

| `time_server` | Servers tried, in order |
|---------------|-------------------------|
| set | that server only |
| empty | the NTP servers from the DHCP lease (option 42), then `pool.ntp.org` |

`dhcpcd` (version 6.8.2) keeps the last DHCP reply for Wi-Fi in `/tmp/dhcp/dhcpcd-wlan0.lease`, as the raw DHCP message. `clockd` reads option 42 from it. The clock's `dhcpcd` has no configuration file, and its embedded option definitions do not request option 42: `strings /bin/dhcpcd` shows `define 42 array ipaddress ntp_servers` without `request`, while routers and DNS servers have it. So a DHCP server only includes it if it sends it unasked (?, not confirmed with a packet capture). `dhcpcd -U wlan0` prints nothing on the clock.

### Sync

`clockd` has its own SNTP client (RFC 4330, version 4, UDP port 123; 5 s for the connection including the DNS lookup, and 5 s for the reply). `sntpd` is stopped (see [Stock services](#stock-services)).

- It syncs at startup and then every hour.
- After a failure it retries after 10 s, then doubles the wait up to 5 minutes, until a sync works.
- When the system time jumps by more than 2 s compared to the monotonic clock, for example after `date -s`, it syncs at once. So does a change of `time_server`.
- A result before the build date counts as a failed sync, so a broken server cannot set the clock back.
- It sets the system time with `settimeofday` when the offset is more than 50 ms, and leaves the clock alone otherwise. The virtual RTC follows the system time: `/sys/class/rtc/rtc0/since_epoch` matched `date +%s` after a sync.

Every sync is logged with the server, the offset and the round trip:

```
time synced with pool.ntp.org: offset -4h18m29.47121s, round trip 7.696ms, clock stepped
```

## Brightness

`clockd` reads the STK3311 light sensor every second (`in_illuminance_raw` x `in_illuminance_scale`, see [hardware.md](hardware.md#light-and-proximity-sensor-stk3311)) and picks a step of this curve:

| Step | From lux | Duty | Current | Brightness byte |
|------|----------|------|---------|-----------------|
| 0 | 0 | 1/16 | 2/8 | `89` |
| 1 | 0.5 | 2/16 | 2/8 | `49` |
| 2 | 1 | 3/16 | 2/8 | `c9` |
| 3 | 2 | 4/16 | 2/8 | `29` |
| 4 | 4 | 4/16 | 4/8 | `2d` |
| 5 | 8 | 6/16 | 4/8 | `6d` |
| 6 | 15 | 10/16 | 4/8 | `5d` |
| 7 | 50 | 12/16 | 6/8 | `3b` |
| 8 | 150 | 15/16 | 6/8 | `fb` |
| 9 | 500 | 15/16 | 8/8 | `ff` |

The curve is anchored on the measurements in [hardware.md](hardware.md): `5d`, the stock brightness, for room light (217 raw at scale 0.1, ~22 lux, from the light sensor table), `89` ("very dim" in the display section) for a dark room, and `ff` ("clearly brighter") for bright light. The steps in between are ordered by duty x current; whether each one looks brighter than the one before was not checked.

- A step changes only when the level is 25 % past the boundary, so the display does not flicker between two steps.
- A new step is applied after three readings in a row agree on it, so the display follows a change of light within 3 s, and one or two odd readings, such as a hand passing over the sensor, do not change it.
- `brightness_offset` moves the result up or down by whole steps, limited to steps 0 and 9.
- With `display_off_below_lux` set, the display turns off (brightness byte `01`) below that level and back on once the level is 25 % above it.

The display's own light changes the reading by at most one count (see [hardware.md](hardware.md#light-and-proximity-sensor-stk3311)), so the brightness does not feed back into it.

Each change of brightness is logged:

```
brightness duty 4/16 current 4/8 (light 6.7 lux, step 4, offset 0)
```

## Stock services

At startup `clockd` stops:

- Cast and Google Assistant, with `/system/chrome/cast_cli stop cast`. This also stops `update_engine` and `crash_uploader`, which Cast's process manager starts.
- `lenovo_alarm`, `local_alarm`, `lenovo_status`, `panel_service`, `input_service`, `mute_service`, `iot_audio`, `audio_source`, `external_control`, `fdr_notify`, `sntpd` and `collectd`, with `stop`.

It logs each one, skips those that are already stopped, and checks that `adbd`, `wpa_supplicant`, `dhcpcd`, `net_mgr`, `watchdog`, `process_monitor` and `sshd` still run. `ota_service`, `bluetoothtbd` and `burning` are left alone.

The services stay stopped after `clockd` exits. `start <name>` brings one back, and a reboot brings back all of them.

## Exit

On `SIGTERM` or `SIGINT`, `clockd` blanks both chips and sets the brightness byte to `01` (display off), so a stopped `clockd` does not leave a time on the display that no longer advances. After `kill -9` the last frame stays. The status LEDs and the night light are not touched.

## Resource use

Measured over 640 s with `-debug` and all the services above stopped:

| Measure | Value |
|---------|-------|
| CPU time | 3.7 s (user 1.6 s, system 2.1 s), 0.6 % of one core |
| memory (`VmRSS`) | 8.3 MB |
| threads | 10 |

During that run Wi-Fi stayed connected (`wpa_state=COMPLETED`) and the clock did not reboot.

## Code

| Path | Content |
|------|---------|
| `cmd/clockd` | the daemon: main loop, clock face, stopping the stock services |
| `internal/display` | frames, digits, icons by name, temperature digits, brightness byte, serial ports |
| `internal/buttons` | `gpio_keypad`: current key state (`EVIOCGKEY`) and key down/up events with timestamps for the four buttons and the mute switch |
| `internal/brightness` | light sensor and brightness curve |
| `internal/timesync` | SNTP client, DHCP lease, periodic sync |
| `internal/settings` | settings file |
| `scripts/clockd_push.sh` | build, install and restart |
