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

The scan also showed 21/tcp as open, but that came from the scanning network, not the clock: the same port shows as open on every address, including hosts on the internet. `tcpdump` on the clock shows it answering a connection to port 21 with a reset, the same as for the closed port 23.

### SSH

`sshd` is Dropbear 2020.80 (`/usr/bin/sshd` -> `dropbearmulti`), started from `init.rc` as `/usr/bin/sshd -G -r /etc/rsa_host_key -F`. This build has a non-standard `-G` option; its `-h` output describes it as "Allow blank password logins".

- With `factory_mode=1` it accepts TCP connections and closes them before sending a banner (`kex_exchange_identification: read: Connection reset by peer`). Confirmed again after relocking the clock with `luna-unlock.py --lock`.
- With `factory_mode=0` it completes the handshake and logs in as `root` without any password: OpenSSH reports `Authenticated ... using "none"` and `id` returns `uid=0(root)`.

How Dropbear decides between the two is not known (?).

## System

- Kernel `Linux 4.9.113` aarch64, built 2022.
- Userspace is 32-bit ARM (EABI5); our own code targets static `armv7`.
- Android-style boot image with a ramfs root (`rootfstype=ramfs init=/init`). `/init.rc` lives in the ramdisk.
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

The MD5 comparison only proves the transfer. To check that reads are repeatable, the partitions that are not mounted were read again after a reboot: `tpl`, `misc`, `boot_a`, `boot_b` and `system_b` gave the same MD5 as the backup. `factory` differed, because it is mounted read-write. `system_a`, `factory` and `data` are mounted while they are dumped, so their dumps are not consistent snapshots.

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

`init.rc` also contains a commented-out `autostartscript` service that would run `/data/autostart.sh`.

Stopping a service with `stop <name>` and starting it with `start <name>` works over adb.
