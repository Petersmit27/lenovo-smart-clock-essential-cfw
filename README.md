# Lenovo Smart Clock Essential custom firmware

Custom firmware that runs the Lenovo Smart Clock Essential without Google services, and a guide to tinkering with its hardware. Built for model CD-4N341Y (codename `luna`).

<img src="docs/media/web-ui-demo.avif" width="840" alt="Logging in to the web UI and changing settings, next to the clock">

Web UI login, settings and alarms with the clock updating live. [MP4 at full quality](docs/media/web-ui-demo.mp4)

I wanted to connect my Smart Clock Essential to Home Assistant without Google Assistant listening in, and to have full control over its hardware: the LED clock display, status LEDs, night light, buttons, sensors, speaker and microphones. Others have got root on it before (see credits), but I couldn't find anyone who had built custom firmware for it, so this repo documents how far I got.

As you may notice from the repo, this work is heavily clanker-assisted. My aim is still to make this a useful resource for humans, with deep research while keeping it accessible. Everything in the docs was checked against a real device, unless it's marked as inferred or (?).

This repo is not a firmware image to flash. The stock system stays on the clock. `clockd`, a small daemon installed over adb, stops Google's software and replaces the clock face and alarm clock; it starts at boot in place of Lenovo's updater. Uninstalling it and rebooting brings the stock firmware back. It is a work in progress.

## Features

The clock as it was: the clock face with weekday and weather, alarms with tap to snooze, the buttons, the night light, auto-brightness, time sync. No Google account or app. On top of that:

- A web UI on the clock (port 80) with its status, settings, alarms, Wi-Fi and updates. You log in with a 4-digit code that the clock shows on its display
- A setup hotspot with a sign-in page, so a phone can give the clock its Wi-Fi network
- adb and SSH, which root access leaves open to the whole network, are closed unless you switch developer access on in the web UI. adb over USB stays open.
- Names are looked up through your router's DNS server, with [Quad9](https://quad9.net/) as the fallback, in place of Google's
- Home Assistant through its ESPHome integration: sensors, buttons, alarms, the night light, a media player, and a voice assistant with a wake word, see [docs/home-assistant.md](docs/home-assistant.md)
- Documentation of the hardware and the stock firmware, so you can drive all of it yourself from a root shell

Does not feature Google Assistant and casting by design. Bluetooth audio is not built, see [Plans](#plans).

<img src="docs/media/web-ui-status.png" width="720" alt="The status page of the web UI">

## Quick start

If you have one of these clocks lying around, you need a computer, [adb](https://developer.android.com/tools/adb) and a USB cable; [Getting root](#getting-root) lists exactly what and how.

1. Download `cfw` for your computer from the project's release page, see [Getting root](#getting-root).
2. [Get root](#getting-root) over USB with `cfw unlock`. No soldering, no Google account, and it can be undone.
3. [Back up the flash](#back-up-the-flash) with `cfw backup` before changing anything.
4. Install [clockd](#clock-daemon) with `cfw install`. It downloads `clockd` and the wake word helper from the same release. A clock without a Wi-Fi network (for example after a factory reset) then starts its setup hotspot, on which a phone enters the code from the display and then the network.
5. Open the web UI at `http://luna.local/` or at the clock's address (your router's client list shows it, or `adb shell ip addr show wlan0`; see [docs/daemon.md](docs/daemon.md#web-ui)), enter the code from the display, and set your location for the weather and your alarms.
6. To use the clock with Home Assistant, pair it on the web UI's Home Assistant page, see [docs/home-assistant.md](docs/home-assistant.md).
7. To tinker further, read [docs/hardware.md](docs/hardware.md): the display, LEDs, buttons, sensors, speaker and microphones from a root shell. Stop `clockd` first with `adb shell stop ota_service`, because it drives the display, the speaker and the buttons itself.

## Documentation

If you only want the clock without Google, [docs/daemon.md](docs/daemon.md) is the manual, and [docs/home-assistant.md](docs/home-assistant.md) adds Home Assistant. If you want to tinker, start with [docs/hardware.md](docs/hardware.md) and [docs/access.md](docs/access.md).

- [docs/daemon.md](docs/daemon.md): the manual for `clockd`
- [docs/home-assistant.md](docs/home-assistant.md): the manual for Home Assistant, the media player and the voice assistant
- [docs/daemon-internals.md](docs/daemon-internals.md): how `clockd` works and how it was verified
- [docs/home-assistant-internals.md](docs/home-assistant-internals.md): how the Home Assistant parts work and how they were verified
- [docs/access.md](docs/access.md): getting root
- [docs/hardware.md](docs/hardware.md): the hardware and how to drive it from a root shell
- [docs/stock-firmware.md](docs/stock-firmware.md): the stock firmware and its components
- [docs/kernel.md](docs/kernel.md): the stock kernel

## Firmware version

Everything here was tested on firmware version `1.56.310669`. The clock runs Google's Cast platform, the same software as a Chromecast or Nest speaker; this is the version the Google Home app shows; Lenovo's build number is `1.56.3.0.3`, kernel built 2022-06-29. 

The clock had not received a newer update by 2026, and no newer version could be found online. This is assumed to be the last release. Firmware updates are delivered over the air by Google; Lenovo offers no firmware downloads. A clock with different firmware may behave differently, especially in how root access works.

Lenovo publishes the GPL source code for an older build, `1.46.0.0.2`: [Open Source Code - Lenovo Smart Clock Essential](https://smartsupport.lenovo.com/us/en/products/smart/smart-home/lenovo-smart-clock-essential/downloads/ds546028) (`lenovo_cd-4n341y_cd-4n341y.1.46.0.0.2_luna_opensource.tar.gz`, 511 MB, SHA-256 `ec3a2e61261180b06748db6d273479722103b397a97674e41a690a6a7d86629f`).

## Getting root

You need a USB-A to USB-C cable (or USB A-to-A), a computer with [adb](https://developer.android.com/tools/adb), and nothing else. No Google account or app is involved. This voids any remaining warranty.

Everything on the computer is done with one tool, `cfw`. Download it from the project's release page:

| System | File |
|--------|------|
| Linux | `cfw-linux-amd64`, `cfw-linux-arm64` |
| macOS | `cfw-darwin-arm64` (Apple Silicon), `cfw-darwin-amd64` (Intel) |
| Windows | `cfw-windows-amd64.exe`, `cfw-windows-arm64.exe` |

To check the download, put `SHA256SUMS` from the same release next to it and run `sha256sum -c SHA256SUMS --ignore-missing`. Then rename it to `cfw` (`cfw.exe` on Windows), and on Linux and macOS make it executable with `chmod +x cfw`. The examples here write `cfw`; on Linux and macOS that is `./cfw` when it is in the current folder. With [Go](https://go.dev/) installed, `go run ./cmd/cfw <command>` in the repository runs the same tool from the source.

1. Allow `cfw` to reach the clock while it is in USB burn mode. On Linux, as a normal user:
   ```
   echo 'SUBSYSTEM=="usb", ATTR{idVendor}=="1b8e", ATTR{idProduct}=="c003", MODE="0666"' | sudo tee /etc/udev/rules.d/70-amlogic-burn.rules
   sudo udevadm control --reload
   ```
   On macOS, install libusb (`brew install libusb`). On Windows, bind the WinUSB driver once with Zadig. Both are described under [USB backends](docs/access.md#usb-backends).
2. Connect the USB-A port on the back of the clock to your computer.
3. Run `cfw unlock`, then unplug and replug the clock's power. The tool catches the clock while it boots, changes one U-Boot setting and reboots it.
4. When the clock has booted, `adb shell` gives a root shell.

`cfw lock` reverts it, and `cfw status` only reads the setting. See [docs/access.md](docs/access.md) for what this changes. Unlocking is tested on Linux only; the macOS and Windows builds have not been tried yet.

### Back up the flash

Run this before changing anything:

```
cfw backup flash-stock
```

Root on a stock clock opens adb and a passwordless root shell over SSH to everyone on your network; `clockd` closes both unless you switch developer access on. Only root a clock on a network you trust.

Without `clockd`, Wi-Fi can be set up over USB with `cfw wifi "<network name>" "<password>" <country code>`; see [docs/stock-firmware.md](docs/stock-firmware.md#wi-fi).

## Clock daemon

`clockd` is what [Features](#features) describes. Install it with root over adb:

```
cfw install
```

It downloads the daemon from the release that `cfw` came from and checks it against the release's `SHA256SUMS`. It puts it on the clock as `/data/cfw/clockd`, with a fallback copy on `/system`, a start script in place of `/bin/ota` (Lenovo's updater, which then no longer runs) and the hotspot's `dnsmasq.conf`, and starts it. It also installs the wake word helper for the voice assistant.

When a new binary keeps exiting with an error, the start script falls back to the previous binary or to the copy on `/system`. Later versions can be installed with the `cfw` of a newer release or on the Update page of the web UI, see [Updates](docs/daemon.md#updates).

`cfw uninstall` plus a reboot brings the stock software back, with the Wi-Fi network kept; `cfw uninstall -all` also removes the settings. Only root access stays. See [Uninstalling](docs/daemon.md#uninstalling).

Holding the alarm and minus buttons for 12 seconds resets `clockd`: it clears the Wi-Fi network and the settings and starts the setup hotspot, see [docs/daemon.md](docs/daemon.md#reset-and-setup-hotspot). On the stock firmware the same buttons do a factory reset, which wipes `/data` but keeps root access, see [docs/stock-firmware.md](docs/stock-firmware.md#factory-reset).

See [docs/daemon.md](docs/daemon.md) to use it.

## Building

From the repository, with [Go](https://go.dev/), `go run ./cmd/cfw install` builds the daemon from the source and installs it, see [docs/daemon.md](docs/daemon.md#installing); during development `go run ./cmd/cfw push` builds, replaces and restarts it, see [docs/daemon.md](docs/daemon.md#building-and-running). Both cross-compile for the clock's 32-bit ARM userspace.

The wake word helper is C++ and is built on Linux with `scripts/build_wakeword.sh`, see [docs/home-assistant.md](docs/home-assistant.md#the-wake-word-helper). `go run ./cmd/cfw install` and `go run ./cmd/cfw wakeword` then install the `build/clockd-wakeword.tar.gz` it writes.

The small tools (`cmd/rawwrite`, `cmd/hciscan`) are built the same way and pushed to `/data/cfw/bin`:

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o build/rawwrite ./cmd/rawwrite
adb shell mkdir -p /data/cfw/bin
adb push build/rawwrite /data/cfw/bin/
```

### Making a release

A release holds `cfw` for six systems, `clockd`, its start script and `dnsmasq.conf`, the wake word archive and `SHA256SUMS`. The workflow `.forgejo/workflows/release.yml` builds them on a [Forgejo](https://forgejo.org/) forge and publishes them when a tag starting with `v` is pushed:

```
git tag v0.1.0
git push origin v0.1.0
```

Each `cfw` gets the address of its own release built in (`-X main.releaseURL`, from the forge's address, the repository and the tag), so it downloads the `clockd` and the wake word archive of that release. A `cfw` built without it, as by `go build`, builds `clockd` from the repository and needs the wake word archive given as a file.

Once, on the forge:

- Enable Actions in the repository's settings, and Releases.
- Register a [Forgejo runner](https://forgejo.org/docs/latest/admin/actions/) for the repository or the instance, with the label `docker` and Docker or Podman. The job runs in the image `ubuntu:24.04`, for amd64 or arm64, and needs internet access for apt, Go, the Go modules and the wake word sources. It took about 15 minutes on two cores when its steps were run by hand, most of it the wake word helper. The workflow itself has not run on a forge yet.
- The release is created with the workflow's own token. If the forge refuses that (an error from the last step), create an access token with write access to the repository, store it as a secret, and give it to the last step as `token: ${{ secrets.NAME }}`.

The release page has to be readable without a login, or `cfw` cannot download from it; it then says so, and the files can be downloaded in a browser and given with `-release <folder>`.

The release action creates the release as a draft, uploads the files and then publishes it. It does not replace an existing release, so a run for a tag that already has a release fails, also when that release is a draft left by a failed run (?, read in the action's script, which creates the release without looking for one first; not tried). Delete that release on the forge before running the workflow again.

`SHA256SUMS` is fetched from the same server as the files. It catches a broken or incomplete download and a file that does not belong to the release. It does not protect against someone who can change the release itself: they can change `SHA256SUMS` as well. HTTPS protects the way from the server.

The wake word archive links the GNU C library statically, which brings obligations under the LGPL; see the licence notes under [Build](docs/home-assistant-internals.md#build) of the wake word helper (?, not a legal review).

## Plans

What the research makes possible beyond `clockd`. Which parts get built is still open.

- Bluetooth: LE connections, GATT and A2DP, for a Bluetooth proxy for Home Assistant on top of the LE scanning that already works. See [docs/bluetooth.md](docs/bluetooth.md).
- Kernel modules for the stock kernel, built from Lenovo's GPL source, in case a driver is ever needed. See [docs/kernel.md](docs/kernel.md).

## Credits

- [pullasuti/luna-unlock](https://github.com/pullasuti/luna-unlock): the `factory_mode` unlock over USB burn mode, which the unlock in `cmd/cfw` is based on
- [superna9999/pyamlboot](https://github.com/superna9999/pyamlboot): documentation of the Amlogic USB burn protocol
- [haxx.in: Dumping the Amlogic A113X bootrom](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/) and [boredpentester: Retreading the A113X TrustZone exploit](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/): earlier research on this clock
- [EDN teardown](https://www.edn.com/teardown-dissecting-lenovos-smart-clock-essential-a-non-google-google-assistant/): component identification

## License

Everything in this repository, code and documentation, is licensed under the GNU General Public License, version 3 or (at your option) any later version. See [LICENSE](LICENSE).

