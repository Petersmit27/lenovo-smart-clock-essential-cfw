# clockd internals

How each part of `clockd` works and how it was verified on the clock. How to install and use it is in [daemon.md](daemon.md).

## Design

The main loop in `cmd/clockd` wakes every half second. Each time it looks for due alarms and writes the display when anything on it changed; every second it also reads the light sensor, checks the settings file for changes and writes both display chips. Button events and taps are handled as they arrive.

The main loop in `cmd/clockd/main.go` is the single owner of the settings and the clock's state. The web handlers run in other goroutines. They read a snapshot of the status that the loop publishes after every wake-up, so at least twice a second (an atomic pointer). They send changes to the loop on a channel; the loop applies and saves them and replies. The time sync, the weather poller, the button reader, the accelerometer reader and the setup hotspot are goroutines that report to the loop through channels; the loop sends sounds to the audio player through its channel. The Wi-Fi and Update pages change files that the loop does not own (the Wi-Fi configuration and the binary) directly from the handler. The [login](#login) state (the code on the display, the sessions, the lock) is one struct under a mutex. The loop asks it for the code at every wake-up and tells it about the play button, and the handlers call it from their goroutines. The [Home Assistant](#home-assistant) pairing is another struct under a mutex, used the same way; its server runs each session in goroutines of its own.

```
+----------------+                 +------------------------------------+
| gpio_keypad    |-- key events -->|                                    |-- display frames --> /dev/ttyS2, /dev/ttyS3
+----------------+                 |                                    |
+----------------+                 |             main loop              |-- sounds ----------> audio player goroutine
| accelerometer  |-- taps -------->|        (cmd/clockd/main.go)        |
+----------------+                 |                                    |-- brightness ------> night light
+----------------+                 |  owns the settings and the clock   |
| timesync       |-- SNTP reply -->|  state; publishes a status         |<-- change requests -- web UI handlers on :80
+----------------+                 |  snapshot (atomic pointer) at      |--- replies ---------> web UI handlers on :80
+----------------+                 |  every wake-up, at least 2x/s      |
| weather poller |-- weather ----->|                                    |
+----------------+                 |                                    |
+----------------+                 |                                    |
| setup hotspot  |<-- start -------|                                    |
|                |-- done -------->|                                    |
+----------------+                 +------------------------------------+
```

The parts below are in their own packages, listed in [Code](#code).

## Start script

`scripts/clockd_start.sh` is installed as `/system/bin/ota`. init runs it as the `ota_service` service: `/bin/logwrapper /bin/ota`, user root, group `chrome`, class `service`, not `oneshot`. It is a loop in the clock's `ash`:

| Rule | Value |
|------|-------|
| binary | `/data/cfw/clockd`; `/system/bin/clockd` when that is missing or not executable |
| short run | `clockd` exited with a status other than 0 less than 60 s after it was started, measured on `/proc/uptime` so that a clock step does not count. A clean exit, such as after an update, never counts |
| back to the previous binary | after 3 short runs in a row, when `/data/cfw/clockd.prev` exists: `clockd` becomes `clockd.failed`, `clockd.prev` becomes `clockd`, and the count starts again |
| `/system` copy | after 3 short runs in a row without a `clockd.prev`; until a run that is not short resets the count |
| pause before a restart | 5 s; 60 s after 6 or more short runs in a row |
| another `clockd` running | checked with `pidof clockd` every 5 s before each start; the script starts nothing while one runs |
| log | `clockd`'s standard output and error and the script's own lines are appended to `/data/cfw/clockd.log`; before each start a log over 1,000,000 bytes is renamed to `clockd.log.old`. When the log cannot be created (`/data` read-only or not mounted), the output goes to `/dev/null` and `clockd` still starts |

`logwrapper` would send the output to logcat's `main` buffer under the tag `ota`, a 1 MB ring buffer shared with the other services; the script writes to a file instead, so `logcat` shows nothing from it. The log only grows while `clockd` runs without restarting: a few lines per hour, and four lines per weather update, about 40 kB per day without `-debug` (?, estimated from the log).

How init handles the service, checked on the clock:

- init restarts it within 0.2 s of an exit when the last start was long ago, and otherwise 5 s after the last start. The stock `ota` exits every ~5 s while Cast is stopped (`Failed to WaitforCastControlConnection` in logcat); 22 hours after boot, with Cast stopped for most of that time, init still restarted it every ~5 s. Six kills in a row with `kill -9` gave restarts at 0.2, 5.2, 5.2, 5.2, 4.1 and 5.2 s.
- When the service exits, init kills its whole process group (`init: process 'ota_service' ... killing any children in process group` in `dmesg`), so `clockd` does not outlive a killed start script, and the new script does not find an old `clockd`. `stop ota_service` kills the group with `SIGKILL` as well: `clockd` logs no exit and leaves the last frame on the display.

The script itself does not exit, so init's restarts only matter when it is killed.

Verified on the clock, after installing and rebooting, and then with the files moved and replaced on the clock:

| Step | Result |
|------|--------|
| after the reboot | `ps` showed `logwrapper`, `/system/bin/sh` (the script) and `/data/cfw/clockd`; the stock services stopped; adb, Wi-Fi (`wpa_state=COMPLETED`) and the watchdog running |
| timing after boot | the script started `clockd` 12 s after boot; the clock face was written 15 s after boot (in two boots); the Lenovo services were stopped about 14 s after boot; Cast, which init starts at 21 s, was stopped at 26 s |
| `/data/cfw/clockd` moved away | `/system/bin/clockd` started; after it was moved back and the running one stopped, `/data/cfw/clockd` again |
| `/data/cfw/clockd` replaced by a script that exits with status 1, `clockd.prev` present | 3 starts 5 s apart, then `going back to clockd.prev`, and the real `clockd` ran |
| the same without `clockd.prev` | 3 starts, then `/system/bin/clockd` |
| the start script killed with `kill -9` | init killed `clockd` and started the script again at once |

At start, `clockd` switches the four status LEDs off: it writes 12 zero bytes to the SN3112 file in one `write()` (see [hardware.md](hardware.md#status-leds-sn3112)), because `panel_service`'s boot animation leaves them lit when `clockd` stops it, and logs `status LEDs off`. It does the same each time it stops Cast, which also drives them.

`cfw install` copies the original `ota` with `cp -p` to `ota.orig.new`, checks the MD5 of the copy and only then renames it to `ota.orig`, so a copy cut short by Ctrl-C or a lost connection is never kept as the original. It does so only when `ota.orig` does not exist and `ota` is not already the start script (it contains the word `clockd`). `cfw uninstall` copies `ota.orig` back and checks the MD5 before it removes anything. It removes `ota.orig` last, after `sync`, so an uninstall that is cut short can be run again; it also removes what an install cut short can leave on `/system` (`clockd.new`, the `.orig.new` copies). The commands of `install` and both forms of `uninstall` are fixed by tests that compare every `adb` call with a recorded list. Checked on the clock, with the bash scripts that `cfw` replaced (see [Host tool](#host-tool)): after uninstalling, `/system/bin/ota` had the MD5 of the original, `72c591c9dba30d351394adb6e8aca76a`, and after a reboot `ota`, Cast, `update_engine` and the Lenovo services ran; installing again and rebooting brought `clockd` back.

Both commands treat `/system/etc/dnsmasq.conf` the same way, with `dnsmasq.conf.orig` as the copy; the installed file is recognised by an `address=` line (see [Setup hotspot](#setup-hotspot)). `cfw uninstall` checks both copies before it changes anything. It leaves a stock `dnsmasq.conf` alone when there is no `.orig` (a clock installed before the sign-in page). Checked on the clock: after uninstalling, `dnsmasq.conf` had the MD5 of the stock file, `4fbf78160e8866d8271ad76befb779ca`, with its owner and date, and `.orig` was gone; installing again put the new file and `.orig` back. The new file is owned by root, which `dnsmasq` does not mind.

`/system` free space, from `df`: 26380 kB before installing, 15004 kB right after copying the 10.6 MB binary and 19704 kB after the next reboot (UBIFS compresses, and `df` overestimates the use of a file until it is committed); 26364 kB after uninstalling and rebooting.

## Host tool

`cmd/cfw` replaced the bash scripts `backup_flash.sh`, `setup_wifi.sh`, `install_clockd.sh`, `uninstall_clockd.sh` and `clockd_push.sh`, and the separate unlock tool `cmd/unlock`, on 2026-12-09. The USB code moved over unchanged. The commands run on the clock are the scripts' commands: each goes to `adb shell` as one argument, with stdin closed and `\r` stripped from the output. The host side moved into Go: MD5, file sizes, the build date, the temporary file for `wifi`, and reading the free space from `df`. So the computer needs `adb`, and Go only to run `cfw` from the source, but no shell and no GNU tools. `scripts/wakeword_push.sh` followed on 2026-12-10 as `cfw wakeword`, with the same commands on the clock.

Where `cfw` differs from the scripts:

- `push` and `install` exit with status 1 when `clockd` is not running at the end. The scripts meant to, but the clock's `adbd` does not pass the exit status of a remote command back (`adb shell false` returns 0), so they exited with 0.
- The arguments after `push` are quoted for the clock's shell. The script put them into the command unquoted.
- Comparing two MD5s on the clock fails when both are empty, that is when the files are missing. The scripts took two empty strings as equal.
- `adb push` is silenced by discarding its output instead of with `-q`, which adb 34 does not know.
- `wifi` checks the network name, password and country with the same rules as the Wi-Fi page (see [Wi-Fi configuration](#wi-fi-configuration)). The script counted the password in characters; the clock's `wpa_supplicant` counts bytes and refused a 32-character, 64-byte password with `Invalid passphrase length 64` (tried with a scratch file on the clock on 2026-12-09), so the script could write a network that does not work (?).
- `install` and `uninstall` run `sync` on the clock before they move the new files into place, and again after. The scripts did not. A file edited on the clock without `sync` was once left with 0 bytes by a power cut a few seconds later, so the same could happen to the start script (?). Not yet run on the clock.
- Ctrl-C ends the adb call or the download that is running, and `cfw` then stops before the next one. `install`, `uninstall` and `backup` first remove their temporary files on the clock (the `.new` files, and the 160 MB staged copy in `/dev/shm`), and `wifi` its temporary file on the computer. A second Ctrl-C quits at once. Tested with a fake `adb` on the `PATH`. The scripts' cleanup trap covered the `.new` files, but not the staged copy.

Added on 2026-12-10:

- A `cfw` built with `-X main.releaseURL=<address>` takes `clockd`, `clockd_start.sh`, `dnsmasq.conf` and the wake word archive from that release, or from a folder given with `-release`. It first fetches `SHA256SUMS` from the same folder and refuses a file whose SHA-256 differs or that has no line there. A download is limited to 64 MB. An answer of 404, 401 or 403 is reported with the hint to download the files in a browser and give the folder. A `cfw` without the address builds `clockd` in the repository, as before.
- `install` fetches and checks every file, the wake word archive included, before it changes anything on the clock, and installs the archive after `clockd` runs. The archive is checked on the computer first: only `wakeword` and `wakeword-models/`, regular files and directories, no `..`, at least one manifest, and a helper that is a static 32-bit ARM ELF binary. These are the rules of the Update page, except that the page also reads each manifest.
- `wakeword` runs the commands of `scripts/wakeword_push.sh` on the clock: unpack next to the installed files, check that `wakeword` and `wakeword-models` arrived, swap them, remove the archive and the unpacked directory, `sync`. It also compares the MD5 of the pushed archive first, and removes the archive and `wakeword.new` after an error or Ctrl-C. `adb shell` does not return the exit status here, so `cfw` looks for the line `installed` in the output, as the script did.
- `uninstall -all` removes `/data/cfw` as a whole in place of the binaries alone. Plain `uninstall` also removes an unfinished upload (`clockd.upload`, `clockd.upload.part`).
- `wifi` takes its rules from `internal/wifi` (`config.go`, which builds on every system) in place of a copy.

Verified on 2026-12-10 over adb on the network, developer access on, no USB cable: `push` from the repository (the MD5 of `/data/cfw/clockd` matched `build/clockd`, `clockd` ran), `wakeword` with the archive of 2026-12-10 as a file (the MD5s of the helper and both models on the clock matched the archive's, the log said `wake word: 2 models ... helper installed` 20 s later, no archive or `wakeword.new` left), and the error messages of `wakeword` without an archive, with an address that answers 404, and of `push` outside the repository. With the release files from a local run of the release workflow's steps: `cfw-linux-amd64 -release http://127.0.0.1:<port> push` downloaded `clockd` and the two `/system` files from a local HTTP server and pushed `clockd` (MD5 matched); `-release <folder> wakeword` and `wakeword http://127.0.0.1:<port>/clockd-wakeword.tar.gz` installed the archive; a folder with one edited file was refused before any adb call. The helper built by that run had the same MD5 as the one built the day before; only the archive differs, by the files' dates. The download, the checksum and the archive checks are also covered by tests with a local HTTP server. `install` and `uninstall` were not run on the clock for this change; `uninstall`'s commands are checked by a test with a fake `adb`.

Verified on 2026-12-09 over adb on the network, with developer access on. There was no USB cable.

| Step | Result |
|------|--------|
| `go vet`, `go test -race` | pass. The tests cover the argument checks, the parsing of `/proc/mtd` and `df`, the Wi-Fi file (compared byte for byte with `internal/wifi`), quoting through two shells, and the refusal while developer access is off, with a fake `adb` on the `PATH` |
| builds and `go vet` for other systems | pass for Linux, Linux with `-tags libusb`, macOS arm64 and amd64, Windows amd64 and arm64 |
| `push` | the MD5 of `/data/cfw/clockd` matched `build/clockd`; `clockd` ran without arguments; the settings file was unchanged |
| `push -debug` | `clockd -debug` ran |
| quoting with the clock's shell | `two words`, `it's`, `$HOME "x" \n` and an empty argument came through two levels of `sh -c` unchanged |
| `install` on a clock with `clockd` installed | it said that `ota.orig` and `dnsmasq.conf.orig` exist and kept them (MD5s unchanged); `/data/cfw/clockd` and `/system/bin/clockd` matched `build/clockd`, and `ota` and `dnsmasq.conf` the repository's files; no `.new` file was left; the start script ran `clockd`; the settings file was unchanged |
| `install` from a checkout of the commit that the bash script had installed earlier that day | every file it writes had the same MD5 as before, so the result is the same as the script's. The build is reproducible: the same commit and build date give the same binary |
| `/system` free space | 13952 KB right after that `install`, 19404 KB after a `sync` on the clock (UBIFS, see above) |
| `status` without a clock | the usbfs and the libusb build polled for the wait time and stopped with `no burn-mode device within 3s` |
| `backup` | `mtd0` to `mtd4` (bootloader, tpl, misc, boot_a, boot_b): the on-device and local MD5 matched, and matched the stock backup made with `backup_flash.sh`; `mtd0` stopped at 1044480 bytes and was reported as a size mismatch, as with the script. The run was stopped during `mtd5`, because the pull over that network link ran at well under 1 MB/s; `mtd5` to `mtd8` were not read. The stopped run left the staged copy `/dev/shm/mtd.bin` on the clock, in RAM; `cfw` now removes it after Ctrl-C or an error, which was tested with a fake `adb` only |

Not verified: everything over USB (`unlock`, `lock`, `status` and `dump` with a clock; `push` and `install` with developer access off, where the new `clockd` restarts `adbd`), `uninstall`, `wifi`, and anything on macOS or Windows, including whether `adb.exe` passes the remote commands with their `"` through unchanged.

## Updates

The Update page streams the upload to `/data/cfw/clockd.upload.part` (at most 16 MB; the other pages take 64 kB) and takes its SHA-256 on the way. The file is created exclusively, so a second upload while one runs is refused with `another upload is running`. Then it checks the file with Go's `debug/elf`:

| Check | Refused with |
|-------|--------------|
| an ELF file | `incomplete, or not an ELF binary: ...` |
| class `ELFCLASS32`, machine `EM_ARM` | `built for ELFCLASS64 EM_X86_64, not 32-bit ARM` |
| no `PT_INTERP` program header | `dynamically linked; build clockd with CGO_ENABLED=0` |
| type `ET_EXEC` | `ET_DYN, not an executable` |

A file that passes is renamed to `/data/cfw/clockd.upload`, with mode 755, replacing an upload that was still waiting. The page shows its size and SHA-256 with an Install and a Cancel button; `clockd` keeps the hash and size in memory, and shows nothing waiting once the file is gone. Install (`POST /update/install`) renames `clockd` to `clockd.prev` and `clockd.upload` to `clockd`. The page answers, and `clockd` sends itself `SIGTERM`, so it exits as described in [Exit](daemon.md#exit) and the start script starts the new binary. Cancel (`POST /update/cancel`) removes the upload; `clockd` removes a leftover `clockd.upload` and `clockd.upload.part` at start.

A file that starts with gzip's magic bytes is taken as the [wake word](#wake-word) archive instead. It is unpacked into `/data/cfw/bin/wakeword.upload.part/`, at most 8 MB and 64 entries, and checked there. Only a regular file `wakeword`, which must pass the ELF check above, and the directory `wakeword-models/` with files and directories in it are allowed. Any other entry, a link, a device, a name with `..`, an entry twice, or a `wakeword-models/` without a valid manifest refuses the whole archive with `not a wake word archive: ...`, and the partial directory is removed. A good archive is then renamed to `wakeword.upload/`, which replaces an earlier upload of either kind. Install renames `wakeword-models` to `wakeword-models.prev`, the unpacked directory and helper into place, removes the old one and calls `sync`; when the helper cannot be renamed, the old models go back. `clockd` does not exit, because it reads the models again when the helper or the directory changes (checked every second). Cancel and a start of `clockd` remove the unpacked directory.

For both kinds the install form sends the SHA-256 the page showed, and install refuses when it is not the pending upload's: an upload from another tab in between cannot be installed unseen. Placing an upload, install and cancel hold one lock, so install never sees a half-placed upload.

The ELF check only proves the file can run on the clock, not that it is `clockd`. The hash is there for the person to see that the file arrived as built, and the start script's fallback covers a binary that exits. The page is behind the [login](#login) like every page, and the setup hotspot does not reach it (see [Setup hotspot](#setup-hotspot)); the earlier rule that refused uploads while the hotspot runs is gone.

Verified with `curl -F binary=@...` from another computer:

| Step | Result |
|------|--------|
| a text file, an x86-64 executable and the clock's own `ota.orig` (a dynamically linked 32-bit ARM executable), through the one-step flow of the earlier build | refused with HTTP 400 and the messages above, and `/data/cfw` unchanged. The check is the same function in the two-step flow, and the unit test sends a text file through that flow |
| `build/clockd` (10,748,064 bytes) through the two-step flow | HTTP 200 with the same size and the SHA-256 that `sha256sum build/clockd` printed on the computer; `clockd.upload` was there with mode 755 |
| Cancel | the upload was gone (`update: upload removed` in the log) |
| uploaded again and installed | the page said `Installed.`; the MD5 of `/data/cfw/clockd` matched `build/clockd`; the previous binary was in `clockd.prev`; the start script started the new binary 3 s after the exit (that `clockd` had been started by `clockd_push.sh`, so the script's 5 s poll loop started it, not its 5 s pause after an exit); the login cookie still worked after the restart. The log is below |
| a request with `Sec-Fetch-Site: cross-site` | HTTP 403, like the other forms |
| a 10 MB post to `/settings` | HTTP 400 |

The log of the install:

```
update: received 10748064 bytes, SHA-256 9673e0d7...b708be, waiting for confirmation
update: installed 10748064 bytes (SHA-256 9673e0d7...b708be) as /data/cfw/clockd, the previous binary is /data/cfw/clockd.prev; exiting
terminated, clearing the display, switching off the night light and the amplifier
start: starting /data/cfw/clockd, 19855 s after boot
```

The uploads took 22 to 23 s that day, against 2.2 s when the one-step flow was measured. An `adb push` of the same file took 70 s at the same time, so the Wi-Fi link was slow, not the hash (?).

## Wi-Fi configuration

`internal/wifi` writes `/data/wifi/wpa_supplicant.conf` byte for byte like `cfw wifi` (a test in `cmd/cfw` compares the two): the same five header lines, a `network` block with `scan_ssid=1`, `key_mgmt=WPA-PSK`, and the password quoted, or a 64-digit hex key unquoted. It refuses a name longer than 32 bytes, a password that is not 8 to 63 bytes or 64 hex digits, double quotes and control characters, and a country that is not two capital letters. Control characters are refused because a line break would let a name add lines to the file. It writes the file as `wpa_supplicant.conf.new`, owned like the directory (`wifi:wifi`, mode 600), renames it over the old one after copying that to `.bak`, and runs `wpa_cli -p /data/wifi -i wlan0 reconfigure`. A configuration counts as having a network when it contains `network={`.

The Wi-Fi page loads without a scan and then fetches `GET /wifi/networks`, which scans with `wpa_cli scan`, waits 4 s, reads `scan_results` and answers the networks as JSON with the signal word of the status page; the page lists them as buttons that fill in the name. `wpa_cli` writes bytes outside printable ASCII as `\xNN` and `"` and `\` with a backslash, so names are decoded with Go string unquoting, and a name that does not decode is left out. It lists each name once, with its strongest signal, strongest first, and leaves out hidden networks and `clock-setup`. The country field starts with the `country=` of the current file.

For tests, the environment variable `CLOCKD_WIFI_CONF` points `clockd` at another file; `clockd` then logs that, and does not run `wpa_cli reconfigure`. Everything else, the setup hotspot included, works as usual. Verified with a scratch file on the clock: the file that the Wi-Fi page wrote for a test network had the same MD5 as the output of `setup_wifi.sh`'s template (now `cfw wifi`) for the same values. A name with a double quote and a 5-character password were refused with HTTP 400. The real `/data/wifi/wpa_supplicant.conf` was never written by a test.

## Reset

The reset chord comes from `internal/buttons` (see [Button presses](#button-presses)), which also gives the time left while both buttons are held. The digits show it in whole seconds, rounded up, from 12 to 1, replacing everything else on the time digits. The reset itself:

- writes `/etc/wpa_supplicant.conf.in` (no network) over the Wi-Fi configuration, removes `wpa_supplicant.conf.bak` and runs `wpa_cli reconfigure`;
- stops a ringing alarm, leaves set mode and switches the night light off;
- writes the default settings;
- removes `/data/cfw/sessions.json` and clears the [login](#login) state in memory: every browser is logged out, and the count of wrong codes is 0;
- removes the [Home Assistant](#home-assistant) key and closes port 6053;
- starts the setup hotspot.

Verified with `CLOCKD_WIFI_CONF` on a scratch file and alarm and minus held for 13 s with `sendevent` into `/dev/input/event0`: the `-debug` log showed the time digits `12`, `11`, ... `1` for one second each, then

```
buttons: alarm and minus held for 12s
reset: clearing the Wi-Fi network, the settings and the alarms
setup: reset, starting the setup hotspot
setup hotspot clock-setup started
```

and the scratch file held the template, its `.bak` was gone, and the settings file had the defaults (it was restored afterwards). A reset with the real Wi-Fi configuration was not tested, and the reset was not run again after the login was added: that it clears the login is covered by the unit test of `login.Reset`.

## Setup hotspot

`clockd` runs the stock hotspot through `net_mgr`, the same way Cast does (see [stock-firmware.md](stock-firmware.md#setup-hotspot)): it sends `hotspot ssid clock-setup` and `hotspot start` to `/dev/socket/net_mgr`, and `hotspot stop` to stop it. `net_mgr` then runs `hostapd` (open network, 2.4 GHz) and `dnsmasq` (DHCP for 192.168.255.250 to .254) on `uap0` at 192.168.255.249/29.

### The DNS server for the sign-in page

`dnsmasq` (2.78) is started as `/bin/dnsmasq` without arguments, so everything comes from `/etc/dnsmasq.conf`. `/etc` is a symlink to `/system/etc`, so the file survives a reboot. The stock file has DHCP only and `port=0`, no DNS. `cfw install` replaces it with `scripts/dnsmasq.conf` and keeps the stock file as `dnsmasq.conf.orig`. The new file keeps the stock lines (user, group, lease file, `no-daemon`, the DHCP range and the router option) and adds a DNS server for the sign-in page:

| Line | Effect |
|------|--------|
| `address=/#/192.168.255.249` | every name gets the clock's address; `#` matches all domains |
| `no-resolv`, `no-hosts` | the clock's own `/etc/resolv.conf` and `/etc/hosts` are left out, so nothing is forwarded |
| `dhcp-option=option:dns-server,192.168.255.249` | the lease names the clock as the DNS server |
| `bind-interfaces` | port 53 is bound on the addresses of `uap0` and loopback only (`dnsmasq` adds loopback to `interface=uap0` by itself), not on the Wi-Fi address |

### The sign-in prompt

A phone that joins a network fetches a known URL over plain HTTP and expects a fixed answer: Android `connectivitycheck.gstatic.com/generate_204`, iOS `captive.apple.com/hotspot-detect.html`, Windows `www.msftconnecttest.com/connecttest.txt`, Firefox `detectportal.firefox.com/canonical.html`. A redirect instead means a sign-in page, which the phone announces and opens in its sign-in browser. On the hotspot those names resolve to the clock. `gate` in `cmd/clockd/web.go` answers every request on the hotspot (`onHotspot`, below) whose `Host` header is not the hotspot address, with or without `:80`, with 303 to `http://192.168.255.249/wifi`. There is no list of probe paths. The sign-in browser loads that address, gets 303 to `/login?next=%2Fwifi` without a session, and the login works as on the network. This rule comes first in `gate`, before the path rule below.

### Running the hotspot

A goroutine runs the hotspot from the moment the setup starts until the configuration has a network and `wpa_cli status` reports `wpa_state=COMPLETED`. The setup starts at startup when the configuration has no network, after a reset, and after a network was saved on the Wi-Fi page. Every 5 s the goroutine sends `hotspot ssid` and `hotspot start` again, which `net_mgr` answers with `0 Success` while the hotspot runs, keeping the same `hostapd`, and then checks the connection. A failing start is logged once, and again when it works. At start, `clockd` sends `hotspot stop` once, so a hotspot left by a `clockd` that was killed is switched off; on a clean exit it stops a running hotspot.

While the hotspot runs:

- `GET /` redirects to `/wifi`, the status page shows `Setup hotspot: on`, and the [login](#login) keeps a code on the display.
- A request on the hotspot (`onHotspot`) is served only `/login`, `/login/alive`, `/logout`, `/wifi` and `/wifi/networks`; every other path answers 303 to `/wifi`. A request counts as on the hotspot when it came in on the hotspot's own address (the connection's local address, from `http.LocalAddrContextKey`, equals `wifi.HotspotAddr`, 192.168.255.249), or from a client address on the hotspot's network (`wifi.HotspotNet`, 192.168.255.248/29). The second rule is there because a client has the clock as its router and might reach the Wi-Fi address through it (?, not tried).
- The login applies on the hotspot as on the network, so a phone on the hotspot sees the Login page, enters the code from the display and lands on the Wi-Fi page.

### Verification

Verified with `CLOCKD_WIFI_CONF` on a scratch file without a network, while `wlan0` stayed connected, before the sign-in page:

| Step | Result |
|------|--------|
| the hotspot started | `ps` showed `/bin/hostapd` and `/bin/dnsmasq` as children of `net_mgr`; `uap0` had 192.168.255.249/29; `iw dev` showed `uap0` as type AP with the SSID `clock-setup`; `wlan0` stayed `managed`, with `wpa_state=COMPLETED` on 5 GHz |
| `GET /` | 303 to `/wifi` |
| a test network saved through the page | the hotspot stopped 3 s later (`setup done: connected, setup hotspot stopped`), and `hostapd` and `dnsmasq` were gone |

Verified again with the sign-in page, the installed `dnsmasq.conf` and the same scratch configuration, `wlan0` connected:

| Step | Result |
|------|--------|
| the hotspot started | `ps` showed `/bin/dnsmasq` without arguments as a child of `net_mgr`, user `wifi`; `uap0` had 192.168.255.249/29 |
| `netstat -ulnp` and `-tlnp` | port 53 on 192.168.255.249 and 127.0.0.1 only, UDP and TCP, DHCP on `0.0.0.0:67`, and nothing new on the Wi-Fi address. So `bind-interfaces` works: `net_mgr` gives `uap0` its address before it starts `dnsmasq` (?, seen once; a `dnsmasq` that found no address would exit, and nothing checks for that after `hotspot start`) |
| a Go program on the clock that sends its queries to a given server asked 192.168.255.249 and 127.0.0.1 for `connectivitycheck.gstatic.com`, `captive.apple.com` and `lenovo` | both answered every A record with 192.168.255.249 and every AAAA record with no address. busybox's `nslookup NAME SERVER` on the clock is no use for this: it prints the server and then answers from `/etc/resolv.conf` |
| `curl` on the clock, to 192.168.255.249 with a probe's `Host` header: `/generate_204` with `connectivitycheck.gstatic.com`, `/hotspot-detect.html` with `captive.apple.com`, `/connecttest.txt` with `www.msftconnecttest.com` and `/canonical.html` with `detectportal.firefox.com` | all answered `303 See Other` with `Location: http://192.168.255.249/wifi` |
| `/` with `Host: 192.168.255.249` | 303 to `/wifi` |
| `/wifi` with `Host: 192.168.255.249:80` | 303 to `/login?next=%2Fwifi`; following the redirects from `/wifi` ended on the Login page with 200 |
| the `generate_204` probe sent to the Wi-Fi address | the normal 303 to `/login?next=%2Fgenerate_204` |
| `/tmp/dnsmasq.leases` | stayed empty, as no client joined |
| `killall clockd` | `hostapd` and `dnsmasq` were gone, `uap0` had no address and port 53 was closed |

The phone's side, the prompt and its sign-in browser, was not tested (?). The unit test sends the probes with the hotspot address injected as the local address and checks the redirects. It also checks that a probe host on the Wi-Fi address is not redirected.

## DNS

`/etc/resolv.conf` is a symlink to `/tmp/resolv.conf`, owned by `dhcp`. `init.rc` writes `nameserver 8.8.8.8` into it at boot. `dhcpcd`'s hook `/etc/dhcpcd/dhcpcd-hooks/20-dns.conf` rewrites it through `/etc/dhcpcd/update_resolv_config` and `resolv_conf_func` whenever a lease brings DNS servers that are not in the file yet, under `flock` on `/tmp/resolv.conf.lock`. The hook reads the property `disable_google_dns`. With `false`, the stock value, it puts `8.8.8.8` and `2001:4860:4860::8888` first and `8.8.4.4` and `2001:4860:4860::8844` last, with the DHCP servers between the lines `# Dynamic DNS Start: do not remove` and `# Dynamic DNS End: do not remove`. With `true` it writes only the DHCP servers. The file ends with `options timeout:1 attempts:5`. The property does not survive a reboot. `/system/chrome/cast_shell` and `net_mgr` contain the property's name as well, so Cast may set it back during the seconds it runs after boot (?, not observed).

`cmd/clockd/dns.go` runs in a goroutine from the start. Once a second it reads the file and rewrites it when it has Google's `nameserver` lines or lacks `nameserver 9.9.9.9`. Google's lines and the comment `# use Google DNS as primary` go, and the Quad9 line goes after the `# Dynamic DNS End` line, or at the end when the markers are missing. Whenever Google's lines were there, it also runs `setprop disable_google_dns true`, so that the hook's next rewrite leaves them out. It does not run the hook's own scripts: as root, with `clockd`'s umask of 077, an interrupted run would leave a temporary file that the hook, as `dhcp`, could not replace. It writes the file in place with `os.WriteFile`, so the file keeps its owner, `dhcp`, and mode 0644, and the hook can still write it. The write is done under the hook's lock when the lock file exists. Before the first lease of a boot it does not exist, and the two writes could cross (?, a window of microseconds; the hook's next lease repairs it). Each rewrite is logged in one line. Go's resolver re-reads the file within 5 s of a change, so `clockd`'s own lookups follow it. It uses the first three `nameserver` lines, in order, with the timeout and attempts from the `options` line.

Before `clockd` starts, from boot until about 12 s after it, the stock file with Google's servers is in use, and so after `cfw uninstall` and a reboot.

Verified on the clock:

| Step | Result |
|------|--------|
| the stock form of the file, made by hand with `setprop disable_google_dns false` and `/etc/dhcpcd/adjust_resolv_conf_priority false`, which rewrites it as the hook would: Google's servers first and last, the server from DHCP between the markers | 2 s later: the file held the markers with the server from DHCP, `nameserver 9.9.9.9` after the end marker, the blank line and the `options` line as before; `getprop disable_google_dns` was `true`; `ls -l /tmp/resolv.conf` still showed `dhcp dhcp` and 0644; the log said `dns: Google's servers taken out of /etc/resolv.conf and disable_google_dns set; the DHCP servers, then 9.9.9.9` |
| `/etc/dhcpcd/adjust_resolv_conf_priority true` by hand, which rewrites the file as the hook does with the property set | the file had no Quad9 line; 2 s later `dns: 9.9.9.9 added to /etc/resolv.conf after the DHCP servers`, and the line was back after the end marker |
| a start of `clockd` with the file already in the wanted form | no rewrite and no log line |
| lookups | the weather fetch after a start got `200 OK` from Open-Meteo and MeteoAlarm through the new file; a Go lookup of `open-meteo.com` sent to 9.9.9.9 got the same addresses as one sent to the server from DHCP |

A lease with new DNS servers was not tested (?); the hook's scripts show that its rewrite is the one run by hand.

## mDNS

`internal/mdns` is a small multicast DNS responder (RFC 6762, with the DNS-SD records of RFC 6763), built on `golang.org/x/net/dns/dnsmessage`. On the stock firmware Cast probably holds UDP port 5353 (?, not checked); with Cast stopped nothing else does (`netstat -ulnp` showed no socket on 5353 before `clockd` had one).

### Records

With the name `luna` and the web UI as its only service, the clock has these records:

| Name | Type | TTL | Value |
|------|------|-----|-------|
| `luna.local` | A | 120 s | the IPv4 address of `wlan0` |
| `_services._dns-sd._udp.local` | PTR | 4500 s | `_http._tcp.local` |
| `_http._tcp.local` | PTR | 4500 s | `luna._http._tcp.local` |
| `luna._http._tcp.local` | SRV | 120 s | port 80 at `luna.local` |
| `luna._http._tcp.local` | TXT | 4500 s | one empty string |

The services are a list that `clockd` can change while it runs (`Responder.Set`); it adds `_esphomelib._tcp` while it waits to pair with [Home Assistant](#home-assistant) and while it is paired. Every service gets the same four kinds of record, with the device name as the instance name.

### Answers

- A message that is a response, or has another opcode than a query or a response code other than 0, is ignored.
- A query is answered when a question's name and type match a record; the names are compared without regard to case, and the type `ANY` matches every type. A query that matches nothing gets no answer.
- With a service's PTR record the answer carries its SRV and TXT records and the A record as additional records. With an SRV record it carries the A record.
- A question for the host name with another type than A, such as AAAA, is answered with an NSEC record that says the name has an A record only. The clock announces no IPv6 address.
- A query from port 5353 is answered to the group, `224.0.0.251:5353`, with the cache-flush bit on the A, SRV, TXT and NSEC records and an IP TTL of 255.
- A query from another port is a legacy query, as `dig` sends: the answer goes back to the sender alone, with the query's ID and question, TTLs of at most 10 s and no cache-flush bit.

Left out, to keep it small: probing for a name that is taken, known-answer suppression, unicast answers to questions with the unicast-response bit (they are answered to the group), the 1 s limit on repeating a record, and IPv6. A legacy query is answered whatever its source address, also one from another network.

### Announcements

- At start, and whenever `wlan0` gets an address or another one, the responder sends all records unasked, and again a second later.
- When the name or the services change, it first sends the records that are gone with a TTL of 0 (a goodbye), then announces as above.
- On `SIGTERM` it sends a goodbye for every record.

### Interface

The responder works on `wlan0` only. It reads the interface's first IPv4 address every 5 s. Without one it has no socket. With one it opens a socket on `0.0.0.0:5353` that is joined to the group on `wlan0`; when the address changes it closes the socket and opens a new one. So a clock that boots before the Wi-Fi is up starts answering within 5 s of getting its address. The [setup hotspot](#setup-hotspot) interface `uap0` is left alone: the hotspot has one fixed address, and `gate` sends every other host name there to it.

### Web UI and the name

The web UI does not check the `Host` header on the Wi-Fi network, so it serves `<name>.local` as it serves the address. The session cookie has no `Domain`, so a browser sends it only to the host name it got it from: each name needs its own login. The cross-origin check (Go's `http.CrossOriginProtection`) uses the browser's `Sec-Fetch-Site` header, or compares `Origin` with `Host`, and so works for either. A page from another site that points its own host name at the clock (DNS rebinding) gets no cookie from the browser and lands on the Login page. There it can do what anyone on the network can: put a code on the display, guess, and with 5 wrong guesses lock the login until play is held at the clock.

### Verification

On the clock, with `-debug` (a line per answered query), `dig` on another computer that reaches the clock through a router, so with unicast only, and a helper on the clock that prints every packet with port 5353 passing `wlan0` (an `AF_PACKET` socket) and can send one query to the group from port 5353:

| Step | Result |
|------|--------|
| `dig @<address> -p 5353 luna.local A`, and the same for `LUNA.local` | `luna.local. 10 IN A <address>`, flags `qr aa`, the query's ID |
| `luna.local AAAA` | `luna.local. 10 IN NSEC luna.local. A` |
| `_http._tcp.local PTR` | `_http._tcp.local. 10 IN PTR luna._http._tcp.local.`, and as additional records the A record, `SRV 0 0 80 luna.local.` and `TXT ""` |
| `luna._http._tcp.local SRV`, then `TXT` | the SRV record with the A record as additional; the TXT record |
| `_services._dns-sd._udp.local PTR` | `PTR _http._tcp.local.` |
| `luna.local ANY` with `+notcp` | the A record |
| `other.local A`, `_ipp._tcp.local PTR` | no answer (`dig` timed out) |
| the helper's query for `_http._tcp.local` PTR, sent to the group from port 5353 | within 2 ms a packet from `<address>:5353` to `224.0.0.251:5353` with IP TTL 255, ID 0, no question: the PTR record with TTL 4500 and class `0x1`, and the A (120), SRV (120) and TXT (4500) records with class `0x8001` |
| the same for `luna.local` A, and for AAAA | to the group: the A record with TTL 120 and class `0x8001`; the NSEC record |
| `killall clockd`; the start script starts it again | at the kill one packet to the group with all five records at TTL 0; 3 s later, when the new `clockd` started, all five with their TTLs, and the same packet again 1.0 s later |
| the name changed to ` Luna-Test ` on the Settings page (logged in with the code read from the display bytes in the log) | saved as `luna-test`, and the page said `This clock is at http://luna-test.local/`; the log had `mdns: goodbye sent for 4 records of luna.local` and `mdns: luna-test.local announced at <address> on wlan0, services: _http._tcp`; the helper saw the goodbye with the A, PTR, SRV and TXT records of `luna` at TTL 0 (the service-list PTR stays the same, so it is not in it), then two announcements of the `luna-test` records; `dig` got the `luna-test` records and no answer for `luna.local` |
| the name `Bed Room` | 400 with `device_name "bed room" is not 1 to 31 lowercase letters, digits or hyphens, without a hyphen at the start or the end`; nothing changed |
| requests with `Host: luna-test.local` | `/settings` with the session cookie 200; `/` without one 303 to `/login`; the form that changed the name back, posted with `Origin: http://luna-test.local`, 200; a post with another `Origin` 403 |
| the helper for 7 minutes | packets to the group from other devices on the network arrived, so the Wi-Fi driver passes the group's traffic once the socket has joined; in 90 s before `clockd` had the socket, none did |

The address handling was tried on the build computer instead, with the responder on one end of a veth pair between two network namespaces and a listener on the other end. The interface had no address at the start: no packets. 5 s after an address was added the listener got the two announcements, 1 s apart, with IP TTL 255. After the address was replaced by another, it got two announcements with the new address, and queries to the group were answered from it. After the address was removed the log said `mdns: va has no address, not answering`, and after it came back the responder announced again.

Not tried (?): a real mDNS client on the clock's network (a browser opening `luna.local`, `avahi-browse`, Home Assistant's discovery), the clock losing and getting its Wi-Fi address, a boot, and the responder while the setup hotspot runs. The message building, the answers and the goodbyes are also in the unit tests of `internal/mdns`.

## Home Assistant

`clockd` speaks the ESPHome native API on TCP port 6053, so Home Assistant's ESPHome integration takes the clock for an ESPHome device. `internal/esphome` is the server: framing, the Noise handshake, the protobuf subset, the messages and the entities. `cmd/clockd/homeassistant.go` holds the key, the pairing window, the entities with what feeds them, and the web UI page.

The protocol was read on 2026-12-08 in three places:

- aioesphomeapi 46.30.0, the client library of Home Assistant 2026.12.1: `_frame_helper/noise.py`, `_frame_helper/plain_text.py`, `connection.py`, `client.py`, and the message definitions in `api_pb2.py`;
- Home Assistant 2026.12.1, `homeassistant/components/esphome/`: `config_flow.py`, `manager.py`, `entry_data.py`, `entity.py`, `sensor.py`, `binary_sensor.py`, `event.py`, `light.py`, `number.py`, `select.py`, `switch.py`, `time.py`, and on 2026-12-09 `media_player.py` and `ffmpeg_proxy.py`;
- ESPHome's `dev` branch of that day: `api_frame_helper_noise.cpp`, `api_frame_helper_plaintext.cpp`, `api_connection.cpp`, `api_server.cpp`, `api.proto`, `mdns_component.cpp` and `noise.h`.

### Framing

| Session | Frame |
|---------|-------|
| plaintext | `00`, the body length as a varint, the message type as a varint, the protobuf body |
| Noise | `01`, the payload length as 2 bytes big-endian, the payload. After the handshake the payload is encrypted; inside it are the message type (2 bytes), the body length (2 bytes) and the body |

The first byte of a connection decides. `01` starts a Noise handshake. `00` is a plaintext session, taken only while the clock waits to pair. A paired clock answers `00` with the Noise frame `01` `Bad indicator byte`, as ESPHome's Noise code does; aioesphomeapi reports that as "Connection requires encryption". Any other first byte closes the connection.

The Noise handshake is `Noise_NNpsk0_25519_ChaChaPoly_SHA256`, done with `github.com/flynn/noise`:

1. The client sends a hello frame. aioesphomeapi sends it empty, `01 00 00`. Its length (2 bytes) and its payload follow `NoiseAPIInit` in the prologue, which is therefore `NoiseAPIInit\0\0`.
2. The clock answers with its hello: `01` (the protocol it chose), the device name, `00`, the MAC of `wlan0` as 12 lowercase hex digits, `00`. aioesphomeapi reads the name and MAC from it, also when the handshake then fails.
3. The client sends `00` and the first handshake message (its ephemeral key and a tag, 48 bytes).
4. The clock answers `00` and the second message (48 bytes). From then on the client sends with the first cipher state of the split, the clock with the second.

A handshake that fails gets a frame with `01` and the reason, then the connection closes. `Handshake MAC failure`, the reason for a wrong key, is the text aioesphomeapi reports as "Invalid encryption key".

### Protobuf

`internal/esphome/proto.go` encodes varints, length-delimited fields (strings, bytes) and fixed32 fields (floats, entity keys), and leaves out zero values, as proto3 does. The decoder also skips fixed64 fields. There is no generated code and no protobuf library.

### Messages

| Type | Message from the client | The clock |
|------|-------------------------|-----------|
| 1 | `HelloRequest` | `HelloResponse` (2): API version 1.10, `clockd <build date>`, the device name |
| 3 | `AuthenticationRequest` | ignores it. Home Assistant 2026.12.1 still sends it; ESPHome dropped passwords in 2026.1 |
| 5 | `DisconnectRequest` | `DisconnectResponse` (6), then closes |
| 7 | `PingRequest` | `PingResponse` (8) |
| 9 | `DeviceInfoRequest` | `DeviceInfoResponse` (10), below |
| 11 | `ListEntitiesRequest` | one list message per [entity](#entities): `ListEntitiesBinarySensorResponse` (12), `...LightResponse` (15), `...SensorResponse` (16), `...SwitchResponse` (17), `...TextSensorResponse` (18), `...NumberResponse` (49), `...SelectResponse` (52), `...MediaPlayerResponse` (63), `...TimeResponse` (103) or `...EventResponse` (107); then `ListEntitiesDoneResponse` (19) |
| 20 | `SubscribeStatesRequest` | a state message for each state it has, another one at every change: `BinarySensorStateResponse` (21), `LightStateResponse` (24), `SensorStateResponse` (25), `SwitchStateResponse` (26), `TextSensorStateResponse` (27), `NumberStateResponse` (50), `SelectStateResponse` (53), `MediaPlayerStateResponse` (64) or `TimeStateResponse` (104); and an `EventResponse` (108) for each event from then on |
| 32, 33, 51, 54, 65, 105 | `LightCommandRequest`, `SwitchCommandRequest`, `NumberCommandRequest`, `SelectCommandRequest`, `MediaPlayerCommandRequest`, `TimeCommandRequest` | passes the command to the entity, only in a session encrypted with the key; see [Controls](#controls) and [Media player](#media-player) |
| 38 | `SubscribeHomeAssistantStatesRequest` | one `SubscribeHomeAssistantStateResponse` (39) per state the clock wants, only in a session encrypted with the key; see [Weather and alerts from Home Assistant](#weather-and-alerts-from-home-assistant) |
| 40 | `HomeAssistantStateResponse` | kept when it is one of the states asked for, in a session that got them |
| 89, 91, 92, 119, 121, 123 | `SubscribeVoiceAssistantRequest`, `VoiceAssistantResponse`, `VoiceAssistantEventResponse`, `VoiceAssistantAnnounceRequest`, `VoiceAssistantConfigurationRequest`, `VoiceAssistantSetConfiguration` | see [Voice assistant](#voice-assistant), only in a session encrypted with the key |
| 124 | `NoiseEncryptionSetKeyRequest` | `NoiseEncryptionSetKeyResponse` (125), see [Pairing](#pairing) |
| other | | ignored, with a line in the `-debug` log. Home Assistant 2026.12.1 sends 34 (subscription to its actions) after connecting; it needs no answer |

Before the hello only a ping or a disconnect is taken; anything else closes the connection.

The API version is 1.10. In aioesphomeapi 46.30.0 and Home Assistant 2026.12.1, below 1.6 lights use the old color fields, and below 1.10 the voice assistant features come from an old field. From 1.14 on the object id may be left out. From 1.15 on Home Assistant asks for `DeviceCapabilities` (149) after the device info and waits for the answer, which `clockd` does not give. Below 1.11 the media player's features are made up from its `supports_pause` field; from 1.11 on they come from its `feature_flags` field (see [Media player](#media-player)). So 1.10 covers the lights, the media player and the voice assistant, and stays below 1.15.

`DeviceInfoResponse`:

| Field | Value |
|-------|-------|
| `name` | `device_name` |
| `mac_address` | the MAC of `wlan0`, in capitals with colons; Home Assistant's unique id for the device |
| `esphome_version` | the build date of `clockd`; Home Assistant shows it as the firmware |
| `model`, `manufacturer` | `Smart Clock Essential`, `Lenovo` |
| `webserver_port` | 80, which gives the device a Visit link to the web UI |
| `api_encryption_supported` | true |
| `api_encryption_provisionable` | true while the clock is not paired |
| `voice_assistant_feature_flags` | 53, see [Voice assistant](#voice-assistant) |
| `friendly_name`, `project_name` | empty |

With `friendly_name` empty, Home Assistant names the device after `name`, with a capital: `Luna`. `project_name` stays empty because Home Assistant splits it at the first dot into the manufacturer and the model it shows (`async_get_manufacturer_model` in `manager.py`); a project name would replace Lenovo and Smart Clock Essential, and one without a dot fails there (?, read in the source, not tried).

### Entities

| Object id | Type | Device class | Unit, decimals, state class | Category | Event types |
|-----------|------|--------------|-----------------------------|----------|-------------|
| `illuminance` | sensor | `illuminance` | lx, 1, measurement | | |
| `mute` | binary sensor | | | | |
| `alarm_button`, `play_button`, `plus_button`, `minus_button` | event | `button` | | | `press`, `hold` |
| `tap` | event | | | | `tap` |
| `alarm` | event | | | | `ringing`, `snoozed`, `dismissed`, `timeout` |
| `alarm_ringing` | binary sensor | | | | |
| `ringing_alarm` | sensor | | 0 | | |
| `time_synced` | binary sensor | | | diagnostic | |
| `wifi_signal` | sensor | `signal_strength` | dBm, 0, measurement | diagnostic | |
| `weather_warning` | text sensor | | | | |

The names are the object ids in words: `Illuminance`, `Mute switch`, `Alarm button`, `Wi-Fi signal` and so on. The controls are listed in [Controls](#controls). An entity's key in the API is the 32-bit FNV-1 hash of its object id, so it stays the same across restarts. Home Assistant 2026.12.1 builds the entity's unique id from the device's MAC and the entity's name (`build_unique_id` in aioesphomeapi's `model.py`, version 3: `<MAC>/0/sensor/Illuminance`), so renaming an entity in `clockd` would give Home Assistant a new entity and orphan the old one. Home Assistant calls them `sensor.luna_illuminance`, `binary_sensor.luna_mute_switch`, `event.luna_alarm_button` and so on.

States and events are sent differently, as in ESPHome:

- A state (sensor, binary sensor) is kept by the server. A client gets each state when it subscribes and then every change; a value equal to the last one is not sent again.
- An event is not kept. It goes to the sessions subscribed at that moment, in the order of firing, and is lost for a client that is not connected. Home Assistant's `entry_data.py` passes on every `EventResponse`, also one equal to the previous (it skips equal states, but not events).
- Each session has a queue of 16 events. When it is full, because the client does not read, further events for that session are dropped, with a line in the `-debug` log. Firing an event never waits for the network, so the buttons and the alarms behave the same whether Home Assistant is connected, slow or gone.
- One goroutine per session sends both. Events keep their order among themselves. Before an event the goroutine sends every state that was set before the event was fired, so the `ringing_alarm` sensor arrives before its `ringing` event (unit test `TestSensorsAndEvents`, and measured against Home Assistant, see [Verification](#verification-2)). A state set after an event may still arrive before it: at a dismissal, the sensor's `0` came before the `dismissed` event 11 times out of 13 and after it twice.

Because events are lost while Home Assistant is not connected, the `alarm` event alone cannot tell whether an alarm rings now: after a restart of `clockd` during a ring, Home Assistant's last `alarm` event stays `ringing` (measured, see [Verification](#verification-2)). The binary sensor `alarm_ringing` is there for that: the main loop sets it every round from the alarm's state, and as a state it is sent again at every connect.

What feeds them:

- `illuminance`: the light level rounded to 0.1 lux, sent when it changed by at least 0.2 lux and by a tenth of the last value sent, and at most every 10 s. Without that margin a dark room, where the reading moves between 0.0 and 0.1 lux, gave Home Assistant a new value every 10 to 15 s. The value is a 32-bit float, so Home Assistant stores 0.6 as `0.600000023841858` and shows it with one decimal.
- `mute`: the switch read with `EVIOCGKEY` at start, then each key event of the switch (see [hardware.md](hardware.md#mute-switch)). It has no state when the keypad cannot be opened.
- the button events: the presses of [`buttons.Presses`](#button-presses), a short press as `press` and a long press as `hold`, before the main loop acts on them. A long press is reported at 2 s while the key is still down. The reset chord and presses of two keys together give none.
- `tap`: every tap that the [tap detector](#tap-detection) reports, whether or not an alarm rings. Moving or picking up the clock is not reported: the detector takes it as one long spike and drops it, so there is no movement event.
- `alarm`: `ringing` when an alarm starts and when a snooze ends, `snoozed` on a tap while it rings, `dismissed` on the alarm button while it rings or is snoozed, `timeout` after `ring_timeout_minutes`. A [reset](#reset) while it rings stops it without an event; the reset unpairs anyway.
- `time_synced`: on while the last successful sync with the [time server](#time-server) is less than 3 hours old (a sync every hour, so two may fail). A time set from a browser does not count.
- `weather_warning`: with an alert entity set, the text of that entity (see [Weather and alerts from Home Assistant](#weather-and-alerts-from-home-assistant)); otherwise the headlines of the [MeteoAlarm](#meteoalarm) warnings in force now, as long as the warning icon would show them (`weather_alerts` on, data less than an hour old), each headline once, joined with `; ` and cut to 255 characters, Home Assistant's limit for a state. `none` otherwise.
- `wifi_signal`: the level of `wlan0` in `/proc/net/wireless` (the fourth column, `-56.` for -56 dBm), read once a minute and sent when it moved by 3 dB or more from the last value sent; no value while the line is missing or not negative, and Home Assistant keeps the last one. The web UI's status page reads the same file. On the clock that value matched `wpa_cli signal_poll`'s `RSSI` in 6 readings 3 s apart (-56 to -60 dBm). It also changes without `wpa_cli`, by 1 to 5 dB from one reading to the next 4 s later. Reading it costs a file read a minute, also when the clock is not paired.

### Controls

| Object id | Type | Range, options | Category | Setting |
|-----------|------|----------------|----------|---------|
| `night_light` | light, color mode brightness (3) | brightness 0 to 1 | | on: the state set by holding minus; brightness: `night_light_level` / 255 |
| `brightness_offset` | number | -9 to 9, step 1 | config | `brightness_offset` |
| `display_off_below_lux` | number, lx | 0 to 50, step 0.1 | config | `display_off_below_lux` |
| `volume` | number | 1 to 10, step 1 | config | `volume` |
| `time_format` | select | `24h`, `12h` | config | `time_format` |
| `temperature_unit` | select | `C`, `F` | config | `temperature_unit` |
| `weather_alerts` | select | `auto`, `on`, `off` | config | `weather_alerts` |
| `alarm_<n>_time` | time | hour and minute | | slot n's time |
| `alarm_<n>` | switch | | | slot n's enabled flag |
| `alarm_<n>_repeat` | select | `once`, `weekdays`, `weekend`, `daily`, `custom` | | slot n's repeat rule |
| `alarm_<n>_silent` | switch | | | slot n's silent flag |

The ranges and options are the constants and lists of `internal/settings` that the settings file and the web UI check, so there is one copy of them. `display_off_below_lux` got its upper limit of 50 lux with the controls, because a number in Home Assistant needs one. Before, any value from 0 up was taken. 50 lux is where the second-brightest step of the [brightness curve](#brightness) starts; room light with lamps on reads about 2 lux. A settings file with more than 50 gets the default, 0.5, with a line in the log, and the web UI refuses it. The light lists only the color mode brightness: with API 1.10, Home Assistant reads `supported_color_modes` and ignores the legacy flags (`supported_color_modes_compat` in aioesphomeapi's `model.py`); it sends the brightness as 0 to 1. Home Assistant offers flash and transition for every ESPHome light with brightness; the clock ignores both. `weather_alerts` is a select rather than a switch, because `auto` is a third state that a switch cannot show.

The command path:

1. The session's reader gets the command. In a plaintext session or a Noise session with the zero key, that is while pairing, it is refused and logged at most once a minute. A command for an unknown key, or of the wrong kind for its entity, is ignored with a line in the `-debug` log. A select command with an option that is not in the list is ignored.
2. The entity's callback in `cmd/clockd/homeassistant.go` turns it into the text the web UI's forms send: a number as its shortest decimal (`7`, `0.1`, `NaN`), the light's brightness as `round(brightness × 255)`, an alarm time as `HH:MM`. Seconds of a time are dropped.
3. It goes to the main loop as a `request` on the same channel as the web UI's forms, and the loop checks it with `settings.Apply` for settings and with `MinuteOfDay.UnmarshalText` and `Days.UnmarshalText` for alarms, as the forms are checked. NaN, infinities, a volume of 2.5, an hour of 24 or more, an alarm slot that no longer exists: all are refused there.
4. A refused command changes nothing and is logged with the reason. Home Assistant does not change its state for a command (its `number.py`, `select.py`, `switch.py`, `light.py` and `time.py` only send the command and wait for a state), so it keeps showing the clock's value. Sending the same state again would not help: `entry_data.py` drops a state equal to the last one.
5. An accepted command changes the settings at once and is saved at once, unless the last save for a command is less than 5 s old. Then the save waits until 5 s after that one and takes every change that came in the meantime. A save for any other reason (a button, the web UI, a ringing alarm) also saves a waiting change, `SIGTERM` saves it before `clockd` exits, and a change of the settings file on disk drops it; Home Assistant then gets the file's values.

`custom` in the repeat select stands for any set of days that is not one of the four rules. Choosing it from Home Assistant is refused, and the select keeps its state.

States go the other way through one call: every round of the main loop (twice a second, and after each request) calls `setControls` with the settings, the night light's state and the warning text. When they differ from the last round's, it builds every control's state and the server sends the ones that changed; otherwise it only compares (15 µs on the clock, against 0.45 ms for building the states; Go benchmarks run on the clock). So a change from the web UI, the buttons, set mode, the settings file, a `once` alarm that switches itself off, or Home Assistant itself reaches Home Assistant the same way.

The alarm entities follow the number of slots in the settings. When it changes, the server gets the new list and sends a `DisconnectRequest` to every session, as when the key is set. Home Assistant lists the entities only when it connects (`device_info_and_list_entities` in `manager.py`); when it reconnects, `async_static_info_updated` in `entity.py` adds the new ones and removes from its entity registry the ones that are no longer listed. The unique id comes from the name (`<MAC>/0/switch/Alarm 4`), so a slot that comes back gets its old entity ids again.

Limits for the controls, against a client that has the key and misbehaves:

- commands are taken one at a time, at most every 50 ms over all sessions; the reader of the session waits, so a flood fills the socket buffers and delays the commands, Home Assistant's included, but not the main loop;
- commands write the settings file at most once per 5 s, also under a steady flood. The file is about 1 KB. `/data` is UBIFS on 476 erase blocks of 248 KiB with 4 KiB pages; the highest erase count in `/sys/class/ubi/ubi8/max_ec` was 240 on 2026-12-08. How many erase cycles the NAND takes is not known (?), so the limit guards against an automation that loops, not against normal use;
- out-of-range and non-finite values, unknown options and keys and long strings are refused before or in the main loop, as above. Messages stay below the 8 KiB limit of every session.

### Media player

The entity `media_player`, named `Media player`, is listed with `ListEntitiesMediaPlayerResponse` (63): `supports_pause` (field 8) set, and two `supported_formats` (field 9), both `flac`, 48000 Hz, 2 channels, `sample_bytes` 2, the first with purpose default (0) and the second with purpose announcement (1). Its state is `MediaPlayerStateResponse` (64): state idle (1), playing (2) or paused (3), `volume` as `media_volume` / 10, and `muted`. Read on 2026-12-09 in Home Assistant 2026.12.1 (`esphome/media_player.py`, `esphome/ffmpeg_proxy.py`) and aioesphomeapi 46.30.0 (`model.py`, `client.py`):

- Below API 1.11, aioesphomeapi gives the player play media, browse media, stop, volume set, mute and announce, and pause and play when `supports_pause` is set (`feature_flags_compat`). That is everything the clock does, so it stays at 1.10. At 1.11 the field `feature_flags` (11) would be used instead; it would add turn on and off, volume step, enqueue, repeat and clear playlist, none of which the clock does. Measured: Home Assistant showed `supported_features` 1200653, which is pause, volume set, mute, play media, stop, play, browse media and announce.
- Home Assistant maps the states idle, playing, paused, off and on, but has no state for announcing (`_STATES` in `media_player.py`), so the clock reports playing during an announcement, as ESPHome does.
- For a URL, Home Assistant hands the clock a URL of its own ffmpeg proxy, `/api/esphome/ffmpeg_proxy/<device>/<random>.flac`, made absolute with Home Assistant's internal URL. It picks the first format with purpose default, or for an announcement the first with purpose announcement. The proxy needs no login and runs `ffmpeg -i <url> -f flac -ar 48000 -ac 2 -sample_fmt s16 ... pipe:`, and streams ffmpeg's output without a `Content-Length`. So a radio station is one endless FLAC stream, and a file one that ends. `extra: {bypass_proxy: true}` in `play_media` skips the proxy; Music Assistant does that and sends its own stream in the first listed format (read in Music Assistant 2.10.15, not tried).
- `MediaPlayerCommandRequest` (65) carries `has_command`/`command` (3), `has_volume`/`volume` (5), `has_media_url`/`media_url` (7) and `has_announcement`/`announcement` (9). A URL with the announcement flag is an announcement; any other URL replaces the media, also with `command` enqueue (8), because the clock keeps no queue. Commands play (0), pause (1), stop (2), mute (3), unmute (4) and toggle (5) act on the player, volume up (6) and down (7) change `media_volume` by one; repeat, clear playlist and turn on or off do nothing. A volume becomes `round(volume × 10)`, held to 1 to 10, so 0 gives 1.
- The volume goes to the main loop as a change of `media_volume`, like the other [controls](#controls), and is saved with the same 5 s rule. Mute and the other commands go to the main loop as a request for the player and are not saved. The URL is logged without its query, because Home Assistant signs media URLs with a token there.

How the clock plays it is in [Media](#media).

### Weather and alerts from Home Assistant

The settings `weather_entity` and `alert_entity` make the clock ask Home Assistant for entity states, as an ESPHome device does with `homeassistant` sensors. Read on 2026-12-08 in aioesphomeapi 46.30.0 (`client.py`: `subscribe_home_assistant_states_and_services`, `client_base.py`, message ids 38, 39 and 40 in `core.py`, fields in `api_pb2`) and Home Assistant 2026.12.1 (`manager.py`: `async_on_state_subscription`, `_send_home_assistant_state`, `_send_home_assistant_state_event`):

- After connecting, Home Assistant sends `SubscribeHomeAssistantStatesRequest` (38, no fields) together with 20 and 34. It keeps listening for `SubscribeHomeAssistantStateResponse` (39: `entity_id` 1, `attribute` 2, `once` 3) for the whole session.
- For each subscription it sends the current state at once, then each change, as `HomeAssistantStateResponse` (40: `entity_id` 1, `state` 2, `attribute` 3). For an attribute it sends the attribute as text (`str()` in Python; booleans as `on`/`off`).
- It sends nothing when the entity does not exist, or the attribute is missing. When the entity or the attribute is removed later, it sends `None`. It sends nothing again while the value stays the same, so there is no periodic resend.
- The integration's "allow the device to perform Home Assistant actions" option applies to actions only, not to these subscriptions.

What the clock asks for: with a weather entity, its state (the condition) and the attributes `temperature`, `temperature_unit`, `wind_speed` and `wind_speed_unit`; with an alert entity, its state. `once` is never set. Home Assistant asks for the list only when it connects, so a changed list ends the sessions with a `DisconnectRequest`, as a changed list of entities does, and Home Assistant connects again about 5 s later.

Limits:

- The clock answers 38 only in a session encrypted with the key. A plaintext or zero-key session in the pairing window gets no subscriptions, and its states are ignored, so it cannot feed the clock weather.
- A state is kept only from a session that got the subscriptions, and only for an entity and attribute asked for. It is kept as at most 255 printable characters; messages are at most 8 KiB anyway.
- The states sit in a map in `internal/esphome`. The main loop reads it once per round (twice a second) and makes no request of its own, so a flood of states does not wake the main loop. Nothing of it is saved. Each change of values is one line in the log, so a flood that keeps changing them writes at most two lines a second per entity.
- When the last session that got the subscriptions ends, the states are dropped; Home Assistant sends them all again when it reconnects.
- Numbers are taken only when finite and at most 1000 in size, so `nan`, `inf` or `1e300` cannot reach the conversion to whole degrees.

Conversion (`internal/weather/homeassistant.go`): temperature from `°C` or `°F` to °C (the two units Home Assistant has for a weather entity); wind from `km/h`, `m/s`, `mph`, `kn`, `ft/s` or `Beaufort` (0.836 × B^1.5 m/s, so force 6 is 44 km/h and lights the wind icon, force 5 is 34 km/h and does not) to km/h. These are the units Home Assistant's weather entities allow (`VALID_UNITS_TEMPERATURE` and `VALID_UNITS_WIND_SPEED` in its `weather/const.py`, plus kelvin). A missing value, an unknown unit or a value that is not a number leaves the temperature digits blank or the wind icon off; the condition icons still show. The condition is mapped to icons by the table in [daemon.md](daemon.md#weather-from-home-assistant). It follows the mapping of Open-Meteo's codes where the two meet (Home Assistant's own `open_meteo` integration maps codes 0 and 1 to `sunny`, 2 to `partlycloudy`, 3 to `cloudy`, 45 and 48 to `fog`, and so on); `clear-night` shows the sun, as WMO code 0 does at night. The display has no hail or night icon: `hail` shows snow.

The alert rule: a state of `off`, `none`, `false` (any case), a number equal to zero (`0`, `0.0`) or empty is no warning; any other known state is one, with the state as its text. `on` says nothing by itself, so its text is `<entity> is on`.

The clock's own `sensor.<device_name>_weather_warning` is refused as alert entity by the settings check, also when `device_name` is changed to match. Home Assistant builds that id with `slugify("<device_name> Weather warning")`, which turns hyphens into underscores: checked with its `slugify` for `luna`, `m-five` and `my-clock-2`, and on the test Home Assistant for a device named `mfive`. An entity renamed in Home Assistant gets past the check. That loop is harmless: with a test server on the host and the test Home Assistant on 2026-12-08, the own sensor as alert entity stayed at `none`, and an echo of a text gives the same text.

Staleness, in `cmd/clockd/weather.go` (`haFeed`): Home Assistant counts as vouching for its values while a session that got the subscriptions is open and the entity's state is known, that is not `unavailable`, `unknown` or `None`. The values of the last such round are kept, with that time as their age. Before the first such round, after a start of `clockd` or with a newly set entity, Home Assistant is not the source yet and the poller goes on, so a clock that starts while Home Assistant is away shows Open-Meteo's weather at once (unit test `TestWeatherFeed`, and measured on the clock, see below).

- Home Assistant is the source for an hour after it last vouched. In that hour the clock shows its last values, if any, and the poller does not ask Open-Meteo or MeteoAlarm. This is the same hour after which Open-Meteo data is blanked, so a value is never shown more than an hour after its source last stood by it.
- After that hour, the clock uses Open-Meteo or MeteoAlarm data again, which the poller now fetches at once, if `location` is set. As soon as Home Assistant vouches again, it is the source again. Switching to Open-Meteo needs an hour without Home Assistant, so the sources cannot flap.
- Home Assistant cannot tell the clock that a weather integration stopped updating while its entity stays available; the clock then shows the old values for as long as that lasts.
- The hour is measured on Go's monotonic clock, so the time sync after a boot does not shorten or stretch it.
- Home Assistant sends the state and each attribute as separate messages. A round that falls between them would show the new condition with the old temperature, or no temperature after a reconnect, for half a second (?, not seen: the messages of one change arrived within the same round in every test).

The clock logs each switch (`weather: from Home Assistant's weather.home, Open-Meteo is not asked`, `weather: no values from Home Assistant's weather.home, Open-Meteo is asked`) and each change of values (`weather from weather.home: -3.4 °C, condition rainy, icons rain+wind, wind 45 km/h`).

The bytes were checked against aioesphomeapi 46.30.0's `api_pb2` (`SerializeToString` of `SubscribeHomeAssistantStateResponse` with and without an attribute, and of the `HomeAssistantStateResponse` messages its client sends), in `internal/esphome/subscribe_test.go`.

Checked without the clock on 2026-12-08: `clockd`'s Home Assistant code (`loadHomeAssistant`, `states`, `updateFeeds`, `shownWeather`, `setControls`) ran in a throwaway Go test on the host, and the test Home Assistant 2026.12.1 paired with it as a second ESPHome device. States were set through Home Assistant's REST API and the display bytes and states were logged every 200 ms:

- the state and the 4 attributes arrived within a second of connecting; alert `on`, `Red: storm <b>&` and `0` gave the expected text and warning bit;
- `unavailable` set without attributes: Home Assistant sent `None` for every attribute, and the last values stayed;
- -0.4 °C showed `0` without a minus; `12,5` left the digits blank; 99.5 °F showed `38`; Beaufort 6 lit the wind icon;
- an entity deleted in Home Assistant: `None` for the state and the attributes; an entity that did not exist when Home Assistant connected: nothing, then all values as soon as it was created;
- a restart of Home Assistant: the session ended, the states were dropped, and the last values stayed while it came back;
- aioesphomeapi's own client with the key: without a subscription request, nothing changed; with one, it got the 6 subscriptions (`attribute` empty for the state) and its states replaced Home Assistant's until Home Assistant sent a change. Any client with the key is trusted that far.

Verified on the clock on 2026-12-08 against Home Assistant 2026.12.1 with a template weather entity driven by `input_select` and `input_number` helpers, an `input_boolean` and an `input_text` as alert entities, and the display bytes from the `-debug` log (second chip; byte 1 the ones digit, byte 3 minus `01`, hundreds `06`, °F `08`, °C `10`, fog `20`, warning `40`; byte 4 sun `01`, cloudy `02`, wind `04`, snow `08`, rain `10`, thunderstorm `20`):

| Step | Result |
|------|--------|
| both entities set on the Home Assistant page | `asking for 6 states`, the session ended, Home Assistant connected again 5 s later, the weather 1 s after that; `weather: from Home Assistant's weather.test, Open-Meteo is not asked` and the same for MeteoAlarm. On 2026-12-09 the log had no `GET` line for 20.5 minutes after that, past the 15-minute poll, without `-debug` and with it |
| every condition at 5 °C, wind 10 km/h | byte 4: `sunny`, `clear-night` `01`; `partlycloudy`, `cloudy` `02`; `rainy`, `pouring` `10`; `snowy`, `hail` `08`; `snowy-rainy` `18`; `fog` byte 3 `30` (°C and fog); `lightning` `20`; `lightning-rainy` `30`; `windy` `04`; `windy-variant` `06`; `exceptional` `00` |
| -3.4, -15, -0.4, 99.5, 150, 199, 200, -199.6 °C, clock in °C | `-3`, `-15`, `0`, `100`, `150`, `199` with minus and hundreds as needed; 200 and -199.6 left the digits and unit blank |
| 40, -30, 93.4 °C, clock in °F | `104`, `-22`, blank (200 °F) |
| Home Assistant switched to US customary units (`temperature: 104`, `-22`, `26` °F; wind in mph), clock in °F, then in °C | `104`, `-22`, `26` °F; `-3` °C |
| wind 38.9 and 39 km/h | wind icon off, on. In mph Home Assistant rounds 39 km/h to 24.23 mph, 38.99 km/h, so the icon stayed off |
| six temperature changes, read on `/status.json` from another computer | 0.14 to 0.59 s after the service call returned |
| the weather entity `unavailable` | the last values stayed on the display; the page said `weather.test is unavailable; the last values are shown until` an hour later |
| `input_boolean` alert on, off | warning bit `40` on and off; `sensor.luna_weather_warning` `input_boolean.test_storm is on`, then `none`, both before the display was read 2.5 s after the change |
| `input_text` alert `Orange wind warning <b>&`, then `none` | warning on, the sensor showed the text unchanged; then off and `none` |

Verified on the clock on 2026-12-09 with the committed build, the same entities and Home Assistant, the display bytes from the `-debug` log and the page and `/status.json` read with `curl`:

| Step | Result |
|------|--------|
| alert state set to each of `Red: storm`, `green`, `on` | warning bit `40` on; the Weather warning sensor showed `Red: storm`, `green`, `input_text.test_warning is on` |
| alert state set to each of `0`, `0.0`, ` 0 `, `off`, `OFF`, `none`, `false`, empty | warning bit off, the Weather warning sensor `none` |
| alert `unavailable` and `unknown` set through the REST API while `Red: storm` was shown | the warning and the sensor stayed; the page said `input_text.test_warning is unavailable; the last values are shown until` an hour after the last known state |
| refusals on the page: `sensor.outside`, `weather`, `weather.`, `weather.test!` as weather entity; `sensor.luna_weather_warning` (also in capitals and with spaces around it), `input_text`, a space in the id, `_x.y`, `a.b.c`, `sensor.x_`, `sensor.ü`, `sensor..x`, a newline, 257 characters as alert entity | each 400 with the reason, the settings file unchanged (same `md5sum`); a POST without a session went to `/login`, one with a foreign `Origin` got 403 |
| the clock's other entities as alert entity: `binary_sensor.luna_alarm_ringing`, `binary_sensor.luna_time_synced` | taken; off and `none`, then the warning on and the sensor `binary_sensor.luna_time_synced is on`, steady |
| entities that do not exist set on the page | Open-Meteo and MeteoAlarm fetched at once and shown; the page said `Waiting for Home Assistant (Home Assistant sent nothing for weather.nope: check that the entity exists); Open-Meteo is used until it sends.` |
| entities made through the REST API, set on the page, then deleted in Home Assistant | 12 °C, sun and the warning shown; after the deletion the display stayed, the sensor kept `Red: storm`, the page named the entity and said the last values are shown until an hour later (the build of that day worded it `weather.tmp is None`; it now says `weather.tmp no longer exists in Home Assistant`); no log line |
| `ha-test` stopped while it was the source (`docker stop`), the clock not restarted | the page said `Home Assistant is not connected; the last values are shown until` an hour after the session ended; no `GET` and the same display for 59 minutes; exactly one hour after the session ended the switch to Open-Meteo (and MeteoAlarm) was logged, both fetched in the same second, Open-Meteo's values and no warning on the display, the page said `Home Assistant has given nothing for an hour (Home Assistant is not connected), so Open-Meteo is used until it does.` |
| `ha-test` started again | 2 s after Home Assistant connected, `weather: from Home Assistant's weather.test, Open-Meteo is not asked` and the same for MeteoAlarm; its values and the warning back on the display |
| `clockd` restarted while `ha-test` was stopped | the time and Open-Meteo's temperature and icons on the display 1 s after the start, both feeds fetched; the page said `Waiting for Home Assistant (Home Assistant is not connected); Open-Meteo is used until it sends.` After `docker start`, Home Assistant's values 2 s after it connected, and no `GET` in the 16 minutes that followed |
| `clockd` restarted with `ha-test` running | `asking for 6 states` at the start, Home Assistant connected 3 s later and the values came 1 s after that. The poll at the start had begun before: the Open-Meteo request was 1 s before Home Assistant's values, and the MeteoAlarm request in the same second as them |
| both fields cleared on the page | `asking for 0 states`, Open-Meteo and MeteoAlarm fetched in the same second and shown; no note on the page |
| `docker logs ha-test` over the whole run | no line about the clock or the ESPHome integration; only the warning for the test's custom component and, after the first `docker stop`, the recorder's warning that the database was not shut down cleanly |

CPU and memory with Home Assistant as the source are in the table under [Resource use](#resource-use).

### Pairing

| State | Port 6053 | Takes | `_esphomelib._tcp` TXT records |
|-------|-----------|-------|--------------------------------|
| not paired | closed | nothing | not announced |
| pairing window, 5 minutes | open | plaintext, and Noise with the all-zero key | `version=<build date>`, `mac=<12 hex digits>`, `network=wifi`, `api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256`, `api_provisioning=zero-psk` |
| paired | open | Noise with the key | `version`, `mac` and `network` as above, `api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256` |

These are the TXT records of ESPHome's `mdns_component.cpp` that Home Assistant reads, without the ones that describe ESPHome firmware (`config_hash`, `platform`, `board`). The service goes into the [mDNS](#mdns) responder's list when a window opens or the clock is paired, and leaves it otherwise; a change of the TXT records sends a goodbye for the old record and announces the new one.

The key is only taken from a `NoiseEncryptionSetKeyRequest` in a Noise session with the zero key, while the window is open: base64 of 32 bytes that are not all zero. Over plaintext it is refused, so the key never crosses the network unencrypted; ESPHome still takes it there, with a warning that this ends in 2027.2.0, and Home Assistant 2026.12.1 uses the zero-key session when the device info says `api_encryption_provisionable`. A paired session cannot change the key either.

When the key is taken, `clockd` writes `/data/cfw/homeassistant.json` with the key in base64 (`{"noise_psk": "..."}`, mode 600, through a temporary file, `fsync` and rename like the [settings file](#settings-file)), closes the window and answers success. 100 ms later it sends a `DisconnectRequest` to every session, closes them, and from then on takes only the new key, as ESPHome's `api_server.cpp` does. At start a file that cannot be read, or whose key is not 32 bytes, is logged and counts as not paired.

Unpair in the web UI, a [reset](#reset) and the end of a window without pairing all close the port and end the sessions. Unpair and the reset also remove the file. The window opens only from the web UI, behind the [login](#login), and not on the setup hotspot, which serves only the Login and Wi-Fi pages.

Home Assistant's `config_flow.py` has two ways in, and both end in the same key exchange. Discovery (`async_step_zeroconf`) aborts without a `mac` TXT record. It takes the unique id from `mac` and the name from `friendly_name` or the host name; with `api_encryption` in the TXT records it skips plaintext. The manual step (`async_step_user`) takes the host and port. Both go on to `_async_try_fetch_device_info`. Without `api_encryption`, it fetches the device info in plaintext and creates the entry. The integration then sends the key itself (`_handle_dynamic_encryption_key` in `manager.py`).

### Limits

Against a peer on the network that does not follow the protocol:

- at most 4 sessions at a time. A fifth connection ends a session that has not said hello yet, so silent connections cannot keep Home Assistant out; when all 4 have said hello, the new connection is closed at once;
- the handshake and the hello within 20 s of the connection;
- after the hello, a session ends after 2 minutes without a message. `clockd` pings each session every minute, as ESPHome does. aioesphomeapi pings only after 20 s without a message from the clock, so while the light level changes it does not ping at all;
- a write that takes more than 10 s ends the session;
- handshake frames of at most 128 bytes and messages of at most 8 KiB, as ESPHome's limits for the handshake and for small devices; a larger length ends the session before anything is read;
- two goroutines per session, one reading, one sending state changes, events and pings;
- at most 16 events queued per session, see [Entities](#entities);
- refused sessions are logged at most once a minute.

### Verification

Against Home Assistant 2026.12.1 in a container on another computer, which reached the clock through a router and a VPN, so without mDNS. The flows were driven through Home Assistant's REST and WebSocket API, the web UI with `curl` and the login code read from the `-debug` log.

| Step | Result |
|------|--------|
| not paired, no window | `dig @<address> -p 5353 _esphomelib._tcp.local PTR` got no answer, `_services._dns-sd._udp.local PTR` only `_http._tcp.local.`; port 6053 closed |
| Pair in the web UI | 303 back to the page, which said "Waiting for Home Assistant" and the end time; `home assistant: pairing window open for 5m0s`; the next display write `73 77 30 50 00 00 / 00 00 00 00 00 00, control ff`: `PAIr`, no icons, full brightness; `netstat` showed 6053 |
| `dig` in the window | PTR `luna._esphomelib._tcp.local.`, SRV `0 0 6053 luna.local.`, TXT with the records in the table above |
| Home Assistant's manual step with the address and port 6053 | `create_entry`, title `luna`. In the clock's log: a plaintext session of the flow; a plaintext session of the integration; a Noise session with the zero key; `key set`; the sessions closed; 6 s later a Noise session with the key that stayed. The page said Paired, with Home Assistant connected; the TXT record had `api_encryption`; the digits showed the time again; the file had mode 600 |
| the device in Home Assistant | name `Luna`, manufacturer Lenovo, model Smart Clock Essential, firmware `2026-12-08`, configuration URL `http://<address>:80`; entity `sensor.luna_illuminance` in lx, device class illuminance |
| values | 0.0 lux in the dark room; with a login code on the display the night light breathes and the sensor read 0.5 to 0.6 lux; Home Assistant's history had 0.0, 0.6, 0.5, 0.6, 11 s apart |
| aioesphomeapi 46.30.0 inside the container, paired | plaintext: `RequiresEncryptionAPIError` "Connection requires encryption"; the zero key: `InvalidEncryptionKeyAPIError` with `received_name=luna` and the MAC; Home Assistant's key: API 1.10, the device info above, the sensor and a state |
| `killall clockd`, restarted by the start script | `home assistant: paired, listening on port 6053`, and Home Assistant connected with its key 1 s after the start. A restart of Home Assistant reconnected as well |
| Unpair in the web UI | the file gone, port 6053 closed, a goodbye for the 4 records of the service; Home Assistant showed the sensor `unavailable` |
| Pair, and no pairing for 5 minutes | `home assistant: pairing window closed without pairing, port 6053 closed` exactly 5 minutes later, a goodbye, no PTR answer, the time back on the digits. During the window Home Assistant, which still had the old key, got `Handshake MAC failure`, fetched the device info in plaintext and started a re-authentication flow, step `reauth_encryption_removed_confirm` |
| Pair, and that flow confirmed | `reauth_successful`; the clock got a key over the zero-key session and Home Assistant reconnected with it |
| discovery | the entry deleted, Unpair, Pair. A small test integration in that Home Assistant started the ESPHome flow with source `zeroconf` (`hass.config_entries.flow.async_init`) with the host name, port and TXT records that `dig` read from the clock. The flow stopped at `discovery_confirm`, titled `luna`, with the MAC as unique id; confirmed, it created the entry and paired as above |

The sensors and events were checked the same way on 2026-12-08, with a script in the container that printed every `state_changed` of the clock's entities from Home Assistant's WebSocket API. Buttons were injected with `sendevent` into `/dev/input/event0`, taps with `rawwrite` into `/dev/input/event1` (see [hardware.md](hardware.md#accelerometer-mir3da)).

| Step | Result |
|------|--------|
| the encoding | the Go tests compare the list, state and event messages with the bytes that aioesphomeapi 46.30.0's `api_pb2` classes give for the same values, one per entity type; the message ids 12, 21, 107 and 108 and the field numbers were read from the same classes |
| `clockd` started with the new entities | Home Assistant reconnected by itself and added the 9 new entities, with the device classes, units, categories and event types of the table above; no new line in Home Assistant's log |
| plus held 3 s, then minus, play twice, alarm twice, short presses (150 ms) | `hold` for the plus button 2 s after the key went down, then `press` for each of the others, each in the same second as its press line in the `-debug` log (the log has whole seconds) |
| alarm held 3 s | `hold`; set mode opened and closed by itself 30 s later |
| a tap | `tap` |
| an alarm with `snooze_minutes` and `ring_timeout_minutes` 1, volume 1: a tap 10 s after it started, the alarm button 10 s after the snooze ended; a second alarm left alone | `ringing`, `tap` and `snoozed`, `ringing` 60 s later, `press` for the alarm button and `dismissed`; then `ringing` and `timeout` 60 s later. Each in the same second as its line in the clock's log |
| mute | `off` with the switch as it is. A key-down of the switch (`KEY_POWER`, 116) injected with `sendevent`, then a key-up 3 s later: `on`, then `off`. Flipping the real switch was not tried |
| Wi-Fi signal | -56, -61, -55, -59 dBm over 10 minutes; by hand, `/proc/net/wireless` and `wpa_cli signal_poll` both read -57 |
| time synced | `on` |
| a second client, paired with Home Assistant's key through aioesphomeapi, subscribed and then stopped with `SIGSTOP`; 40 play presses, 300 ms apart | all 40 handled in the clock's log at the usual pace (the night light on and off, as play did then), all 40 events in Home Assistant, none dropped for the stopped client (they fit in the socket buffers); the stopped client's session ended when it was killed |
| `clockd` restarted | the same 10 entities in Home Assistant's entity registry, none twice; the event entities kept the time of their last event; no new line in Home Assistant's log |
| an alarm snoozed twice with taps, then the alarm button while snoozed (second check, same day) | `ringing`, `snoozed`, `ringing`, `snoozed`, then `press` for the alarm button and `dismissed` |
| `clockd` stopped with `killall` 6 s into a ring; the start script started it again 4 s later | the entities went `unavailable`, then back; the `alarm` entity came back with its last event, `ringing`. The new `clockd` did not ring that alarm again, so no further `alarm` event came |

The controls were checked on 2026-12-08 against the same Home Assistant, through its REST API (service calls and states), with the same `state_changed` script running, and on the clock with the settings file, the log and `/sys/class/leds/night_light/brightness`.

| Step | Result |
|------|--------|
| the encoding | the Go tests compare every new list and state message with aioesphomeapi 46.30.0's `api_pb2` for the same values, and decode the command messages its client builds (`light_command` with brightness and transition, `number_command` with 7 and NaN, `select_command`, `switch_command`, `time_command` 06:45:30 and 99:00). The message ids and field numbers were read from the same classes |
| `clockd` started with the controls | Home Assistant reconnected by itself and added 17 entities (3 slots), with the ranges, steps, unit, options and categories of the table above, and states equal to the settings file; no new line in Home Assistant's log |
| `number.set_value` volume 3, brightness offset -2, display off below 1.3; `select.select_option` 12h, F, alerts off | each in the log (`home assistant: volume 3`), in the settings file, and back in Home Assistant's state; the display showed the time without a leading zero and the temperature in °F |
| `light.turn_on` with brightness 128, `light.turn_off`, `light.turn_on` without brightness, `light.turn_on` with `brightness_pct` 10 and a transition | the LED at 128, 0, 128, 26; Home Assistant's state on 128, off, on 128, on 26; the transition was ignored |
| `time.set_value` 06:45:30 for alarm 3, its repeat to `weekend`, alarm 2's repeat to `custom` | alarm 3 at 06:45, weekend; `custom` refused in the log, Home Assistant kept `once` |
| out of range through Home Assistant | volume 11, display off below 1e30, time 25:00, option `36h`: refused by Home Assistant itself (HTTP 400). Volume 2.5 and NaN reached the clock and were refused there; Home Assistant kept 3. Brightness 300 was cut to 255 by Home Assistant and taken |
| a client with Home Assistant's key, through aioesphomeapi: NaN, ±infinity, ±1e38, 0.5 and 11 for the volume and the display-off level; an option of 8000 characters and one with a NUL; times 99:00, 4294967295:4294967295, 23:60, 24:00; switch commands for unknown keys and a number command for a switch; brightness NaN, -1 and 1e38 | all refused with a log line, the long and the NUL option ignored in silence, the unknown keys in the `-debug` log; 0.5 and 11 lux were valid and taken. `clockd` kept running, `VmRSS` 15.2 MB before and after |
| the settings page of the web UI: volume 8, 24h, C, brightness offset 1, display off 0.5, alerts auto | Home Assistant followed within the second |
| minus twice, alarm short twice, injected | volume 7, then 6, alarm 1 on, then off, each in Home Assistant in the same second as the log line |
| with `setControls` skipping unchanged rounds: minus, alarm short, play, alarm short, play, injected; a whole settings file with another volume pushed, moved in place and synced | each in Home Assistant within 2 s of the injection (the REST API read 1 s after); the volume from the file within 2 s |
| set mode, injected: alarm held 3 s, plus, play three times | `Alarm 1 time` 08:00 and `Alarm 1` on in Home Assistant |
| the alarms page, 3 slots to 4 and back to 3 | the clock sent a disconnect; Home Assistant reconnected 5 s later and had `switch.luna_alarm_4` and the other two; back to 3, they were gone from the entity registry. Every entity of the clock was `unavailable` for those 5 s; no new line in Home Assistant's log |
| alarm 2 set from Home Assistant to two minutes ahead and switched on, volume 1, `snooze_minutes` 1; a tap 12 s into the ring, the alarm button 5 s after the snooze ended | `alarm_ringing` on 0.5 s after the `ringing` event, `Alarm 2` off at the same moment (a `once` alarm), `alarm_ringing` off with `snoozed`, on 0.5 s after the second `ringing`, off with `dismissed` |
| 100 `number.set_value` calls for the volume; Home Assistant took them in 0.5 s | taken at 20 a second over 5 s. The settings file was replaced twice (its inode, polled every 0.2 s on the clock): with the first command, and 5 s later with the last value. In the `-debug` log the light sensor was read once a second and the display written twice a second (the colon), as without commands |
| volume 3, then 2, from Home Assistant within a second; `clockd` killed with `kill -9` right after | the file had 3, saved with the first command; the 2 was lost. The start script started `clockd` again, and Home Assistant showed 3 when it reconnected 2 s later |
| 1000 commands from a client with the key in 0.05 s, with the first build of the controls (saves 5 s after a change) | taken at 20 a second over 50 s, the settings file written every 5 s (10 times), `VmRSS` 15.2 to 15.6 MB |

`alarm_ringing` comes 0.5 s after the `ringing` event because the main loop sets it at the start of a round, before the round that starts the alarm ends.

Each command wakes the main loop for a round. Before a fix on 2026-12-08, a round woken by anything but the half-second timer counted as a once-a-second round whenever the timer's count was even. Key events and commands then made the loop read the light sensor and write the display again, up to 20 times a second during the flood of the first build. A press and release of a button could also count as two of the three readings that a new brightness step needs (?, not measured). Now only the timer's rounds count, as the 100 calls above show.

Without the ping from the clock, Home Assistant lost the connection every 2 minutes while the light level changed between 0.0 and 0.1 lux every 10 to 15 s: the sensor's history showed `unavailable` at each drop. With it, one session stayed up for 8 minutes, until the next restart of `clockd`, and the next one for 5 minutes, while the value changed 12 times; `unavailable` showed only at the restart.

Against a peer on the network, measured from another computer while paired: 300 connections in 18 s, each sending one of ten malformed starts (no bytes, varints of 11 bytes, lengths of 65535, a client hello of 129 bytes, random handshake bytes, an HTTP request) and then closing or waiting 0.5 s. `clockd` had 15 open files and 14.9 MB resident before and after. A Noise client sending one byte a second was closed after 20 s. With Home Assistant connected and 6 silent connections opened, 3 were taken; aioesphomeapi with the key then connected, and one silent connection was closed for it. A client name with `<script>`, a newline, an escape character and 5000 more characters showed escaped on the Home Assistant page, without the control characters and cut to 64 characters, and so in the log. A hello of more than 8 KiB ends the session.

In a pairing window, aioesphomeapi 46.30.0: a key sent over plaintext was refused; two zero-key sessions setting different keys at the same time: one was taken, the other refused; after that the zero key and plaintext were refused, the first key connected and the second did not.

Home Assistant's own log had one warning during each pairing, "Connection requires encryption", about 5 s after the key was set: a plaintext attempt by Home Assistant just before the Noise sessions that worked (?, which part of Home Assistant makes it was not looked into).

The unit tests cover the protobuf encoding, the framing, a full handshake with `flynn/noise` as the client, pairing, the refusals, the limits, the window expiry, the key file and Unpair; for the controls, commands refused over plaintext and the zero key and taken with the key, a changed entity list ending the sessions, and the path through the main loop: a command over plaintext refused, commands checked, applied, saved at once and then once more for the rest of a burst, and sent back as states, refused ones changing nothing, a web UI change and button presses sent as states, a command for a removed slot refused. A reset with a key was not run on the clock: it calls the same Unpair, which the unit tests cover.

The silent switches were checked on 2026-12-09 without the clock: the Home Assistant code of `clockd` (the server, `setControls`, the main loop's `change` and the alarms page) ran on a Linux computer as a second device, with a settings file and key file of its own, against the same Home Assistant 2026.12.1 in a container.

| Step | Result |
|------|--------|
| paired with the build before the switches, then that build replaced by the new one with the same key and a settings file without `silent` | the file loaded without a problem. Home Assistant reconnected and added `switch.<name>_alarm_1_silent` to `_alarm_3_silent`, unique ids `<MAC>/0/switch/Alarm 1 silent` and so on, all `off`. The 28 entities from before kept their entity ids and unique ids (the entity registry compared before and after) |
| `switch.turn_on` for Alarm 2 silent | `home assistant: alarm 2 silent on` in the log, `"silent": true` for slot 2 in the file, the state `on` |
| the alarms page posted with slot 1 silent ticked and slot 2 not | the file and Home Assistant followed: 1 on, 2 off |
| Alarm 3 silent switched on from Home Assistant, then the alarms page saved with a snapshot from before that, slot 3 unchanged on the page | slot 3 stayed silent, the other change on the page (slot 2's time) was taken |
| `switch.turn_off` for Alarm 1 silent, the process stopped and started again | the file had 1 off, 3 on; Home Assistant showed the same after it reconnected, the entity registry was unchanged |
| the alarms page, 3 slots to 4 | `switch.<name>_alarm_4_silent` added with the other three entities of slot 4 |

The unit tests cover:

- the flag in the file: missing reads as `false`, saved as `"silent"`;
- the switch as a command and as a state, the alarms page and its snapshot;
- with a recording player in place of the speaker: a silent alarm that rings, is snoozed, comes back and is dismissed, with only stops sent to the player; a silent alarm taking over from one with sound, and the other way round, and both at the same minute in either slot order, with the chime played in each case;
- set mode saving slot 1 with `silent` off, and the alarm button keeping it.

The silent alarm and the `ringing_alarm` sensor were then checked on the clock on 2026-12-09, paired with the same Home Assistant:

- Alarms were set from Home Assistant. Taps were injected with `rawwrite`, the alarm and play buttons with `sendevent`.
- A script on the clock read gpio-453 in `/sys/kernel/debug/gpio` and the night light's `brightness` every 250 ms.
- The microphones were recorded during the rings (16 kHz, both channels). The first 3 s of each recording are the capture settling and are left out below.
- A script in the container printed every `state_changed` of the clock's entities with Home Assistant's time. An automation on the `alarm` event entity's change to `ringing` fired an event carrying `states('sensor.<name>_ringing_alarm')`.
- Settings: volume 1, `snooze_minutes` 1, `ring_timeout_minutes` 2, `wake_light` on with `wake_light_minutes` 1.

| Step | Result |
|------|--------|
| pairing with the new build, settings file without `silent` | the file loaded without a line about it in the log. Home Assistant kept the 28 entity ids and unique ids and added `switch.<name>_alarm_1_silent` to `_alarm_3_silent` and `sensor.<name>_ringing_alarm` |
| alarm 2 silent, 2 minutes ahead | `alarm 2: ringing for Wed 14:32 CET, silent` and no `audio: amplifier on` line. gpio-453 read `lo` in all 753 readings, from 75 s before the alarm to 45 s after the dismissal. The recording stayed at the quiet room's level, -84 to -85 dBFS RMS, for the 33 s after the alarm time |
| the display and the light during that ring | the alarm icon bit (second chip, byte 2, bit 0) was set in one frame and clear in the next, every second, while the alarm rang and while it was snoozed; the display stayed lit. The night light rose from 1 at 60 s before the alarm to 255 at the alarm time, stayed at 255 during the snooze and went to 0 at the dismissal |
| the same ring in Home Assistant | `ringing_alarm` `2.0`, then the `alarm` event `ringing`, then `alarm_ringing` `on` 0.5 s later and Alarm 2 `off` (a once alarm) |
| a tap 25 s after the alarm | `alarm 2: snoozed for 1 minutes`. Home Assistant got `alarm_ringing` `off` and the `snoozed` event; `ringing_alarm` stayed `2.0` |
| the end of the snooze | `alarm 2: snooze over`, the `ringing` event, `alarm_ringing` `on`. Still no amplifier line, gpio-453 `lo`, the recording at the quiet room's level |
| the alarm button | `alarm 2: dismissed`; `alarm_ringing` `off`, `ringing_alarm` `0.0`, the `press` and `dismissed` events |
| alarm 1 with sound at volume 1, for comparison | `audio: amplifier on`, gpio-453 `hi` from 2 s after the alarm time. The chime's peaks every 2 s rose from the room's level to -72 dBFS RMS at 31 s, with -83 dBFS between them |
| 17 `ringing` events: 7 rings a minute apart alternating alarm 1 (sound) and alarm 2 (silent), and the rings of the other steps | at each of the 15 rings that changed `ringing_alarm`, the sensor's new value came earlier in the stream than the `ringing` event, 0.5 to 4.5 ms earlier by Home Assistant's time. The automation's template read the ringing alarm's number every time, also after a snooze, when the sensor did not change |
| alarm 1 with sound ringing, silent alarm 2 due a minute later | `alarm 2: ringing for Wed 14:46 CET`, without `, silent`. gpio-453 stayed `hi`, and the amplifier went off 30 s after the dismissal. The chime started its 30 s rise from quiet again at the takeover: -75 dBFS RMS before it, the room's level in the 16 s recorded after it |
| alarm 1 with sound snoozed by a tap, silent alarm 2 due during the snooze | the amplifier went off 30 s after the snooze. At the alarm time `alarm 2: ringing for Wed 14:49 CET`, without `, silent`, then `audio: amplifier on` and gpio-453 `hi` from 2 s after |
| alarms 1 and 2 at the same minute: 1 silent and 2 with sound, then 1 with sound and 2 silent | the one with sound rang each time, with `audio: amplifier on` and gpio-453 `hi` from 2 s after; the other one did not ring |
| Alarm 1 silent on, then set mode: alarm held 2.6 s, play pressed three times | `set mode: alarm 1 set to 14:53 once, on`. Home Assistant showed Alarm 1 `on` and Alarm 1 silent `off` |
| Alarm 1 silent on, then two short presses on the alarm button | `alarm 1: 14:53 once, off, silent`, then `on, silent`. Alarm 1 silent stayed `on` in Home Assistant |
| the alarms page posted with slot 1's Silent switch off, then slot 2's off and on again | each post showed `Saved.` and the switches as posted; Home Assistant followed within 2 s |
| `clockd` restarted with silent off, on, on for slots 1 to 3 | `settings: alarm 3 07:00 once, off, silent` in the log; Home Assistant showed `off`, `on`, `on` again 3 s after the start |

Home Assistant's own log had no warning or error from the pairing to the end.

- Home Assistant shows the sensor's state as `2.0`, not `2`. A template that compares it with a whole number needs `| int`.
- A silent ring that starts less than 30 s after a sound finds the amplifier still on. It only stops the sound, so the amplifier stays on until those 30 s are over: after a dismissal 20 s before a silent alarm, the log had `audio: amplifier off` 10 s into the silent ring (gpio-453 was not read then).

Not tried (?): discovery by a Home Assistant that sees the clock's mDNS, `luna.local` as the host in the manual step, a change of `device_name` after pairing, the Visit link, and Home Assistant versions other than 2026.12.1.

## Settings file

`clockd` checks the file's modification time and size every second and reloads it when either changes. It writes the file atomically: a temporary file in the same directory, `fsync`, rename. When it writes the file, it writes every key, so a file that lacked some keys has all of them afterwards. Changes from Home Assistant are written at once, and at most once per 5 s, see [Controls](#controls).

A named time zone comes from the clock's `/usr/share/zoneinfo` (2022 data) when it is there, and from the time zone database embedded in `clockd` otherwise, so any IANA name works.

## Web UI

Port 80 is free once Cast is stopped. With `clockd` running, `netstat -tlnp` on the clock shows `clockd` on port 80, SSH on 22 and adb on `0.0.0.0:5555` only while [developer access](#developer-access) is on; while it is off, `clockd` itself holds `127.0.0.1:5555`.

The stylesheet and the icons are in `cmd/clockd/web/layout.html`, embedded in the binary with the templates: about 55 lines of CSS with the colours as custom properties, and the stroke icons as SVG `<symbol>`s, drawn for this project. The wifi, display, lamp and terminal icons follow [Lucide](https://lucide.dev/) (ISC licence). The cards and fields come from `settingCards` and `statusCards` in `cmd/clockd/web.go`; a card or field with `ReadOnly` set is shown disabled and left out of the change when the form is saved. The status page script compares each refreshed value with the one shown and adds the class `changed` for 400 ms when it differs, which a CSS transition turns into a short highlight.

| Status row | Source |
|------------|--------|
| Time | the system time in the set time zone, marked "not valid" until the time is [valid](#time-validity) |
| Last sync | the time of the last successful sync since `clockd` started |
| Time zone | the `time_zone` setting, the location's zone, or "system zone", with its abbreviation and UTC offset |
| Wi-Fi signal | the signal level of `wlan0` from `/proc/net/wireless`, in dBm, and a word for it (`signalWord`); the thresholds -50, -60 and -70 dBm are common rules of thumb, not measured on the clock |
| Setup hotspot | on while the [setup hotspot](#setup-hotspot) runs |
| Wrong codes | the count of wrong [login](#login) codes since the last login, from the login state |
| Developer access | the `developer_access` setting: "off: adb over USB only" or "on: adb and SSH open on the network", see [Developer access](#developer-access) |
| Light | the light level, the brightness step before the offset, and the brightness |
| Proximity | `in_proximity_raw` of the light sensor, and "something near" from 20; room light reads about 12, a hand about 5 cm away about 21 and a hand on the glass up to 494 (see [hardware.md](hardware.md#light-and-proximity-sensor-stk3311)) |
| Accelerometer | `axis_data` of the accelerometer, and the position from the first axis that reads at least 360 counts (0.7 g, so within about 45 degrees of the position) either way: a positive X (up) gives upright, a positive Y (right) on its left side, a positive Z (back) on its face, and the negative ones upside down, on its right side and on its back (axes in [hardware.md](hardware.md#accelerometer-mir3da)); "tilted" when no axis does |
| Buttons down | the buttons that are held, from the key state (`EVIOCGKEY`) |
| Mute switch | on or off |
| Night light | its level, or off |
| Alarm | the slot that is ringing or snoozed, and until when |
| Location | the place that `location` was resolved to, with its coordinates and time zone, "not found yet", or "not set" |
| Weather | the temperature, WMO weather code and wind speed, the provider and the age of the data |
| Weather alerts | the warnings for the location that have not expired, with their start and end, the provider and the age of the data; "off" when `weather_alerts` is off |

`/status.json` is a JSON object of strings keyed by row: `time`, `sync`, `zone`, `wifi`, `hotspot`, `codes`, `access`, `light`, `proximity`, `accel`, `buttons`, `mute`, `nightlight`, `alarm`, `location`, `weather`, `alerts`. Without a [login](#login) it answers 401, on which the status page's script reloads the page, which leads to the Login page.

Forms: a value that is not a number is reported before the range checks run. Each form posts a hidden `base` snapshot of the values the page was loaded with, and only fields that differ from it are applied (`sameAlarm` for the alarm slots), so a change made at the buttons or in set mode while the page was open survives the save. `last_alarm` is kept when a form is saved. On the alarms page, the named rules (`weekdays`, `weekend`, `daily`) are written to the file for the matching sets of days. Every accepted change is logged, followed by all settings:

```
settings changed in the web UI
settings: time_format 12h, time_zone "Europe/Amsterdam" (Europe/Amsterdam), time_server "pool.ntp.org", brightness_offset 1, display_off_below_lux 0.5
...
settings: alarm 2 06:30 mon,wed,fri, on
```

The set-time button sends `POST /set-time` with the browser's `Date.now()` in milliseconds as `unix_ms`. It is only on the page when the page was loaded while the time was not valid; the refreshed values do not add or remove it. A set time counts as valid, as after a sync. Verified on the clock, with `time_server` unreachable and the time set to 2015: the page showed the button, the request set the clock and logged the line below, and a second request was refused with "the clock already has a valid time". The limits of the build date and 10 years after it are checked in the unit tests, not on the clock.

```
time set from a browser to 2026-01-15T06:30:12Z; time valid: true
```

## Login

The login is in `cmd/clockd/login.go`: one struct with a mutex, owned by the web UI. The main loop calls it at every wake-up for the code to show and when play is held; the handlers call it from their goroutines. The page is `cmd/clockd/web/login.html`; the navigation is left out on it.

Codes:

- A code is four digits from `crypto/rand`, formatted `%04d`. It is live for 5 minutes or until it is used, and dies after 3 wrong guesses on it. While one is live, every request reuses it. A guess while no code is live (expired, used, or never shown) does not count as wrong, because there is nothing to compare it with; the page says the code expired and shows a new one.
- `GET /login` makes a code only for a page load by a browser: a request with `Sec-Fetch-Dest: document`, or without any `Sec-Fetch-Dest` header but with `text/html` in `Accept`, which older browsers send and `curl`, a scanner or a `HEAD` request do not. The others get a page with a Show code button, which is `POST /login` without a `code` field. `POST /login` with a `code` field is a guess.
- The code shows for a minute after the page load, and the page reports in with `POST /login/alive` every second, which sets that window to 3 s from the report; so the code leaves the display about 3 s after the page is closed, and a page without JavaScript keeps it for the minute. A tap on the clock while no alarm rings dismisses the code: it dies, and the log says `login: code dismissed with a tap`. On the hotspot the code shows the whole time, see [Setup hotspot](#setup-hotspot).
- At most 10 codes per hour, a sliding window of their times in memory. Play held for 2 s clears it. The codes made while the [setup hotspot](#setup-hotspot) runs are not counted.
- The main loop puts the code on the time digits after the frame is composed, that is, after set mode, the messages and the reset countdown are decided. It clears the frame and sets the four digits, so nothing but the code is lit; it replaces the time, `--:--`, the 3 s messages after a button press and the digits while an alarm rings. While the digits are in use at the clock (set mode, the reset countdown), the loop shows no code and publishes `Busy` in the status snapshot. The page then says the clock is busy, and a live code stays live, hidden, until then. The code is shown at the top step of the brightness curve (`codeFrame`), whatever the light sensor says. While it shows, a goroutine breathes the night light along a sine from 0 to 255 and back over 3 s in 20 ms steps (`pulseNightLight`); the main loop hands the light back to its normal level when the code goes.
- Each new code is logged as `login: new code on the display`; the code itself is never logged.

Guesses and the lock:

- Wrong guesses are counted since the last login, in memory and in the file. At 5 the login locks: no code is shown, no guess is taken, and the page says to hold play. A right code sets the count to 0.
- Play held for 2 s (`buttons.Long`, reported by the press detector while the key is still down, see [Button presses](#button-presses)) sets the count and the hourly budget to 0 and makes a fresh code, locked or not. A short press on play pauses and resumes media; the long press does not. In set mode and while an alarm rings the long press goes where it went before (set mode ignores it, a ringing alarm takes only the alarm button), so the unlock needs the clock to be idle.

Sessions:

- A right code gives a session: 16 bytes from `crypto/rand` as 32 hex characters in the cookie `session`, with `Path=/`, `Max-Age` of 7 days, `HttpOnly` and `SameSite=Strict`, and without `Secure`, because the UI is plain HTTP. The session ends 7 days after its last saved use. A use is saved at most once an hour per session, to spare the flash, and the cookie is sent again when it is saved, so the browser keeps it for 7 days from then too. A session made while the time is not valid carries that wrong time and ends with the first valid check after it (?, not tried).
- `/data/cfw/sessions.json` holds the sessions with their last use in UTC and the count of wrong codes, written atomically like the settings file (`settings.WriteFile`), on every change. A file that cannot be read is logged and the login starts empty. A [reset](#reset) removes it. `POST /logout` removes the session, clears the cookie and answers 303 to `/login?out`, which shows the Show code button instead of making a code, so that the clock does not light up again after a logout.
- Without a session, a `GET` of a page answers 303 to `/login?next=<path>`; after the login the browser lands on `next`, which is only used when it starts with a single slash. Any other method without a session answers 303 to `/login`, and `/status.json` 401. `/login` with a valid session answers 303 to `next` without showing a code.
- The checks sit in one handler around the pages, after the cross-origin check: first the hotspot rules (the sign-in redirect and the pages the hotspot may reach, see [Setup hotspot](#setup-hotspot)), then the session.

Logged: each new code, a wrong guess with the client's address and the count, the lock, a login and a logout with the client's address, and play held for 2 s.

Verified on the clock with `-debug`, which logs every display write (the first four bytes are the time digits as 7-segment codes), and `curl` from another computer:

| Step | Result |
|------|--------|
| `GET /alarms`, `POST /settings`, `GET /status.json` without a session | 303 to `/login?next=%2Falarms`, 303 to `/login`, 401 |
| `GET /login` without `Sec-Fetch-Dest`, and `HEAD /login` | the page with the Show code button (200 for `HEAD`); no `login:` line, and the display kept the time |
| `GET /login?next=/alarms` with `Sec-Fetch-Dest: document` | the form with the numeric field and `next` as a hidden field; `login: new code on the display`; the next display write `3f 3f 66 5b 00 00 / 00 7d 01 10 02 04`: `0042` on the digits, colon bits (byte 2 of the second chip) off, the temperature, °C and weekday icons as before |
| three guesses of a wrong code | `Wrong code, 2 guesses left.`, `Wrong code, 1 guess left.`, `Wrong code three times, a new code is shown.`; the log counted 1 to 3 `since the last login`, the file had `"wrong_guesses": 3`, the display showed a new code |
| two more wrong guesses | `Wrong code, 2 guesses left.`, then `Wrong code.` with the locked text; `login: locked after 5 wrong codes; hold play for 2 s to unlock`; the display went back to the time with the colon; the right code and a navigation both got the locked text |
| play held 3 s with `sendevent` (key 139) | `press play long`, `buttons: play held for 2 s`, `login: new code on the display`, `login: play held for 2 s: unlocked, wrong codes and code budget cleared`; the file had 0 wrong codes; a new code on the display; the night light stayed at 0. A 200 ms press then switched the night light to 64 and a second one back to 0 (that build; a short press on play now pauses media) |
| the right code with `next=/alarms` | 303 to `/alarms` with `Set-Cookie: session=<32 hex>; Path=/; Max-Age=604800; HttpOnly; SameSite=Strict`; `login: <address> logged in`; the display back to the time |
| with the cookie | `/alarms`, `/settings`, `/update`, `/status.json` 200; `/login?next=/settings` 303 to `/settings`; the status page `Wrong codes: none since the last login` |
| set mode (alarm held 2 s) while a code was live | the Login page said the clock is busy; after a short press on alarm (set mode left without saving) it showed the form again, with no new code made |
| `scripts/clockd_push.sh` (now `cfw push`) and the update's restart | the cookie answered 200 after both; the file kept the session |
| `POST /logout` | 200 with the Login page in its Show code form and `Set-Cookie: session=; Path=/; Max-Age=0; HttpOnly; SameSite=Strict`, and no `login:` line (so no code was made); with a session, `login: <address> logged out`, the file's `sessions` empty, and `/alarms` with the old cookie 303 |
| the log | `grep` for the codes used found none in `clockd.log` and `clockd.log.old` |

Not tried on the clock, and covered by the unit tests instead: the brightness with the display off (the room was lit), the 5-minute expiry, the 3 wrong guesses limit through the handler, the hourly budget, the 7-day session expiry, the hotspot address rule, the reset. The code over the 3 s button messages and over a ringing alarm follows from where the loop applies it, after those are decided (not tried either).

## Developer access

`cmd/clockd/access.go` closes adb over the network and SSH while `developer_access` is off, and opens them while it is on. The main loop applies the setting at every wake-up when it differs from the one applied last: once at start, within about a second of a change through the file, and within half a second of a change through the web UI or a reset. Each change is logged in one line, plus the restart line below when `adbd` held the port:

```
developer access off: adb over USB only, SSH stopped
developer access on: adb on port 5555 and SSH open to the network
```

SSH is `sshd`, Dropbear, an init service declared `oneshot` and `disabled` in `init.rc`. `stop sshd` closes port 22 within a second and ends the open SSH sessions; `start sshd` opens it again, and `init.svc.sshd` follows. `clockd` skips a stop or start that `getprop init.svc.sshd` shows is not needed, so a restart of `clockd` with the setting off leaves a stopped `sshd` alone.

adb has no switch. `/sbin/adbd` reads `service.adb.tcp.port` and `persist.adb.tcp.port`, but only to move the port: `-1`, `0` and an empty value all give the default 5555, and `5556` moves the listener to 5556. The clock has no `iptables` or `tc`. The kernel has `IP_NF_FILTER` and `IP_NF_TARGET_REJECT`, but a 32-bit ARM build of iptables would need a cross compiler that Lenovo's archive does not have. What works, measured on the clock: while something listens on `127.0.0.1:5555`, `adbd` keeps running with the same pid, never binds `0.0.0.0:5555` (it retries every second), and binds it within seconds once the port is released. So `clockd` holds a listener on `127.0.0.1:5555` while the setting is off, accepting and closing each connection at once so that the backlog never fills. It closes the listener when the setting goes on; `adbd` then opens the port by itself, without a restart.

The bind fails with `EADDRINUSE` when `adbd` holds the port:

- at boot, because `adbd` starts before `clockd`;
- at every other start of `clockd` with the setting off, because `adbd` takes the port back in the seconds between two runs (an update, a push, a crash);
- when the setting goes from on to off.

`clockd` then runs `stop adbd`, retries the bind every 100 ms for up to 5 s, and runs `start adbd` whether the bind worked or not, so that `adbd` is never left stopped. The log says `developer access: adbd restarted to take port 5555 from it`. The restart ends every adb session, over USB as well. The exit of `adbd` also unbinds the USB gadget: `/sys/kernel/config/usb_gadget/amlogic/UDC` becomes empty, the host loses the device, and nothing binds it again, because init does that only once at boot, a second after it starts `adbd`. So `clockd` writes the controller name, `ff400000.dwc2_a`, into that file after `start adbd`, trying every 500 ms for up to 5 s, and logs `USB gadget bound again`; the host sees the clock again about 2 s after the restart. When the bind still fails after 5 s, or a `stop` or `start` fails, `clockd` logs that adb over the network or SSH may be open and tries again a minute later. The Status page shows the setting, not that state. The `stop` and `start` commands run in the main loop, like the stock services at start; only the accept loop runs in a goroutine of its own.

Verified on the clock with the `-debug` build, a script started detached on the clock, and polls from another computer on the Wi-Fi. The script has to be detached with `setsid nohup`, because the restart of `adbd` cuts adb over the network, and needs a `sleep` after the `&`, or it dies with the adb shell:

| Step | Result |
|------|--------|
| `developer_access` changed from `true` to `false` in the file | within a second: `netstat -tln` showed `127.0.0.1:5555` and no port 22, `adbd` had a new pid with `init.svc.adbd running`, `init.svc.sshd stopped`; the log had `developer access: adbd restarted to take port 5555 from it` and the off line; the adb connections from the network were cut (`FIN_WAIT1`), and an SSH session that was open got `Connection to ... closed by remote host` |
| back to `true` in the file | `0.0.0.0:5555` and port 22 listening again, `sshd` running, `adbd` with the same pid, the on line in the log; the other computer could connect to 5555 two seconds after the change |
| the settings form posted with the switch off, from the clock itself with `busybox wget` and a session cookie | `Saved.`, `settings changed in the web UI`, and the same state as in the first row one second after the post |
| the form posted with the switch on | the same state as in the second row two seconds after the post |
| `ssh` from the other computer while off | `Connection reset`, no SSH banner. A plain port scan was not usable for port 22 from that computer: something on that network answered port 22 for every address, existing or not, so only the clock's own `netstat` and the `ssh` attempt count |
| `scripts/clockd_push.sh` (now `cfw push`) over adb on the network | ran through with the key `true` on the clock. With a fake `adb` on the `PATH` that answered with a network serial, both scripts refused with the key absent, with `false` and with no settings file, and went on with the key `true` or with a USB serial |

The `EADDRINUSE` path was exercised by the change from on to off, where `adbd` holds the port as it does at boot.

Verified with the USB cable connected, from the same computer:

| Step | Result |
|------|--------|
| the switch from on to off with the first build, which did not bind the gadget again | the host lost the clock on USB (`lsusb` without it for 16 s), `UDC` was empty and the state `not attached`, until the controller name was written by hand; so a boot with the setting off would have left USB adb dead |
| the switch from on to off with the binding | the clock stayed on the host's USB throughout (`lsusb` every 2 s), `UDC` stayed `ff400000.dwc2_a` and the state `configured`; `adbd restarted to take port 5555 from it, USB gadget bound again` 2 s after the change; 5555 on `127.0.0.1` only |
| `scripts/clockd_push.sh` (now `cfw push`) over USB with the setting off | ran through; the new `clockd` restarted `adbd` and bound the gadget again |
| `adb reboot` with the setting off | `adb devices` showed the clock over USB after the boot; the restart and binding lines 2 s after `clockd starting`; 5555 on `127.0.0.1` only and closed from the network |
| the setting back on over USB | 5555 open to the network within 4 s |

`cfw push` and `cfw install` look for `"developer_access"` followed by `true`, with any spacing, in `/data/cfw/settings.json` with `grep -E` on the clock, and only over a network serial (one with a `:` from `adb get-serialno`). They run the restart of `clockd` detached on the clock (`setsid nohup sh -c`) and wait for the device with `adb wait-for-device` before their last check. That is because a `clockd` that starts with the setting off restarts `adbd` and ends the adb session that runs the command. Verified with the bash scripts over the network with the setting on, with `-debug` and without, and over USB with the setting off; `cfw` over the network with the setting on (see [Host tool](#host-tool)).

## Display

The display is driven through the two TM1652 chips on `/dev/ttyS2` and `/dev/ttyS3` (protocol and bit map in [hardware.md](hardware.md#clock-display-tm1652)). `clockd` sets both ports to 19200 baud, 8 data bits, odd parity, 1 stop bit, raw, and reads the settings back, so it does not depend on `lenovo_alarm` having configured them.

Both chips are written at least once per second, like the stock firmware, and at once when anything on the display or the brightness changes; with the blinking colon that is every half second. A write is a data frame to each chip, then the brightness byte to each chip, with 5 ms of silence on the line after each, because the TM1652 takes a frame after more than 3 ms of silence. On exit, `clockd` blanks both chips and sets the brightness byte to `01` (display off).

The `internal/display` package can set every icon of the bit map by name, digits, spaces and dashes on the time digits, the temperature digits (-199 to 199) and the brightness, independently of the clock face.

## Time

### Time validity

There is no battery-backed RTC, so after a power cut the clock starts at 2015-01-01 (see [stock-firmware.md](stock-firmware.md#time)).

- At startup, the system time is trusted if it is not before the build date. After a reboot without power loss the time comes from the virtual RTC and is trusted; after a power cut it is 2015 and is not.
- A time that is not trusted becomes valid with the first successful sync, or when it is set from a browser.
- A time before the build date is never valid, even after a sync.

### Time server

| `time_server` | Servers tried, in order |
|---------------|-------------------------|
| set | that server only |
| empty | the NTP servers from the DHCP lease (option 42), then `pool.ntp.org` |

`dhcpcd` (version 6.8.2) keeps the last DHCP reply for Wi-Fi in `/tmp/dhcp/dhcpcd-wlan0.lease`, as the raw DHCP message. `clockd` reads option 42 from it. The clock's `dhcpcd` has no configuration file, and its embedded option definitions do not request option 42: `strings /bin/dhcpcd` shows `define 42 array ipaddress ntp_servers` without `request`, while routers and DNS servers have it. So a DHCP server only includes it if it sends it unasked (?, not confirmed with a packet capture). `dhcpcd -U wlan0` prints nothing on the clock.

### SNTP client

`clockd` has its own SNTP client (RFC 4330, version 4, UDP port 123; 5 s for the connection including the DNS lookup, and 5 s for the reply). `sntpd` is stopped (see [daemon.md](daemon.md#stock-services)).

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
| 1 | 0.3 | 2/16 | 2/8 | `49` |
| 2 | 0.4 | 3/16 | 2/8 | `c9` |
| 3 | 0.5 | 4/16 | 2/8 | `29` |
| 4 | 0.6 | 4/16 | 4/8 | `2d` |
| 5 | 0.8 | 6/16 | 4/8 | `6d` |
| 6 | 1.0 | 10/16 | 4/8 | `5d` |
| 7 | 1.2 | 12/16 | 6/8 | `3b` |
| 8 | 50 | 15/16 | 6/8 | `fb` |
| 9 | 200 | 15/16 | 8/8 | `ff` |

The curve is based on readings in one room. The light sensor table in [hardware.md](hardware.md#light-and-proximity-sensor-stk3311) has the raw values.

| Light | Reading | What was chosen |
|-------|---------|-----------------|
| room light, curtains closed, lamps on | 2.0 lux (1.3 to 2.5 lux over an afternoon) | `3b` by eye, so step 7 |
| a dim room with some light | 0.5 lux | `89`, the dimmest step, was still readable |
| a dark room at night | 0 to 0.1 lux | display off |
| bright light | not measured with this curve | `ff`, "clearly brighter" in the display section; where steps 8 and 9 start was not checked by eye (?) |

An earlier curve put the stock brightness `5d` at ~22 lux, a reading from a brighter room. With it the display was too dim in the room light above. The steps in between are ordered by duty x current. Whether each one looks brighter than the one before was not checked.

How the step is chosen:

- The light has to pass a boundary by 25 % before the step changes. A reading that wobbles by one count therefore does not make the display flicker.
- Three readings in a row must agree on a new step. The display follows a change of light within 3 s, and a hand passing over the sensor does not change it.
- `brightness_offset` moves the result up or down by whole steps, limited to steps 0 and 9.

Between 0.3 and 0.5 lux the boundaries are only about one count apart, so noise of two counts could still switch steps there. With the default `display_off_below_lux` the display is off at those levels anyway.

Each change of brightness is logged:

```
brightness duty 4/16 current 4/8 (light 0.7 lux, step 4, offset 0)
```

### Display off in the dark

Below `display_off_below_lux` (0.5 lux by default) the display is off (brightness byte `01`). It comes back on once the light is 25 % above that level. The sensor counts in steps of 0.1 lux, so with 0.5 the display goes off at 0.4 lux and comes back at 0.7 lux.

Even below that level the display shows, at the step for the current light shifted by `brightness_offset`:

- for 10 s after the last tap or button event (a press or a release); in the dark that is step 0
- while an alarm rings and is not snoozed
- in set mode and during the reset countdown

The login code shows at step 9 either way. When the light sensor cannot be read while the display is off, the display comes back on at the last step, so a sensor fault does not leave it dark.

The display's own light changes the reading by at most one count (see [hardware.md](hardware.md#light-and-proximity-sensor-stk3311)). In the dark the reading was 0 to 0.1 lux with the display on at step 0. One more count gives at most 0.2 lux, well below 0.5 lux, so waking the display in the dark does not keep it on. Near the threshold the extra count can matter (?): at 0.6 lux a tap might bring the display on for good, and at 0.4 lux a lit display might stay on. This is worked out from the one-count figure, which was measured with every segment at full brightness, and was not observed.

## Audio

`clockd` drives the speaker through the ALSA kernel interface directly, without `libasound`: it opens `/dev/snd/pcmC0D2p` (`hw:AMLAUGESOUND,2`) and sets it up with ioctls, see [hardware.md](hardware.md#alsa-from-a-static-program) for the ioctl layouts. The stream is 2 channels, 48 kHz, `S32_LE`, with periods of 1024 frames (21 ms) and a buffer of 4096 frames (85 ms). Both channels carry the same samples.

`internal/audio` plays one sound at a time: a mono clip with a gain, optionally looped and with a rising level at the start. A new sound replaces the one that is playing. On a write error to the device it closes the device, switches the amplifier off and drops the sound. Next to the sound it plays one stream, the [media](#media).

### Amplifier

The amplifier is switched with the `Dummy Power` mixer control, through `/dev/snd/controlC0`. One `on` gives sound only 2.3 to 2.7 s later, because the driver only schedules a delayed job; a second `on` sets gpio-453 at once (see [hardware.md](hardware.md#speaker)). So:

- When a sound starts and the amplifier is off, `clockd` writes `on` twice, opens the PCM device and writes one buffer (85 ms) of silence before the sound, because the amplifier needs about 70 ms from the GPIO edge to full sound.
- When the sound ends, it drains the device, closes it and switches the amplifier off at once. `Stop` (a snooze, a dismissed alarm) does the same without the drain.
- The delayed job of the first `on` still sets gpio-453 high 2.3 to 2.7 s later, also after the `off`. So when the amplifier goes off less than 3.5 s after it went on, `clockd` writes `off` again 3.5 s after the `on`, unless a new sound has started by then. At exit it waits for that second `off`.
- When switching on, opening the device or a write fails, the sound is dropped with a line in the log. A looped sound, the alarm, is kept and tried again every second until it plays or is stopped (unit test `TestLoopedSoundSurvivesFailures`; no such failure was seen on the clock).
- At start it switches the amplifier off, with the same second `off` 3.5 s later.
- Each time it stops Cast, it switches the amplifier off the same way, unless a sound plays. Cast switches the amplifier on during its own start: after a reboot on 2026-12-09, once `clockd` had stopped Cast, `Dummy Power` read `on` and gpio-453 was `hi` with no sound and no PCM device open (`/proc/asound/card0/pcm2p/sub0/status` `closed`). Earlier builds left it on like that until the first sound. After a real boot on 2026-12-10, 63 s after power-on and 47 s after `services: stopped cast` in the log, gpio-453 read `lo` in `/sys/kernel/debug/gpio` and the status LEDs' brightness files read 0.

Measured on the clock on 2026-12-09 with a test program that recorded the microphones through `audio.OpenMic` (16 kHz, +24 dB), polled gpio-453 in `/sys/kernel/debug/gpio` every 2 ms and injected a button press into `/dev/input/event0` (the sound counts from the first 10 ms window 15 dB above the floor before it, at the tone's frequency):

| Check | Result |
|-------|--------|
| volume tone from an idle amplifier, four presses of plus or minus (volumes 5 and 6) | gpio-453 high 6 to 29 ms before the test program noted the release of the button (`clockd` read the event first); the tone at the microphones 70 to 90 ms after that note, 96 to 102 ms after gpio-453 went high. Its level in 20 ms windows was within 2 dB of its peak from the first window on, then fell with the note's decay |
| gpio-453 after the volume tone | low 0.38 to 0.40 s after it went high (the tone is 0.3 s); high again at 2.63 to 2.69 s from the driver's delayed job; low at 3.47 to 3.49 s from the second `off`; then low for the remaining 14.5 s of each run |
| six presses of plus and minus within 3.6 s (at 0, 0.15, 1.0, 2.6, 3.45 and 3.55 s), back to the volume before | four tones; a press during a tone replaced it without a gap. gpio-453 was high during every tone and went low within 0.5 s after each; high again from 6.29 to 7.04 s (delayed job, then the second `off`), then low. No 10 ms window 15 dB above the floor while gpio-453 was low |
| the player itself, from the test program: a 1 kHz tone at -35 dBFS looped, stopped, replaced and started again at 0, 0.5, 3.4, 3.6, 3.7, 6.9, 7.0, 7.05, 7.1 and 9.0 s | gpio-453 high during every sound; delayed jobs fired 2.27 to 2.65 s after the first `on`, each followed by the second `off` or by a new sound; no loud window while gpio-453 was low; low at the end |
| the same tone looped for 70 s, then stopped | gpio-453 high 22 ms after the start and low 17 ms after the stop, with no change in between; the tone at the microphones without a 10 ms gap below -45 dBFS, between -33.5 and -30.5 dBFS throughout |
| alarm at volume 1, dismissed after 25 s with the alarm button through `sendevent` | `alarm 2: ringing` and `audio: amplifier on` in the same second as the alarm time; the chime rang until the button, `alarm 2: dismissed` and `audio: amplifier off` in the same second; gpio-453 low within 2 ms polling of that and for the remaining 19 s |

The chime's start could not be timed at the microphones: at volume 1 it starts 30 dB below the set level (-75 dBFS peak) and first rose 15 dB above the floor 6.1 s after gpio-453 went high. It is played by the same code as the volume tone. A louder alarm to time it was not run.

Earlier, with the single `on` and 3 s of silence, a tone came out of the speaker 3 s after the amplifier was switched on, and eight start-play-close cycles of 1 s each, which all switched off within the delay, left gpio-453 `lo`.

### Volume

The speaker has no hardware volume, so `clockd` multiplies the samples. The clips are normalised to full scale and `volume` sets their peak level, in steps of 4 dB:

| `volume` | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 |
|----------|---|---|---|---|---|---|---|---|---|----|
| peak level, dBFS | -45 | -41 | -37 | -33 | -29 | -25 | -21 | -17 | -13 | -9 |

Only volumes 1 and 2 were played on the clock (the higher levels are uncomfortably loud close by), so how loud the upper levels are in a bedroom is not tested.

### Chime

The alarm sound is generated, with no sound files: a rising A major arpeggio (880, 1109 and 1319 Hz, a quarter of a second apart, each a bell-like note with a 250 ms decay), repeated every 2 seconds. The volume tone is the 1319 Hz note alone, 0.3 s long. An alarm's level rises from 30 dB below the set volume to the set volume over the first 30 s, evenly in decibels, and starts from the low level again after a snooze.

Verified with the microphones at volume 2: the chime rose from below the noise floor to its full level (~-80 dBFS at the microphones, 2.5 s averages) in the first 30 s and then stayed level. With `ring_timeout_minutes` 1 it stopped 60 s after the alarm time. A tap 10 s into the ringing stopped the sound at once, the alarm rang again 60 s later with `snooze_minutes` 1, and the alarm button dismissed it.

## Media

Three parts play the [media player](#media-player)'s URLs:

- `internal/media` fetches a URL with Go's HTTP client (redirects followed, at most 10) and decodes it with `github.com/mewkiz/flac` v1.0.14 (Unlicense), frame by frame from the response body. Anything but status 200, a body that does not start as FLAC, or a sample rate other than 48000 Hz ends the stream with an error. The channels of each frame are averaged into one, scaled to -1 to 1, and each frame is sent on as one slice; Home Assistant's ffmpeg writes frames of 4608 samples, 96 ms. The channel to the player holds 8 frames, so a stream holds at most the response's read buffer, one frame being decoded, 8 waiting and the player's 85 ms of ALSA buffer, whatever its length. When no data arrives for 10 s while the decoder waits for it, the fetch ends with `the stream stalled`; the time a full channel waits for the speaker does not count. A panic in the decoder is recovered and ends the stream with an error.
- The player in `internal/audio` has two stream slots next to the sound: the media and an announcement. A sound always wins over both, and an announcement wins over the media. A stream that does not play is not read, and the one below goes on after it without closing the device. The media can also be held (`HoldMedia`): it is not read, and the device closes when nothing else plays. The device is opened for a stream only when its first samples have arrived, so a URL that never delivers leaves the amplifier off. When the stream that plays runs dry, the player writes silence and keeps the amplifier on. When it ends, the player reports the end; if nothing else is to play, it drains the device, closes it and switches the amplifier off as after a sound. Both streams have one gain (`SetStreamGain`), 0 while muted. When opening the device or a write fails, both streams are dropped, unlike the alarm, which is tried again.
- `cmd/clockd/media.go` belongs to the main loop: the URL, whether the person paused it, whether an alarm holds it, the announcement and mute. After every change the loop calls `update`, which sets the hold (paused or held by an alarm) and starts or cancels the fetch of each slot to match. Each URL is fetched once. A pause or an alarm holds the media: its fetch waits with the connection open, and Home Assistant's ffmpeg waits with it. Play goes on where it stopped. A fetch reports its end on a channel the main loop waits on, with the id of its URL or announcement; an end with an id that is no longer fetched is ignored. The end of the media sets the player to idle; the end of an announcement lets the media go on.

Home Assistant's proxy URLs cannot be opened again once their first connection has ended (read in `esphome/ffmpeg_proxy.py` of 2026.12.1, measured on the clock): a conversion is marked finished when its connection ends, and the next proxy URL Home Assistant makes for the device drops the finished ones; a request for a dropped one gets `400 Invalid proxy URL`. Home Assistant keeps at most 2 conversions per device and stops the oldest one beyond that. An earlier build of `clockd` closed the connection at a pause, an alarm or an announcement and opened the URL again afterwards; the media then ended with `HTTP 400 Bad Request` after an announcement during a pause or an alarm, and after the first or second announcement over playing media. ESPHome's own media player also keeps the connection open while paused (the proxy's comments say so).

The alarm never waits for the media. A ringing alarm calls `Play` as before, and the chime takes the speaker from the streams at the next period. The media code in the main loop only sends requests on the player's buffered channel and starts goroutines; the network and the decoder run in the fetch goroutines.

Alarms: a ring with sound holds the media from its start until it is dismissed or times out, also through snoozes. A new URL during that time is fetched at once and held. An announcement is fetched at once too; it waits behind the chime while the alarm rings and plays during a snooze (the snooze case read in the code, not tried). A silent ring does not hold the media, because a silent alarm is meant for an automation that plays something else, perhaps on this player.

`announce(url, done)` plays a URL over the media and calls `done` with whether it played to its end; the [voice assistant](#voice-assistant) plays its replies and announcements with it. The play button and Home Assistant's pause end an announcement, with `done(false)`. `converse(true)` holds the media for a conversation, `converse(false)` lets it go on; Home Assistant shows the media player as paused meanwhile.

### Verification

The unit tests decode FLAC files written with the same library's encoder from an `httptest` server: a file to its end, a redirect, an endless stream cut by the caller, the player's `done`, a stall before and after the header, and the refusals (status 404, an MP3 body, 44.1 kHz, a cut file, an `ftp` URL). The player's tests run a stream against a fake device: a sound taking over a stream and the stream going on after it, a stream without samples leaving the device closed, an alarm during a stalled stream, a stream dropped when the device fails, `Close` ending a stream, an announcement over media, and held media left unread with the device closed; the random test of the player plays streams among its sounds. A second random test starts a looped alarm over each state a stream can be in (none, waiting for its first samples, run dry, playing, ending in the same periods, closed, stopped, held, under an announcement), sometimes with a new stream right after the alarm, and checks that the alarm's level is written within 30 ms, always with gpio-453 high, and that nothing else is written after it. The main loop's tests use a fake fetch: the commands (a pause and a resume keep the one fetch), announcements over media, an announcement during an alarm (`done` called once), an alarm holding media until dismissal or time-out, the buttons, and a command from Home Assistant. The protobuf bytes of the media player's messages were compared with those aioesphomeapi 46.30.0 encodes and decodes for the same values.

On the clock on 2026-12-09, against Home Assistant 2026.12.1 in a container on another computer. The clock could not open connections to that computer, so Home Assistant's port was forwarded to the clock's `127.0.0.1:8123` through an SSH tunnel (`ssh -R` to the clock's Dropbear) and Home Assistant's internal URL set to that address; the tunnel holds about 16 s of audio in its buffers. A shell loop on the clock read gpio-453, the number of files under `/dev/snd` that `clockd` held open, its CPU ticks and its `VmRSS` twice a second; `clockd -record` recorded the microphones. Media volume 3 or lower; the alarm at volume 3.

| Check | Result |
|-------|--------|
| entities before and after the update, read from Home Assistant's entity registry | the same 32, plus `media_player.luna_media_player`; `supported_features` 1200653, state idle, volume 0.5 |
| a 4 s 1 kHz WAV file through `media_player.play_media` | playing for about 4 s, then idle; `audio: amplifier on`, `media: idle`, `audio: amplifier off`; gpio-453 high and one file open only while it played; at the microphones -51.7 dBFS against a floor of -60 |
| an internet radio station (MP3, 128 kbit/s): play, pause, play, volume 0.2, mute, unmute, volume 0.3, stop | Home Assistant's state after each: playing, paused, playing, volume 0.2, muted, unmuted, volume 0.3, idle. At the microphones about -49 dBFS playing, -52 at volume 0.2, -60 paused, muted or stopped. Paused and stopped: gpio-453 low, no file open |
| the play button, short press, with the radio playing, then again, with the earlier build that opened the URL again | paused (gpio-453 low, no file open), then playing again live; Home Assistant followed. With no media: nothing, the night light stayed off |
| plus and minus | with the radio playing: `media_volume` 2 to 3 and back, Home Assistant 0.2 and 0.3, no tone. Idle: the alarm volume one step and back, each with the tone |
| minus held 2.6 s | the night light to `night_light_level`, held again to 0; with the radio playing the same, and the radio went on |
| an announcement (the 4 s WAV, `announce: true`) over the radio, with the earlier build that opened the URL again | Home Assistant showed playing throughout. During the tone the 1 kHz component at the microphones was -49.2 dBFS and the whole band -51.7, as for the tone alone, so the radio was silent; the radio came back about 1 s after the tone |
| an alarm 2 minutes ahead, set through Home Assistant, during the radio, with the earlier build that opened the URL again | `alarm 3: ringing` and `media: held for the alarm` in the alarm's second; the radio's level at the microphones fell from -50 to -59 dBFS within 0.2 s of the alarm time and the chime rose from there as usual; Home Assistant showed paused. Between the chime's notes the quietest 0.1 s of each 2 s was -60 to -64 dBFS, the floor, for the whole 45 s of ringing. Dismissed with the alarm button: `media: the alarm is over`, the radio back at the microphones 1.1 s later, Home Assistant playing. gpio-453 stayed high throughout |
| current build: a 300 s 440 Hz WAV as media, two announcements (a 4 s 1 kHz WAV) one after the other, a pause, an announcement while paused, play, stop | Home Assistant playing, playing, paused, paused, playing, idle; the media went on after each announcement and after the pause, and Home Assistant's log had one ffmpeg run for the media in all of it. The earlier build went idle with `HTTP 400 Bad Request` after the first announcement in the same sequence |
| current build, recorded at the microphones: the 440 Hz media, a 1 kHz announcement after 4 s | 440 Hz at -57 dBFS, then within one 0.5 s window 1 kHz at -64 and 440 Hz below -94 for the 4 s of the announcement, then 440 Hz back at -57 in the next window |
| current build: an alarm 2 minutes ahead during the 440 Hz media, an announcement 3 s into the ring, dismissed 10 s into the ring | `media: held for the alarm` at the ring, Home Assistant paused, then playing from the announcement on; after the dismissal the announcement and then the media played (Home Assistant playing, the amplifier on without a break until stop); with no media, the announcement played after the dismissal for 4 s and the amplifier went off |
| current build: the 440 Hz media paused for 5 minutes, then play | playing again at once, `audio: amplifier on` in the second of the play, no new ffmpeg run; the connection through the tunnel stayed open for the 5 minutes |
| Home Assistant's ffmpeg stopped (`SIGSTOP`) | `media: the stream stalled` and idle 26 s later (the tunnel's buffer, then the 10 s), amplifier off, gpio-453 low |
| Home Assistant's ffmpeg killed | idle about 16 s later, once the buffered audio had played; no error in the log, because the proxy ended the response cleanly. Amplifier off, gpio-453 low |
| `clockd` restarted while playing | `audio: amplifier off` at the exit; Home Assistant reconnected and showed idle |
| 15 minutes of the radio, without `-debug` | Home Assistant playing throughout, gpio-453 high and one file open; at the microphones -52.8 dBFS median in 50 ms windows. The music has quiet passages down to the floor, so a gap in the sound could not be told from them; see the tone below. CPU 14.6 % of one core (126 s in 867 s: user 102 s, system 24 s), against about 2 % idle; `VmRSS` 16.4 to 16.9 MB from the second minute to the 16th, with no growth |
| 15 minutes of a 1 kHz tone (a 920 s FLAC file at -3 dBFS, in Home Assistant's `www` folder), without `-debug` | at the microphones the 1 kHz component in each of 45449 windows of 20 ms over 909 s was between -32.7 and -32.5 dBFS, so not one window had a gap. CPU 10.3 % of one core over 792 s (user 58 s, system 24 s); `VmRSS` 16.5 to 16.9 MB, no growth. At the end of the file `media: idle` and `audio: amplifier off` in the same second, gpio-453 low and no file open |

Decoding alone takes a small part of that CPU time: 35.5 s of the radio's FLAC from Home Assistant's proxy decoded in 2.7 s of CPU on the clock, 7.6 % of a core (a test program with the same library). The rest is the HTTP read, the player's mixing and the writes to the device (?, not profiled on the clock).

`docker logs` of that Home Assistant had no error or warning caused by the media player; the only warning from the clock was one `Connection requires encryption` during the pairing.

Not tried (?): Music Assistant, text to speech, a file from Home Assistant's media browser, a station that redirects, a stream that is not 48 kHz from `bypass_proxy`, a radio station paused for a long time, an announcement during a snooze, and Wi-Fi dropping during playback.

## Microphones

`internal/audio` reads the microphones for the [voice assistant](#voice-assistant). `audio.OpenMic` opens `/dev/snd/pcmC0D3c` (`hw:AMLAUGESOUND,3`) for 16 kHz mono `S16_LE`, periods of 256 frames (16 ms) and a buffer of 8 periods. Then it sets `PDM HCIC shift gain from coeff` to `shift with -0x4` (+24 dB, see [hardware.md](hardware.md#microphones)) and prepares the stream again, because the driver applies the setting only when a stream is prepared (`aml_pdm_dai_prepare` in Lenovo's kernel source). In this order, an open that fails because another program holds the microphones leaves that program's gain alone. `Read` blocks for the next samples; after an overrun it prepares the stream again and goes on. `Close` closes the device and sets the gain back to `keep with coeff`, the stock setting. Only one program can hold the device, and the level needs about 2.5 s to settle after opening, so the voice assistant keeps it open while Home Assistant is connected. `audio.Level` gives the RMS level of a block of samples in dBFS, without the DC offset.

For tests, `clockd -record FILE` records the microphones for 5 s (`-record-for` sets another length) into a WAV file, prints the level of each half second and exits. It cannot run while the `clockd` that serves the clock holds the microphones, that is while Home Assistant is connected to it.

Measured on the clock on 2026-12-09 with `clockd -record` next to the running `clockd`:

| Recording | Level per half second (RMS, without DC) |
|-----------|-----------------------------------------|
| 5 s, quiet room | -12.4 dBFS in the first 0.5 s, -45 and -54 in the next two, then -59 to -61 dBFS from 1.5 s on |
| 8 s, a 1 kHz tone at -40 dBFS on both channels played with `aplay -D hw:0,2` from 3 s to 6 s (`Dummy Power` on twice before, off twice after) | -60 dBFS before, -35.4 dBFS during the tone (1 kHz component -32.4 dBFS), -60 dBFS after |

The table was measured with the gain set before the open. With the open first and a second prepare, ten-millisecond windows of a quiet room had a median of -62.5 to -62.9 dBFS, against -62.5 to -63.3 dBFS with the gain set first (two runs each), so the second prepare applies the gain.

The tone's level matches the -56.5 dBFS measured at the stock setting during the research of that day plus the 24 dB. The WAV file had 1 channel, 16 bits, 16000 Hz and 128000 frames for 8 s. `amixer cget` read `keep with coeff` after each recording. The volume tone and alarm measurements above ran with the microphones open in another process, and the tone's level envelope at the microphones showed no gap; `clockd` logged no audio error. The overrun path was not triggered.

## Status LEDs

`internal/leds` owns the status LED file (see [hardware.md](hardware.md#status-leds-sn3112)). One goroutine computes 25 frames a second while a pattern shows and writes each frame that differs from the last one, all 12 bytes in one `write()`; while the LEDs are off it does nothing. It never reads the file, because reading turns the LEDs on white. At start it writes them off and logs `status LEDs off`; at exit it writes them off again. When `clockd` stops Cast, which may have turned them on, it asks the goroutine to write the current frame again: all off while no pattern shows, so a pattern that shows is not cut short. Nothing else in `clockd` writes the file. After a real boot on 2026-12-10 the LEDs were off once Cast was stopped (see [Amplifier](#amplifier)).

The patterns are for the [voice assistant](#voice-assistant). All are in one soft blue (green 35 %, red 10 %, blue 100 % of a base brightness of 40 %, so blue is at 102 of 255), with brightness squared so that fades look even (?):

| Pattern | Meant for | Look |
|---------|-----------|------|
| steady | listening | all four on |
| sweep | thinking | a spot one LED wide moving from left to right, once every 1.2 s |
| pulse | replying | all four, brightness rising and falling between 20 % and 100 % every 2 s |
| error | an error | all four red for 1 s, then off |
| off | idle | all off |

`Level(v)` makes the brightness follow an audio level from 0 to 1 until the next pattern: it rises fast (60 % of the step per frame) and falls slowly (15 % per frame), and scales the pattern from 60 % at level 0 to full at level 1. The LEDs follow the square of that, so a steady pattern in a quiet room is at about a third of its full brightness (blue 37 of 255). The voice assistant maps levels in dBFS onto 0 to 1.

For tests, `clockd -show-leds` shows steady, sweep, pulse, steady and pulse following a level that rises and falls, and the error, 4 s each, then switches the LEDs off and exits. With `-debug` it, and the running `clockd`, log every frame's bytes. It writes the same file as the running `clockd`, which leaves the LEDs alone while no Cast runs and no conversation goes on.

Checked on the clock on 2026-12-09 without seeing the LEDs: `clockd -show-leds -debug` logged the frames, and `strace -y -e trace=write` on a second run showed 375 writes of 12 bytes to the SN3112 file and no other file, the last one all zero; the `steady` frame was `24 0a 66` on each LED, the sweep moved its spot from the first LED to the fourth, the error was `00 66 00` for 25 frames and then zero. `strace` on the running `clockd` showed a 12-byte zero write to the file on `SIGTERM`, and the next start logged `status LEDs off`. How the patterns look is not judged yet.

## Voice assistant

`clockd` is a voice satellite of Home Assistant's Assist over the [ESPHome native API](#home-assistant), like ESPHome's `voice_assistant` component on a Home Assistant Voice PE. Three parts:

- `internal/esphome/voice.go`: the messages.
- `cmd/clockd/satellite.go`: the conversation's states, in the main loop.
- `cmd/clockd/microphone.go`: the microphones, in their own goroutine.

The replies and announcements play through the [media player's](#media) `announce`. A conversation starts with the [wake word](#wake-word), from Home Assistant (`start_conversation`, `ask_question`), or from `kill -USR1` on `clockd`, a test trigger. No button starts one.

The protocol was read on 2026-12-09 in aioesphomeapi 46.30.0 (`api_pb2.py`, `client.py`, `model.py`), Home Assistant 2026.12.1 (`esphome/assist_satellite.py`, `assist_satellite/entity.py`, `assist_pipeline/pipeline.py`) and ESPHome's `voice_assistant.cpp` and `api.proto`.

### Messages

| Type | Direction | Message | The clock |
|------|-----------|---------|-----------|
| 89 | from Home Assistant | `SubscribeVoiceAssistantRequest` | the session becomes the one that runs the voice assistant; a newer session takes over from an older one. Home Assistant sends it after the entities, with `flags` 1 (audio over the API connection). Unsubscribing or the session's end ends a conversation |
| 90 | to Home Assistant | `VoiceAssistantRequest` | `start` true, `flags` 1 (`USE_VAD`), `audio_settings` with `volume_multiplier` 1, and the wake word's phrase, empty for a run without one. `start` false stops a run |
| 91 | from | `VoiceAssistantResponse` | the run started, or `error` true |
| 92 | from | `VoiceAssistantEventResponse` | a step of the run, with name and value pairs; below |
| 106 | to | `VoiceAssistantAudio` | 512 samples of 16-bit mono at 16 kHz (32 ms, 1024 bytes), as ESPHome sends them |
| 119 | from | `VoiceAssistantAnnounceRequest` | the URL of the message, the text, the URL of the preannouncement and `start_conversation` |
| 120 | to | `VoiceAssistantAnnounceFinished` | a reply or an announcement has ended, `success` false when it did not play to its end |
| 121, 122 | from, to | `VoiceAssistantConfigurationRequest`, `...Response` | the wake words available (id, phrase, trained languages, from the installed manifests), the active ones, and how many may be active: 2. The request's list of Home Assistant's own wake word models is ignored |
| 123 | from | `VoiceAssistantSetConfiguration` | the active wake words, kept when the clock has them, at most 2, and saved as `wake_words`. There is no answer; Home Assistant sends 121 right after it |

All of them are taken only in a session encrypted with the key; 91, 92 and 119 only from the session that subscribed. The device info's `voice_assistant_feature_flags` is 53: voice assistant (1), audio over the API (4), announce (16) and start conversation (32). Without the speaker flag (2), Home Assistant sends every reply as a URL. That flag would have Home Assistant stream the audio over the API connection. The media player then plays the URLs, as for a Voice PE.

Events used:

| Event | The clock |
|-------|-----------|
| `RUN_START` (1) | keeps `url`, the reply's URL when Home Assistant streams the text-to-speech |
| `STT_VAD_END` (12), `STT_END` (4) | stops sending the microphones, thinking |
| `INTENT_PROGRESS` (100) | with `tts_start_streaming` 1, plays the URL from `RUN_START` at once |
| `INTENT_END` (6) | keeps `continue_conversation` for the follow-up |
| `TTS_END` (8) | plays `url`, unless the streamed reply already plays |
| `RUN_END` (2) | idle, unless a reply plays |
| `ERROR` (0) | logs `code` and `message`, idle, red light |

Read in Home Assistant 2026.12.1 and seen on the clock: Home Assistant ignores a conversation id from the device. It sets the satellite back to idle when 120 arrives. When the announcement asked for a conversation, it waits for 120 before it starts the run. It refuses `start_conversation` while the pipeline uses its built-in conversation agent. With no wake words offered (no helper installed), its wake word selects stay unavailable.

### States

| State | LEDs | Microphones | Ends with | Timeout |
|-------|------|-------------|-----------|---------|
| idle | off | open while subscribed, not sent | | |
| starting | steady | not sent | 91: listening; 91 with an error: idle, red | 5 s |
| listening | steady, following the microphones' level | sent | `STT_VAD_END` or `STT_END`: thinking | 30 s |
| thinking | sweep | not sent | the reply's URL: replying; `RUN_END`: idle | 1 min |
| replying | pulse, following the reply's level | not sent | the reply's end: 120, then a follow-up run or idle | 5 min |
| announcing | pulse, following the level | not sent | the announcement's end: 120, then a run if asked, or idle | 5 min |

- A start is refused, with the red light, while Home Assistant is not subscribed, an alarm with sound rings, the microphones are muted, or they have not settled. A second start during a conversation is ignored.
- A timeout sends a stop (90 with `start` false) or 120 with `success` false, and shows the red light.
- An `ERROR` event, the session's end, or a reply that does not play also show the red light.
- An announcement during a conversation ends it without a message, as on ESPHome. Home Assistant ends its own run before it announces, and it waits for the announcement's 120 from the moment it sends 119, so a 120 for the reply that was cut off would end the new announcement's wait at once.
- When an announcement asked for a conversation and none follows (the alarm, the play button, a timeout, muted microphones, an announcement that did not play), the clock sends a start and at once a 106 with `end` true. Home Assistant runs a pipeline without audio, which ends with `stt-no-text-recognized`. Without that run, `assist_satellite.ask_question` would wait for ever, and Home Assistant would refuse every later announcement on the clock as busy (read in `assist_satellite/entity.py`: the answer comes only with a run's `RUN_END`, without a timeout).
- A follow-up starts a new run right after 120, without the media going on in between. When the microphones are muted by then, the conversation ends with the red light.
- The play button sends a stop or 120 with `success` false; Home Assistant shows idle.
- The media is held from the start to the end: `converse(true)` and `converse(false)`.

Alarms: the main loop gives the satellite whether an alarm with sound rings (not snoozed, not silent) at every tick. A ring ends the conversation or announcement at once, with a stop or 120 with `success` false, and while it rings, starts get the red light and announcements an immediate 120 with `success` false (and the empty run above when they asked for a conversation). The alarm takes the speaker from the announcement through the player anyway, so the reply is not heard over it.

Mute: the main loop reads the mute switch's key state every tick. Muted while starting or listening ends the run with a stop and the red light; a muted start is refused. An announcement plays while muted; if it asked for a conversation, the red light shows after it instead.

### Microphones

The microphones stay open from Home Assistant's subscription to the session's end, because they need 2.5 s to settle after opening and a run should listen at once. Audio leaves the clock only while listening; the rest of the time each chunk is read and dropped. When opening them fails, the feed tries again every 10 s. At exit they are closed, which sets their gain back.

While the speaker sounds (from `audio: amplifier on` to `audio: amplifier off`), chunks are sent as silence: the speaker reaches the microphones louder than a voice, and Home Assistant's voice activity detection would take it for speech (?). The chunks are queued without waiting; the session holds 64 messages, 2 s of audio, and drops chunks beyond that, with a line in the `-debug` log.

The LEDs' level: while listening, the microphones' level from -60 dBFS (the floor at the +24 dB gain) to -25 dBFS; while the clock speaks, the announcement's level before the volume from -45 to -15 dBFS. The player computes that level per period, so the LEDs follow what plays, not what was fetched.

For tests, `-mic-file FILE` sends a WAV file (16-bit mono, 16 kHz) in place of the microphones at the start of each run, then the microphones.

### Verification

The unit tests (`cmd/clockd/satellite_test.go`, `microphone_test.go`, `internal/esphome/voice_test.go`) cover:

- the bytes of every voice message, compared with those aioesphomeapi 46.30.0 encodes and decodes for the same values, and the device info with the feature flags;
- that a plaintext session cannot subscribe, a second subscriber takes over and the end of a session is reported;
- the configuration request and set;
- with fakes: a conversation, a streamed reply, a follow-up, refused starts, errors, every timeout, alarms in each state, announcements with and without a preannouncement and a conversation after it, mute, the play button, and the end of the session;
- with the real media player and alarm clock: the media held through a conversation, an alarm ending it, starts allowed during a snooze;
- the microphone feed with a fake microphone: the file in place of the microphones, silence while the speaker sounds, the LED levels, closing; and the WAV reader, also with ffmpeg's sizes of `0xFFFFFFFF` on 32-bit.

On the clock on 2026-12-09, against Home Assistant 2026.12.1 in a container, through the same SSH tunnel as for the [media player](#media), with local Whisper and Piper (Wyoming containers) and, for `start_conversation`, a custom conversation agent that repeats what it heard, and once asks a question back after "ask me". Questions came from WAV files made with that Piper (`-mic-file`). Media volume 3; the alarm volume unchanged.

| Test | Result |
|------|--------|
| the clock connected | Home Assistant made an Assist satellite entity (`supported_features` 3: announce and start conversation), the Assistant selects with the pipelines, a Finished speaking detection select, and the Wake word selects as unavailable. `microphones open` in the log |
| `assist_satellite.announce` | the chime, then the message; Home Assistant showed responding, then idle after about 5.3 s; `audio: amplifier off` and gpio-453 low after it |
| `kill -USR1` with the real microphones, nobody speaking | Home Assistant's debug recording of the run had the room's floor, about -60 dBFS; after 15 s Home Assistant ended it with `stt-no-text-recognized`; the clock went idle |
| `kill -USR1` with "What time is it?" | Whisper heard " What time is it?"; the reply played; Home Assistant showed listening, processing, responding and idle, idle 7.9 s after the start. Repeated with `-debug`, the LED frames were: steady at full blue (`24 0a 66` on all four) at the start; while listening all four, blue between 37 (`0d 04 25`, the quiet floor) and 102 of 255 with the file's level (6 before the floor was raised the same day); while thinking one or two LEDs lit, the spot moving from the first to the fourth; while replying all four, blue between 0 and 92 with the reply's level; then all off |
| `start_conversation` with the repeating agent | the start message, listening, the repeated question played, idle |
| "Ask me something." | the agent's question played, the clock listened again at once, the second answer played, idle |
| the same with a 300 s tone playing as media | the media paused from the start to the end of the conversation, also between the two runs, and went on afterwards (`media: the voice assistant is done`). Home Assistant showed paused, and playing while a reply played, as for any announcement |
| `assist_satellite.ask_question` | the question played, the clock listened, and the action returned `sentence` " What time is it?" |
| Whisper's container stopped | `stt-stream-failed` at once, idle |
| Piper's container stopped | a reply Piper had made before came from Home Assistant's cache and played; a new one got `HTTP 500` from Home Assistant, `the reply did not play to its end`, idle, and the red frame (`00 66 00` on all four) for 1 s |
| Home Assistant's container stopped during listening | idle and `microphones closed` within a second; after the restart Home Assistant subscribed again and the microphones opened |
| Home Assistant's container killed during listening | `Home Assistant went away during the conversation`, idle, `microphones closed` in the same second |
| an alarm during listening | `voice: an alarm ends the listening` in the alarm's second; Home Assistant idle 0.5 s later. During the ring a start and an announcement were refused, the announcement action returning at once |
| an alarm during a long announcement | `voice: an alarm ends the announcing` in the alarm's second; the announcement action returned then |
| a conversation during that alarm's snooze | listening, reply, idle as without an alarm |
| `assist_satellite.ask_question`, the play button during its question | before the fix of the same day the action never returned, and every later announcement failed at once with Home Assistant's `SatelliteBusyError` until `clockd` reconnected. With the empty run: the action returned "No answer received from the satellite" in the button's second, and the next announcement played |
| `assist_satellite.announce` while a reply plays | the reply stopped and the announcement played; the action returned after 4.8 s, when it had played (before the fix: after 0.0 s, on the 120 sent for the reply) |
| an alarm during listening with Home Assistant frozen (`docker pause`) 4 s before | `voice: an alarm ends the listening` and `audio: amplifier on` in the alarm's second; dismissed 20 s later; after `docker unpause` the next conversation worked |
| three runs with the real microphones that Home Assistant ended after about 2 s without anyone speaking | the same floor of about -60 dBFS as a run that ran its full 15 s; Home Assistant's own VAD (`pymicro_vad`, run on its debug recordings) scored the short ones 0.4 to 0.9 and the long one at most 0.01, so there was sound in the room that it took for speech (?, nobody listened to the recordings) |
| CPU and memory, without `-debug` | see [Resource use](#resource-use): the open microphones cost about 2.5 % of one core, listening about 4 % more |

### Wake word

The wake word runs in a helper program, `wakeword`, next to `clockd`: the official microWakeWord runtime is C++ (TensorFlow Lite Micro and its feature front end), and `clockd` stays pure Go. The helper does the same as ESPHome 2026.11's `micro_wake_word` component; `clockd` starts it, feeds it the microphones and acts on what it hears.

#### The helper

`wakeword/wakeword.cc`, about 240 lines:

```
wakeword MODEL CUTOFF WINDOW ARENA STEP [MODEL CUTOFF WINDOW ARENA STEP]...
```

It reads 16-bit little endian mono samples at 16 kHz from standard input until its end. For each model: the `.tflite` file, the probability cutoff (0 to 1), the sliding window size, the tensor arena size and the feature step in ms, all from the model's manifest. All models share one feature front end, so they need the same step; every v2 model has 10 ms. It writes `ready` once the models are loaded, then a line per detection with the model's file name without `.tflite`, the average probability over the window and the position in the input in seconds: `okay_nabu 0.979 4.64`. Errors go to standard error, which `clockd` logs.

What it copies from ESPHome (`micro_wake_word.cpp`, `streaming_model.cpp`, `preprocessor_settings.h` of 2026.11.2):

- the front end's settings: 30 ms window, 40 channels from 125 to 7500 Hz, noise reduction, PCAN gain control and log scale with ESPHome's values, and the conversion of each feature to int8;
- the 20 operations of the op resolver, and 20 resource variables;
- the streaming inference: each feature vector goes into row `step % stride` of the input, and the model runs when the stride is full (every 30 ms for both models);
- the detection: the sum of the last `WINDOW` probabilities above `cutoff × 255 × WINDOW`, with the cutoff quantized as `int(cutoff × 255)`; after loading and after its own detection a model waits until 100 features in a row were below the cutoff.

Two differences: the tensor arena is twice the manifest's size and the variable arena 4096 bytes instead of 1024 (ESPHome tries 1, 1.5 and 2 times; memory is no concern here), and there is no voice activity model.

#### Build

`scripts/build_wakeword.sh` downloads pinned sources, checks their SHA-256 and builds with Ubuntu's cross compiler (`g++-arm-linux-gnueabihf` 13.3): the TensorFlow Lite Micro sources that Espressif's own CMake list names, with the reference kernels, and the feature front end's 21 C files, `-O2` for the Cortex-A53 with NEON and hard float, linked statically. No CMake, no other library.

| Source | Version | Licence |
|--------|---------|---------|
| `espressif/esp-tflite-micro` (TensorFlow Lite Micro, with flatbuffers, gemmlowp, ruy and kissfft) | v1.3.3.1, commit `78e5532e`, the version ESPHome 2026.11 pins | Apache-2.0; kissfft BSD-3-Clause |
| `esphome-libs/esp-micro-speech-features` | v1.2.3, commit `351c4c69` | Apache-2.0 |
| `esphome/micro-wake-word-models`, `models/v2/hey_jarvis` | commit `40ff33f5` | Apache-2.0 for the code, the weights and the manifests, per its `NOTICE` (added 2026-10-01) |
| Okay Nabu: `okay_nabu.json` and `.tflite` of the release `okay_nabu_20241226.3` of `kahrendt/microWakeWord` | release assets, SHA-256 pinned | the repository is Apache-2.0 (GitHub's licence API and its `LICENSE` at the tag's commit `4665173c`); the release names no licence of its own, so the repository's is assumed for the model (?) |
| the GNU C library, linked in | Ubuntu's `libc6-dev-armhf-cross` 2.39 | LGPL-2.1-or-later |

The licences were checked by reading the `LICENSE`, `COPYING` and `NOTICE` files in the downloaded sources. The archive carries them in `wakeword-models/licenses/`, with a README naming the sources. A statically linked C library under the LGPL asks that a user can relink the program with another version of it; the helper's source and build script are in the repo for that (?, not a legal review). The release workflow builds the archive in `ubuntu:24.04` with the same packages, so a release carries the glibc of that image's `libc6-dev-armhf-cross`, named in the archive's README. Its source is Ubuntu's `glibc` source package of that version. Whether a release should also offer that source, or the object files for relinking, next to the archive is open (?, not a legal review).

The build took 12 minutes on a 2-core VPS; a change of `wakeword.cc` alone rebuilds in 20 s, because the script keeps the other objects. The helper is 583,280 bytes stripped. The script writes `build/clockd-wakeword.tar.gz` (449,452 bytes): `wakeword`, and `wakeword-models/` with the two manifests and models and the licences. Unpacked on the clock: `/data/cfw/bin/wakeword` and `/data/cfw/bin/wakeword-models/`. Nothing of it is committed: the models are 52 and 60 kB and could be under Apache-2.0, but they belong with the helper, which is a download.

The Okay Nabu model is the one the Home Assistant Voice PE firmware uses (`home-assistant-voice.yaml` on its `dev` branch, read on 2026-12-09), not the v2 `okay_nabu` of `micro-wake-word-models`. The Voice PE's has cutoff 0.85 and seven trained languages (`en`, `nl`, `fr`, `de`, `it`, `es`, `sv`), 80,824 bytes and a tensor arena of 37,000 bytes; the v2 one has cutoff 0.97 and English only. The older model missed clean speech too often; see Verification. The build script and its pinned checksums produce an archive whose helper is byte for byte the same as before the model change (`cmp`).

#### In `clockd`

`cmd/clockd/wakeword.go`:

- The models are the `*.json` manifests in `/data/cfw/bin/wakeword-models` and in `/data/cfw/wake-words` (see [Added wake words](#added-wake-words)) of type `micro`, version 2, with their `.tflite` next to them; the id is the manifest's file name. A manifest that does not qualify, and one with a tensor arena above 4 MB or a sliding window above 1000, is logged and left out. `clockd` reads them again when the helper's or a directory's modification time or size changes, checked every second and when Home Assistant sets the wake words, and starts the helper again.
- The helper runs while Home Assistant is subscribed to the voice assistant (the microphones are open then) and an active wake word has a model, with the active models in the order of `wake_words`. A change of the arguments (wake words, sensitivity) stops it and starts it again.
- Audio: the microphone reader hands every 32 ms chunk, once the microphones have settled (2.5 s after opening), to a buffered channel of 16 chunks, without waiting; a full channel drops the chunk, with one log line per helper start. A goroutine writes the channel into the helper's standard input. While the speaker sounds the chunks are not handed on at all, so the helper never hears the clock's own sound.
- The helper is started with `Pdeathsig` `SIGKILL`, from a goroutine locked to its thread, so it dies with `clockd` also when `clockd` is killed; at a normal exit `clockd` kills it first. It also ends at the end of its input.
- The models can come from Home Assistant or a browser, so the helper parses them without root: started as root, it reads the model files, then switches to uid and gid 65534 with no supplementary groups and `PR_SET_NO_NEW_PRIVS`, and only then checks each model with the flatbuffers `Verifier` of TensorFlow Lite (`VerifyModelBuffer`) and loads it. The kernel clears the parent death signal at the switch, so the helper sets `SIGKILL` again and exits when its parent changed meanwhile. The clock has no `/etc/passwd`; the uid needs none. The verifier checks the file's structure only: a well-formed model can still hold values that TensorFlow Lite Micro does not check (?), which is why the switch matters.
- A helper that exits is started again after 1 s, then 2, 4 and so on up to 5 minutes, back to 1 s after one that ran 5 minutes. A missing helper is logged once (`no helper at /data/cfw/bin/wakeword; the wake word is off`) and not retried until the files change.
- A detection goes to the main loop, which finds the model by the helper's name for it (the `.tflite` file's name) among the active wake words; a detection of a helper that ran with other wake words is ignored. It is also ignored, with a log line, while an alarm rings (silent or not, not snoozed), the microphones are muted, the speaker sounds or sounded less than 1 s ago, a conversation or announcement runs, Home Assistant is not subscribed, or the microphones have not settled. Otherwise `satellite.start` sends the start request with the model's phrase, and when that started a run the wake sound plays.
- Sensitivity: the cutoffs of the Voice PE firmware (`apply_wake_word_sensitivity` in `home-assistant-voice.yaml`, read 2026-12-09) for slightly, moderately and very sensitive: Okay Nabu 0.85, 0.69 and 0.56, Hey Jarvis 0.97, 0.92 and 0.83. The firmware's comments give the false wake-ups per hour it measured on the Dinner Party Corpus for each. They apply only when the manifest's cutoff is the first of these, so to the same models; any other model goes down from its manifest's cutoff by Hey Jarvis's steps, 0.05 and 0.14. ESPHome itself has no sensitivity, only a settable cutoff per model.
- The wake sounds are made in code (`tones.go`): soft, one 988 Hz tone of 0.2 s; rising, 659 then 988 Hz, 0.25 s; low, a 523 Hz tick of 0.15 s; each with a 10 ms attack and an exponential decay, at the media volume's gain less 6 dB (-35 dBFS peak at media volume 5).

Home Assistant: the configuration response lists every model (id, phrase, trained languages), the active ones that have a model, and 2 as the maximum (`settings.MaxWakeWords`). A set configuration keeps the known ids, at most 2, and passes them to the main loop, which saves them as `wake_words` like any change from Home Assistant and keeps only those that have a model; the session answers the next request with that once the main loop is done (at most 1 s later). Home Assistant picks the pipeline whose wake word select shows the phrase in the start request (`esphome/assist_satellite.py`, 2026.12.1). The selects Wake word sensitivity and Wake sound are ordinary setting selects. The API version stays 1.10: nothing here needs more.

Hidden flags for tests: `-wake-file FILE` replaces the microphones with a WAV file (16-bit mono, 16 kHz) at each `kill -USR2`, for the wake word and Home Assistant alike; `-wake-ungated` hands the helper the microphones also while the speaker sounds, and logs what it hears then; `-play-wake-sounds` plays the three sounds at the settings' media volume and exits. With `-debug` the log has microseconds.

#### Verification

Unit tests (`cmd/clockd/wakeword_test.go`, `update_test.go`, `internal/esphome/voice_test.go`, `internal/settings`): the manifests (a v1 manifest and one without its model are left out), the helper's arguments for each sensitivity (the Voice PE's cutoffs for its two models, the steps for another model), order and step, which model a detection belongs to, the configuration; the supervision with the test binary as a fake helper (start, a detection, a helper that exits and is started again after 1 s, a helper that stops reading while 1000 chunks are handed on in under 100 ms and dropped, new arguments, stop); a missing helper; the reasons a detection is ignored; the microphone feed's hand-over and `-wake-file`; the archive upload (a text file as helper; entries `../evil`, `wakeword-models/../../evil`, an absolute path, an entry outside the two names, an entry twice; a symlink, a hard link, a device and a fifo; 8 MB unpacked, 65 entries, a broken gzip stream: all refused with nothing left behind; a good one installed in place of an old models directory; an install whose SHA-256 is not the pending upload's refused, for the binary too); the settings; and the bytes of the configuration response with two active wake words and of the set configuration, compared with aioesphomeapi 46.30.0's `api_pb2`. `go test -race ./...`, `go vet ./...` and `gofmt -l` were clean, and the ARM build passed.

On the clock on 2026-12-09, against Home Assistant 2026.12.1 in a container (`ha-test`) through the SSH tunnel, with local Whisper (`base-int8`) and Piper and the repeating test agent as a second pipeline, `clockd` mostly with `-debug`. These tests ran with the v2 Okay Nabu model (cutoff 0.97); the ones after the change to the Voice PE's model follow below.

| Test | Result |
|------|--------|
| the helper alone, the six public test files of `OHF-Voice/pymicro-wakeword` joined with silence (28.4 s) | Okay Nabu at 4.64, 8.24, 12.11 and 16.70 s, Hey Jarvis at 20.36, 23.96 and 26.87 s, none crossed: the same as the research build on the VPS and the clock, and under `qemu-arm-static` on the VPS. 3.20 s CPU with both models (11.3 % of one core), 1.75 s with Okay Nabu alone (6.2 %); `VmRSS` and `VmHWM` 748 kB |
| first pairing | Home Assistant listed both wake words and Okay Nabu as active (its debug log: `Received satellite configuration`), but its first Wake word select showed No wake word; after a reload of the config entry it showed Okay Nabu, and the same again on 2026-12-09 and 2026-12-10. Home Assistant's select learns the configuration only through a callback it registers when it is added, and does not ask for the current one (`esphome/select.py`, `entry_data.py`, 2026.12.1), so a configuration that arrives before the select is added is missed. The clock listened for Okay Nabu either way |
| `-wake-file` with Okay Nabu, 0.3 s of silence and "What time is it?" (Piper), `kill -USR2`, five times | heard four times (probability 0.97 or 0.98, the cutoff is 0.97); Whisper heard " What time is it?" each time; reply, idle. The one miss was the first replacement after a restart (?) |
| the same, times in the `-debug` log | the wake word's speech ends 3.90 s into the file; heard 4.18 s after the signal, so about 0.25 s after the end of the speech. LEDs on 0.1 ms after, amplifier on 1.6 ms after, Home Assistant's run started (`voice: listening`) 23 ms after, the first chunk sent 27 ms after, amplifier off 301 ms after: the chunks of those 0.3 s go out as silence |
| the question 0.1, 0.4 and 0.7 s after the end of the wake word's speech, twice each | 0.1 s: " time is it?", "What" lost both times; 0.4 and 0.7 s: " What time is it?". Words spoken before the wake word is heard are not sent: no audio from before the start is buffered |
| Hey Jarvis chosen in Wake word 2 with the Echo pipeline in Assistant 2, from Home Assistant | `home assistant: wake words ["okay_nabu" "hey_jarvis"]`, the helper started again with both within 8 ms, `wake_words` saved in the settings. Hey Jarvis from the file: heard (0.99, 1.00), and the two runs were in the Echo pipeline's debug list; Okay Nabu afterwards ran in the Home Assistant pipeline |
| a restart of `clockd` | the selects kept both, the helper started with both after Home Assistant subscribed again |
| sensitivity from Home Assistant: very, moderately, slightly | the helper started again with cutoffs 0.83, 0.92 and 0.97 within 4 ms of each change |
| `kill -9` of the helper | `helper exited (signal: killed); starting it again in 1s`, started 1.0 s later, and Hey Jarvis was heard again |
| `kill -9` of `clockd` | the helper was gone 0.3 s later; the start script started `clockd`, which started a new helper |
| `killall clockd` | `helper stopped`, no `wakeword` process left |
| helper removed | `helper not installed` and once `no helper at /data/cfw/bin/wakeword; the wake word is off`, nothing more in the next 45 s; the Home Assistant page said the helper is not installed |
| the archive uploaded on the Update page with `curl` | the page showed the SHA-256 that `sha256sum` printed on the computer; Install put the helper and models in place; `clockd` read them and started the helper 1 s later, without a restart |
| the six test phrases played as media from the clock's own speaker, `-wake-ungated` | media volume 3: none heard; 5: 1 of 7 (Hey Jarvis); 5 and very sensitive: 2 of 7. The speaker reaches the microphones through the case, not like a voice across a room, so this says little about a person at a distance; it only shows the path from the microphones to the helper works |
| the same, media volume 5, very sensitive, gated (normal) | nothing heard: the helper gets no audio while the speaker sounds |
| 15 minutes of NPO Radio 1 as media at volume 3, `-wake-ungated`, slightly sensitive, both wake words | no detection |
| 15 minutes of the quiet room after it, both wake words | no detection |
| an alarm (sound, volume unchanged) due 20 ms after the wake word was heard | heard at 19:47:59.983, start request sent, the wake sound started; the alarm rang at 19:48:00.003, which ended the start (`voice: an alarm ends the starting`); dismissed 3 s later, idle |
| `clockd -play-wake-sounds` next to the running `clockd`, media volume 3 | the three sounds, each with the amplifier on for about 1 s; gpio-453 low afterwards |
| after the room test | `Dummy Power` off and gpio-453 low |

Why the model was changed. On the VPS, the x86 build of the same helper source got each Okay Nabu test file after 5 s of room noise recorded on the clock, started at 15 different offsets of 32 samples (the hand-over in 512-sample chunks moves the 160-sample feature step against the speech by that much from one replay to the next):

| Files | v2 Okay Nabu, cutoff 0.97 | Voice PE's Okay Nabu, cutoff 0.85 |
|-------|---------------------------|-----------------------------------|
| the five Okay Nabu files of the test rig (Piper) and `okay_nabu_1` of `pymicro-wakeword` | heard at 13 of 15 offsets each, average probability 0.969 to 0.982 | heard at 15 of 15, 0.875 to 0.935 |

So the old model sat at its cutoff, and whether it heard the same file depended on where the replay fell on the feature grid; that explains the miss above (not the restart). Hey Jarvis heard its five files at all 15 offsets, 0.969 to 0.999. On the clock, `-wake-file` with the same file ten times, 22 s apart: the old model 7 of 10, of which two were replays while the reply of the one before still played, so 7 of 8; the new model 10 of 10.

False wake-ups: 19 minutes of NPO Radio 1 (Dutch talk and music), fetched with `ffmpeg` and fed to the x86 helper: no detection from either Okay Nabu model or Hey Jarvis at any of the three sensitivities.

On the clock on 2026-12-09 and 2026-12-10, with the Voice PE's Okay Nabu:

| Test | Result |
|------|--------|
| the archive on the Update page | the SHA-256 shown matched `sha256sum`; an install form with another SHA-256 was refused ("another file was uploaded since this page was shown"); with the right one the helper started again with `okay_nabu.tflite 0.85 5 37000 10` 0.4 s later |
| hostile archives on the Update page: a symlink to `/system/bin`, `wakeword-models/../../../cfw/evil`, `/data/cfw/evil`, 200 MB of zeros | each refused with `not a wake word archive: ...`; no file outside `/data/cfw/bin/`, nothing left in it |
| `scripts/wakeword_push.sh` (now `cfw wakeword`, which runs the same commands on the clock) with an archive without `wakeword-models/` | refused, the archive and the unpacked directory removed on the clock, the installed helper and models untouched (the first version of the script had moved the models aside and stopped) |
| `-wake-file` with Okay Nabu and "What time is it?", ten times in a row, 22 s apart, on the final build | heard 10 of 10 (0.87 to 0.93), Whisper " What time is it?" each time |
| the question 0.1 s after the end of the wake word, wake sound off, three times | " What time is it?" each time |
| the same with the soft wake sound, three times | " time is it?" twice, " I miss it." once: the microphones send silence while the sound plays. The Voice PE waits 300 ms after its own wake sound before it starts a run (`home-assistant-voice.yaml`) |
| Okay Nabu with the Home Assistant pipeline, Hey Jarvis in Wake word 2 with the Echo pipeline | `home assistant: wake words ["okay_nabu" "hey_jarvis"]`, the helper started again with both; Hey Jarvis from the file heard twice (0.99), both runs in the Echo pipeline's debug list, the Okay Nabu runs in the Home Assistant pipeline's |
| an alarm due 0.16 s after the wake word was heard | heard at 07:23:59.845, listening from 59.866; the alarm rang at 07:24:00.001 and ended the listening; dismissed with the alarm button 3 s later, idle |
| `kill -9` of the helper | started again 1.0 s later |
| `kill -9` of `clockd` | the helper was gone 0.5 s later; the start script started `clockd` (without flags), which started a new helper; no zombie in `ps` |

Resource use with `-debug` (which costs `clockd` CPU of its own), Home Assistant connected, the microphones open, nothing playing:

| Run | `clockd` | helper |
|-----|----------|--------|
| 600 s, both wake words | 33.4 s CPU, 5.6 % of one core, `VmRSS` 15.8 to 16.2 MB | 70.5 s, 11.7 %, 748 kB |
| 300 s, no wake word (helper stopped) | 13.2 s, 4.4 %, 15.7 MB | |

Without `-debug`, on 2026-12-10, with the Voice PE's Okay Nabu, the same conditions:

| Run | `clockd` | helper |
|-----|----------|--------|
| 300 s, Okay Nabu and Hey Jarvis | 16.5 s CPU, 5.5 % of one core, `VmRSS` 13.2 to 13.8 MB | 43.9 s, 14.6 %, 748 kB |
| 300 s, Okay Nabu alone | 16.3 s, 5.4 %, 13.8 to 13.9 MB | 28.4 s, 9.5 %, 748 kB |

The new Okay Nabu costs more than the v2 one (6.2 % of one core on the test files); the clock has four cores.

What nobody has tried: a real voice saying the wake word at the clock, near or across a room; false wake-ups over days of normal life; the wake sounds by ear; the mute switch with the wake word; a second Home Assistant session taking over while the helper runs.

### Added wake words

`cmd/clockd/wakeadd.go`, and the configuration messages in `internal/esphome/voice.go`.

#### From Home Assistant

Home Assistant 2026.12.1 lists the files of `<config>/custom_wake_words/` in every configuration request (121) as external wake words (`async_get_custom_wake_words` in `esphome/assist_satellite.py`, read on 2026-12-10): for each `<id>.json` with an `<id>.tflite` next to it and the keys `type` and `wake_word`, the id (the file name), the phrase, `trained_languages`, `model_type` (the manifest's `type`), the `.tflite`'s size and SHA-256 in hex, and the URL `<internal URL>/api/esphome/wake_words/<id>.json`. It reads the folder once per start (`@singleton`; a pair of files added while `ha-test` ran was not offered in the next configuration request). The folder is served as a static path without a token; the path exists only once the ESPHome integration is set up (HTTP 404 before the clock was paired with `ha-test`, 200 after, with `curl`). Home Assistant's own documentation does not describe the folder (its page on wake words covers openWakeWord, read on 2026-12-10).

ESPHome does not use the list: its `on_voice_assistant_configuration_request` ignores the request's fields in 2026.11.2 and on `dev` of 2026-12-09 (`api_connection.cpp`). `micro_wake_word` on `dev` can add and remove models at run time (`add_runtime_model`), but nothing in the API calls it. So the clock follows only Home Assistant's side.

| Step | What the clock does |
|------|---------------------|
| configuration request | keeps the session's offers; the answer lists the installed models, then each offer of type `micro` whose id and phrase (ignoring case) no installed model and no earlier offer has. Home Assistant's selects show phrases and map them back to ids by phrase, so two wake words with one phrase would make one of them unreachable |
| set configuration | for each requested id, at most 2: an offer of the session goes to `fetchWakeWord`, which does nothing when the id is installed; a failed download leaves the id out with a log line `esphome: wake word <id> from Home Assistant: <reason>`. An id that is neither installed nor offered is left out. The downloads of one set configuration share 3 s: Home Assistant asks for the configuration right after it and waits 5 s for the answer (`_CONFIG_TIMEOUT_SEC`). Then the main loop saves the ids and reloads the models, and the session answers the next request. Meanwhile the session reads nothing, so Home Assistant's pings and voice messages wait up to about 4 s; aioesphomeapi 46.30.0 closes a session only after 90 s without a pong (`KEEP_ALIVE_TIMEOUT_RATIO` 4.5 times the 20 s ping). The main loop, and so the alarms, do not wait for a download (measured, below) |
| configuration request after it | the active ids are those the main loop kept, so the select shows "No wake word" for one that failed: Home Assistant's select keeps an option only when its id is in the answer's active list (`esphome/select.py`) |

Only a session encrypted with the clock's key takes voice messages at all, so only the paired Home Assistant can cause a download. `fetchWakeWord`:

- refuses a model above 1 MB (the shipped ones are 52 to 81 kB), a URL that is not `http` or `https`, has a user name, or does not end in `.json`;
- makes every connection to the session's peer address and the URL's port, whatever host the URL names, so the URL cannot point the download at another computer; the host name is not looked up, so a name the clock cannot resolve, such as `homeassistant.local`, works too, and is still used for `Host` and for TLS;
- refuses redirects, uses no proxy, and reads at most 64 kB of manifest and one byte more than the size Home Assistant gave;
- fetches the manifest, then `<id>.tflite` next to it, the file Home Assistant measured (not the manifest's `model` field, which can name another file);
- checks the model's size and SHA-256 against Home Assistant's, then hands both to `addWakeWord`.

A hostile file can only end up as data for the helper: nothing downloaded is executed, the manifest goes through the same check as the shipped ones, and the model is loaded by the helper in a test run first (below).

#### From the web UI

`POST /homeassistant/wakeword` takes a form with the files `manifest` and `model` (up to 64 kB and 1 MB; the request up to 1.1 MB), behind the login like every page. The manifest's file name without `.json` is the id. `POST /homeassistant/wakeword/remove` with `id` removes an added wake word, and refuses any other id. It refuses one that is in `wake_words` while a Home Assistant session is connected, because the clock cannot tell Home Assistant's select that it is gone (Home Assistant asks for the configuration only when it connects and after a set configuration). Without a connection it removes the files and the id from `wake_words`, and the select shows "No wake word" after the next connection. There is no SHA-256 step as for binaries: a model is data, chosen by the person at the browser.

#### Storage and checks

`addWakeWord`, under one lock for both ways:

1. The id must match `[A-Za-z0-9][A-Za-z0-9_.-]{0,63}`.
2. The manifest must be a JSON object. Its `model` is set to `<id>.tflite`; the other keys are kept.
3. Both files are written and synced in a new directory `/data/cfw/.wake-addNNN`, on the same file system, so that a refused model does not change `/data/cfw/wake-words/` and does not restart the helper. Directories left by an earlier attempt, for example after a power cut, are removed first.
4. The manifest is checked as the shipped ones are (also: a sliding window of at most 1000), and must have a feature step of 10 ms, because the helper runs all models with one front end.
5. The id and the phrase (ignoring case) must not be installed yet, in either directory: nothing replaces an installed wake word, and the shipped ones cannot be overwritten or removed. To replace an added one, remove it first.
6. The helper loads the model: `wakeword <model> <cutoff> <window> <arena> 10` with an empty input must print `ready`, within 3 s; then it is killed, and `clockd` waits at most 1 s more for its output to close. Only the first kilobyte of its output is kept. A model that fails the verifier, or crashes the helper, ends only the test run, a separate process, and its message becomes the error. Without the helper this step is skipped.
7. The `.tflite`, then the `.json` are renamed into `/data/cfw/wake-words/`, and the file system is synced.

`/data/cfw/wake-words/` is not touched by the archive install, which replaces only `/data/cfw/bin/wakeword` and `/data/cfw/bin/wakeword-models/`. The archive's models come first: an added model with the id or the phrase of one of them is logged and left out.

#### Verification

Unit tests: `internal/esphome/voice_test.go` (`TestVoiceExternalWakeWords`: a configuration request with three offers, from aioesphomeapi 46.30.0's `api_pb2` in `ha-test`, and the answer's bytes compared with the same library's: the offer with an installed phrase and the one of another type are not listed; a set configuration fetches the offered id from 127.0.0.1 with a deadline; a failed fetch leaves it out), `cmd/clockd/wakeadd_test.go` (ids `../evil` and `bad id`, an installed id and an installed phrase in other case, feature step 20, a version 1 manifest, a manifest that is not JSON, `null` and `[1]` as manifest, a model that crashes the fake helper: each refused with nothing left, also no stage directory, and a stage directory left from before removed; a good one stored with `model` rewritten and the other keys kept; an added model with a shipped id left out; removal of a shipped, a path-like and an unknown id refused; the download from an `httptest` server: a peer address where nothing answers (the deadline), a wrong hash, a size above 1 MB, a `file:` URL, a longer body than announced, a redirect, a body that stalls (ended by the deadline in 0.3 s), a 404; a good download from a URL that names another address, made to the peer; an installed id fetched again without a request), and the web form (a model above 1 MB, a shipped id, a good one listed on the page with its Remove button, the removal of a shipped id refused as not added, the removal of an active one without Home Assistant taking it out of `wake_words`).

A configuration request made with aioesphomeapi's `api_pb2` with 60 offers (26.5 kB), phrases in Latin with accents, Japanese, Cyrillic, with an emoji and one of 300 characters, and one offer with the phrase `Okay Nabu`: the clock's answer, parsed by the same library, listed Okay Nabu and the 59 others with their phrases and languages unchanged (the long phrase in full). Phrases are passed back as Home Assistant sent them, because its selects map a phrase back to an id by exact match.

On the clock on 2026-12-10, against `ha-test` (Home Assistant 2026.12.1) with Whisper, Piper and the Echo pipeline; `ha-test`'s internal URL set to `http://127.0.0.1:8123`, reached from the clock through `ssh -R`, and the clock's API port reached by `ha-test` through `ssh -L` on the VPS, so that the clock sees Home Assistant at 127.0.0.1, the host in its URLs. The stand-in for a model of one's own: `alexa` of `esphome/micro-wake-word-models` `models/v2` (55,856 bytes); its test file `tests/alexa/1.wav` of `OHF-Voice/pymicro-wakeword`, followed by 0.3 s of silence and "What time is it?" (Piper).

| Test | Result |
|------|--------|
| `alexa.json` and `.tflite` in `custom_wake_words/`, Home Assistant restarted, the clock paired | both Wake word selects offered Alexa, Hey Jarvis and Okay Nabu |
| Okay Nabu in Wake word, Alexa in Wake word 2 (Echo pipeline) | `wake word: alexa (Alexa) downloaded from 127.0.0.1, 55856 bytes, SHA-256 9011a815...`, the helper started again with `okay_nabu.tflite` and `/data/cfw/wake-words/alexa.tflite 0.90 5 22348 10`; the select showed Alexa. In Home Assistant's debug log 169 and 189 ms from `Set active wake words` to `Received satellite configuration` for two downloads, test run included |
| the test file through `-wake-file`, `kill -USR2` | `alexa heard (0.95)`, Whisper " What time is it?", the run in the Echo pipeline's debug list (Assistant 2), none in the Home Assistant pipeline's |
| a restart of `clockd` | the helper started with Okay Nabu and Alexa once Home Assistant subscribed, the selects kept both, no download |
| `ha-test` stopped, `clockd` restarted, `ha-test` started | with Home Assistant away: `3 models`, `wake_words` still held `alexa`; once it was back the helper started with both, no download |
| `truncated` (the first 20,000 bytes of the model), Home Assistant restarted, chosen in Wake word 2 | before the verifier: `the wake word helper cannot load the model (signal: aborted)` with the flatbuffers assertion `i < size()`; with it: `(exit status 1) .../truncated.tflite: not a TensorFlow Lite model`. The select went back to No wake word; `clockd` kept its pid |
| `garbage` (30,000 random bytes) | before the verifier `(signal: segmentation fault)`; with it `not a TensorFlow Lite model`, the same outcome |
| `mismatch`: the model replaced in `custom_wake_words/` after Home Assistant had read the folder | `... has 55856 bytes and SHA-256 162e413f..., not the 55856 bytes and 9011a815... Home Assistant gave`; No wake word |
| Alexa removed on the web page while not chosen, Alexa chosen in Home Assistant 0.1 s later | the first build took Alexa as installed, because the main loop had not read the models again yet, made it active without a download, and the answer then had no Alexa (No wake word); fixed by sending every offered id to `fetchWakeWord`, which looks at the files. With the fix: downloaded again, Alexa shown |
| removing Alexa on the web page while chosen and Home Assistant connected | HTTP 400 with the message to choose another wake word first |
| Hey Mycroft (`models/v2/hey_mycroft`) added on the web page with `curl` | stored, `4 models`, listed with a Remove button, request 0.09 s; the same again refused (`installed already`); a manifest with `garbage.tflite` refused with the helper's segmentation fault; nothing left in `/data/cfw/wake-words/` |
| Hey Mycroft in Home Assistant | not in the selects' options until the next configuration request, which a change of Wake word 2 caused; then chosen, and the helper started with it |
| resource use, 300 s without `-debug`, Home Assistant connected, the microphones open, nothing playing, Okay Nabu and Alexa active | `clockd` 16.5 s CPU, 5.5 % of one core, `VmRSS` 14.8 to 15.3 MB; helper 45.5 s, 15.2 %, 748 kB (Okay Nabu and Hey Jarvis: 14.6 %, above) |
| `clockd-wakeword.tar.gz` installed again on the Update page | the shipped models replaced, `/data/cfw/wake-words/` unchanged, the helper started again with Okay Nabu and Alexa |
| the helper with the verifier and the switch to uid 65534, run by `clockd` and by hand as root | `/proc/<pid>/status`: `Uid: 65534 65534 65534 65534`, `Gid` the same, `Groups:` empty; Okay Nabu's test file detected (0.883 at 3.98 s, as before), Alexa through `-wake-file` heard (0.92) and the question reached Whisper |
| `kill -9` of `clockd` while the helper ran as uid 65534 | the helper was gone 0.3 s later, no zombie; the start script started `clockd` again, and it started a new helper |
| an alarm due while a download stalls: Alexa served through a proxy on the VPS at 10 kB/s, chosen in Home Assistant 1.5 s before the alarm minute | the alarm rang at the minute (`ringing` logged 36 ms after it), `Alarm ringing` was on in Home Assistant 0.6 s after it, the download ended at its 3 s deadline (`context deadline exceeded`), and the select went back to No wake word; the alarm button dismissed it as usual |
| the web form with `curl`: no session, an `Origin` of another site, `Sec-Fetch-Site: cross-site` | 303 to `/login`, 403, 403; the same for the removal |
| the web form: manifest file names `../evil.json`, `.hidden.json`, `...json`, `okay_nabu.json`, `x.txt`; phrase `OKAY nabu` or `alexa` under another name; manifest `null`; a 1.2 MB model; 30,000 random bytes as model | `evil` stored (the browser's path is dropped); the others refused with a message; the request above 1.1 MB with `http: request body too large`; the random model refused by the verifier in 0.09 s, without a helper restart |
| the same model added twice at once | one stored, the other refused as installed already |
| removing `okay_nabu`, `../bin/wakeword-models/okay_nabu` and an unknown id | `no added wake word` each |

What nobody has tried: a model really trained by the user; a Home Assistant whose internal URL is a host name, or another address than the one the clock sees it at, such as a container's own address (the download goes to the address the clock sees, so it should work (?)); `https`, where the certificate must be valid for the URL's host (?).

## Tap detection

Taps are read from the `accelerometer` input device (`/dev/input/event1`, ~120 reports per second, see [hardware.md](hardware.md#accelerometer-mir3da)). For each report `clockd` takes the length of the acceleration vector and its deviation from a running average (an exponential average over 32 reports, ~0.27 s, which follows the slightly different lengths of 499 to 526 counts in different positions).

| Threshold | Value |
|-----------|-------|
| a spike starts | deviation of 25 counts (~0.05 g) or more |
| it ends | after 30 reports (~0.25 s) below 25 counts |
| it is a tap when | its peak is above 80 counts (~0.16 g) and it lasted at most 36 reports (~0.3 s) |

Moving the clock gives deviations that last longer, or several deviations without a quiet gap between them, which make one long spike; short movements stay below the peak threshold. A tap is reported ~0.25 s after it, at the end of the quiet period.

`clockd` writes `1` to the accelerometer's `enable` file (`/sys/class/input/event1/device/enable`) when it starts, in case it was left switched off.

The thresholds come from a recording on the clock, `internal/tap/testdata/phases.txt`, used by the unit test: at rest, held tilted in a hand, laid on each side, tapped on top 3 times and knocked on the table next to it 3 times. The spikes in it, as the detector measures them:

| Spike | Length, reports | Peak deviation, counts |
|-------|-----------------|------------------------|
| tap on top | 6 to 13 | 102 to 199 |
| knock on the table | 22 to 31 | 422 to 581 |
| short movements while holding or laying down the clock, and the table settling after a knock | 1 to 32 | 27 to 67 |
| longer movements: holding, laying down, setting upright (90 reports) | 57 to 215 | 63 to 318 |

The peak threshold rejects the short movements, with a margin of 13 counts; the length limit rejects the longer ones. The detector finds all six taps and knocks and nothing else in the recording. The knocks look longer and stronger here than in [hardware.md](hardware.md#accelerometer-mir3da) (~0.14 s, up to ~400 counts). The detector measures the deviation from the running average, including the ringing until 25 counts, while hardware.md gives the deviation from the 1 g baseline in 0.1 s bins.

The stock `lenovo_alarm` reads the Android properties `vendor.gsensor.tap.mintime`, `vendor.gsensor.tap.maxtime`, `vendor.gsensor.peakthreshold` and `vendor.gsensor.duty.threshold` as well as `vendor.gsensor.filter.threshold` and `vendor.gsensor.dumpdata` (names from `strings /bin/lenovo_alarm`). Its log strings (`aml_process_single_tap`, `aml_process_double_tap`, `snooze moment ,ignore single tap`) show that the stock firmware handles single and double taps for snoozing. `getprop` shows none of the properties on the clock and their defaults are not in the binary's strings, so the values above are chosen from the recording, not taken from the stock firmware.

## Button presses

Short and long presses are told apart in software, because the kernel only reports key down and key up (see [hardware.md](hardware.md#buttons-and-mute-switch)). Press lengths are measured from the time `clockd` reads each event, on the monotonic clock: the kernel's event timestamps follow the system time, which jumps when it is set.

- A short press is reported when the key comes up within 2 s.
- A long press is reported when the key has been held for 2 s, while it is still down (checked every half second), and the key gives nothing when it comes up. A key released after 2 s but before that check gives the long press on release. The alarm button's long press starts set mode, play's unlocks the [login](#login), minus's switches the night light, plus's is a step of the volume like a short press.
- A key that is down together with another key gives neither.
- Alarm and minus held together for 12 s are reported as the reset chord.

The long press length is chosen, not copied: `input_service` counts long presses in 50 ms steps (`delay50msCount`, `longPressCnt` in `strings`), but the count is not visible in its strings.

## Alarm scheduling

- Alarms ring only while the time is [valid](#time-validity). An alarm whose time passed while the time was not valid is not rung afterwards: the search for due alarms starts again at the moment the time becomes valid.
- Every half second `clockd` looks for an enabled alarm whose time lies between the previous check and now, in the `time_zone` that is set at that moment. A change of time zone or of the alarms in the file takes effect at the next check. When the clock steps forward over an alarm time, for example after a sync, the alarm rings late; when it steps back, an alarm that already rang does not ring again, because the search never starts before `last_alarm`.
- A change of time zone to the west can ring a daily alarm a second time on the same morning: a 07:00 alarm that rang in `Europe/Amsterdam` rings again at 07:00 after `time_zone` is changed to `Europe/London`, an hour later.
- A settings reload that disables or removes the alarm that is ringing or snoozed does not stop the ringing or the snooze.
- After a start, the search begins at the start of the current minute, so an alarm is not missed when `clockd` restarts in its minute, but not before `last_alarm`, so an alarm that rang before the restart does not ring again.
- When an alarm time does not exist on a day because of daylight saving time, the alarm rings at the same time one hour later; when it exists twice, at the first.
- A "once" alarm is disabled in the file when it starts ringing.
- An alarm that comes due while another rings or is snoozed takes over: its event is sent, its time-out counts from then, and the snooze of the other one is gone.
- Only one alarm per minute rings: the search returns the first alarm due, and the next search starts after `last_alarm`. Of alarms at the same time it takes one with sound before a silent one.
- A ring is silent when its alarm is silent and, if it took over, the ring before was silent too. It keeps this until it stops, also across snoozes, so a silent alarm never quiets an alarm with sound that rings or is snoozed. Where a ring with sound starts the chime, a silent ring sends the player a stop: no sound starts and the [amplifier](#amplifier) is not switched on for it.
- Set mode writes slot 1 as a new alarm, so it saves `silent` as `false`; the alarm button's short press only flips `enabled`.

| Verified on the clock | Result |
|-----------------------|--------|
| alarm set 2 minutes ahead | rang at its minute, disabled itself in the file and set `last_alarm` |
| started 5 s before an alarm | rang |
| restarted 21 s after an alarm had rung | did not ring again |
| time not valid (2015, syncing blocked through `time_server`) while an alarm passed, synced again 25 s after the alarm time | did not ring |

## Night light

The night light is set through `/sys/class/leds/night_light/brightness` (0 to 255, see [hardware.md](hardware.md#night-light)). `clockd` sets it to 0 at start and at exit.

The wake-up light rises from 1 to 255 along a square curve (a quarter of full brightness halfway), because low levels look brighter than they are. Verified with `wake_light_minutes` 1: the log showed level 1 at 60 s before the alarm, 64 at 30 s, 255 at the alarm time, and 0 after dismissing; reading `brightness` gave the same values.

## Weather

Without a valid time, `clockd` makes no weather, warning or geocoding request, see [HTTPS](#https).

### Location

`location` is looked up with Open-Meteo's [geocoding API](https://open-meteo.com/en/docs/geocoding-api) (`https://geocoding-api.open-meteo.com/v1/search`, English names), and the first result is taken. A name followed by a comma and a two-letter country code only searches that country. The result is stored in the settings file, so `clockd` does not look it up again at the next start:

| Key | Example |
|-----|---------|
| `location_query` | `Rotterdam`: the `location` text this place was found for |
| `location_place` | `Rotterdam, Rotterdam Municipality, South Holland, The Netherlands`: the place, the administrative areas it lies in from small to large, and the country |
| `location_latitude`, `location_longitude` | `51.9225`, `4.47917` |
| `location_country` | `NL` (ISO 3166-1 code) |
| `location_time_zone` | `Europe/Amsterdam` |

- The place counts as found only while `location_query` equals `location`. When they differ, because `location` was changed in the web UI or in the file, also while `clockd` was not running, `clockd` drops the weather and warnings and looks up the new name at once. A name that is not found is logged (`location "Xyz": no place named "Xyz"`) and looked up again every 15 minutes.
- Until the new name is found, the previous place and its time zone stay in use, so a misspelled name or a lookup without internet does not move the clock to another time zone. The settings and status pages then say that the new name is being looked up or was not found, and which place is still in use.
- While `time_zone` is empty, the clock uses `location_time_zone`. A `time_zone` set by hand takes precedence.

The lookup is logged:

```
GET https://geocoding-api.open-meteo.com/v1/search?count=1&format=json&language=en&name=Rotterdam: 200 OK, 839 bytes in 198ms
location "Rotterdam" is Rotterdam, Rotterdam Municipality, South Holland, The Netherlands (51.9225, 4.4792, NL, Europe/Amsterdam)
```

### Current weather

The weather comes from [Open-Meteo](https://open-meteo.com/), which needs no account or API key: the forecast API with `current=temperature_2m,weather_code,wind_speed_10m` for the location's coordinates and Open-Meteo's default choice of weather models. It gives the temperature at 2 m in °C, a WMO weather code and the wind speed at 10 m in km/h.

`clockd` asks every 15 minutes, and at once when the time becomes valid, when the location is resolved, and when `location` or `weather_alerts` change. Each request and its result are logged:

```
GET https://api.open-meteo.com/v1/forecast?latitude=51.9225&longitude=4.4792&current=temperature_2m,weather_code,wind_speed_10m: 200 OK, 406 bytes in 426ms
weather: 4.5 °C, WMO code 45, icons fog, wind 13 km/h
```

The weather code selects the icons:

| WMO codes | Icons |
|-----------|-------|
| 0, 1 | sun |
| 2, 3 | cloudy |
| 45, 48 | fog |
| 51 to 67, 80 to 82 | rain |
| 71 to 77, 85, 86 | snow |
| 95 to 99 | thunderstorm |
| others | none |

The wind icon is lit as well when the wind speed is 39 km/h or more: force 6 on the Beaufort scale, "strong breeze" (39 to 49 km/h), the first force the scale calls strong.

The temperature:

- is rounded to whole degrees, and converted to °F when `temperature_unit` is `"F"`, with the °C or °F icon lit;
- uses the minus sign below zero and the two halves of the hundreds "1" from 100 up (see [hardware.md](hardware.md#clock-display-tm1652)), so the digits show -199 to 199; a value outside that range leaves the digits and the unit blank, while the weather icons are still shown;
- is blank, with the weather icons, when there is no data, and when the last answer is an hour old or older, so three missed updates in a row blank it. The age is measured on the monotonic clock, so setting the system time does not change it.

Verified on the clock with `-debug`, as the bytes written to the second chip:

| Place and weather | Bytes | Shown |
|-------------------|-------|-------|
| Rotterdam, 4.5 °C, code 45 | `00 6d 0c 70 00 01` | ones digit `5`; byte 3 = °C, fog and warning |
| Höxter in °F, 1.9 °C (35.4 °F), code 61 | `4f 6d .. 48 10 01` | `35`, °F and warning, rain |

### MeteoAlarm

The warnings come from [MeteoAlarm](https://meteoalarm.org/), which collects the warnings of the European national weather services, KNMI's among them. Its Atom feeds need no API key; the data is licensed under CC BY 4.0, and the status page names MeteoAlarm as its source.

`weather_alerts` switches them: `"on"`, `"off"`, or `"auto"` (the default), which is on when `location_country` is `NL` and off elsewhere. While it is on, `clockd` fetches the feed of the location's country together with the weather, every 15 minutes:

```
https://feeds.meteoalarm.org/feeds/meteoalarm-legacy-atom-<country>
```

with the country names that [feeds.meteoalarm.org](https://feeds.meteoalarm.org/) lists (`netherlands`, `germany`, `united-kingdom`, `republic-of-north-macedonia`, ...; 39 countries). For a location in a country without a feed, `clockd` makes no request and the status page says `no MeteoAlarm feed for <country code>`.

The feed has one entry per warning and area, with the CAP fields of the warning as `cap:` elements: area description, onset, expiry, message type, and either one or more `cap:polygon` (latitude,longitude pairs) or a `cap:geocode` with an `EMMA_ID` code. `clockd` keeps an entry when:

- its level is yellow, orange or red. The level is the first word of the entry's title (`Yellow Fog Warning issued for The Netherlands - ...`), because the Atom feed carries MeteoAlarm's awareness level nowhere else. `cap:severity` does not follow it: in the German feed, entries titled Orange had severity Moderate, and entries titled Yellow had Minor or Moderate. Green entries, which mean no warning, are skipped;
- its message type is not `Cancel`, and it has not expired;
- its area contains the location, see below.

The warning icon is lit while one of the kept warnings has started and not expired, as long as the last answer from the feed is less than an hour old. The status page lists the kept warnings with their start and end, including those that start later.

#### Matching the location to the feed's areas

| Entry has | Match | Countries whose feeds carried it when checked |
|-----------|-------|------------------------|
| `cap:polygon` | the location's coordinates lie inside one of the polygons (ray casting, latitude and longitude taken as plane coordinates) | Estonia, Israel, Netherlands, Norway, Slovenia, Sweden, Ukraine, United Kingdom, and some entries of Iceland |
| `cap:geocode` only | the area description is, ignoring case, one of the names in `location_place` | the other feeds that had entries, among them Germany, Belgium, France, Austria, Spain, Italy, Poland and the other entries of Iceland |

The polygons of the `EMMA_ID` codes would allow a point test for every country, but MeteoAlarm only gives them out through its metadata API, which needs an API key (`https://api.meteoalarm.org/metadata/v1/regions` answers 401 without one). So for entries without polygons the names are compared. This only works where the feed's area name is exactly one of the names that Open-Meteo's geocoding (GeoNames, in English) gives for the place; where the names differ, no warning is shown, without any error or log line.

| Place | Result |
|-------|--------|
| Höxter (`Höxter, Kreis Höxter, Regierungsbezirk Detmold, North Rhine-Westphalia, Germany`), on the clock | matched the three warnings for `Kreis Höxter` in the German feed (3.4 MB, 2225 entries), and nothing else |
| Strasbourg | matched the French feed's `Bas-Rhin` |
| Traunstein | miss: geocoded `Landkreis Traunstein`, feed `Kreis Traunstein` |
| Ulm | miss: `Stadtkreis Ulm`, feed `Alb-Donau-Kreis und Stadt Ulm` |
| Hamburg | miss: `Hamburg, Freie und Hansestadt`, feed `Hansestadt Hamburg` |
| Nancy | miss: `Meurthe et Moselle`, feed `Meurthe-et-Moselle` |
| Spain, Poland, Italy | the names checked differ, so no warnings match. Spain uses forecast zones (`La Mancha toledana`), Poland names such as `Dolnośląskie Province Jaworski County`, Italy Italian region names (`Emilia e Romagna`, where GeoNames has `Emilia-Romagna`) |
| Belgium (provinces such as `Liège`), Austria (districts such as `Imst`), other countries | not checked |

In the Netherlands the warnings are given for groups of provinces (`Western Netherlands and parts of: North Brabant`) with polygons, and the polygon test decides. In a sample of the Dutch feed (`internal/weather/testdata/meteoalarm.atom`, used by the unit test), Rotterdam and Utrecht lie inside the polygon of a yellow fog warning for the west and Groningen does not; on the clock, Rotterdam matched that warning in the live feed.

The polygon test treats coordinates as flat, which is exact enough for areas the size of provinces.

### HTTPS

The weather, the warnings and the geocoding are fetched over HTTPS, so `clockd` makes these requests only while the time is [valid](#time-validity): without a valid time, certificates cannot be checked. When the time becomes valid, it fetches at once. Verified on the clock with the time set to 2015 and `time_server` unreachable: no request for 60 s after the start, and the weather and warnings fetched one second after the time was synced again; the same after `date -s` to 2015 while running.

The clock's root certificates (`/etc/ssl/certs/ca-certificates.crt`) are from 2022 and are not updated. `clockd` uses its own instead: it embeds Mozilla's root certificates from the Go module `golang.org/x/crypto/x509roots/fallback`, and the line `//go:debug x509usefallbackroots=1` in `cmd/clockd/main.go` makes Go use them in place of the system's. They are as new as the module version in `go.mod`; `go get golang.org/x/crypto/x509roots/fallback@latest` and a new build update them.

Verified on the clock with the system roots replaced by one unrelated certificate (`SSL_CERT_FILE` pointing at a file with that certificate and `SSL_CERT_DIR` at an empty directory): the requests worked, and with `GODEBUG=x509usefallbackroots=0` added they failed with `x509: certificate signed by unknown authority`. `SSL_CERT_FILE` alone does not show this, because Go then still reads `/etc/ssl/certs/`. The clock's own bundle also verified Open-Meteo and MeteoAlarm when checked.

Every request has a timeout of 30 s for the whole exchange and the `User-Agent` `smart-clock-cfw clockd`. It sends nothing but the place name or the coordinates. The weather and the warnings are fetched one after the other, so a request that times out delays the next one by up to 30 s (the timeout was not tested on the clock). A failed request is logged, the data of the other provider is still used, and the request is made again at the next 15-minute poll.

## Resource use

Measured with the stock services stopped (see [daemon.md](daemon.md#stock-services)):

| Run | CPU time | CPU, one core | `VmRSS` |
|-----|----------|---------------|---------|
| 600 s, without `-debug`, no alarm ringing, the amplifier off, no web UI requests | 13.2 s (user 5.6 s, system 7.6 s) | 2.2 % | 9.4 to 10.0 MB a few seconds after start, 12.6 MB after 10 minutes |
| 601 s, web UI polled (`/status.json` every 2 s, status page every 10 s, 291 requests from another computer on the Wi-Fi, none failed) | 13.8 s (user 5.9 s, system 8.0 s) | 2.3 % | 9.0 MB to 12.7 MB |
| 1926 s, location in the Netherlands, weather and warnings every 15 minutes | 42.0 s | 2.2 % | 14.6 to 15.3 MB from the first minute to the 32nd, peak (`VmHWM`) 15.5 MB |
| 600 s from 10 s after a start, with the mDNS responder, weather as above; 27 mDNS packets from other devices arrived in a 7-minute sample of the same network | 10.2 s (user 5.1 s, system 5.1 s) | 1.7 %; the build before it, running for days, used 1.6 % over 90 s the same hour | 14.2 MB at the start, 15.3 MB after 10 minutes, peak 15.6 MB |
| 605 s from 11 s after a start, with the Home Assistant entities, Home Assistant connected, weather as above, no button pressed | 10.5 s (user 5.7 s, system 4.8 s) | 1.7 % | 14.3 MB at the start, 15.5 MB after 10 minutes, peak 15.8 MB |
| 602 s from 10 s after a start, with the Home Assistant controls (3 alarm slots), Home Assistant connected, weather as above, no button pressed | 11.7 s (user 7.5 s, system 4.2 s) | 1.9 % | 14.9 MB at the start, 15.6 MB after 10 minutes, peak 16.0 MB |
| 300 s from about 30 s after a start, the same with `setControls` skipping unchanged rounds | 5.2 s (user 3.0 s, system 2.2 s) | 1.7 % | 15.6 MB at the end |
| 600 s from 13 s after a start, with a weather and an alert entity from Home Assistant as the source (no Open-Meteo or MeteoAlarm request in that time), 3 alarm slots, no button pressed | 11.1 s (user 6.0 s, system 5.1 s) | 1.9 % | 15.5 MB at the start, 16.2 MB after 10 minutes, peak 16.2 MB |
| 600 s from about 30 s after a start, with the fast amplifier start, the microphone code and the status LED goroutine (idle, LEDs off), Home Assistant not connected, no button pressed | 10.9 s (user 5.2 s, system 5.6 s) | 1.8 % | 15.8 MB after 10 minutes, peak 15.9 MB |
| 120 s, twice, with the voice assistant: Home Assistant connected, the microphones open and read, no conversation | 5.19 s and 5.18 s (user 1.9 and 1.7 s, system 3.3 and 3.5 s) | 4.3 % | 15.4 to 15.5 MB, 11 threads |
| 120 s right after, Home Assistant stopped, the microphones closed | 2.14 s (user 0.9 s, system 1.2 s) | 1.8 % | 15.7 MB |
| 13 s of listening (a run started with `kill -USR1`, nobody speaking, Home Assistant ended it after 14 s) | 1.09 s | 8.4 % | 15.8 MB |
| 600 s with `-debug`, the [wake word](#wake-word) helper running with both wake words, nothing playing; then 300 s without wake words | `clockd` 33.4 s, the helper 70.5 s; then `clockd` 13.2 s | `clockd` 5.6 %, the helper 11.7 %; then `clockd` 4.4 % | `clockd` 15.8 to 16.2 MB, the helper 0.7 MB |
| 300 s without `-debug`, the helper running with both wake words (the Voice PE's Okay Nabu), nothing playing | `clockd` 16.5 s, the helper 43.9 s | `clockd` 5.5 %, the helper 14.6 % | `clockd` 13.2 to 13.8 MB, the helper 0.7 MB |
| 620 s, an earlier build without the web UI | | 1.9 %, and 0.4 % with the accelerometer switched off through its `enable` file | |

- Threads: 9 to 11. Binary size: 10.4 MB, 10.9 MB with the mDNS responder, 11.1 MB with the Home Assistant controls, and 11.3 MB with the voice assistant.
- Most of the CPU time goes to reading the accelerometer's ~120 reports per second (the 620 s run). During that run Wi-Fi stayed connected (`wpa_state=COMPLETED`) and the clock did not reboot.
- Web UI response times, measured with `curl -w '%{time_total}'` while polled: median 27 ms, 95 % below 130 ms, slowest 0.98 s. A single page load takes 10 to 40 ms.
- The weather polls were 15 minutes apart in the log. The Dutch feed is about 70 kB. The German feed is 3.4 MB and is read into memory whole: after fetching it, `VmRSS` was 17.9 MB, with a peak of 21.1 MB.

## Code

| Path | Content |
|------|---------|
| `cmd/clockd` | the daemon: main loop, clock face, alarms, set mode, chime, stopping the stock services |
| `cmd/clockd/web.go`, `cmd/clockd/web/` | the web UI: handlers and HTML templates |
| `cmd/clockd/weather.go` | polling the weather and the warnings, and showing them on the display |
| `cmd/clockd/setup.go` | the setup hotspot and the Wi-Fi page |
| `cmd/clockd/update.go` | the Update page and the ELF check |
| `cmd/clockd/login.go` | the web UI login: codes, guesses, the lock, sessions and their file |
| `cmd/clockd/access.go` | the developer access switch: holding adbd's port, stopping and starting sshd |
| `cmd/clockd/dns.go` | DNS: Google's servers switched off in the dhcpcd hook, Quad9 kept in `/etc/resolv.conf` |
| `cmd/clockd/media.go` | the media player's state: pause, the alarm's hold, announcements, starting and stopping the stream |
| `cmd/clockd/satellite.go`, `cmd/clockd/microphone.go` | the voice assistant: the conversation's states, and the microphones streamed to Home Assistant |
| `cmd/clockd/wakeword.go` | the wake word: the manifests, running the helper and what it hears |
| `wakeword/wakeword.cc`, `scripts/build_wakeword.sh` | the wake word helper, in C++, and its build |
| `cmd/clockd/homeassistant.go` | Home Assistant: the key file, the pairing window, the entities and what feeds them, the commands of the controls, the Home Assistant page |
| `internal/esphome` | the ESPHome native API server: framing, Noise, protobuf, messages, entities, controls, the media player entity, the voice assistant messages |
| `internal/media` | fetching a FLAC stream over HTTP and decoding it |
| `internal/mdns` | the mDNS responder: the clock's name and services on the network |
| `internal/display` | frames, digits, icons by name, temperature digits, brightness byte, serial ports |
| `internal/buttons` | `gpio_keypad`: current key state (`EVIOCGKEY`), key down/up events, and short presses, long presses and the reset chord |
| `internal/audio` | ALSA PCM and mixer controls through ioctls, sound and stream player, amplifier handling, microphone capture, WAV writer |
| `internal/leds` | the status LED patterns |
| `internal/tap` | accelerometer events and the tap detector |
| `internal/brightness` | light sensor and brightness curve |
| `internal/timesync` | SNTP client, DHCP lease, periodic sync |
| `internal/settings` | settings file, its limits and the alarm model |
| `internal/weather` | Open-Meteo geocoding and current weather, MeteoAlarm feed, area matching; reading Home Assistant weather and alert states |
| `internal/wifi` | `wpa_supplicant` configuration, `wpa_cli` status and scan, the hotspot through `net_mgr` |
| `cmd/cfw` | the tool on the computer: unlock, flash backup, Wi-Fi, install, uninstall, push |
| `scripts/clockd_start.sh`, `scripts/dnsmasq.conf` | the start script; the setup hotspot's `dnsmasq` configuration |
