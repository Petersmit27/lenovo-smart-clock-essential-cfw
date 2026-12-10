# clockd internals

How each part of `clockd` works and how it was verified on the clock. How to install and use it is in [daemon.md](daemon.md).

## Design

The main loop in `cmd/clockd` wakes every half second. Each time it looks for due alarms and writes the display when anything on it changed; every second it also reads the light sensor, checks the settings file for changes and writes both display chips. Button events and taps are handled as they arrive.

The main loop in `cmd/clockd/main.go` is the single owner of the settings and the clock's state. The web handlers run in other goroutines. They read a snapshot of the status that the loop publishes after every wake-up, so at least twice a second (an atomic pointer). They send changes to the loop on a channel; the loop applies and saves them and replies. The time sync, the weather poller, the button reader, the accelerometer reader and the setup hotspot are goroutines that report to the loop through channels; the loop sends sounds to the audio player through its channel. The Wi-Fi and Update pages change files that the loop does not own (the Wi-Fi configuration and the binary) directly from the handler. The [login](#login) state (the code on the display, the sessions, the lock) is one struct under a mutex. The loop asks it for the code at every wake-up and tells it about the play button, and the handlers call it from their goroutines. The [Home Assistant](home-assistant-internals.md#pairing) pairing is another struct under a mutex, used the same way; its server runs each session in goroutines of its own.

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

`cfw install` copies the original `ota` with `cp -p` to `ota.orig.new`, checks the MD5 of the copy and only then renames it to `ota.orig`, so a copy cut short by Ctrl-C or a lost connection is never kept as the original. It does so only when `ota.orig` does not exist and `ota` is not already the start script (it contains the word `clockd`). `cfw uninstall` copies `ota.orig` back and checks the MD5 before it removes anything. It removes `ota.orig` last, after `sync`, so an uninstall that is cut short can be run again; it also removes what an install cut short can leave on `/system` (`clockd.new`, the `.orig.new` copies). The commands of `install` and both forms of `uninstall` are fixed by tests that compare every `adb` call with a recorded list. Checked on the clock with the bash scripts that came before `cfw` and ran the same commands (see [Host tool](#host-tool)): after uninstalling, `/system/bin/ota` had the MD5 of the original, `72c591c9dba30d351394adb6e8aca76a`, and after a reboot `ota`, Cast, `update_engine` and the Lenovo services ran; installing again and rebooting brought `clockd` back.

Both commands treat `/system/etc/dnsmasq.conf` the same way, with `dnsmasq.conf.orig` as the copy; the installed file is recognised by an `address=` line (see [Setup hotspot](#setup-hotspot)). `cfw uninstall` checks both copies before it changes anything. It leaves a stock `dnsmasq.conf` alone when there is no `.orig` (a clock installed before the sign-in page). Checked on the clock: after uninstalling, `dnsmasq.conf` had the MD5 of the stock file, `4fbf78160e8866d8271ad76befb779ca`, with its owner and date, and `.orig` was gone; installing again put the new file and `.orig` back. The new file is owned by root, which `dnsmasq` does not mind.

`/system` free space, from `df`: 26380 kB before installing, 15004 kB right after copying the 10.6 MB binary and 19704 kB after the next reboot (UBIFS compresses, and `df` overestimates the use of a file until it is committed); 26364 kB after uninstalling and rebooting.

## Host tool

`cmd/cfw` is the tool on the computer. The burn-mode commands (`unlock`, `lock`, `status`, `dump`) talk to the clock over USB, see [access.md](access.md#usb-backends). Every other command runs shell commands on the clock through `adb`: each goes to `adb shell` as one argument, with stdin closed and `\r` stripped from the output. The rest happens in Go on the computer: MD5 sums, file sizes, the build date, the temporary file for `wifi`, and reading the free space from `df`. So the computer needs `adb`, and Go only to run `cfw` from the source, but no shell and no GNU tools.

- The clock's `adbd` does not pass the exit status of a remote command back (`adb shell false` returns 0). So `push` and `install` check at the end that `clockd` runs and exit with status 1 when it does not, and `wakeword` looks for the line `installed` in the output.
- The arguments after `push` are quoted for the clock's shell.
- Comparing two MD5 sums on the clock fails when both are empty, that is when the files are missing.
- `adb push` is silenced by discarding its output, because adb 34 does not know `-q`.
- `wifi` checks the network name, password and country with the rules of the Wi-Fi page, from `internal/wifi` (see [Wi-Fi configuration](#wi-fi-configuration)). The password is counted in bytes, as the clock's `wpa_supplicant` does: it refused a 32-character, 64-byte password with `Invalid passphrase length 64` (tried with a scratch file on the clock on 2026-12-09).
- `install` and `uninstall` run `sync` on the clock before they move the new files into place, and again after. A file edited on the clock without `sync` was once left with 0 bytes by a power cut a few seconds later, so the same could happen to the start script (?). These `sync` steps have not been run on the clock yet.
- Ctrl-C ends the adb call or the download that is running, and `cfw` then stops before the next one. `install`, `uninstall` and `backup` first remove their temporary files on the clock (the `.new` files, and the 160 MB staged copy in `/dev/shm`), and `wifi` its temporary file on the computer. A second Ctrl-C quits at once. Tested with a fake `adb` on the `PATH`.
- `uninstall -all` removes `/data/cfw` as a whole in place of the binaries alone. Plain `uninstall` also removes an unfinished upload (`clockd.upload`, `clockd.upload.part`).

Releases:

- A `cfw` built with `-X main.releaseURL=<address>` takes `clockd`, `clockd_start.sh`, `dnsmasq.conf` and the wake word archive from that release, or from a folder given with `-release`. It first fetches `SHA256SUMS` from the same folder and refuses a file whose SHA-256 differs or that has no line there. A download is limited to 64 MB. An answer of 404, 401 or 403 is reported with the hint to download the files in a browser and give the folder. A `cfw` without the address builds `clockd` in the repository.
- `install` fetches and checks every file, the wake word archive included, before it changes anything on the clock, and installs the archive after `clockd` runs. The archive is checked on the computer first: only `wakeword` and `wakeword-models/`, regular files and directories, no `..`, at least one manifest, and a helper that is a static 32-bit ARM ELF binary. These are the rules of the Update page, except that the page also reads each manifest.
- `wakeword` pushes the archive, compares its MD5 sum, unpacks it next to the installed files, checks that `wakeword` and `wakeword-models` arrived, swaps them, removes the archive and the unpacked directory and runs `sync`. After an error or Ctrl-C it removes the archive and `wakeword.new`.

Until 2026-12-09 the same work was done by bash scripts (`backup_flash.sh`, `setup_wifi.sh`, `install_clockd.sh`, `uninstall_clockd.sh`, `clockd_push.sh`, later `wakeword_push.sh`) and a separate unlock tool, `cmd/unlock`. `cfw` runs the scripts' commands on the clock, and the USB code moved over unchanged, so some records in this file were measured with the scripts and say so. Where the scripts differed: they exited with status 0 when `clockd` did not run, put the `push` arguments into the command unquoted, took two empty MD5 sums as equal, counted the Wi-Fi password in characters (so they could write a network that does not work (?)), did not run `sync`, and did not remove the staged copy after Ctrl-C.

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
| `backup` | `mtd0` to `mtd4` (bootloader, tpl, misc, boot_a, boot_b): the on-device and local MD5 matched, and matched the stock backup made with `backup_flash.sh`; `mtd0` stopped at 1044480 bytes and was reported as a size mismatch, as with the script. The run was stopped during `mtd5`, because the pull over that network link ran at well under 1 MB/s; `mtd5` to `mtd8` were not read. The stopped run left the staged copy `/dev/shm/mtd.bin` on the clock, in RAM; the build after it removes the copy after Ctrl-C or an error, tested with a fake `adb` only |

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

A file that starts with gzip's magic bytes is taken as the [wake word](home-assistant-internals.md#wake-word) archive instead. It is unpacked into `/data/cfw/bin/wakeword.upload.part/`, at most 8 MB and 64 entries, and checked there. Only a regular file `wakeword`, which must pass the ELF check above, and the directory `wakeword-models/` with files and directories in it are allowed. Any other entry, a link, a device, a name with `..`, an entry twice, or a `wakeword-models/` without a valid manifest refuses the whole archive with `not a wake word archive: ...`, and the partial directory is removed. A good archive is then renamed to `wakeword.upload/`, which replaces an earlier upload of either kind. Install renames `wakeword-models` to `wakeword-models.prev`, the unpacked directory and helper into place, removes the old one and calls `sync`; when the helper cannot be renamed, the old models go back. `clockd` does not exit, because it reads the models again when the helper or the directory changes (checked every second). Cancel and a start of `clockd` remove the unpacked directory.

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
- removes the [Home Assistant](home-assistant-internals.md#pairing) key and closes port 6053;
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

The services are a list that `clockd` can change while it runs (`Responder.Set`); it adds `_esphomelib._tcp` while it waits to pair with [Home Assistant](home-assistant-internals.md#pairing) and while it is paired. Every service gets the same four kinds of record, with the device name as the instance name.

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

## Settings file

`clockd` checks the file's modification time and size every second and reloads it when either changes. It writes the file atomically: a temporary file in the same directory, `fsync`, rename. When it writes the file, it writes every key, so a file that lacked some keys has all of them afterwards. Changes from Home Assistant are written at once, and at most once per 5 s, see [Controls](home-assistant-internals.md#controls).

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

`internal/audio` plays one sound at a time: a mono clip with a gain, optionally looped and with a rising level at the start. A new sound replaces the one that is playing. On a write error to the device it closes the device, switches the amplifier off and drops the sound. Next to the sound it plays one stream, the [media](home-assistant-internals.md#media).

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

## Microphones

`internal/audio` reads the microphones for the [voice assistant](home-assistant-internals.md#voice-assistant). `audio.OpenMic` opens `/dev/snd/pcmC0D3c` (`hw:AMLAUGESOUND,3`) for 16 kHz mono `S16_LE`, periods of 256 frames (16 ms) and a buffer of 8 periods. Then it sets `PDM HCIC shift gain from coeff` to `shift with -0x4` (+24 dB, see [hardware.md](hardware.md#microphones)) and prepares the stream again, because the driver applies the setting only when a stream is prepared (`aml_pdm_dai_prepare` in Lenovo's kernel source). In this order, an open that fails because another program holds the microphones leaves that program's gain alone. `Read` blocks for the next samples; after an overrun it prepares the stream again and goes on. `Close` closes the device and sets the gain back to `keep with coeff`, the stock setting. Only one program can hold the device, and the level needs about 2.5 s to settle after opening, so the voice assistant keeps it open while Home Assistant is connected. `audio.Level` gives the RMS level of a block of samples in dBFS, without the DC offset.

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

The patterns are for the [voice assistant](home-assistant-internals.md#voice-assistant). All are in one soft blue (green 35 %, red 10 %, blue 100 % of a base brightness of 40 %, so blue is at 102 of 255), with brightness squared so that fades look even (?):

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
| 600 s with `-debug`, the [wake word](home-assistant-internals.md#wake-word) helper running with both wake words, nothing playing; then 300 s without wake words | `clockd` 33.4 s, the helper 70.5 s; then `clockd` 13.2 s | `clockd` 5.6 %, the helper 11.7 %; then `clockd` 4.4 % | `clockd` 15.8 to 16.2 MB, the helper 0.7 MB |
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
