# Access: burn mode, U-Boot and root

## Cable

The USB-A port on the back is wired to the SoC's USB controller. The laptop must be the USB host and the clock the device.

- Verified: a regular USB-A to USB-C cable, A in the clock and C in a laptop USB-C port. The laptop still takes the host role.
- Also reported to work: a USB A-to-A cable into a laptop USB-A port. It connects the 5 V lines of both ends; the clock has its own power supply, so isolating VBUS (pin 1, an outer pin) with Kapton tape on one plug avoids back-feeding.

Burn mode needs USB access as a normal user, because the window is too short for a password prompt:

```
SUBSYSTEM=="usb", ATTR{idVendor}=="1b8e", ATTR{idProduct}=="c003", MODE="0666"
```

## USB burn mode

On a cold boot (power plugged in) U-Boot waits for an Amlogic USB burning tool (`try_auto_burn=update 700 750`) before it boots Linux. The device is visible on USB for about 2 seconds:

```
usb 6-1: New USB device found, idVendor=1b8e, idProduct=c003, bcdDevice= 0.07
usb 6-1: USB disconnect, device number 2
```

This is U-Boot's burn server, not the bootROM. Through [pyamlboot](https://github.com/superna9999/pyamlboot):

- `bulkCmd` runs a U-Boot command line, e.g. `setenv`, `saveenv`, `reset`.
- `readSimpleMemory` reads RAM.

Once a tool has connected, the clock stays parked in U-Boot until it is reset or power-cycled. Tools must poll for the device and connect immediately; `cmd/cfw` polls every 20 ms. `cfw dump <addr> <len> <file>` saves a RAM range while the clock is parked.

### Protocol

The device has one interface with two bulk endpoints, `0x81` (in) and `0x02` (out). Everything used here is a vendor control request on endpoint 0, described in more detail in [pyamlboot's PROTOCOL.md](https://github.com/superna9999/pyamlboot/blob/master/PROTOCOL.md):

| Request | `bmRequestType` | `bRequest` | `wValue` / `wIndex` | Data |
|---------|-----------------|------------|---------------------|------|
| identify | `0xc0` (in) | `0x20` | 0 / 0 | 8 bytes back; connecting with it parks the clock |
| read memory | `0xc0` (in) | `0x02` | address bits 31-16 / bits 15-0 | up to 64 bytes back |
| U-Boot command | `0x40` (out) | `0x34` | 0 / 2 | the command line, zero-terminated, shorter than 128 bytes |

After a U-Boot command, a 512-byte bulk read from endpoint `0x81` returns the status. It contains `success` when the command worked. The replies are reliable when read ~1.5 s after the command. U-Boot's console output (for example from `printenv`) goes to the UART, not to USB, which is why `cmd/cfw` checks values by searching U-Boot's environment in RAM.

The bootROM has its own, separate USB mode. According to [haxx.in](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/) the eFuses on this clock leave it enabled. The [amlogic-usbdl](https://github.com/frederic/amlogic-usbdl) bootROM exploit for S905D2/D3 does not apply to the A113X. Neither is needed for anything here.

## U-Boot environment

U-Boot 2015.01. The environment can be read from RAM while parked; a copy lies around `0x1ec9e000`-`0x1eca0500`. Relevant variables:

| Variable | Value / meaning |
|----------|-----------------|
| `bootcmd` | `run storeboot` |
| `storeboot` | `if imgread kernel ${boot_part} ${loadaddr}; then bootm ${loadaddr}; fi;run update;` |
| `preboot` | `run bcb_cmd; run factory_reset_poweroff_protect;run upgrade_check;run storeargs;run adb_setting;run switch_bootmode;` |
| `adb_setting` | `factory_mode == 1` appends `androidboot.debuggable=0 androidboot.secure=1`; otherwise `androidboot.debuggable=1 androidboot.secure=0` and a serial console on `ttyS0,115200` |
| `switch_bootmode` | on `cold_boot` runs `try_auto_burn` (the burn window above) |
| `factory_mode_key` | if `GPIOZ_0` is still active after 8 s, runs `setenv factory_mode 0; saveenv`, the same change as `cfw unlock`. Nothing in the environment calls it. `GPIOZ_0` is gpio-411, which the device tree assigns to the alarm button (see [hardware.md](hardware.md#buttons-and-mute-switch)). Holding the alarm button for more than 10 s from power-on did not unlock a locked clock, so either nothing calls it or it expects the opposite pin level (?) |
| `recovery_from_udisk` | loads and runs `aml_autoscript` from a USB stick when the update path runs |
| `initargs` | `rootfstype=ramfs init=/init ...` |

`ipaddr`, `serverip` and `ethaddr` are Amlogic factory defaults. The serial number and MAC addresses are read from the key storage (`keyman`) at boot and are not in the environment.

Whether `imgread`/`bootm` verify the kernel signature has not been tested. The boot image is encrypted and secure boot is enabled, so they most likely do (?); see [kernel.md](kernel.md#secure-boot).

## Root via `factory_mode`

`cfw` (`cmd/cfw`, see [Getting root](../README.md#getting-root)) sets `factory_mode` through burn mode. It is based on [luna-unlock](https://github.com/pullasuti/luna-unlock), which did the same in Python with pyamlboot.

```
cfw status    # read only; leaves the clock parked in U-Boot
cfw unlock    # factory_mode 0, then reset
cfw lock      # factory_mode 1, then reset
```

Run the command, then unplug and replug the clock's power; the tool catches the window by itself. It runs `setenv factory_mode N` and `saveenv`, and checks that both replied `success`. It then looks for `factory_mode=N` in U-Boot's environment in RAM (around `0x1ec9e000` on this clock) and only then sends `reset`. If any step fails, the clock is left parked and nothing is reset. The RAM check confirms `setenv`, not the copy in flash; the reboot shows whether `saveenv` worked.

The clock used for this research came with `factory_mode=1`. Locked (`factory_mode=1`), adb is gone over USB and TCP and Cast works normally; unlocked, adb runs as root. Both directions were verified with luna-unlock. The same code, then still a separate tool `cmd/unlock`, was verified with `status`, `dump` and `unlock`: after `unlock` the clock reboots with adb as root. It moved into `cmd/cfw` unchanged; `cfw` itself has not been run against a clock in burn mode yet.

The tool retries for 1.5 s when opening the device fails with a permission error, because udev applies the rule's permissions a moment after the device appears; without the retry it misses the window.

With `factory_mode=0` the clock boots with:

```
androidboot.debuggable=1 androidboot.secure=0 console=ttyS0,115200 no_console_suspend earlycon=aml_uart,0xff803000
```

and adb runs as `uid=0(root)` over USB (`18d1:4e26`) and TCP port 5555.

From Linux, `fw_printenv` reads U-Boot's environment (for example `fw_printenv factory_mode`), so the setting can be checked without burn mode. A factory reset does not change it: root access survives a reset.

Unlocking also opens a root shell over SSH on port 22 without a password, to anyone on the network, see [stock-firmware.md](stock-firmware.md#ssh). adb on port 5555 is equally open. Only unlock a clock on a network you trust. With [clockd](daemon.md#developer-access) installed, both are closed unless its developer access setting is on. adb over USB stays open.

## USB backends

`cmd/cfw` has one USB backend per system, picked at build time. The commands, the polling and the protocol are the same on all three. Only the Linux backend is verified against a clock. When the device is on the bus but cannot be opened for 1.5 s, every backend stops with a hint for its system.

### Linux: usbfs

The tool talks to the kernel's USB device files under `/dev/bus/usb` directly (`cmd/cfw/usbfs_linux.go`). Install the udev rule from the [Cable](#cable) section. This is the path that was verified with `status`, `dump` and `unlock` on the research clock.

### macOS: libusb

The tool loads `libusb-1.0.dylib` at run time through [purego](https://github.com/ebitengine/purego), without cgo (`cmd/cfw/usb_libusb.go`). It looks in `/opt/homebrew/lib` (Apple Silicon), then `/usr/local/lib` (Intel), then the normal library search path. Install it with:

```
brew install libusb
```

Without the library the tool stops at once and names this step. Run the tool as on Linux. The release binaries are not signed, so macOS may refuse to start a `cfw` downloaded with a browser; `xattr -d com.apple.quarantine cfw` should allow it (?, not tried on a Mac).

Verified: the macOS binaries cross-compile from Linux for arm64 and amd64 and pass `go vet`. Nothing was run on a Mac yet. Open: whether libusb opens the burn-mode device on macOS without a codeless kext or a permission prompt (?).

Testing on Linux: `go run -tags libusb ./cmd/cfw status` runs the same code against the system's `libusb-1.0.so.0`, so the libusb path can be tried with the cable on Linux. Run without a clock, that build loaded the library, polled the bus for the wait time and ended with the same `no burn-mode device` message as the usbfs build.

### Windows: WinUSB

The tool talks to the clock through WinUSB, a driver that ships with Windows, and finds the clock by its hardware ID `USB\VID_1B8E&PID_C003` (`cmd/cfw/usb_windows.go`). Nothing ships next to the binary. It builds for 64-bit Windows only (amd64 and arm64):

```
cfw.exe unlock
```

Bind WinUSB to the clock once with [Zadig](https://zadig.akeo.ie/): Device, Create New Device, VID `1B8E`, PID `C003`, driver WinUSB, Install. The device is created by hand because the burn-mode device is on the bus for about 2 s, too short to pick it from Zadig's list. The tool then reads the interface GUID that Zadig's driver writes into the device's registry key; that it does so is taken from libwdi's INF template, not measured (?).

After unlocking, `adb shell` needs a driver for the clock's adb interface (`18d1:4e26`) as well, a different device from the burn-mode one. Whether Windows installs one by itself, or Google's USB driver has to be added, is not tested (?).

Verified: the Windows binaries cross-compile from Linux for amd64 and arm64 and pass `go vet`. Nothing was run on Windows yet, the Zadig steps included. Open: whether Windows binds WinUSB fast enough to catch the 2 s window (?), and whether Windows gets a working adb driver for the booted clock (?).

## adb quirks

The stock adbd is old:

- `adb exec-out` fails with `error: closed`, and `adb features` is empty (no shell protocol v2).
- `adb shell` uses a pty, which turns `\n` into `\r\n`. Binary data must be written to a file on the clock (e.g. in `/dev/shm`) and fetched with `adb pull`.
- Commands inside a shell `while read` loop must get `< /dev/null`, otherwise adb consumes the loop's input.

## UART

The board has UART test pads that give an interruptible U-Boot shell at 115200 baud ([haxx.in](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/), [boredpentester](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/)). Not needed so far.
