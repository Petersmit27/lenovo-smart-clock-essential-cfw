# Bluetooth

The AP6256 module combines Wi-Fi (on SDIO) and Bluetooth (on a UART). [hardware.md](hardware.md) lists its chip as the BCM43456; the Bluetooth firmware and the stock stack call it BCM4345C5. It supports Bluetooth 5.0 with LE.

There are two ways to drive it:

- the stock stack, `bluetoothtbd`, which Cast talks to over Android binder;
- the kernel's own Bluetooth stack, which the stock firmware does not use but which is fully built in. This gives a normal `hci0` device and raw HCI sockets.

Both work. The kernel route is the one to build on: it needs no Android IPC, and the HCI user channel gives a program exclusive raw access to the controller.

## Hardware

| Item | Value |
|------|-------|
| Controller | Broadcom BCM4345C5, HCI and LMP version 5.0 (`0x9`), LMP subversion `0x6606`, manufacturer Broadcom (15) |
| Transport | `/dev/ttyS1` (`meson_uart` at `0xffd24000`), H4, hardware flow control |
| Firmware patch | `/system/etc/bluetooth/BCM4345C5_003.006.006.0058.0135.hcd`, loaded at 115200 baud |
| Operating speed | 2000000 baud |
| Power / reset | gpio-479 (periphs pin 68), `BT_REG_ON`, driven through rfkill `bt-dev` (`/sys/class/rfkill/rfkill0`) |
| Address | the controller's own OTP address, see below |

The device tree node `bt-dev` (`compatible = "amlogic, bt-dev"`) only has `gpio_reset`. There are no host-wake or device-wake GPIOs, so sleep signalling over GPIO is not available (?). The 32.768 kHz clocks on pwm-0 and pwm-2 are probably the module's low-power clock, see [hardware.md](hardware.md#night-light) (?).

Writing `0` to `/sys/class/rfkill/rfkill0/state` sets gpio-479 low, writing `1` sets it high again. After that the controller needs its firmware patch again.

### Address

Both stacks read the address from the controller (the stock log says `Controller OTP bdaddr`), and `hciconfig` shows the same one.

`/setup/setup_mac.sh` writes `/factory/mac_addr` at every boot. It takes the `mac_bt` unifykey if there is one; this clock has none, so the file holds a random address starting with `fa8fca5`. Neither stack used it.

## Stock stack

`bluetoothtbd` (`/system/bin/bluetoothtbd --enable-on-start=true`, root) is Android's Fluoride stack built for Linux. From its log at boot:

1. It loads `/etc/bluetooth/bt_vendor.conf` (only `UartPort = /dev/ttyS1` and the patch directory) and Broadcom's vendor library `libbt-vendor.so`.
2. It powers the chip, opens `/dev/ttyS1` at 2000000 baud, drops to 115200 to download the patch, waits 200 ms, and returns to 2000000 baud. The firmware is configured within 0.7 s.
3. It configures SCO audio for the chip's I2S/PCM interface at 8 kHz (`I2SPCM config {0x1, 0x1, 0x0, 0x1}`). Whether that interface is wired to the SoC is not known (?).
4. It registers the profiles A2DP source and sink (SBC and AAC; aptX and LDAC libraries are missing), AVRCP, HID host and GATT.

Its client is Cast, which uses it over binder (`/dev/binder`) and over the `/dev/socket/bluetooth_a2dp` socket, through which `cast_shell` receives A2DP audio (`A2dpSinkFluoride`). Cast keeps the clock non-connectable (`Disabling connectability`) and offers Bluetooth to the Google Home app through its setup API (`bluetooth/scan`, `bluetooth/le/scan`, `bluetooth/bond` and others on port 8008), so a set-up clock can act as a Bluetooth speaker and as a BLE scanner for Google (?).

`/data/misc/bluedroid/bt_config.conf` holds the adapter address, the LE identity keys and, after pairing, the bonded devices.

The `bt_a2dp` service (`/bin/bt_a2dp SmartClock`) is defined in `init.rc` but not started. The `brcm_test` service is not started either; it is used below.

### Command-line client

`/system/bin/bluetooth-cli` is Fluoride's interactive client. It reads commands from standard input, so it can be scripted. An LE scan, verified with Cast still running:

```
(echo register-ble; sleep 1; echo register-le-scanner; sleep 1; echo start-le-scan; sleep 10; echo stop-le-scan; sleep 1) | adb shell bluetooth-cli
```

It printed `Scan result: [<address>] - RSSI: <dBm>` about 30 times in 12 s. `start-le-scan -d` adds the raw advertising data (`- Record: <hex>`). Without `register-ble` first, `start-le-scan` fails with `BLE not registered`. `help` lists the other commands (GATT client, advertising, bonding).

Other tools on `/system/bin`: Google's examples `bt-example-a2dp`, `bt-example-a2dp-source`, `bt-example-hf-client`, `bt-example-hf-server`, `bt-example-hid-host`, `bt-example-hr-server` and `bluetooth_stack_test` (not tried).

## Kernel stack

The kernel has Bluetooth built in (`CONFIG_BT`, BR/EDR and LE, RFCOMM, BNEP, HIDP, `CONFIG_BT_HCIUART` with the H4 and QCA protocols, `CONFIG_UHID`). The Broadcom UART protocol (`CONFIG_BT_HCIUART_BCM`) is not built in, so the firmware has to be loaded from userspace. BlueZ 5.49's `hciattach`, `hciconfig`, `hcitool` and `hcidump` are installed. `bluetoothd` and `btmgmt` are not.

### Attaching the controller

With the stock stack stopped:

```
stop bluetoothtbd
echo 0 > /sys/class/rfkill/rfkill0/state
echo 1 > /sys/class/rfkill/rfkill0/state
/bin/brcm_patchram_plus --enable_hci --no2bytes --tosleep 200000 --baudrate 2000000 \
    --patchram /system/etc/bluetooth/BCM4345C5_003.006.006.0058.0135.hcd /dev/ttyS1 &
hciconfig hci0 up
```

Cast does not have to be stopped for this, but it uses Bluetooth, so stop it too (`/system/chrome/cast_cli stop cast`).

`brcm_patchram_plus` sends an HCI reset, downloads the patch at 115200 baud, switches the controller and the UART to the `--baudrate` speed, and sets the `N_HCI` line discipline with the H4 protocol (seen with `strace`: `TCSETS` to `B115200`, then `B2000000`, `TIOCSETD 15`, `HCIUARTSETPROTO 0`). `hci0` appears a few seconds later. The process has to keep running: the line discipline, and with it `hci0`, goes away when it exits.

`init.rc` defines the same command as the service `brcm_test`, but with `--baudrate 115200`. `start brcm_test` works as well, at the lower speed.

To give the controller back to the stock stack, end `brcm_patchram_plus` and start `bluetoothtbd` again. It loads the firmware itself; no rfkill toggle or reboot is needed. Tested: `bluetooth-cli` reported `ADAPTER_STATE_ON` afterwards.

### LE scanning

With `hci0` up at 2000000 baud, `hcitool lescan` lists nearby devices, and `hcidump -R` shows the raw HCI events, including the complete advertising reports (`04 3E .. 02`). In one room this gave about 20 reports per second.

### HCI user channel

`cmd/hciscan` opens an HCI socket on the user channel (`HCI_CHANNEL_USER`), which gives a program exclusive raw access to the controller: the kernel stops processing it while the socket is open. It resets the controller, enables LE events, starts a scan and prints every advertising report.

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o build/hciscan ./cmd/hciscan
adb push build/hciscan /data/cfw/bin/
adb shell 'hciconfig hci0 down; /data/cfw/bin/hciscan -t 15'
```

`hci0` has to be down; otherwise the bind fails with `device or resource busy`. Results from three runs of 15 s in the same room:

| Scan | Reports | Addresses |
|------|---------|-----------|
| passive | 203 | 8 |
| passive | 221 | 8 |
| active (`-active`) | 376 | 10, 139 of the reports being scan responses |

The user channel is what the Home Assistant Bluetooth proxy needs: raw advertisements, passive or active scanning, and GATT connections, all handled by our own code without BlueZ. Connections and GATT were not tested yet.

A Go program reading from the socket has to retry on `EINTR`: the Go runtime's preemption signals interrupt the `read`.

## Not tested yet

- Classic Bluetooth: A2DP sink (the clock as a Bluetooth speaker) without Cast, using the stock stack or our own.
- LE connections and GATT through the user channel.
- Whether the chip's I2S/PCM interface for SCO audio is connected to the SoC.
- Range, and whether scanning disturbs Wi-Fi (both share the antenna (?)).
- Pairing mode from the buttons (alarm and plus for 3 seconds, from the manual): handled by Cast, so it disappears with Cast.
