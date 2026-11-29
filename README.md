# smart-clock-cfw

Custom firmware research for the **Lenovo Smart Clock Essential** (model CD-4N341Y, internal codename `luna`).

Goal: replace the Google Assistant / Cast stack with firmware that integrates with Home Assistant and gives full control over the hardware (LED display, buttons, light sensor, speaker, microphones).

## Status

| Step | State |
|------|-------|
| Network recon | done |
| Hardware and prior-work research | done |
| USB burn mode (`1b8e:c003`) reachable | done, verified with USB-A to USB-C cable |
| U-Boot environment dumped (read-only, via burn mode) | done |
| Root shell (adb via U-Boot `factory_mode`) | done, adb as root over USB and network |
| Flash backup | done except mtd0 (`scripts/backup_flash.sh`) |
| Hardware map of stock services | done |
| Clock display protocol | decoded, write test pending confirmation |
| Firmware analysis (secure boot, dm-verity, init, assistant process) | not started |
| Custom userspace / Home Assistant integration | not started |

## Hardware

Sources: [EDN teardown](https://www.edn.com/teardown-dissecting-lenovos-smart-clock-essential-a-non-google-google-assistant/), [FCC ID O57CD4N341Y](https://fccid.io/O57CD4N341Y).

| Part | Component |
|------|-----------|
| SoC | Amlogic A113X (meson AXG, quad Cortex-A53) |
| RAM | Micron MT41K256M16TW-107, 512 MB DDR3 |
| Storage | Macronix MX30LF4G28AD-TI, 512 MB SLC raw NAND (TSOP48), exposed as MTD |
| WiFi/BT | AP6256 module (Broadcom BCM43456), 802.11ac + BT 5.0 |
| Audio out | ESMT AD52058 class D amp, 1.5" 3 W speaker |
| Audio in | 2x MEMS microphone |
| Display | 2x Titan Micro TM1652 LED driver, Si-En SN3112 12-channel LED driver |
| Inputs | volume up/down, play, alarm buttons; microphone mute switch; ambient light sensor |
| Ports | DC barrel jack, USB-A (data-connected to the SoC, used for Amlogic USB burn mode) |

## Network recon (stock firmware)

Cast firmware `1.56.310669`, beta channel.

| Port | Notes |
|------|-------|
| 21/tcp, 22/tcp | Accept TCP then reset before sending a banner (`kex_exchange_identification: read: Connection reset by peer`). Allow-listed, not usable. |
| 8008/tcp | Cast HTTP API, `/setup/eureka_info` answers unauthenticated |
| 8009/tcp | Cast v2 (TLS) |
| 8443/tcp | Cast HTTPS |
| 8012, 9000, 10001, 10007, 10101/tcp | Cast / Assistant services, not investigated |

Network access is a dead end; the way in is physical.

## Prior work

- [pullasuti/luna-unlock](https://github.com/pullasuti/luna-unlock): toggles U-Boot env `factory_mode` via Amlogic USB burn mode (`1b8e:c003`) using [pyamlboot](https://github.com/superna9999/pyamlboot). `factory_mode 0` boots with `androidboot.debuggable=1 secure=0` and enables adb. Only the U-Boot environment is changed.
- [haxx.in: Dumping the Amlogic A113X bootrom](https://haxx.in/posts/dumping-the-amlogic-a113x-bootrom/): UART test pads give an interruptible U-Boot shell. The eFuses do not disable the bootROM USB protocol. BL2/BL31 decrypted via a USB recovery decryption oracle; EL3 code execution via a BL31 secure storage bug.
- [boredpentester: Retreading the A113X TrustZone exploit](https://boredpentester.com/retreading-the-amlogic-a113x-trustzone-exploit-process/): root via U-Boot env debug flags, MTD partitions dumped over adb.
- [frederic/amlogic-usbdl](https://github.com/frederic/amlogic-usbdl): bootROM USB exploit for S905D2/D3. Not present in the A113X bootROM.
- [untocodes/lenovo-cube-hacking](https://github.com/untocodes/lenovo-cube-hacking): the original Lenovo Smart Clock (MediaTek MT8167S). Different device, not applicable.

## Connecting to burn mode

Burn mode needs the laptop to be USB host and the clock to be USB device.

- Verified: a regular USB-A to USB-C cable (A in the clock, C in a ThinkPad USB-C port) works. The laptop still takes the host role.
- Also works per luna-unlock: a USB A-to-A cable into a laptop USB-A port.
- An A-to-A cable connects the 5 V lines of both ends. The clock has its own power supply, so isolating VBUS (pin 1, outer pin) with a piece of Kapton tape on one plug avoids back-feeding.

Observed on power-up (cable connected, clock power plugged in):

```
usb 6-1: New USB device found, idVendor=1b8e, idProduct=c003, bcdDevice= 0.07
usb 6-1: USB disconnect, device number 2
```

The burn-mode window is about 2 seconds after power-on, then the bootROM continues to boot from NAND. Tools must poll for the device and connect immediately.

## Findings

### U-Boot (2015.01) over USB

The ~2 s USB device at power-on is not the bootROM but U-Boot's burn server (`try_auto_burn=update 700 750`, run on cold boot). pyamlboot's `bulkCmd` executes U-Boot commands through it and `readSimpleMemory` reads RAM, so it acts as a U-Boot shell without soldering. `scripts/dump_mem.py` reads RAM while the clock is parked there.

Relevant environment (full dump stays local in `dumps/`):

- `bootcmd=run storeboot`, `storeboot=if imgread kernel ${boot_part} ${loadaddr}; then bootm ${loadaddr}; fi;run update;`
- `preboot` runs `adb_setting`: `factory_mode == 1` appends `androidboot.debuggable=0 androidboot.secure=1`, otherwise `androidboot.debuggable=1 androidboot.secure=0` plus a serial console on `ttyS0,115200`.
- `factory_mode_key`: holding the button on `GPIOZ_0` for 8 s clears `factory_mode`. Defined but not called from `preboot`.
- `recovery_from_udisk` loads and runs `aml_autoscript` from a USB stick when the update path runs.
- Whether `imgread`/`bootm` verify the kernel signature is still unknown.

### Stock system with `factory_mode=0`

- adb as `uid=0(root)`, USB id `18d1:4e26` and TCP 5555.
- Kernel `Linux 4.9.113 aarch64`, build fingerprint `Amlogic/s420/s420:1.56/1.56/1.56.3.0.3:eng/test-keys` (Amlogic reference board, engineering build, test keys).
- Android-style boot image with a ramfs root (`rootfstype=ramfs init=/init`), A/B slots, booted from `_a`.
- `/system` is UBIFS mounted read-write, no dm-verity. Changes persist, but an OTA writes the other slot and switches to it, so updates must be blocked.
- The stock adbd has no `exec-out` and no shell protocol v2; `adb shell` uses a pty, so binary data must be staged on the device and pulled.

| MTD | Name | Size |
|-----|------|------|
| mtd0 | bootloader | 4 MiB |
| mtd1 | tpl | 8 MiB |
| mtd2 | misc | 1 MiB |
| mtd3 | boot_a | 16 MiB |
| mtd4 | boot_b | 16 MiB |
| mtd5 | system_a | 160 MiB (UBI, ubifs) |
| mtd6 | system_b | 160 MiB (UBI, ubifs) |
| mtd7 | factory | 16 MiB (UBI, ubifs) |
| mtd8 | data | 119 MiB (UBI, ubifs, mounted as `/data` and `/cache`) |

### Flash backup

`scripts/backup_flash.sh` reads every partition with `dd` from `/dev/mtd/mtdNro` (read-only nodes), stages it in `/dev/shm`, pulls it and compares the on-device MD5 and the size. `nanddump` on the device fails on every partition (`mtd_get_dev_info failed`), and busybox `dd` lacks `conv=`. All partitions verify except `mtd0` (bootloader): the kernel driver returns `read error: No such device` after 1044480 bytes. Read the bootloader through U-Boot instead if it is ever needed.

### Userspace and hardware

`/init.rc` lives in the boot ramdisk. Services that matter:

| Service | Binary | Role |
|---------|--------|------|
| `cast_receiver` | `/system/chrome/cast_cli` -> `cast_shell` | Cast + Assistant, ~290 MB RSS with renderers. Runs as user `chrome` with groups `panel audio led inet root ...`. Lives on writable `/system`: the hook for our own daemon. |
| `ota_service`, `update_engine` | `/bin/ota`, `/system/chrome/update_engine` | updates, must be disabled |
| `lenovo_alarm` | `/bin/lenovo_alarm` | clock face, alarms, night light, accelerometer, weather icon |
| `panel_service` | `/bin/panel_service` | SN3112 LEDs, buttons to uinput, socket `/dev/socket/panel` |
| `input_service` | `/bin/input_service` | input events, socket `/dev/socket/chrome` |
| `adbd` | `/sbin/adbd` | in the ramdisk, survives any change to `/system` |

Userspace is 32-bit ARM (EABI5), so our own code targets static `armv7`. `strace`, `gdbserver` and `tcpdump` are present (engineering build).

| Bus | Chip | Kernel interface |
|-----|------|------------------|
| i2c-0 0x27 | mir3da accelerometer | input `accelerometer`, `/sys/devices/virtual/input/input1/axis_data` |
| i2c-1 0x48 | STK3311 ambient light / proximity | driver `STK3311` |
| i2c-1 0x54 | SN3112 LED driver | `/sys/devices/platform/soc/ff800000.aobus/ff805000.i2c/i2c-1/1-0054/sn3112_gva` |
| PWM | night light | `/sys/class/leds/night_light/brightness` |
| GPIO | buttons | input `gpio_keypad` (`/dev/input/event0`), mute switch `mic_state` |
| `/dev/ttyS2` | TM1652 #1 | four clock digits |
| `/dev/ttyS3` | TM1652 #2 | colon, icons, temperature |

### Clock display (TM1652)

Captured with `strace` on `lenovo_alarm`, which rewrites both chips once per second:

```
ttyS2: 08 3f 07 66 6f 00 00   display data from address 0: "0" "7" "4" "9"
ttyS2: 18 5d                  display control (brightness / duty)
ttyS3: 08 00 5b 0c 10 02 01   icons; byte 3 toggles 0c/00 for the blinking colon
ttyS3: 18 5d
```

Digits are standard 7-segment codes (bit 0 = a ... bit 6 = g), left to right. The serial settings are left configured by `lenovo_alarm`, so after `stop lenovo_alarm` a plain `printf` to the tty drives the display.

## Plan

1. Get adb with luna-unlock.
2. Dump all MTD partitions and the U-Boot environment; keep them as a restore point.
3. Analyse the firmware: boot chain verification, dm-verity, init scripts, the processes driving the display and assistant.
4. Pick a direction:
   - **A, modified stock:** keep the vendor kernel and drivers, disable Assistant/Cast, add a static userspace daemon (LED display, buttons, light sensor over MQTT or the ESPHome native API; speaker and microphones as a Wyoming satellite for Home Assistant Assist).
   - **B, mainline Linux:** mainline supports meson AXG and its raw NAND controller. Requires U-Boot to boot an unsigned kernel and bring-up of every peripheral driver.
