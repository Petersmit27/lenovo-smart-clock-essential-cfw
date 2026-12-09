# Lenovo Smart Clock Essential custom firmware

Custom firmware that runs the Lenovo Smart Clock Essential without Google services, and a guide to tinkering with its hardware. Built for model CD-4N341Y (codename `luna`).

<img src="docs/media/web-ui-demo.avif" width="840" alt="Logging in to the web UI and changing settings, next to the clock">

Web UI login, settings and alarms with the clock updating live. [MP4 at full quality](docs/media/web-ui-demo.mp4)

I wanted to connect my Smart Clock Essential to Home Assistant without Google Assistant listening in, and to have full control over its hardware: the LED clock display, status LEDs, night light, buttons, sensors, speaker and microphones. Others have got root on it before (see credits), but I couldn't find anyone who had built custom firmware for it, so this repo documents how far I got.

As you may notice from the repo, this work is heavily clanker-assisted. My aim is still to make this a useful resource for humans, with deep research while keeping it accessible. Everything in the docs was checked against a real device, unless it's marked as inferred or (?).

This repo is not a firmware image to flash. The stock system stays on the clock. `clockd`, a small daemon installed over adb, stops Google's software and replaces the clock face and alarm clock; it starts at boot in place of Lenovo's updater. Uninstalling it and rebooting brings the stock firmware back. It is a work in progress, with Home Assistant integration planned.

## Features

The clock as it was: the clock face with weekday and weather, alarms with tap to snooze, the buttons, the night light, auto-brightness, time sync. No Google account or app. On top of that:

- A web UI on the clock (port 80) with its status, settings, alarms, Wi-Fi and updates. You log in with a 4-digit code that the clock shows on its display
- A setup hotspot with a sign-in page, so a phone can give the clock its Wi-Fi network
- adb and SSH, which root access leaves pen to the whole network, are closed unless you switch developer access on in the web UI. adb over USB stays open.
- Names are looked up through your router's DNS server, with [Quad9](https://quad9.net/) as the fallback, in place of Google's
- Documentation of the hardware and the stock firmware, so you can drive all of it yourself from a root shell

Does not feature Google Assistant and casting by design. Home Assistant, Bluetooth audio, and voice assistant are planned, see [Plans](#plans).

<img src="docs/media/web-ui-status.png" width="720" alt="The status page of the web UI">

## Quick start

If you have one of these clocks lying around, you need only a Linux computer and a USB cable; [Getting root](#getting-root) lists exactly what and how.

1. [Get root](#getting-root) over USB. No soldering, no Google account, and it can be undone.
2. [Back up the flash](#back-up-the-flash) before changing anything.
3. Install [clockd](#clock-daemon): `go run ./cmd/cfw install`. A clock without a Wi-Fi network (for example after a factory reset) then starts its setup hotspot, on which a phone enters the code from the display and then the network.
4. Open the web UI at the clock's address (your router's client list shows it, or `adb shell ip addr show wlan0`; see [docs/daemon.md](docs/daemon.md#web-ui)), enter the code from the display, and set your location for the weather and your alarms.
5. To tinker further, read [docs/hardware.md](docs/hardware.md): the display, LEDs, buttons, sensors, speaker and microphones from a root shell. Stop `clockd` first with `adb shell stop ota_service`, because it drives the display, the speaker and the buttons itself.

## Documentation

If you only want the clock without Google, [docs/daemon.md](docs/daemon.md) is the manual. If you want to tinker, start with [docs/hardware.md](docs/hardware.md) and [docs/access.md](docs/access.md).

- [docs/daemon.md](docs/daemon.md): the manual for `clockd`
- [docs/daemon-internals.md](docs/daemon-internals.md): how `clockd` works and how it was verified
- [docs/access.md](docs/access.md): getting root
- [docs/hardware.md](docs/hardware.md): the hardware and how to drive it from a root shell
- [docs/stock-firmware.md](docs/stock-firmware.md): the stock firmware and its components
- [docs/kernel.md](docs/kernel.md): the stock kernel

## Firmware version

Everything here was tested on firmware version `1.56.310669`. The clock runs Google's Cast platform, the same software as a Chromecast or Nest speaker; this is the version the Google Home app shows; Lenovo's build number is `1.56.3.0.3`, kernel built 2022-06-29. 

The clock had not received a newer update by 2026, and no newer version could be found online. This is assumed to be the last release. Firmware updates are delivered over the air by Google; Lenovo offers no firmware downloads. A clock with different firmware may behave differently, especially in how root access works.

Lenovo publishes the GPL source code for an older build, `1.46.0.0.2`: [Open Source Code - Lenovo Smart Clock Essential](https://smartsupport.lenovo.com/us/en/products/smart/smart-home/lenovo-smart-clock-essential/downloads/ds546028) (`lenovo_cd-4n341y_cd-4n341y.1.46.0.0.2_luna_opensource.tar.gz`, 511 MB, SHA-256 `ec3a2e61261180b06748db6d273479722103b397a97674e41a690a6a7d86629f`).

## Getting root

You need a USB-A to USB-C cable (or USB A-to-A), a Linux computer with [Go](https://go.dev/) and [adb](https://developer.android.com/tools/adb), and nothing else. No Google account or app is involved. This voids any remaining warranty.

All commands on the computer go through one tool, `cmd/cfw`, run from the repository with `go run ./cmd/cfw <command>`. It calls `adb` for everything except `unlock`, `lock` and `status`, which talk to the clock in USB burn mode.

1. Allow normal users to access the clock while it is in USB burn mode:
   ```
   echo 'SUBSYSTEM=="usb", ATTR{idVendor}=="1b8e", ATTR{idProduct}=="c003", MODE="0666"' | sudo tee /etc/udev/rules.d/70-amlogic-burn.rules
   sudo udevadm control --reload
   ```
2. Connect the USB-A port on the back of the clock to your computer.
3. Run `go run ./cmd/cfw unlock`, then unplug and replug the clock's power. The tool catches the clock while it boots, changes one U-Boot setting and reboots it.
4. When the clock has booted, `adb shell` gives a root shell.

`go run ./cmd/cfw lock` reverts it, and `go run ./cmd/cfw status` only reads the setting. See [docs/access.md](docs/access.md) for what this changes. The tool is tested on Linux. It also builds for macOS and Windows, but neither is tested yet; see [USB backends](docs/access.md#usb-backends) for what to install there.

### Back up the flash

Run this before changing anything:

```
go run ./cmd/cfw backup dumps/flash-stock
```

Root on a stock clock opens adb and a passwordless root shell over SSH to everyone on your network; `clockd` closes both unless you switch developer access on. Only root a clock on a network you trust.

Without `clockd`, Wi-Fi can be set up over USB with `go run ./cmd/cfw wifi "<network name>" "<password>" <country code>`; see [docs/stock-firmware.md](docs/stock-firmware.md#wi-fi).

## Clock daemon

`clockd` is what [Features](#features) describes. Install it with root over adb:

```
go run ./cmd/cfw install
```

It builds the daemon and puts it on the clock as `/data/cfw/clockd`, with a fallback copy on `/system`, a start script in place of `/bin/ota` (Lenovo's updater, which then no longer runs) and the hotspot's `dnsmasq.conf`, and starts it. When a new binary keeps exiting with an error, the start script falls back to the previous binary or to the copy on `/system`. `go run ./cmd/cfw uninstall` plus a reboot brings the stock software back, with the Wi-Fi network kept.

Holding the alarm and minus buttons for 12 seconds resets `clockd`: it clears the Wi-Fi network and the settings and starts the setup hotspot, see [docs/daemon.md](docs/daemon.md#reset-and-setup-hotspot). On the stock firmware the same buttons do a factory reset, which wipes `/data` but keeps root access, see [docs/stock-firmware.md](docs/stock-firmware.md#factory-reset).

See [docs/daemon.md](docs/daemon.md) to use it.

## Building

The daemon is built and installed by `go run ./cmd/cfw install`, see [docs/daemon.md](docs/daemon.md#installing); during development `go run ./cmd/cfw push` builds, replaces and restarts it, see [docs/daemon.md](docs/daemon.md#building-and-running). Both cross-compile for the clock's 32-bit ARM userspace.

The small tools (`cmd/rawwrite`, `cmd/hciscan`) are built the same way and pushed to `/data/cfw/bin`:

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o build/rawwrite ./cmd/rawwrite
adb shell mkdir -p /data/cfw/bin
adb push build/rawwrite /data/cfw/bin/
```

## Plans

What follows is what the research makes possible beyond `clockd`. Which parts get built is still open.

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

The clock would also take the weather and weather warnings from Home Assistant when it sends them, in place of Open-Meteo and MeteoAlarm. Alarms could be set from Home Assistant as well.

### Further research

- Bluetooth: LE connections, GATT and A2DP, for a Bluetooth proxy for Home Assistant on top of the LE scanning that already works. See [docs/bluetooth.md](docs/bluetooth.md).
- Kernel modules for the stock kernel, built from Lenovo's GPL source, in case a driver is ever needed. See [docs/kernel.md](docs/kernel.md).

## Credits

- [pullasuti/luna-unlock](https://github.com/pullasuti/luna-unlock): the `factory_mode` unlock over USB burn mode, which the unlock in `cmd/cfw` is based on
- [superna9999/pyamlboot](https://github.com/superna9999/pyamlboot): documentation of the Amlogic USB burn protocol
- [haxx.in: Dumping the Amlogic A113X bootrom](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/) and [boredpentester: Retreading the A113X TrustZone exploit](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/): earlier research on this clock
- [EDN teardown](https://www.edn.com/teardown-dissecting-lenovos-smart-clock-essential-a-non-google-google-assistant/): component identification

## License

Everything in this repository, code and documentation, is licensed under the GNU General Public License, version 3 or (at your option) any later version. See [LICENSE](LICENSE).

