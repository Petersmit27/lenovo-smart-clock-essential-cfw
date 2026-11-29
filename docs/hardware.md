# Hardware

Sources: [EDN teardown](https://www.edn.com/teardown-dissecting-lenovos-smart-clock-essential-a-non-google-google-assistant/), [FCC ID O57CD4N341Y](https://fccid.io/O57CD4N341Y), and probing a running unit.

## Components

| Part | Component |
|------|-----------|
| SoC | Amlogic A113X (meson AXG, 4x Cortex-A53) |
| RAM | Micron MT41K256M16TW-107, 512 MB DDR3 |
| Storage | Macronix MX30LF4G28AD-TI, 512 MB SLC raw NAND (TSOP48) |
| WiFi/BT | AP6256 module (Broadcom BCM43456), 802.11ac and Bluetooth 5.0 |
| Audio out | ESMT AD52058 class D amplifier, 1.5" 3 W speaker |
| Audio in | 2x MEMS microphone, holes on the top edge of the front |
| Clock display | 2x Titan Micro TM1652 |
| Status LEDs | Si-En SN3112, 12 channels driving 4 RGB LEDs |
| Night light | PWM LED on the back |
| Sensors | mir3da accelerometer, STK3311 ambient light / proximity |
| Inputs | buttons and a microphone mute switch |
| Ports | DC barrel jack, USB-A (data-connected to the SoC, see [access.md](access.md)) |

## Interfaces

| Bus | Chip | Linux interface | Used by (stock) |
|-----|------|-----------------|-----------------|
| `/dev/ttyS2` | TM1652 #1 | serial, raw frames | `lenovo_alarm` |
| `/dev/ttyS3` | TM1652 #2 | serial, raw frames | `lenovo_alarm` |
| i2c-1 0x54 | SN3112 | `/sys/devices/platform/soc/ff800000.aobus/ff805000.i2c/i2c-1/1-0054/sn3112_gva` | `panel_service` |
| PWM | night light | `/sys/class/leds/night_light/brightness` | `lenovo_alarm` |
| i2c-0 0x27 | mir3da | input device `accelerometer`, `/sys/devices/virtual/input/input1/axis_data` | `lenovo_alarm` |
| i2c-1 0x48 | STK3311 | driver `STK3311` | |
| GPIO | buttons | input device `gpio_keypad`, `/dev/input/event0` | `lenovo_alarm` |
| GPIO | mute switch | input device `mic_state`, `/dev/input/event3` | |

Other input devices: `aml_vkeypad`, `kFdrTrigger` (factory reset) and `button_service` (uinput device created by `panel_service`).

`panel_service` also references an AW9523B GPIO expander at i2c-1 0x5b; it is not present on this board.

## Clock display (TM1652)

Each chip takes frames over its serial port. `lenovo_alarm` rewrites both chips once per second:

```
ttyS2: 08 3f 07 66 6f 00 00   display data from address 0
ttyS2: 18 5d                  display control (brightness / duty)
ttyS3: 08 00 5b 0c 10 02 01   icons and temperature
ttyS3: 18 5d
```

A data frame is `08` followed by six bytes. Digits use standard 7-segment codes, bit 0 = segment a through bit 6 = segment g.

`lenovo_alarm` configures the serial ports. After `stop lenovo_alarm` the settings remain, and writing frames with `printf` works.

Every bit was mapped with `scripts/display_walk.py`. Bits not listed are unconnected, verified by lighting all of them at once.

`/dev/ttyS2`, clock digits:

| Byte | Bits 0-6 |
|------|----------|
| 0 | hours tens digit |
| 1 | hours ones digit |
| 2 | minutes tens digit |
| 3 | minutes ones digit |

`/dev/ttyS3`, everything else:

| Byte | Bit 0 | Bit 1 | Bit 2 | Bit 3 | Bit 4 | Bit 5 | Bit 6 |
|------|-------|-------|-------|-------|-------|-------|-------|
| 0 | temperature tens digit, segments a-g |||||||
| 1 | temperature ones digit, segments a-g |||||||
| 2 | alarm icon | mic muted icon | colon top dot | colon bottom dot | AM | PM | - |
| 3 | minus | hundreds "1" top half | hundreds "1" bottom half | °F | °C | fog | warning |
| 4 | sun | cloudy | wind | snow | rain | thunderstorm | - |
| 5 | Sun | Mon | Tue | Wed | Thu | Fri | Sat |

The temperature area shows -199 to 199. The two halves of the hundreds "1" have separate bits.

The colon dots share a light guide, so lighting one makes the other glow faintly. Stock firmware toggles byte 2 between `0c` and `00` for the blinking colon.

## Status LEDs (SN3112)

Four RGB LEDs in a row above the clock face. Stock firmware shows them white while booting and in the four Google colours while the Assistant is active.

The LEDs are set by writing 12 bytes to `/sys/devices/platform/soc/ff800000.aobus/ff805000.i2c/i2c-1/1-0054/sn3112_gva` in a single `write()`, one brightness value (0-255) per channel. Each LED takes three bytes in the order green, red, blue, from left to right:

| Byte | 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11 |
|------|---|---|---|---|---|---|---|---|---|---|----|----|
| LED | 1 | 1 | 1 | 2 | 2 | 2 | 3 | 3 | 3 | 4 | 4 | 4 |
| Colour | G | R | B | G | R | B | G | R | B | G | R | B |

For example, `0000ff 00ff00 ffff00 ff0000` shows blue, red, yellow, green.

Quirks of the driver:

- `write()` returns 0 even though the data is applied. Tools that retry short writes (`printf`, `dd`, `echo`) loop forever, so use `cmd/rawwrite`.
- Reading the file returns a single `00` byte and turns all four LEDs on white. Reproduced with `panel_service` stopped and the LEDs off.

`panel_service` plays its startup animation through the same file: the LEDs light up one by one in the Google colours (`90 1e ff`, `1e ff 00`, `ff ff 00`, `96 00 00`), fade, and go out from the left. Mapped with `scripts/led_walk.py` and confirmed with the colour pattern above.

## Buttons and mute switch

Recorded with `getevent -lt`. The kernel reports only key down and key up with timestamps, no auto-repeat, so long presses have to be detected in software.

| Control | Input device | Key code |
|---------|--------------|----------|
| minus | `gpio_keypad` (`event0`) | `KEY_VOLUMEDOWN` (114) |
| plus | `gpio_keypad` (`event0`) | `KEY_VOLUMEUP` (115) |
| play | `gpio_keypad` (`event0`) | `KEY_MENU` (139) |
| alarm | `gpio_keypad` (`event0`) | `KEY_SETUP` (141) |
| mute switch | `mic_state` (`event3`) | `KEY_MICMUTE` (248): down while muted, up when unmuted |

`gpio_keypad` also advertises `KEY_POWER` (116), but no physical control produced it.

The mute switch holds its state as a key that stays down, so read the current state with the `EVIOCGKEY` ioctl at startup instead of waiting for an event.

`kFdrTrigger` (`event4`) and `aml_vkeypad` (`event2`) produced no events from any control.

## Night light

White PWM LED on the back. `/sys/class/leds/night_light/brightness` takes 0-255 and dims smoothly: 1 is barely visible, 255 is bright. Stock value is 0 (off).

It is a single channel, so brightness only, no colour. The device tree has one `pwm-leds` entry (`leds1`, label `night_light`) on PWM channel 1 of `ffd1b000.pwm`. The other channels of that controller, from `/sys/kernel/debug/pwm`:

| Channel | Use |
|---------|-----|
| pwm-0 | 32.768 kHz, 50% duty, always on. Probably the low-power clock for the WiFi/BT module (?) |
| pwm-1 | night light |
| pwm-2 | 32.768 kHz, 50% duty, always on. Probably the low-power clock for the WiFi/BT module (?) |
| pwm-3 | unused, no pin configured |

