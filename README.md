# smart-clock-cfw

Custom firmware for the Lenovo Smart Clock Essential (model CD-4N341Y, codename `luna`).

I wanted to connect my Smart Clock Essential to Home Assistant without Google Assistant listening in, and to have full control over its hardware: the LED clock display, status LEDs, night light, buttons, sensors, speaker and microphones. Others have got root on it before (see credits), but I couldn't find anyone who had built custom firmware for it, so this repo documents how far I got.

As you may notice from the repo, this work is almost all done by a clanker, with me as a meat proxy to verify the leds/sensors. My aim is still to make this a useful resource for humans, and to be as thorough as possible. Everything in the docs was checked against a real device, unless it's marked as inferred or (?).

This is a work in progress. Nothing here replaces the firmware yet.

## Status

| Area | State |
|------|-------|
| Root access | done: adb as root, no soldering, reversible |
| Flash backup | done, all partitions except the bootloader |
| Clock display | done: protocol and every segment and icon mapped |
| Night light | done |
| Status LEDs | done |
| Buttons, mute switch | done |
| Light and proximity sensor | done |
| Accelerometer | done |
| Audio | speaker and microphones work, mute switch cuts the microphones |
| Disabling Google Assistant / Cast and updates | not started |
| Home Assistant integration | not started |

## Documentation

- [docs/access.md](docs/access.md): USB burn mode, U-Boot, getting root, adb quirks
- [docs/stock-firmware.md](docs/stock-firmware.md): network services, partitions, stock services, watchdog, Wi-Fi, time, factory reset, updates, boot hooks, flash backup
- [docs/hardware.md](docs/hardware.md): components, Linux interfaces, display bit map, status LEDs, buttons, sensors, night light
- [docs/kernel.md](docs/kernel.md): stock kernel, secure boot, options for running kernel code

## Getting root

You need a USB-A to USB-C cable (or USB A-to-A), Python 3, [pyamlboot](https://github.com/superna9999/pyamlboot) and [luna-unlock](https://github.com/pullasuti/luna-unlock). This voids any remaining warranty.

1. Connect the USB-A port on the back of the clock to your computer.
2. Allow normal users to access the burn-mode device:
   ```
   echo 'SUBSYSTEM=="usb", ATTR{idVendor}=="1b8e", ATTR{idProduct}=="c003", MODE="0666"' | sudo tee /etc/udev/rules.d/70-amlogic-burn.rules
   sudo udevadm control --reload
   ```
3. Run `python3 luna-unlock.py --unlock`, then unplug and replug the clock's power.
4. When the clock has booted, `adb shell` gives a root shell.

`python3 luna-unlock.py --lock` reverts it. See [docs/access.md](docs/access.md) for what this changes.

Make a backup before changing anything:

```
scripts/backup_flash.sh dumps/flash-stock
```

## Building

Go code is cross-compiled for the clock's 32-bit ARM userspace and pushed to `/data/cfw/bin` (`/tmp` is mounted `noexec`):

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o build/rawwrite ./cmd/rawwrite
adb shell mkdir -p /data/cfw/bin
adb push build/rawwrite /data/cfw/bin/
```

## Repository layout

| Path | Content |
|------|---------|
| `docs/` | research notes and hardware documentation |
| `scripts/backup_flash.sh` | dump and verify every flash partition over adb |
| `scripts/dump_mem.py` | read a RAM range while the clock is parked in USB burn mode |
| `scripts/display_walk.py` | light one display bit at a time with a label, used to map the display |
| `scripts/led_walk.py` | light one status LED channel at a time with a label |
| `cmd/rawwrite` | write bytes in a single `write()` call, needed for the status LEDs |
| `dumps/` | local dumps, photos and firmware (gitignored, never published) |
| `tools/` | local clones of third-party tools (gitignored) |
| `build/` | cross-compiled binaries (gitignored) |

## Credits

- [pullasuti/luna-unlock](https://github.com/pullasuti/luna-unlock): the `factory_mode` unlock over USB burn mode
- [superna9999/pyamlboot](https://github.com/superna9999/pyamlboot): Amlogic USB burn protocol
- [haxx.in: Dumping the Amlogic A113X bootrom](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/) and [boredpentester: Retreading the A113X TrustZone exploit](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/): earlier research on this clock
- [EDN teardown](https://www.edn.com/teardown-dissecting-lenovos-smart-clock-essential-a-non-google-google-assistant/): component identification
