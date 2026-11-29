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

On a cold boot (power plugged in) U-Boot waits for an Amlogic USB burning tool (`try_auto_burn=update 700 750`) before it boots Linux. The device was visible on USB for about 2 seconds:

```
usb 6-1: New USB device found, idVendor=1b8e, idProduct=c003, bcdDevice= 0.07
usb 6-1: USB disconnect, device number 2
```

This is U-Boot's burn server, not the bootROM. Through [pyamlboot](https://github.com/superna9999/pyamlboot):

- `bulkCmd` runs a U-Boot command line, e.g. `setenv`, `saveenv`, `reset`.
- `readSimpleMemory` reads RAM.

Once a tool has connected, the clock stays parked in U-Boot until it is reset or power-cycled. Tools must poll for the device and connect immediately; `scripts/dump_mem.py` does this and dumps a RAM range.

The bootROM has its own, separate USB mode. According to [haxx.in](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/) the eFuses on this clock leave it enabled. The [amlogic-usbdl](https://github.com/frederic/amlogic-usbdl) bootROM exploit for S905D2/D3 does not apply to the A113X. Neither is needed for anything here.

## U-Boot environment

U-Boot 2015.01. The environment can be read from RAM while parked; a copy was found around `0x1ec9e000`-`0x1eca0500`. Relevant variables:

| Variable | Value / meaning |
|----------|-----------------|
| `bootcmd` | `run storeboot` |
| `storeboot` | `if imgread kernel ${boot_part} ${loadaddr}; then bootm ${loadaddr}; fi;run update;` |
| `preboot` | `run bcb_cmd; run factory_reset_poweroff_protect;run upgrade_check;run storeargs;run adb_setting;run switch_bootmode;` |
| `adb_setting` | `factory_mode == 1` appends `androidboot.debuggable=0 androidboot.secure=1`; otherwise `androidboot.debuggable=1 androidboot.secure=0` and a serial console on `ttyS0,115200` |
| `switch_bootmode` | on `cold_boot` runs `try_auto_burn` (the burn window above) |
| `factory_mode_key` | if `GPIOZ_0` is still active after 8 s, runs `setenv factory_mode 0; saveenv`, the same change as `luna-unlock.py --unlock`. Nothing in the environment calls it. `GPIOZ_0` is gpio-411, which the device tree assigns to the alarm button (see [hardware.md](hardware.md#buttons-and-mute-switch)). Holding the alarm button for more than 10 s from power-on did not unlock a locked clock, so either nothing calls it or it expects the opposite pin level (?) |
| `recovery_from_udisk` | loads and runs `aml_autoscript` from a USB stick when the update path runs |
| `initargs` | `rootfstype=ramfs init=/init ...` |

`ipaddr`, `serverip` and `ethaddr` are Amlogic factory defaults. The serial number and MAC addresses are read from the key storage (`keyman`) at boot and are not in the environment.

Whether `imgread`/`bootm` verify the kernel signature has not been tested. The boot image is encrypted and secure boot is enabled, so they most likely do (?); see [kernel.md](kernel.md#secure-boot).

## Root via `factory_mode`

[luna-unlock](https://github.com/pullasuti/luna-unlock) sets `factory_mode` through burn mode:

```
python3 luna-unlock.py --status    # read only
python3 luna-unlock.py --unlock    # factory_mode 0, then reset
python3 luna-unlock.py --lock      # factory_mode 1, then reset
```

Run the command, then unplug and replug the clock's power; the script catches the window by itself. `--unlock` only resets the clock after `setenv` and `saveenv` succeed and the new value is found in U-Boot's environment in RAM (not read back from flash). The clock used for this research had `factory_mode=1`. `--lock` followed by `--unlock` was tested: after `--lock` adb was gone over USB and TCP and Cast worked normally, and after `--unlock` adb ran as root again.

With `factory_mode=0` the clock boots with:

```
androidboot.debuggable=1 androidboot.secure=0 console=ttyS0,115200 no_console_suspend earlycon=aml_uart,0xff803000
```

and adb runs as `uid=0(root)` over USB (`18d1:4e26`) and TCP port 5555.

Unlocking also opens a root shell over SSH on port 22 without a password, to anyone on the network, see [stock-firmware.md](stock-firmware.md#ssh). adb on port 5555 is equally open. Only unlock a clock on a network you trust.

## adb quirks

The stock adbd is old:

- `adb exec-out` fails with `error: closed`, and `adb features` is empty (no shell protocol v2).
- `adb shell` uses a pty, which turns `\n` into `\r\n`. Binary data must be written to a file on the clock (e.g. in `/dev/shm`) and fetched with `adb pull`.
- Commands inside a shell `while read` loop must get `< /dev/null`, otherwise adb consumes the loop's input.

## UART

The board has UART test pads that give an interruptible U-Boot shell at 115200 baud ([haxx.in](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/), [boredpentester](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/)). Not needed so far.
