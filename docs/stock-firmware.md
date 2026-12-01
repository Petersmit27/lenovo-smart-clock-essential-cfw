# Stock firmware

Cast firmware `1.56.310669` (beta channel), build fingerprint `Amlogic/s420/s420:1.56/1.56/1.56.3.0.3:eng/test-keys`: an engineering build of Amlogic's `s420` reference board, signed with test keys.

## Network services

Scanned from the LAN with `factory_mode=1`:

| Port | Notes |
|------|-------|
| 22/tcp | SSH (Dropbear), see below |
| 8008/tcp | Cast HTTP API, `/setup/eureka_info` answers unauthenticated |
| 8009/tcp | Cast v2 (TLS) |
| 8443/tcp | Cast HTTPS |
| 8012, 9000, 10001, 10007, 10101/tcp | Cast / Assistant services, not investigated |
| 5555/tcp | adb, only with `factory_mode=0` |

21/tcp can show as open in such a scan, but that comes from the scanning network, not the clock: the same port shows as open on every address, including hosts on the internet. `tcpdump` on the clock shows it answering a connection to port 21 with a reset, the same as for the closed port 23.

### SSH

`sshd` is Dropbear 2020.80 (`/usr/bin/sshd` -> `dropbearmulti`), started from `init.rc` as `/usr/bin/sshd -G -r /etc/rsa_host_key -F`. This build has a non-standard `-G` option; its `-h` output describes it as "Allow blank password logins".

- With `factory_mode=1` it accepts TCP connections and closes them before sending a banner (`kex_exchange_identification: read: Connection reset by peer`), also after relocking the clock.
- With `factory_mode=0` it completes the handshake and logs in as `root` without any password: OpenSSH reports `Authenticated ... using "none"` and `id` returns `uid=0(root)`.

How Dropbear decides between the two is not known (?). Dropbear itself has no such check in the source that Lenovo published, but that source is version 2016.74, older than the binary. The binary reads the Android property `ro.product.release.track`, which the published source does not do.

## System

- Kernel `Linux 4.9.113` aarch64, built 2022.
- Userspace is 32-bit ARM (EABI5); our own code targets static `armv7`.
- Android-style boot image with a ramfs root (`rootfstype=ramfs init=/init`). `/init.rc` lives in the ramdisk.
- `/bin`, `/etc`, `/usr` and `/chrome` are symlinks into `/system`, so almost every service binary lives on `/system`. Only `/init.rc`, `/sbin`, `/setup` and `/lib` (with the kernel modules) are in the ramdisk.
- A/B slots for `boot` and `system`, booted from `_a`.
- `/system` is UBIFS mounted read-write. UBIFS cannot use dm-verity. A file written to `/system` survived a reboot.
- With A/B slots, an update probably writes the inactive slot and switches to it, which would undo changes to `/system` (?).
- `strace`, `gdbserver` and `tcpdump` are installed. There is no `python`, `stty` or `file`; busybox `dd` has no `conv=`.
- About 300 MB of the 480 MB RAM is free with the stock services running.

## Flash partitions

MTD device nodes are in `/dev/mtd/` (`mtdN` and read-only `mtdNro`).

| MTD | Name | Size | Content |
|-----|------|------|---------|
| mtd0 | bootloader | 4 MiB | Amlogic bootloader |
| mtd1 | tpl | 8 MiB | |
| mtd2 | misc | 1 MiB | |
| mtd3 | boot_a | 16 MiB | Android boot image |
| mtd4 | boot_b | 16 MiB | Android boot image |
| mtd5 | system_a | 160 MiB | UBI, ubifs `/system` |
| mtd6 | system_b | 160 MiB | UBI, ubifs |
| mtd7 | factory | 16 MiB | UBI, ubifs `/factory` |
| mtd8 | data | 119 MiB | UBI, ubifs `/data` and `/cache` |

### Backup

`scripts/backup_flash.sh [output dir]` reads every partition with `dd` from the read-only nodes, stages it in `/dev/shm`, pulls it and compares the on-device MD5 and the size. All partitions verify except `mtd0`: the kernel driver returns `read error: No such device` after 1044480 bytes. Read the bootloader through U-Boot if it is ever needed. The device's `nanddump` fails on every partition (`mtd_get_dev_info failed`).

The MD5 comparison only proves the transfer. Reads are repeatable: read again after a reboot, `tpl`, `misc`, `boot_a`, `boot_b` and `system_b` give the same MD5 as the backup. `factory` differs, because it is mounted read-write. `system_a`, `factory` and `data` are mounted while they are dumped, so their dumps are not consistent snapshots.

Restoring has not been tried. Writing a raw UBI image back needs `flash_erase` and `nandwrite` rather than `dd`, and does not handle bad blocks that have moved since the dump.

## Services

From `/init.rc`:

| Service | Binary | Role |
|---------|--------|------|
| `cast_receiver` | `/system/chrome/cast_cli` -> `cast_shell` | Cast and Google Assistant; the largest memory user (its five processes add up to ~290 MB RSS, which overcounts shared memory). Runs as user `chrome` with groups `chrome graphics wifi net_mgr watchdog log panel metrics mdns audio inet root net_bt_stack led`. On writable `/system`. |
| `ota_service` | `/bin/ota` | updates |
| - | `/system/chrome/update_engine` | updates; not started from `init.rc` |
| `lenovo_alarm` | `/bin/lenovo_alarm` | clock face, alarms, night light, accelerometer, weather icon |
| `local_alarm` | `/bin/local_alarm` | alarm server (log prefix `[alarmserver]`) |
| `panel_service` | `/bin/panel_service` | status LEDs, buttons to uinput, socket `/dev/socket/panel` |
| `input_service` | `/bin/input_service` | input events, socket `/dev/socket/chrome` |
| `mute_service` | `/bin/mute_service` | microphone mute switch (inferred from the name) |
| `iot_audio` | `/chrome/bin/iot_audio_capture` | microphone capture, started with echo cancellation parameters |
| `audio_source` | `/bin/audio_source` | |
| `lenovo_status` | `/bin/lenovo_gva_status` | Assistant status (inferred from the name) |
| `external_control` | `/bin/external_control` | |
| `bt_a2dp`, `bluetoothtbd` | | Bluetooth (A2DP is the Bluetooth audio profile) |
| `adbd` | `/sbin/adbd` | in the ramdisk, survives any change to `/system` |
| `sshd` | `/usr/bin/sshd` | Dropbear, see [SSH](#ssh) |
| `collectd`, `crash_uploader` | | statistics and crash reports (from the names) |
| `watchdog` | `/bin/watchdog -F` | feeds the hardware watchdog, see [Watchdog and reboots](#watchdog-and-reboots) |
| `process_monitor` | `/bin/process_monitor` | out-of-memory handling and freeing flash space, see [Watchdog and reboots](#watchdog-and-reboots) |
| `wpa_supplicant`, `dhcpcd`, `net_mgr` | | Wi-Fi, see [Wi-Fi](#wi-fi) |
| `sntpd` | `/bin/sntpd` | time sync, see [Time](#time) |
| `fdr_notify` | `/bin/fdr_notify` | factory reset, see [Factory reset](#factory-reset) |

`init.rc` also contains a commented-out `autostartscript` service that would run `/data/autostart.sh`.

Stopping a service with `stop <name>` and starting it with `start <name>` works over adb.

## Watchdog and reboots

The SoC's hardware watchdog (`meson_wdt`, `/dev/watchdog`) is fed by `/bin/watchdog -F`. Its configuration, `/data/watchdog/watchdog.conf`, is generated at every boot from `/etc/watchdog.conf.in`:

- It feeds the hardware watchdog every 10 s, with a hardware timeout of 20 s.
- Every interval it runs `/bin/health_check`, which must finish within 9 s. From its strings, `health_check` checks Wi-Fi and the SoC temperature (`thermal_zone0`). What exactly the Wi-Fi check tests was not analysed.
- `/sbin/watchdog_setup.sh` can add processes to watch, but `init.rc` calls it without arguments, so no process is watched.

Cast is therefore not watched: with Cast stopped the clock ran for over two hours without rebooting. Stopping the `watchdog` service itself was not tried; the hardware watchdog would probably reset the clock 20 s later (?).

The watchdog daemon also runs a reboot service on the socket `/dev/socket/watchdog`. From its strings, it accepts reboot and recovery requests, including recovery with `--wipe_data`.

`process_monitor` handles out-of-memory events (it can reboot the clock after repeated ones) and frees flash space by deleting caches, crash dumps and logs under `/data/chrome`, `/data/misc/logd` and `/cache` (from its strings). `/etc/process_monitor.conf` lists `bluetoothtbd` and `wpa_supplicant`.

`lenovo_alarm` logs a `reboot_timer` of 604800 s (one week) once per second, so it probably reboots the clock weekly (?). This was not observed. Cast's `update_engine` also has options for a "forced idle reboot".

## Wi-Fi

Wi-Fi does not depend on Cast. `init.rc` starts `wpa_supplicant` (as user `wifi`), `dhcpcd` and `net_mgr`; with Cast stopped for hours the clock stayed connected. At boot it also creates a second interface, `uap0`, for the setup hotspot.

The network settings are a standard `wpa_supplicant` configuration in `/data/wifi/wpa_supplicant.conf`, with `ctrl_interface=/data/wifi` and `update_config=1`. Cast's setup flow writes the network into it. `wpa_cli -p /data/wifi status` works, so networks can probably be changed with `wpa_cli` without Cast (?). If the file is missing or damaged, `/setup/wpa_supplicant_setup.sh` replaces it with `/etc/wpa_supplicant.conf.in` at boot. That template has `ctrl_interface=/data/wifi`, `update_config=1` and `country=US`, and no network.

`scripts/setup_wifi.sh "<network name>" "<password>" <country code>` writes that file over adb, with the two-letter country code for the radio rules, and tells `wpa_supplicant` to reload it; the previous file is kept as `wpa_supplicant.conf.bak`. It works on a factory-reset clock that was never set up with the Google Home app, and the setting survives a reboot.

`init.rc` writes `nameserver 8.8.8.8` to `/etc/resolv.conf` before `dhcpcd` replaces it. `dhcpcd`'s hook puts Google's servers first and last, with the router's between them, unless the property `disable_google_dns` is `true`. `clockd` sets it and adds Quad9, see [daemon.md](daemon.md#dns).

### Setup hotspot

`net_mgr` runs the setup hotspot. It has a command socket, `/dev/socket/net_mgr` (`SOCK_SEQPACKET`, `root:net_mgr`), that takes a command as a zero-terminated string and answers with a code and a message, `0` for success, and `500 Command not recognized` for an unknown command (probably Android's `FrameworkListener` protocol, without sequence numbers (?)). Cast's `/system/chrome/lib/libcast_hotspot_1.0.so` contains the hotspot commands and the socket path, so Cast's setup sends them (?, from the strings; not observed):

| Command | Answer, as observed |
|---------|---------------------|
| `hotspot status` | `0 Stopped` or `1 Started` |
| `hotspot ssid <name>` | `0 Success`; the strings also show an optional `hidden` argument |
| `hotspot start` | `0 Success` |
| `hotspot stop` | `0 Success`, also when it was stopped |
| `hotspot psk`, `hotspot passphrase`, `hotspot set_bssid` | not tried |

On `hotspot start`, `net_mgr` writes `/tmp/hostapd.conf`, starts `/bin/hostapd -e /data/wifi/hostapd_entropy.bin /tmp/hostapd.conf` and `/bin/dnsmasq` as its own children (user `wifi`), and gives `uap0` the address 192.168.255.249/29. Without a passphrase the network is open:

```
interface=uap0
driver=nl80211
ctrl_interface=/data/wifi
channel=6
hw_mode=g
ieee80211n=1
ssid=<name>
ignore_broadcast_ssid=0
```

`dnsmasq` reads `/etc/dnsmasq.conf`: DHCP on `uap0` for 192.168.255.250 to .254 (mask 255.255.255.248, 12 h leases), the clock as the router, and no DNS server (`port=0`). The `dnsmasq` service in `init.rc` and its `dnsmasq.enable` property are not used for this, and the `hostapd.enable` property trigger has no `hostapd` service to start; neither property was set. With `clockd` installed, `/etc/dnsmasq.conf` is replaced by one with a DNS server for a sign-in page, see [daemon-internals.md](daemon-internals.md#setup-hotspot).

The channel: with `wlan0` connected on 5 GHz (channel 48), the hotspot came up on channel 6; `net_mgr`'s strings say `STA is on non-2.4G channel %d, starting AP on channel 6 2.4G`. The Wi-Fi chip (Broadcom, `dhd` driver) allows two channels at once (`iw list`: `#channels <= 2`), and `wlan0` stayed connected while the hotspot ran. `hotspot stop` ended both processes and removed the address from `uap0`.

The name that Cast gives the hotspot was not observed.

`dhcpcd` is version 6.8.2, started as `/bin/dhcpcd eth0 wlan0 -B --noarp -hlenovo`. It has no configuration file; its hook scripts are in `/etc/dhcpcd/`. It keeps its state in `/tmp/dhcp`, including the last DHCP reply for Wi-Fi as a raw DHCP message in `/tmp/dhcp/dhcpcd-wlan0.lease`. Its embedded option definitions do not request option 42 (NTP servers): `strings /bin/dhcpcd` shows `define 42 array ipaddress ntp_servers` without `request`, while routers and DNS servers (`define 3`, `define 6`) have it. So it only gets an NTP server from a DHCP server that sends one unasked (?, not confirmed with a packet capture). `dhcpcd -U wlan0` prints nothing.

## Time

`sntpd` (started from `init.rc`, not by Cast) sets the clock from `time.google.com` and writes the time of its last sync to `/data/share/sntpd/last_sync`.

- It syncs when it starts: right after boot, and within 2 s of a restart (`stop sntpd; start sntpd`), measured with Cast stopped and the clock set to 2020.
- After that sync it does not correct a wrong time within 3 minutes, so it does not check often, if at all (?).

The RTC is `aml_vrtc`, a virtual clock without a battery. At boot the kernel sets the system time from it (`aml_vrtc rtc: setting system clock to ...`). It follows the system time: after `settimeofday`, `/sys/class/rtc/rtc0/since_epoch` matched `date +%s`. It keeps the time across a reboot, but not across a power cut:

- A reboot keeps the system time, even a wrong one set with `date -s` (2020), until `sntpd` corrects it.
- After the power is unplugged for 10 s, the kernel starts at `2015-01-01 00:00:09 UTC`, and `sntpd` sets the correct time about 13 s after boot.

So after a power cut the clock shows a wrong time until it is online, which matters if there is no network.

The time zone comes from `/etc/localtime`, a symlink to `/data/share/chrome/localtime`, which Cast's setup flow points at a zone in `/usr/share/zoneinfo`. `init.rc` creates it pointing at `America/Los_Angeles`, which is what a factory reset leaves.

The clock's `date` uses its own format to set the time: `date -s YYYYMMDD.hhmmss`.

## Factory reset

A factory reset is handled entirely in userspace, by several services together (from their strings):

- `input_service` turns a reset button sequence into `kEventCodeFDR` events (down, up, single click, double click, long press) and writes `/tmp/FDRButtonValue`.
- `lenovo_alarm` has a handler for it (`aml_fdr_key_handler`, `fdr_alarmkey_flag`), which suggests the alarm button is involved (?).
- `panel_service` sends `{"params":"fdr"}` and logs `trigger FDR reboot`.
- `fdr_notify` creates the `kFdrTrigger` input device, counts resets in `persist.chrome.fdr_count` and `/factory/persist_fdr_count`, and then either asks Cast to reset or sets the U-Boot variable `upgrade_step` to 3 and writes `--wipe_cache` to `/cache/recovery/command`. With `upgrade_step` 3, U-Boot's `update` command runs at the next boot.

Lenovo's [user manual](https://www.manualslib.com/manual/2036663/Lenovo-Smart-Clock-Essential.html) gives the button sequence: hold the alarm button and the minus button together for 12 seconds. (Holding the alarm button and the plus button for 3 seconds starts Bluetooth pairing.)

The reset, from the logs of a press of about 14 seconds with all stock services running:

1. As soon as both buttons are down, `input_service` reports `kEventCodeFDR DOWN_EVENT`, then a `REPEATE_EVENT` every second.
2. Cast runs the `FDR_COUNTDOWN` animation on the status LEDs.
3. After exactly 12 seconds `panel_service` logs `total duration 12000 ms` and `trigger FDR reboot`, and sends `EnterRecovery` to `fdr_notify`.
4. `fdr_notify` raises the reset count (`save fdr_count 6`); Cast runs the `FDR` animation and unregisters the clock from Google's cloud (`reason=REBOOT_FDR`).
5. The watchdog's reboot service reboots with the recovery command `FDR`.
6. Early in the next boot the kernel logs `FDR format data`, and the `data` partition is formatted.

The whole reset, including the reboot, takes less than a minute. A shorter press only shows in the logs: with `fdr_notify` and Cast stopped, a press of about 5 seconds gives the `input_service` events of step 1 and `UP_EVENT` on release, and `panel_service` logs `button press down`, then `total duration 4400 ms`. Nothing else happens.

After a reset:

- `/data` and `/cache` are empty (44 KB used). Everything there is gone, including the Wi-Fi settings, Cast's setup and `/data/cfw`.
- `/system` and `/factory` are untouched, and so is U-Boot's environment: `factory_mode=0` stays set, and adb still runs as root.
- `/data/wifi/wpa_supplicant.conf` is the empty template from `/etc/wpa_supplicant.conf.in` (no network).
- The time zone falls back to `America/Los_Angeles`; the time itself stays correct.
- The clock is in setup mode: `hostapd` and `dnsmasq` run a hotspot on `uap0`, presumably for the Google Home app (?), see [Setup hotspot](#setup-hotspot).
- The display shows only `--:--`, even after Wi-Fi is set up over USB and the time is synced. See [Clock face and weather](#clock-face-and-weather).

`scripts/setup_wifi.sh` sets up Wi-Fi over USB on a reset clock: it connects while the setup hotspot keeps running, `sntpd` syncs the time as soon as the network is up, and after a reboot the clock reconnects and the setup hotspot no longer starts.

The reset count is kept in `/factory/persist_fdr_count`, which survives a reset.

With `clockd` installed, these services are stopped, so the button sequence no longer starts this reset: `clockd` handles it instead, without a reboot and without formatting `/data` (see [daemon.md](daemon.md#reset-and-setup-hotspot)). Whether a stock factory reset restores files on `/system` is not known; it formats `data`, so it removes `/data/cfw/clockd`, and the start script then runs the copy on `/system`.

## Clock face and weather

`lenovo_alarm` draws the clock face, but it depends on Cast for part of its information:

- `lenovo_gva_status` connects to Cast (`/tmp/cast-control`, through `libcastcontrol.so`) and passes Cast's setup status and the 12/24-hour setting (`status.setup_status.time_in_12_hour_format`) on to `lenovo_alarm`.
- `lenovo_alarm` has a "not set up" state (`AML_NET_NOSETUP`). Its strings show that it then ignores the alarm button (`no net setup ,no response to short alarm key`).
- The weather comes from the Google Assistant: only `cast_shell` and `libassistant.so` contain weather code. `lenovo_alarm` receives the values as JSON (`weather_current_temp`, `weather_high_temp`, `weather_low_temp`, `weather_unit`, `weather_icon`) and maps the condition to an icon with `/system/etc/gva_weather_icon_map.xls`.

After a factory reset, with Wi-Fi set up over USB but Cast never set up with the Google Home app, the display shows only `--:--` and no weather. Most likely this is the "not set up" state (?). A clock that is not set up with Google therefore needs its own software to show the time; the display protocol is in [hardware.md](hardware.md#clock-display-tm1652).

## Updates

There are two update mechanisms:

- Cast's `/system/chrome/update_engine` checks Google's update server (`tools.google.com`) and listens on `/tmp/socket/updater`. Cast's process manager starts it, so it only runs while Cast runs.
- Lenovo's `/bin/ota` (service `ota_service`, root) is always running. From its strings, it downloads firmware and writes the `boot_a`/`boot_b` and `system_a`/`system_b` partitions directly through MTD. It also tries to use a `system_updater` socket; while Cast is stopped no process listens on it (?). It connects to Cast through `/tmp/cast-control`; while Cast is stopped it logs `Failed to WaitforCastControlConnection` and exits, and init starts it again, about every 5 s.

With `clockd` installed, `/bin/ota` is `clockd`'s start script and the original is kept as `/bin/ota.orig`, so Lenovo's updater does not run. `update_engine` only runs while Cast runs: Cast starts about 21 s after boot, and `clockd` stops it, with `update_engine`, within 10 s (see [daemon.md](daemon.md#stock-services)).

## Boot hooks

`init.rc` is in the ramdisk, which is part of the encrypted boot image (see [kernel.md](kernel.md)), so it cannot be changed. It does run files from `/system`, though, and those can be changed:

- `exec /usr/bin/wifi_monitor.sh` runs as root near the end of boot. A line added to it runs 11.75 s after boot as `uid=0(root)`.
- Services started from `/bin` (that is, `/system/bin`) run as root and are restarted by init when they exit. `ota_service` is `/bin/logwrapper /bin/ota`, user root, group `chrome`; `logwrapper` sends the output to logcat under the tag `ota`. init starts it again within 0.2 s of an exit when the last start was long ago, and otherwise 5 s after the last start, and it still did so every ~5 s for a service that had kept exiting for 22 hours; when it exits, init kills the rest of its process group. `clockd` uses this hook: its start script replaces `/bin/ota` (see [daemon-internals.md](daemon-internals.md#start-script)).
- `cast_receiver` runs `/system/chrome/cast_cli` as user `chrome`, not root, so it is not a good hook for a daemon that needs hardware access.

`/system` has 26 MB free (81 % used) on a stock clock.
