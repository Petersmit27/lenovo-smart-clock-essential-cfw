# Hardware

Sources: [EDN teardown](https://www.edn.com/teardown-dissecting-lenovos-smart-clock-essential-a-non-google-google-assistant/), [FCC ID O57CD4N341Y](https://fccid.io/O57CD4N341Y), and probing a running unit.

## Components

| Part | Component |
|------|-----------|
| SoC | Amlogic A113X (meson AXG, 4x Cortex-A53) |
| RAM | Micron MT41K256M16TW-107, 512 MB DDR3 |
| Storage | Macronix MX30LF4G28AD-TI, 512 MB SLC raw NAND (TSOP48) |
| WiFi/BT | AP6256 module (Broadcom BCM43456), 802.11ac and Bluetooth 5.0, see [bluetooth.md](bluetooth.md) |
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
| i2c-0 0x27 | mir3da | input device `accelerometer` (`/dev/input/event1`) | `lenovo_alarm` |
| i2c-1 0x48 | STK3311 | IIO device `iio:device0` (driver `stk3310`) | |
| GPIO | buttons | input device `gpio_keypad`, `/dev/input/event0` | `lenovo_alarm` |
| GPIO 500 | mute switch | `KEY_POWER` on `gpio_keypad` (`/dev/input/event0`); `mic_state` (`/dev/input/event3`) is created by `mute_service` | `mute_service` |

Other input devices: `aml_vkeypad`, `kFdrTrigger` (factory reset) and `button_service` (uinput device created by `panel_service`).

`panel_service` also references an AW9523B GPIO expander at i2c-1 0x5b; it is not present on this board.

## Clock display (TM1652)

Each chip takes frames over its serial port. `lenovo_alarm` rewrites both chips once per second:

```
ttyS2: 08 3f 07 66 6f 00 00   display data from address 0
ttyS2: 18 5d                  display control: brightness and mode
ttyS3: 08 00 5b 0c 10 02 01   icons and temperature
ttyS3: 18 5d
```

A data frame is `08` (write from the first position) followed by six bytes. Digits use standard 7-segment codes, bit 0 = segment a through bit 6 = segment g.

The serial settings come from the [TM1652 datasheet](https://uploadcdn.oneyac.com/attachments/files/brand_pdf/tm/EE/E2/TM1652_V1.2.pdf): 19200 baud, 8 data bits, odd parity, 1 stop bit. A frame is applied after more than 3 ms of silence on the line.

The byte after `18` sets brightness and mode. Its bits are stored in reverse order within each field (B7 is the lowest bit of the duty cycle):

| Bits | Setting |
|------|---------|
| B7-B4 | duty cycle, 0 to 15/16. 0 turns the display off |
| B3-B1 | segment current, 1/8 to 8/8. The datasheet says 1/8 is too weak for normal LEDs |
| B0 | mode: 1 = 7 segments x 6 positions, 0 = 8 segments x 5 positions |

Stock firmware sends `5d`: duty 10/16, current 4/8, 7 x 6 mode. The 7 x 6 mode is why bit 7 of every data byte is unused. On the clock, `ff` (15/16, 8/8) is clearly brighter, `89` (1/16, 2/8) is very dim and `01` turns the display off.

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

The LEDs are set by writing 12 bytes to `/sys/devices/platform/soc/ff800000.aobus/ff805000.i2c/i2c-1/1-0054/sn3112_gva` in a single `write()`, one brightness value (0-255) per channel. Each LED takes three bytes in the order green, red, blue, from left to right (mapped with `scripts/led_walk.py`, confirmed with the colour pattern below):

| Byte | 0 | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 | 11 |
|------|---|---|---|---|---|---|---|---|---|---|----|----|
| LED | 1 | 1 | 1 | 2 | 2 | 2 | 3 | 3 | 3 | 4 | 4 | 4 |
| Colour | G | R | B | G | R | B | G | R | B | G | R | B |

For example, `0000ff 00ff00 ffff00 ff0000` shows blue, red, yellow, green.

Quirks of the driver:

- `write()` returns 0 even though the data is applied. Tools that retry short writes (`printf`, `dd`, `echo`) loop forever, so use `cmd/rawwrite`.
- Reading the file returns a single `00` byte and turns all four LEDs on white, also with `panel_service` stopped and the LEDs off.

`panel_service` plays its startup animation through the same file: the LEDs light up one by one in the Google colours (`90 1e ff`, `1e ff 00`, `ff ff 00`, `96 00 00`), fade, and go out from the left.

## Light and proximity sensor (STK3311)

Behind the top front of the glass: covering that area blocks it. Probably the light spot between the microphone holes (?). Handled by the mainline `stk3310` IIO driver, so no reverse engineering is needed. Files in `/sys/bus/iio/devices/iio:device0/`:

| File | Meaning |
|------|---------|
| `in_illuminance_raw` | ambient light |
| `in_illuminance_scale` | lux per count, one of `6.4 1.6 0.4 0.1` (default 0.1) |
| `in_illuminance_integration_time` | seconds per reading, writable, default 0.094720 |
| `in_proximity_raw` | reflected infrared, higher is closer |
| `in_proximity_scale`, `in_proximity_integration_time` | as above |

Illuminance in lux is `raw * scale`. At the same light level the product stays constant across scales:

| Scale | Raw | Raw x scale |
|-------|-----|-------------|
| 0.1 | 315 | 31.5 |
| 0.4 | 78 | 31.2 |
| 1.6 | 19 | 30.4 |
| 6.4 | 4 | 25.6 |

The same holds in bright light: a phone flashlight held still against the glass gave ~16000-20900 raw at scale 0.1 and ~3700-4400 at scale 0.4. The raw value is not limited to 12 bits; the STK3311 has a 16-bit light register, so 65535 is the likely ceiling (?), but that was not reached. Scale 0.1 is enough for indoor light. The absolute lux values were not checked against a reference meter (?).

Measured response:

| Situation | Illuminance raw (scale 0.1) | Proximity raw |
|-----------|-----------------------------|---------------|
| room light, an earlier test in a brighter room | ~217 | ~12 |
| room light, curtains closed, lamps on | 13 to 25 | |
| dim room, some light | 5 | |
| dark room at night, display on at its dimmest | 0 and 1, alternating | |
| sensor covered by a hand | down to 4 | up to 494 |
| phone flashlight against the glass | up to 20900 | |
| hand ~5 cm away | | ~21 |
| hand moving closer | | 10 to 271 |

The integration time can be set from 0.000185 to 6.06 s. A longer time should give a proportionally higher raw value, but in the dim room 0.76 s still gave 5 raw (8x the default time, ~40 expected) and 1.5 s gave 11. The cause is unknown (?). `clockd` leaves the default.

Proximity only reacts within a few centimetres, so it suits a "hand over the clock" gesture rather than presence detection.

The clock display's own light barely reaches the light sensor. In room light (~68 lux) the reading was 682 raw with the brightness byte at `ff` (full) and 679 with it at `01` (off); in a dark room it was 15 raw with every segment lit at `ff` and 14 with the display off. The effect is at most one count.

## Accelerometer (mir3da)

MiraMEMS accelerometer, exposed as input device `accelerometer` (`/dev/input/event1`) with `ABS_X`, `ABS_Y` and `ABS_Z`, range -2048 to 2048. At rest the vector length is ~520, so 1 g is ~512 counts and the advertised range is ±4 g. Shaking the clock hard reached 2017 counts (~3.9 g) on X and -1936 on Z without clipping, so the range is at least that. The driver polls continuously (`poll_delay` 1) and sends ~120 reports per second.

Driver files in `/sys/devices/virtual/input/input1/`: `axis_data` (current `x=..;y=..;z=..`), `enable` (1), `poll_delay` (1), `direction_remap` (0), `primary_offset` (a stored calibration of the upright position, `x=506 ,y=-21 ,z=-113`).

Axes as seen from the front, measured by tilting the clock:

| Axis | Positive direction | Evidence |
|------|--------------------|----------|
| X | up | upright: x = +508 |
| Y | right | left side down: y = +467, right side down: y = -505 |
| Z | back | tilted back: z = -426, tilted forward: z = +308 |

Standing upright gives z = -107, so the sensor (and probably the face) leans back ~12°.

Taps are visible as short spikes in the vector length:

| Action | Result |
|--------|--------|
| tapping the top of the case 3 times | 3 spikes about 1 s apart, after a longer one from setting the clock upright (?) |
| knocking on the table next to the clock 3 times | 3 spikes, ~0.14 s each, up to ~400 counts (~0.8 g) from the 1 g baseline |

Picking up or moving the clock gives longer and larger deviations, so a tap detector should look for short spikes only. The detector in `clockd` and its thresholds are in [daemon-internals.md](daemon-internals.md#tap-detection). At rest the vector length differs a little with the position, from ~499 counts on the left side to ~526 on the right side.

The driver only reports the axes that changed since the previous report. Values written to `/dev/input/event1` reach programs that read it, but an `ABS_X` value written with `sendevent` is usually merged into the driver's next report, which overwrites it before the `SYN_REPORT`. Writing the value and `SYN_REPORT` in a single `write()` (with `cmd/rawwrite`, 32 bytes) makes it a report of its own, which is enough to simulate a tap:

```
rawwrite /dev/input/event1 0000000000000000030000002003000000000000000000000000000000000000
```

## Audio

ALSA card 0 `AMLAUGESOUND` (Amlogic AXG audio) and card 1 `Loopback`. `/etc/asound.conf` (for `s420`) defines the routes:

| Function | ALSA device | Format |
|----------|-------------|--------|
| speaker | `hw:AMLAUGESOUND,2` (TDM-C), through `factory_volume` / `spkr_raw` | 2 channels, 48 kHz, `S32_LE` |
| microphones | `hw:AMLAUGESOUND,3` (PDM), in stock firmware through the dsnoop device `master` | 2 channels, 16 kHz, `S32_LE` in stock firmware; the device also gives 1 channel `S16_LE` directly, see [Microphones](#microphones) |
| echo cancellation and Assistant plumbing | card 1 Loopback (`tts_write`, `tts_read`, `write_to_gva`, `aplay_out`, `aux_in`) | |

The mixer has no hardware volume for the speaker. `Master` and `Mute` in `asound.conf` are softvol controls that are not in the output path; `Factory` is the softvol control on the speaker path. `Dummy Power` switches the amplifier through gpio-453 (`dummy_power_pin`), see [Speaker](#speaker). For the microphones, `PDM HCIC shift gain from coeff` works as a gain switch, see [Microphones](#microphones).

In stock firmware `cast_shell` holds the speaker device, and `mute_service` and `iot_audio_capture` share the microphones through the dsnoop device `master` (`ipc_key 28117`). Recording through `master` works while they run; `mic_read` (a dsnoop with a different `ipc_key`) fails with `Device or resource busy`.

```
arecord -D master -f S32_LE -c 2 -r 16000 -d 6 mic.wav
```

### Speaker

Tested with `aplay -D spkr_raw` and 2 second 1 kHz tones at -20 dBFS, with Cast stopped; -20 dBFS is already loud. Their levels, recorded with the clock's own microphones (`arecord -D master` running while `aplay` plays):

| Tone | 1 kHz level at the microphones |
|------|--------------------------------|
| left channel only | -45 dBFS |
| right channel only | -45 dBFS |
| both channels | -39 dBFS |

Both channels reach the single speaker at the same level, and together they add up to +6 dB, as two identical signals summed. `spkr_raw` passes both channels to the hardware unchanged (no `ttable`), so the summing happens after ALSA, in the TDM output or the amplifier (?).

The amplifier is switched with the `Dummy Power` mixer control:

- Setting it `off` sets gpio-453 `lo` immediately.
- Setting it `on` once sets gpio-453 `hi` only 2.3 to 2.7 s later. Sound comes out from that moment.
- Setting it `on` a second time sets gpio-453 `hi` at once (within 2 ms), and a tone comes out about 90 ms after the first write. Of that, about 70 ms is the amplifier itself, from the GPIO edge to full sound.
- Driver bug: the delayed job of the first `on` still sets gpio-453 `hi` when it ends, also after an `off` in between, while the control reads `off`. Setting `off` again after the delay fixes it.
- `cast_shell` switches `Dummy Power` on and off during boot; afterwards it stays `off` while idle. Stopped during its start, Cast can leave it `on`.

The delay is in the driver, not in the amplifier. In Lenovo's kernel source (`sound/soc/codecs/amlogic/dummy_codec_with_power.c`), `Dummy Power` is the only control of the codec on the speaker's link (TDM-C), and its power pin is `GPIOA_16` (gpio-453). Writing `on` while the codec's `inited` flag is 0 only schedules a delayed job and sets the flag; writing `on` while the flag is 1 sets the GPIO at once. `off` sets the GPIO low at once but does not cancel the job. The flag goes back to 0 when a stream on that link is closed. The source gives a delay of 280 ms; on the clock the job fired 2.27 to 2.71 s after the first write (polling `/sys/kernel/debug/gpio`, and in the kernel log), so the shipped kernel (firmware 1.56, newer than the 1.46 source) most likely uses a longer delay (?).

Measured with a test program that recorded the microphones while it played a 1 kHz tone at -40 dBFS (the "tone" is where it first rose 15 dB above the floor in 10 ms windows):

| Path | gpio-453 `hi` after | Tone at the microphones after |
|------|---------------------|-------------------------------|
| amplifier already on (only the 21 ms buffer of the test program) | already `hi` | 20 ms |
| one `on`, stream running | 2.61 s | 2700 ms |
| two `on` in a row, stream running | 0.7 to 0.8 ms | 90 ms (three runs) |
| two `on`, then open the device and write the tone | 1.7 to 1.8 ms | 90 ms (two runs) |

`amixer cset name="Dummy Power" on` twice does the same. With the amplifier on, the microphones picked up no hiss above the room noise (-84 to -86 dBFS, amplifier off, on, and on with a stream of zeros); nobody listened by ear. The clock has no current or power sensor, so the cost of keeping the amplifier on is not measured.

### ALSA from a static program

A static Go program without `libasound` can play through the kernel's ALSA interface, as `clockd` does:

- The kernel is arm64 with a 32-bit userspace, so ioctls go through the kernel's compat layer and take the 32-bit ARM layouts of `include/uapi/sound/asound.h` (from Lenovo's GPL archive, kernel 4.9.113). Compiled for 32-bit ARM, the sizes are: `snd_pcm_hw_params` 604 bytes (`SNDRV_PCM_IOCTL_HW_PARAMS` = `0xc25c4111`), `snd_pcm_sw_params` 104 (`SW_PARAMS` = `0xc0684113`), `snd_ctl_elem_value` 712 (`SNDRV_CTL_IOCTL_ELEM_WRITE` = `0xc2c85513`, the value union starts at offset 72 because of the 8-byte alignment of its 64-bit member).
- `hw:AMLAUGESOUND,2` (`/dev/snd/pcmC0D2p`) accepts `RW_INTERLEAVED` access, `S32_LE`, 2 channels and 48000 Hz, and took a period of 1024 frames with 4 periods (buffer 4096 frames). Plain `write()` on the device file plays interleaved frames; no `WRITEI_FRAMES` ioctl is needed. After an underrun or a drain, `write()` fails with `EPIPE` or `EBADFD` until `SNDRV_PCM_IOCTL_PREPARE`.
- `Dummy Power` can be written with `SNDRV_CTL_IOCTL_ELEM_WRITE` on `/dev/snd/controlC0` with the element id given by interface (mixer, 2) and name, without listing the elements first. An enumerated control such as `PDM HCIC shift gain from coeff` takes the index of its item at the same offset.
- `hw:AMLAUGESOUND,3` (`/dev/snd/pcmC0D3c`, the microphones) is opened read-only with the same ioctls. It offers `S16_LE`, `S24_LE` and `S32_LE`, 1 to 16 channels and 8 to 96 kHz (`arecord --dump-hw-params`). The driver rounds period sizes: 160 frames gave `EINVAL` from `HW_PARAMS`, 256 works. With `start_threshold` 1 in the software parameters, plain `read()` starts the stream and returns frames.

### Microphones

The two channels carry independent signals. In a quiet room the level is ~-85 dBFS. Talking near the clock gave ~-72 dBFS RMS, and talking louder gave ~-48 to -63 dBFS. 

Effect of the PDM mixer controls on a recording of the same speaker tone:

| Setting | Effect |
|---------|--------|
| `PDM HCIC shift gain from coeff` = `shift with -0x4` | +24 dB on the signal and on the noise floor (tone -45 to -21 dBFS, quiet room -83 to -61 dBFS) |
| `PDM Filter Mode` 0 to 4 | no measurable change in level |

The shift raises the signal and the noise equally, so it does not improve the signal-to-noise ratio, but it removes the need for gain in software. Stock firmware leaves it at `keep with coeff`.

Without the stock services, nothing holds the PDM device, so `hw:AMLAUGESOUND,3` can be opened directly, without the dsnoop device. Only one program can open it: a second `arecord -D hw:0,3` fails with `Device or resource busy`. It gives 16 kHz mono `S16_LE` straight from the hardware, the same signal as channel 0 of the 2-channel `S32_LE` recording (a tone measured -56.5 dBFS in both). The 16 bits are the top bits of the 32: at the stock gain setting the room noise is about 12 dB above the 16-bit floor, and with `shift with -0x4` it was at -60 dBFS. After the stream opens, the level falls from about -12.5 dBFS in the first 0.5 s to the floor only after about 2.5 s (16-bit mono recording), longer than the ~0.5 s spike in the 32-bit recordings below.

The speaker reaches the microphones strongly: a -40 dBFS tone arrives at -56.5 dBFS at the stock gain setting.

### Mute switch

The switch is on gpio-500 (AO bank pin 3): `lo` when unmuted, `hi` when muted. The kernel's `gpio_keypad` driver reports it as `KEY_POWER`, see [Buttons and mute switch](#buttons-and-mute-switch).

The switch silences the microphones without help from software. A soft 1 kHz tone from the speaker, recorded with `cast_shell`, `iot_audio_capture`, `mute_service` and `lenovo_alarm` all stopped:

| Switch | 1 kHz level |
|--------|-------------|
| off | -65 dBFS |
| on | not present (-100 dBFS); both channels identical |
| off again | -66 dBFS |

With the switch on, both channels are identical and only show the filter settling after the stream opens (a DC value that decays ~8 dB every 0.5 s). `gpio_keypad` only reads the pin, so the cut is most likely electrical (?). Confirming it would need a look at the board.

Every recording starts with this settling spike in the first ~0.5 s, muted or not.

`mute_service` opens `/dev/mem` and the microphone PCM, creates the `mic_state` uinput device that reports `KEY_MICMUTE`, and writes `/data/chrome/tmp/mic_mute_state`.

## Buttons and mute switch

Recorded with `getevent -lt`. The kernel reports only key down and key up with timestamps, no auto-repeat, so long presses have to be detected in software.

| Control | Input device | Key code |
|---------|--------------|----------|
| minus | `gpio_keypad` (`event0`) | `KEY_VOLUMEDOWN` (114) |
| plus | `gpio_keypad` (`event0`) | `KEY_VOLUMEUP` (115) |
| play | `gpio_keypad` (`event0`) | `KEY_MENU` (139) |
| alarm | `gpio_keypad` (`event0`) | `KEY_SETUP` (141) |
| mute switch | `gpio_keypad` (`event0`) | `KEY_POWER` (116): down while muted, up when unmuted |
| mute switch | `mic_state` (`event3`), created by `mute_service` | `KEY_MICMUTE` (248): down while muted, up when unmuted |

The keys come from the `gpio_keypad` node in the device tree (`key_name`: `mute alarm vol- vol+ play-pause`, polled every 20 ms):

| Key | Code | GPIO |
|-----|------|------|
| mute | 116 `KEY_POWER` | AO bank pin 3, gpio-500 |
| alarm | 141 `KEY_SETUP` | periphs pin 0, gpio-411 |
| vol- | 114 `KEY_VOLUMEDOWN` | periphs pin 6, gpio-417 |
| vol+ | 115 `KEY_VOLUMEUP` | periphs pin 7, gpio-418 |
| play-pause | 139 `KEY_MENU` | AO bank pin 7, gpio-504 |

The mute switch holds its state as a key that stays down, so read the current state with the `EVIOCGKEY` ioctl at startup instead of waiting for an event. Use `KEY_POWER` on `gpio_keypad`: the `mic_state` device only exists while `mute_service` runs.

`kFdrTrigger` (`event4`) and `aml_vkeypad` (`event2`) produced no events from any control.

Events written to `/dev/input/event0` with `sendevent` (for example `sendevent /dev/input/event0 1 116 1` and `sendevent /dev/input/event0 0 0 0`) reach programs that read the device, which is useful to test software without touching the clock. Send the matching key up afterwards.

## Night light

White PWM LED on the back. `/sys/class/leds/night_light/brightness` takes 0-255 and dims smoothly: 1 is barely visible, 255 is bright. Stock value is 0 (off).

It is a single channel, so brightness only, no colour. The device tree has one `pwm-leds` entry (`leds1`, label `night_light`) on PWM channel 1 of `ffd1b000.pwm`. The other channels of that controller, from `/sys/kernel/debug/pwm`:

| Channel | Use |
|---------|-----|
| pwm-0 | 32.768 kHz, 50% duty, always on. Probably the low-power clock for the WiFi/BT module (?) |
| pwm-1 | night light |
| pwm-2 | 32.768 kHz, 50% duty, always on. Probably the low-power clock for the WiFi/BT module (?) |
| pwm-3 | unused, no pin configured |

## Real-time clock

There is no battery-backed RTC. The only RTC is `rtc0`, Amlogic's virtual RTC `aml_vrtc` (device tree `init_date = 2015/01/01`), and no RTC chip sits on either I2C bus. It keeps the time across a reboot but not across a power cut; see [stock-firmware.md](stock-firmware.md#time) for the measurements.
