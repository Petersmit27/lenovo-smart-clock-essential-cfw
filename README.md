# Lenovo Smart Clock Essential custom firmware

Custom firmware for the Lenovo Smart Clock Essential (model CD-4N341Y, codename `luna`).

I wanted to connect my Smart Clock Essential to Home Assistant without Google Assistant listening in, and to have full control over its hardware: the LED clock display, status LEDs, night light, buttons, sensors, speaker and microphones. Others have got root on it before (see credits), but I couldn't find anyone who had built custom firmware for it, so this repo documents how far I got.

As you may notice from the repo, this work is almost all done by a clanker, with me as a meat proxy to verify the leds/sensors. My aim is still to make this a useful resource for humans, and to be as thorough as possible. Everything in the docs was checked against a real device, unless it's marked as inferred or (?).

This is a work in progress. `clockd`, a small daemon, replaces the stock clock face and alarm clock when started by hand over adb. It does not start at boot, so a reboot brings back the stock firmware.

## Quick start

If you have one of these clocks lying around:

1. [Get root](#getting-root) over USB. No soldering, no Google account, and it can be undone.
2. [Back up the flash](#getting-root) before changing anything.
3. [Set up Wi-Fi](#wi-fi-without-the-google-home-app) over USB, if the clock has none (for example after a factory reset).
4. Read [docs/hardware.md](docs/hardware.md) to drive the display, LEDs, buttons, sensors, speaker and microphones from a root shell.
5. Run [clockd](#clock-daemon) for a clock face and alarm clock without Google.

## Documentation

- [docs/access.md](docs/access.md): USB burn mode, U-Boot, getting root, adb quirks
- [docs/stock-firmware.md](docs/stock-firmware.md): network services, partitions, stock services, watchdog, Wi-Fi, time, factory reset, updates, boot hooks, flash backup
- [docs/hardware.md](docs/hardware.md): components, Linux interfaces, display bit map, status LEDs, buttons, sensors, night light
- [docs/kernel.md](docs/kernel.md): stock kernel, secure boot, options for running kernel code
- [docs/bluetooth.md](docs/bluetooth.md): Bluetooth controller, the stock stack, and LE scanning through the kernel's HCI user channel
- [docs/daemon.md](docs/daemon.md): `clockd`, the replacement clock face and alarm clock: settings, web UI, display, time sync, brightness, weather and weather warnings, alarms, buttons, audio, night light, stock services

## Getting root

You need a USB-A to USB-C cable (or USB A-to-A), a Linux computer with [Go](https://go.dev/) and [adb](https://developer.android.com/tools/adb), and nothing else. No Google account or app is involved. This voids any remaining warranty.

1. Build the unlock tool:
   ```
   go build -o build/unlock ./cmd/unlock
   ```
2. Allow normal users to access the clock while it is in USB burn mode:
   ```
   echo 'SUBSYSTEM=="usb", ATTR{idVendor}=="1b8e", ATTR{idProduct}=="c003", MODE="0666"' | sudo tee /etc/udev/rules.d/70-amlogic-burn.rules
   sudo udevadm control --reload
   ```
3. Connect the USB-A port on the back of the clock to your computer.
4. Run `build/unlock unlock`, then unplug and replug the clock's power. The tool catches the clock while it boots, changes one U-Boot setting and reboots it.
5. When the clock has booted, `adb shell` gives a root shell.

`build/unlock lock` reverts it, and `build/unlock status` only reads the setting. See [docs/access.md](docs/access.md) for what this changes. The tool only runs on Linux, because it talks to the kernel's USB device files directly.

Make a backup before changing anything:

```
scripts/backup_flash.sh dumps/flash-stock
```

## Wi-Fi without the Google Home app

With root, Wi-Fi can be set up over USB:

```
scripts/setup_wifi.sh "<network name>" "<password>" [country code]
```

This writes `/data/wifi/wpa_supplicant.conf` on the clock and tells `wpa_supplicant` to reload it. The previous file is kept as `wpa_supplicant.conf.bak`. It was tested on a factory-reset clock that had never been set up with the Google Home app; the setting survives a reboot. See [docs/stock-firmware.md](docs/stock-firmware.md#wi-fi).

A factory reset (hold the alarm and minus buttons for 12 seconds) wipes `/data`, including the Wi-Fi settings, but keeps root access. See [docs/stock-firmware.md](docs/stock-firmware.md#factory-reset).

Without Google's setup, the stock clock face only shows `--:--` and no weather: it waits for Cast to report that the clock is set up, and the weather comes from the Google Assistant. See [docs/stock-firmware.md](docs/stock-firmware.md#clock-face-and-weather).

## Firmware version

Everything here was tested on Cast firmware `1.56.310669` (beta channel, Lenovo build `1.56.3.0.3`, kernel built 2022-06-29). The clock had not received a newer update by 2026, and no newer version could be found online. This is assumed to be the last release. Firmware updates are delivered over the air by Google; Lenovo offers no firmware downloads. A clock with different firmware may behave differently, especially in how root access works.

Lenovo publishes the GPL source code for an older build, `1.46.0.0.2`: [Open Source Code - Lenovo Smart Clock Essential](https://smartsupport.lenovo.com/us/en/products/smart/smart-home/lenovo-smart-clock-essential/downloads/ds546028) (`lenovo_cd-4n341y_cd-4n341y.1.46.0.0.2_luna_opensource.tar.gz`, 511 MB, SHA-256 `ec3a2e61261180b06748db6d273479722103b397a97674e41a690a6a7d86629f`).

## Building

Go code is cross-compiled for the clock's 32-bit ARM userspace and pushed to `/data/cfw` (`/tmp` is mounted `noexec`). The small tools go to `/data/cfw/bin`:

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o build/rawwrite ./cmd/rawwrite
adb shell mkdir -p /data/cfw/bin
adb push build/rawwrite /data/cfw/bin/
```

The daemon goes to `/data/cfw/clockd`: `scripts/clockd_push.sh` builds it, installs it and restarts it, see [docs/daemon.md](docs/daemon.md#building-and-running).

## Clock daemon

`clockd` replaces the stock clock face and alarm clock. Started by hand over adb, it:

- stops Cast, Google Assistant and the Lenovo services around them, and keeps Wi-Fi, the watchdog, adb and SSH;
- shows the time in 12- or 24-hour format, the weekday, the alarm icon and the mic muted icon, and `--:--` while the time is not known;
- syncs the time with its own SNTP client, from the time server set in its settings, the one announced by DHCP, or `pool.ntp.org`, in the time zone set in its settings or the one of the weather location;
- shows the outside temperature in °C or °F and a weather icon for a place set in its settings, from [Open-Meteo](https://open-meteo.com/), and lights the warning icon while [MeteoAlarm](https://meteoalarm.org/) has a yellow, orange or red weather warning for that place;
- dims the display along a fixed curve from the light sensor, with an offset and an optional light level below which the display turns off;
- rings alarms (once, weekdays, weekend, daily or chosen days) with a generated chime through the speaker, rising in volume over 30 s; tapping the clock snoozes, the alarm button dismisses;
- lets the buttons switch and set the button alarm, change the volume and switch the night light, and can fade the night light in before an alarm as a wake-up light;
- serves a web UI on port 80 with the time sync state, Wi-Fi signal, weather, weather warnings and live sensor values, a settings page and an alarms page, and offers to set the clock from the browser's time while it has no valid time;
- keeps its settings and alarms in `/data/cfw/settings.json`, edited in the web UI or with `adb pull` and `adb push`, and picks up changes without a restart.

The web UI is at `http://<address>/`, with the address the clock got from DHCP; the clock does not announce a host name yet. It has no authentication.

It does not start at boot. See [docs/daemon.md](docs/daemon.md).

### Time server

The stock `sntpd` syncs with `time.google.com`, hard-coded. `clockd` stops it and uses the `time_server` setting, or the NTP server announced by DHCP, if any, otherwise `pool.ntp.org` (the [NTP Pool Project](https://www.ntppool.org/), run by volunteers). A local server (a router or Home Assistant) is the most private choice. The clock's `dhcpcd` does not ask for an NTP server, so `clockd` only finds one when the DHCP server sends it unasked; otherwise set `time_server`.

## Plans

What follows is what the research makes possible beyond `clockd`. Which parts get built is still open.

### Replacing the stock software

`clockd` is to grow into the single daemon that replaces Cast and the Lenovo services around it:

- Start it from a root hook on `/system`, most likely in place of `/bin/ota`, so that init keeps it running and Lenovo's updater is gone at the same time. Without Cast, Google's updater does not run either. See [docs/stock-firmware.md](docs/stock-firmware.md#boot-hooks).
- Make it easy to undo: keep the original files next to the replacements.

### Clock

- Take the weather and weather warnings from Home Assistant when it sends them, in place of Open-Meteo and MeteoAlarm.
- Alarms set from Home Assistant.

### Home Assistant

Most likely through MQTT with Home Assistant's discovery, so that the clock appears as a device without a custom integration. What it could offer:

| Hardware | In Home Assistant |
|----------|-------------------|
| Buttons and mute switch | events and a switch state, to trigger automations |
| Light sensor | illuminance sensor |
| Proximity sensor | "hand over the clock" event |
| Accelerometer | tap and movement events |
| Status LEDs | four RGB lights, for notifications |
| Night light | dimmable light |
| Display | the clock face, plus short messages, numbers or icons sent from automations |
| Speaker | media player for notifications, text-to-speech and alarms |
| Microphones | a voice assistant satellite for Home Assistant's Assist, with the mute switch cutting the microphones |

### DNS

The stock `/etc/resolv.conf` falls back to Google's `8.8.8.8`; the plan is to use only the DNS server announced by DHCP, with [Quad9](https://quad9.net/) (`9.9.9.9`, a non-profit that does not log IP addresses) as the fallback.

### Further research

- Bluetooth: LE scanning works through the kernel's HCI user channel, without the stock stack, which is the basis for a Bluetooth proxy for Home Assistant. Connections, GATT and A2DP are not tested yet. See [docs/bluetooth.md](docs/bluetooth.md).
- Kernel modules for the stock kernel, built from Lenovo's GPL source, in case a driver is ever needed. See [docs/kernel.md](docs/kernel.md).

## Repository layout

| Path | Content |
|------|---------|
| `docs/` | research notes and hardware documentation |
| `scripts/backup_flash.sh` | dump and verify every flash partition over adb |
| `scripts/display_walk.py` | light one display bit at a time with a label, used to map the display |
| `scripts/led_walk.py` | light one status LED channel at a time with a label |
| `scripts/setup_wifi.sh` | set up Wi-Fi over adb |
| `scripts/clockd_push.sh` | build `clockd`, install it in `/data/cfw` and restart it |
| `cmd/clockd` | the clock daemon and its web UI, see [docs/daemon.md](docs/daemon.md) |
| `internal/` | packages used by `clockd`: display, buttons, light sensor and brightness, time sync, settings, audio, tap detection, weather |
| `cmd/unlock` | read and change `factory_mode` (root access) through USB burn mode, and read RAM while the clock is parked there |
| `cmd/rawwrite` | write bytes in a single `write()` call, needed for the status LEDs |
| `cmd/hciscan` | LE scan through the HCI user channel, prints raw advertising reports |
| `dumps/` | local dumps, photos and firmware (gitignored, never published) |
| `tools/` | local clones of third-party tools (gitignored) |
| `build/` | cross-compiled binaries (gitignored) |

## Credits

- [pullasuti/luna-unlock](https://github.com/pullasuti/luna-unlock): the `factory_mode` unlock over USB burn mode, which `cmd/unlock` is based on
- [superna9999/pyamlboot](https://github.com/superna9999/pyamlboot): documentation of the Amlogic USB burn protocol
- [haxx.in: Dumping the Amlogic A113X bootrom](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/) and [boredpentester: Retreading the A113X TrustZone exploit](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/): earlier research on this clock
- [EDN teardown](https://www.edn.com/teardown-dissecting-lenovos-smart-clock-essential-a-non-google-google-assistant/): component identification

## License

Everything in this repository, code and documentation, is licensed under the GNU General Public License, version 3 or (at your option) any later version. See [LICENSE](LICENSE).
