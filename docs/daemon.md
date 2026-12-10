# clockd

`clockd` (`cmd/clockd`) replaces the stock clock face and alarm clock. It stops Cast and the Lenovo services that drive the display, then shows the time and weekday, keeps the time synced and dims the display with the light sensor. It rings alarms through the speaker, shows the outside temperature, a weather icon and official weather warnings, and handles the buttons, the night light and tapping the clock to snooze. A web UI shows its status, edits the settings and alarms, sets up Wi-Fi and installs updates. A setup hotspot lets a phone set up Wi-Fi on a clock without a network. It can pair with Home Assistant, which then shows its sensors, buttons and alarms, and can play media and announcements on it. It works without Cast or Google's setup. It needs the internet only for a time server and, when a location is set, for the weather from Open-Meteo and the warnings from MeteoAlarm.

Installed, it starts at boot in place of Lenovo's updater. It can also run by hand over adb without being installed; a reboot then brings back every stock service. How each part works, and how it was verified, is in [daemon-internals.md](daemon-internals.md).

## Installing

With root over adb (see [access.md](access.md)), and `cfw` downloaded for your computer from the project's release page:

```
cfw install
```

`cfw` from a release downloads `clockd`, its two `/system` files and the [wake word](#wake-word) helper from the same release, and checks each against the release's `SHA256SUMS` before it changes anything on the clock. From the repository, `go run ./cmd/cfw install` builds `clockd` from the source instead, and installs the wake word helper only when `scripts/build_wakeword.sh` has built it. An archive can also be given: `cfw install clockd-wakeword.tar.gz`, a file or a download address. Without one, `cfw` says so and installs `clockd` only.

It installs:

| File | Content |
|------|---------|
| `/data/cfw/clockd` | the daemon |
| `/system/bin/clockd` | a fallback copy, used when the one on `/data` is missing (after a factory reset) or keeps failing |
| `/system/bin/ota` | the start script, `scripts/clockd_start.sh` |
| `/system/bin/ota.orig` | Lenovo's updater, the original `/system/bin/ota` |
| `/system/etc/dnsmasq.conf` | the setup hotspot's DHCP and DNS configuration, `scripts/dnsmasq.conf`, see [Reset and setup hotspot](#reset-and-setup-hotspot) |
| `/system/etc/dnsmasq.conf.orig` | the original, with DHCP only |
| `/data/cfw/bin/wakeword`, `/data/cfw/bin/wakeword-models/` | the wake word helper and its models, when an archive was found |

`/system/bin/ota` is what init runs as the `ota_service` service at every boot, as root, and starts again when it exits. Putting the start script there starts `clockd` at boot and keeps Lenovo's updater from running (see [stock-firmware.md](stock-firmware.md#updates)). `cfw install` refuses to install when `/system` does not have room for the copy with 4 MB to spare; `clockd` takes about 10.5 MB of the 26 MB free on a stock clock. It then restarts `ota_service`, so `clockd` runs at once; no reboot is needed.

Over adb on the network `cfw install` refuses to run while [developer access](#developer-access) is off on the clock, which it is before the first install: use USB for that.

When a download fails, for example because the release page needs a login, `cfw` stops before it changes anything. Download the files from the release page in a browser into one folder, with `SHA256SUMS`, and give that folder: `cfw -release <folder> install`.

The stock services still start at every boot, and `clockd` stops them: for the first seconds after boot the stock clock face shows, then `clockd`'s.

The start script restarts `clockd` when it exits. When `clockd` keeps failing (exiting with an error) soon after it starts, the script goes back to the previous binary that an [update](#updates) kept, and otherwise to the copy on `/system`. It also uses that copy when `/data/cfw/clockd` is missing. The rules are in [Start script](daemon-internals.md#start-script).

The log is `/data/cfw/clockd.log`: `clockd`'s own lines, and a line from the start script each time it starts `clockd` and each time `clockd` exits. At each start, a log larger than 1 MB is renamed to `clockd.log.old`, which replaces the previous one.

`stop ota_service` stops the start script and `clockd`, without the clean exit described under [Exit](#exit), and `start ota_service` starts them again.

### Uninstalling

```
cfw uninstall
```

stops `clockd` and undoes everything `cfw install` changed on `/system`:

- `/system/bin/ota` is Lenovo's updater again, from `ota.orig`, and `ota.orig` is removed.
- `/system/etc/dnsmasq.conf` is the stock file again, from `dnsmasq.conf.orig`, and `dnsmasq.conf.orig` is removed.
- `/system/bin/clockd` is removed.
- In `/data/cfw`, the `clockd` binaries are removed (`clockd`, `clockd.prev`, `clockd.failed` and an unfinished upload).

The rest of `/data/cfw` stays, so that a later install finds it: the settings and alarms, the web UI logins (`sessions.json`), the Home Assistant key (`homeassistant.json`), added wake words, the wake word helper and the log. `cfw uninstall -all` removes `/data/cfw` as a whole as well.

The stock services come back with the next reboot, with the Wi-Fi network kept. `clockd` writes the Wi-Fi network in the stock format, so the stock firmware uses it as it is; a `wpa_supplicant.conf.bak` from an earlier change of network can be left in `/data/wifi`.

After that, the stock firmware's own [factory reset](stock-firmware.md#factory-reset) (alarm and minus for 12 s) leaves nothing of `clockd`: it formats `/data`, which removes `/data/cfw` and `/data/wifi` with everything in them (measured on a stock clock), and `/system` is already stock. Whether that reset also checks or restores files on `/system` is not known (?); after `cfw uninstall` there is nothing of `clockd` left there either way.

That uninstalling puts the stock `ota` and `dnsmasq.conf` back byte for byte was checked with the bash scripts that `cfw` replaced (see [Start script](daemon-internals.md#start-script)). `cfw uninstall` itself, `-all`, and an uninstall followed by a stock reset have not been run on a clock yet (?).

What stays on purpose is root access: `factory_mode=0` in U-Boot's environment, which neither `cfw uninstall` nor a factory reset changes. It keeps adb as the way back. `cfw lock` (see [access.md](access.md#root-via-factory_mode)) sets it back to stock.

That is also the way back to Google: after uninstalling and rebooting, Cast and the Lenovo services run as before. `clockd` and Cast cannot run together, because Cast and its services own the speaker, the microphones, the status LEDs and the clock face. Whether Google still lets a clock with this 2022 firmware through its setup was not tested (?).

## Updates

The Update page of the [web UI](#web-ui) takes a new `clockd` binary in two steps. First the upload is checked and kept next to the binary as `/data/cfw/clockd.upload`. The page shows its size and SHA-256, to compare with the line for `clockd` in the release's `SHA256SUMS`, or with `sha256sum build/clockd` on the computer that built it. Install then moves it in place: `clockd` saves it as `/data/cfw/clockd`, keeps the running binary as `/data/cfw/clockd.prev`, and exits; the start script starts the new one 5 s later. Cancel removes the upload, and so does a start of `clockd`. A file that is not a static executable for 32-bit ARM is refused with HTTP 400 and changes nothing. The copy on `/system` is only changed by `cfw install`.

Over adb, `cfw push` (below) replaces `/data/cfw/clockd` as well, installed or not.

The same page takes the [wake word](#wake-word) helper, `clockd-wakeword.tar.gz`, in the same two steps. Install puts it in `/data/cfw/bin/` without a restart.

## Developer access

Root access (`factory_mode=0`, see [access.md](access.md)) opens two doors on the network: adb as root on port 5555, and a root shell over SSH on port 22. Both take anyone on the network, without a password. `clockd` keeps both closed unless the setting `developer_access` is on. It is off by default and after a [reset](#reset-and-setup-hotspot). With the setting off, the ways in are the web UI and adb over USB. adb over USB works either way.

The switch is the Developer access card on the Settings page of the [web UI](#web-ui). The Network card of the Status page shows the state: "off: adb over USB only" or "on: adb and SSH open on the network". Switching it on opens adb over the network and SSH within about 2 seconds. Switching it off closes them within a second; open adb and SSH sessions end, over USB too, and adb over USB is back about 2 seconds later. While the setting is on, both doors are open on the setup hotspot as well, whenever it runs (?).

While the setting is off:

- While `clockd` is not running, adb over the network is open: the stock `adbd` takes port 5555 back within seconds. That happens during the restart after an [update](#updates), after a crash, and after `cfw uninstall`. SSH stays closed until the next reboot starts `sshd` again.
- When `clockd` starts with the setting off, it restarts `adbd`, which drops adb sessions over USB for about 2 seconds.

A clock that ran an older build has no `developer_access` in its settings file yet, so the setting counts as off. The first start of a build with the setting then closes adb over the network. To open it again: log in to the web UI, switch Developer access on under Settings and save. That takes about a minute and needs no cable.

`cfw push` and `cfw install` refuse to run over adb on the network while the setting is off on the clock, because the `clockd` they start would cut that connection. Over USB they work in both states.

How the port is kept from `adbd` is in [Developer access](daemon-internals.md#developer-access).

## Building and running

From the repository, `go run ./cmd/cfw push` builds the binary, copies it to `/data/cfw/clockd`, stops a running `clockd` and starts the new one in the background. Over adb on the network this works only while [developer access](#developer-access) is on. With `clockd` installed, it stops `ota_service` before that start and starts it again after, so that the start script does not start the binary first, without the arguments:

```
go run ./cmd/cfw push            # normal logging
go run ./cmd/cfw push -debug     # also log every display write, light reading, key event, press and night light level
```

By hand, the same steps are:

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath \
    -ldflags="-s -w -X main.buildDate=$(date -u +%F)" -o build/clockd ./cmd/clockd
adb push build/clockd /data/cfw/clockd
adb shell 'cd /data/cfw && setsid nohup ./clockd >>clockd.log 2>&1 </dev/null & sleep 2'
```

The build date is used to recognise a clock that lost its time (see [Time validity](daemon-internals.md#time-validity)). Without `-X main.buildDate` it is 2026-01-01.

When `clockd` is installed, the start script waits while the one started by hand runs, and starts `/data/cfw/clockd` again when it exits.

`clockd` runs in the foreground and logs to standard error, with timestamps in UTC. Started as above, the log is `/data/cfw/clockd.log`. Without `-debug` it gets a few lines per hour, about four lines per weather update every 15 minutes, and a line per button press, tap, alarm, amplifier switch, login code shown, web UI login, announcement of the name and Home Assistant connection. With `-debug` it gets about three lines per second. `killall clockd` stops it.

## Settings

`/data/cfw/settings.json` is a JSON object with the settings and the alarms. When the file does not exist, `clockd` writes it with the defaults, so every key is there to edit. Keys missing from the file keep their default; an invalid value is logged and replaced by its default. Two kinds of error reject the whole file: a value of the wrong JSON type (for example `"1"` for `brightness_offset`), and an alarm with a time or repeat rule that cannot be read. A file that is not valid JSON is logged and rejected as well. The previous settings then stay in use. Unknown keys are ignored.

| Key | Type | Default | Meaning |
|-----|------|---------|---------|
| `time_format` | string | `"24h"` | `"24h"`, or `"12h"` with AM/PM |
| `time_zone` | string | `""` | IANA zone name, for example `"Europe/Amsterdam"`. Empty uses the zone of the location, and without a location the system zone, `/etc/localtime` |
| `time_server` | string | `""` | host name or address of an NTP server. Empty uses the server from DHCP if there is one, otherwise `pool.ntp.org` |
| `brightness_offset` | integer | `0` | shifts the brightness curve by this many steps, -9 to 9 |
| `display_off_below_lux` | number | `0.5` | turns the display off below this light level in lux, 0 to 50; 0 never does |
| `volume` | integer | `5` | alarm volume, also of the tone for + and -, 1 to 10, see [Volume](daemon-internals.md#volume) |
| `media_volume` | integer | `5` | volume of the [media player](#media-player), 1 to 10, on the same scale as `volume` |
| `snooze_minutes` | integer | `9` | snooze length, 1 to 60 |
| `ring_timeout_minutes` | integer | `15` | an alarm stops ringing by itself after this time, 1 to 120 |
| `night_light_level` | integer | `64` | night light brightness when switched on by holding minus, 1 to 255 |
| `wake_light` | boolean | `false` | fade the night light in before each alarm |
| `wake_light_minutes` | integer | `15` | how long the wake-up light fades in, 1 to 120 |
| `alarms` | list | 3 slots, `07:00`, `once`, off | the alarm slots, see [Alarms](#alarms) |
| `last_alarm` | string | absent | written by `clockd`: the time of the last alarm that rang, so that a restart does not ring it again |
| `location` | string | `""` | place name for the weather, for example `"Utrecht"`, or with a country code, `"Utrecht, NL"`. Empty: no weather and no weather warnings. See [Weather](#weather) |
| `location_query`, `location_place`, `location_latitude`, `location_longitude`, `location_country`, `location_time_zone` | string, number | `""`, `0` | written by `clockd`: the `location` text that was resolved, the place it was resolved to, its coordinates, ISO country code and time zone |
| `temperature_unit` | string | `"C"` | `"C"` or `"F"` |
| `weather_alerts` | string | `"auto"` | the warning icon for MeteoAlarm warnings: `"on"`, `"off"`, or `"auto"`, which is on for a location in the Netherlands and off elsewhere |
| `developer_access` | boolean | `false` | adb as root on port 5555 and a root shell over SSH on port 22, open to the network; see [Developer access](#developer-access) |
| `device_name` | string | `"luna"` | the clock's name on the network, `<name>.local`; see [The clock's name](#the-clocks-name) for the rules |
| `weather_entity` | string | `""` | a Home Assistant weather entity, such as `"weather.home"`, shown in place of Open-Meteo's weather. Empty uses Open-Meteo. See [Weather from Home Assistant](#weather-from-home-assistant) |
| `alert_entity` | string | `""` | a Home Assistant entity, such as `"binary_sensor.storm_warning"`, that lights the warning icon in place of MeteoAlarm. Empty uses MeteoAlarm |
| `wake_words` | list | `["okay_nabu"]` | the active [wake words](#wake-word), at most two, in the order of Home Assistant's Wake word selects; `[]` for none. Set from Home Assistant |
| `wake_word_sensitivity` | string | `"slightly sensitive"` | `"slightly sensitive"`, `"moderately sensitive"` or `"very sensitive"` |
| `wake_sound` | string | `"soft"` | the sound at the wake word: `"soft"`, `"rising"`, `"low"` or `"off"` |

Settings and alarms are changed in the [web UI](#web-ui), or by editing the file:

```
adb pull /data/cfw/settings.json
# edit settings.json
adb push settings.json /data/cfw/settings.json
```

`clockd` reloads the file within a second of a change; no restart is needed. It writes the file itself (see [Settings file](daemon-internals.md#settings-file)) when an alarm is changed with the buttons, a "once" alarm disables itself, a volume changes, an alarm rings (`last_alarm`), `location` is resolved (the `location_` keys), or [Home Assistant](#home-assistant) changes a setting or an alarm. A change from Home Assistant is saved at once, like one from the web UI. Only when Home Assistant changes something again within 5 seconds of its last save does the clock wait: it saves 5 seconds after that save, together with whatever came in between. A power cut in those seconds loses those changes.

The time zone is `time_zone` when set, otherwise the location's (`location_time_zone`), otherwise the system zone: what Cast's setup chose, and `America/Los_Angeles` after a factory reset (see [stock-firmware.md](stock-firmware.md#time)). Any IANA zone name works.

The stock `sntpd` syncs with `time.google.com`, hard-coded. With `time_server` empty, `clockd` uses the NTP server announced by DHCP. The clock's `dhcpcd` does not ask for one (?, see [Time server](daemon-internals.md#time-server)), so that only works when the DHCP server sends it unasked. Otherwise it uses `pool.ntp.org`, the [NTP Pool Project](https://www.ntppool.org/), run by volunteers. A local server (a router or Home Assistant) is the most private choice.

## Web UI

`clockd` serves a web UI on port 80, at `http://luna.local/`. When the name does not work, use `http://<address>/`, where the address is the one the clock got from DHCP (shown by the router, or by `adb shell ip addr show wlan0`). See [The clock's name](#the-clocks-name).

The pages are plain HTML with one stylesheet, all embedded in `clockd`; nothing is loaded from the internet. The forms work without JavaScript; the status page uses a few lines of it to refresh its values.

| Page | Path | Shows and sets |
|------|------|----------------|
| Login | `/login` | the 4-digit code shown on the clock, see [Login](#login) |
| Status | `/` | the values below, refreshed every 2 s |
| Settings | `/settings` | every key of the settings file except the alarms, `last_alarm` and the `location_` keys; the place that `location` was resolved to is shown under it |
| Alarms | `/alarms` | each alarm slot: time, on or off, the weekdays it repeats on, and silent; the number of slots, 1 to 10 |
| Wi-Fi | `/wifi` | the network the clock is connected to, the signal and the address; a form to join another network, see [Wi-Fi](#wi-fi) |
| Home Assistant | `/homeassistant` | pairing with Home Assistant, see [Home Assistant](#home-assistant); the installed wake words and a form to add one, see [Your own wake word](#your-own-wake-word) |
| Update | `/update` | the running binary and its build date; a form to upload a new binary, see [Updates](#updates) |

Each page groups its values into cards, in one column on a phone and two on a wide screen. The settings page has one form with one Save button below the cards:

| Card | Settings |
|------|----------|
| Clock | `time_format`, `time_zone`, `time_server` |
| Display | `brightness_offset`, `display_off_below_lux` |
| Sound | `volume`, `media_volume`, `snooze_minutes`, `ring_timeout_minutes` |
| Night light | `night_light_level`, `wake_light`, `wake_light_minutes` |
| Weather | `location`, `temperature_unit`, `weather_alerts` |
| Network | `device_name`, see [The clock's name](#the-clocks-name) |
| Developer access | `developer_access` |

On the alarms page each slot is a card with a switch for on or off in the top right corner, the time, a row of seven chips, one per weekday, that are filled while ticked, and a Silent switch. The number of slots and the Save button are below the cards. The `wake_light` setting is a switch. A saved form shows "Saved." at the bottom of the screen, above the cards, for a few seconds. The colours follow the browser's light or dark mode, and the animations other than that message are left out when the browser asks for reduced motion.

The status page has five cards:

| Card | Shows |
|------|-------|
| Clock | the time and whether it is valid, the last sync and the time zone |
| Network | the Wi-Fi signal, the setup hotspot, the count of wrong login codes since the last login and whether developer access is on |
| Sensors | the light level and brightness, the proximity and accelerometer readings, the buttons held and the mute switch |
| Alarm and light | the night light and the ringing or snoozed alarm |
| Weather | the location, the weather and the weather warnings |

A value that changes is briefly highlighted. Three readings get a word after the number:

| Row | Word |
|-----|------|
| Wi-Fi signal | excellent from -50 dBm, good from -60 dBm, fair from -70 dBm, bad below that |
| Proximity | something near from 20, nothing near below; a hand about 5 cm from the top of the glass reads about 21 |
| Accelerometer | upright, upside down, on its left side, on its right side, on its back or on its face, when the clock is within about 45 degrees of that position; tilted otherwise |

`/status.json` gives the same values as JSON. Where each value comes from is in [Web UI](daemon-internals.md#web-ui). Below the values the page names Open-Meteo and MeteoAlarm as the sources of the weather and the warnings, with their licence, CC BY 4.0.

A form is checked with the same rules as the settings file, but an invalid value rejects the whole form instead of being replaced by its default: the page lists the problems and returns HTTP 400. Both pages keep what was entered. An accepted form is saved to the settings file, applied at once and [logged](daemon-internals.md#web-ui). The settings page changes only the keys it shows and the alarms page only the alarms. Each form carries a hidden snapshot of the values the page was loaded with, and only fields that differ from that snapshot are saved, so a change made with the buttons after the page was loaded (the volume, the button alarm) survives a save, unless the form changed that same field. On the alarms page an alarm with no weekday ticked rings once; slots added by raising the number of alarms start at 07:00, off.

While the time is not valid, for example after a power cut on a network without internet access, the status page offers a button that sets the clock to the browser's time. It needs JavaScript, and is only there when the page was loaded while the time was not valid. The time then counts as valid, and `clockd` keeps trying its time server. The request is refused while the time is valid, so a browser with a wrong clock cannot change a synced time. A time before the build date or more than 10 years after it is refused too.

### The clock's name

The clock has a name on the network, `luna` unless it is changed. It answers to `<name>.local` with multicast DNS (mDNS), which computers and phones use to find devices on the local network without a DNS server. It also announces the web UI as a web site (`_http._tcp`), so programs that list the services on a network show it.

- The name is the `device_name` setting: Name in the Network card of the Settings page. It takes lowercase letters, digits and hyphens, at most 31 characters, and no hyphen at the start or the end. Capitals typed in the form are made lowercase.
- A change works at once. The clock tells the network to forget the old name and announces the new one, and the Settings page shows the new address under the field.
- Two clocks on one network need two names. The clock does not check whether a name is taken.
- A browser keeps the [login](#login) per host name. So `luna.local`, the address and a new name each need their own login.
- The name is not announced on the [setup hotspot](#reset-and-setup-hotspot). There the clock is at `http://192.168.255.249/`.

Opening `luna.local` from a phone or a computer on the same network was not tried yet (?). The answers were checked with `dig` and on the clock itself, see [mDNS](daemon-internals.md#mdns).

### Login

The pages need a login, which proves that the person at the browser can see the clock. Opening a page in a browser without one leads to the Login page. The clock then shows a 4-digit code on its time digits alone, at full brightness, with every icon off, and the night light breathes to draw attention to it. The code stays on the display while the page is open and goes away about 3 seconds after the page is closed, or at once when the clock is tapped; a page without JavaScript keeps it for a minute. A code that was typed still works for 5 minutes after it was shown. Entering the code logs the browser in for 7 days from its last visit. There is no password to remember or to store. A Logout button at the right end of the navigation ends the login. The page after it has a Show code button, so logging out does not put a code on the display.

- The code is good for 5 minutes and 3 tries, and the page says how many tries are left. After 3 wrong tries, or after 5 minutes, the page shows a new one. At most 10 codes are shown per hour; beyond that the page says to wait, or to hold play.
- After 5 wrong codes in total the login locks: no codes are shown and none are taken, and the page says so. Holding play on the clock for 2 seconds unlocks it, clears the count and shows a fresh code. That works whether the login is locked or not, so the person at the clock is never shut out. A short press on play still pauses and resumes media. A correct code clears the count as well, and the status page shows it under Wrong codes.
- No code is shown while the digits are in use at the clock, in [set mode](#set-mode) or during the reset countdown; the page then says the clock is busy. The code shows at full brightness, also when the display is off because of `display_off_below_lux`.
- Only a page load by a browser shows a code at once. Any other request, such as `curl` or a network scanner, gets a Show code button instead, so the clock does not light up for every probe. Anyone on the network can press that button or load the page, and so put a code on the digits in place of the time for up to 5 minutes. The limit of 10 codes per hour bounds that.
- Logins survive a restart and an update: they are kept in `/data/cfw/sessions.json`, with the count of wrong codes. A [reset](#reset-and-setup-hotspot) logs every browser out.

What the login does and does not cover:

- On the network, the only page reachable without a login is the Login page; everything else, the status values included, needs one.
- A form post that a browser sends from another web site is refused (HTTP 403), so a web page cannot change the clock through a visitor's browser.
- The pages are plain HTTP, so the code and the login cookie cross the Wi-Fi network without encryption of their own. Someone who can read that network's traffic could take them.
- Root access would open adb as root on port 5555 and passwordless root over SSH to the network, with no login at all. `clockd` keeps both closed unless [developer access](#developer-access) is switched on, and while it is on they are open to everyone on the network.
- While the [setup hotspot](#reset-and-setup-hotspot) runs, anyone in range can join it. On the hotspot the clock serves only the Login and Wi-Fi pages, with the code on the display the whole time. So whoever can join the hotspot and see the display can set the clock's network, which is what the hotspot is for.

## Display

| Part | Shown |
|------|-------|
| time digits | hours and minutes. In 24-hour format with a leading zero (`07:05`), in 12-hour format without (` 7:05`) |
| colon | lit for the first half of every second |
| AM, PM | in 12-hour format |
| weekday | the icon of the current day |
| mic muted | while the mute switch is on |
| alarm | while any alarm is enabled; blinking while an alarm rings or is snoozed |
| temperature digits, °C or °F, minus, hundreds | the current temperature at the location, see [Weather](#weather) |
| weather icons | sun, cloudy, fog, rain, snow, thunderstorm and wind, see [Weather](#weather) |
| warning | while a weather warning is in force, see [Weather](#weather) |

Until the time is valid, the digits show `--:--` with a steady colon, and no weekday, AM/PM, temperature or weather icons. The digits also show the button alarm while it is being set (see [Set mode](#set-mode)). For 3 s after a button press they show a message: the button alarm's time after the alarm button, and the volume (for example `   5`, right-aligned, no colon) after + or -. The [login](#login) code takes the place of the time and of these messages while it is shown, without colon or AM/PM. Set mode and the reset countdown take precedence over it. While the clock waits for [Home Assistant](#home-assistant) to pair, the digits show `PAIr` in the same way, unless a login code shows.

The brightness follows the light sensor along a fixed curve (see [Brightness](daemon-internals.md#brightness)), shifted by `brightness_offset`.

In the dark the display turns off. A tap on the clock or a button press shows it for 10 s. It also shows while an alarm rings, in set mode and during the reset countdown, but not while an alarm is snoozed.

The display turns off below 0.5 lux by default. Set `display_off_below_lux` to 0 to keep it on. A settings file from an older version of `clockd` keeps the value it has, usually 0; change it on the Settings page.

## Buttons

### While no alarm rings

| Button | Effect |
|--------|--------|
| alarm, short press | switches the button alarm (slot 1) on or off; its time is shown for 3 s, with the alarm icon showing the new state |
| alarm, long press (2 s) | [set mode](#set-mode) for the button alarm |
| +, - | alarm volume up or down by one; the level is shown for 3 s and a short tone plays at that level |
| +, - while media plays or is paused | [media volume](#media-player) up or down by one, shown for 3 s, without the tone |
| minus, long press (2 s) | night light on (at `night_light_level`) or off |
| play, short press | pauses or resumes the [media player](#media-player); nothing while no media plays |
| play, long press (2 s) | unlocks the web UI [login](#login) and shows a fresh code |
| alarm and minus, held 12 s | [reset](#reset-and-setup-hotspot); the digits count down from 12 while both are held, and releasing either one before 0 cancels it |

The volume tone comes from the speaker about 0.1 s after the press (see [Amplifier](daemon-internals.md#amplifier)).

The night light and the reset share the minus button. Pressing alarm and minus within 2 s of each other leaves the night light as it is. Minus held alone for 2 s switches the night light first; pressing alarm after that still starts the reset countdown. Both were checked with unit tests, not on the clock.

### Set mode

1. The hours blink. + and - change them by one, play confirms.
2. The minutes blink. + and - change them by one, play confirms.
3. The weekday icons blink and show the repeat rule: one day (once, the day the alarm will ring), Monday to Friday (weekdays), Saturday and Sunday (weekend), or all seven (daily). + and - cycle through these four, play confirms. An alarm with another set of days from the file keeps it unless + or - is pressed.

After the third confirmation the alarm is saved and switched on, with sound: set mode switches [silent](#alarms) off. A short press on alarm, or 30 s without a press, leaves set mode without saving. In 12-hour format the hours show with AM or PM. Holding a key does not repeat it.

### While an alarm rings

| Action | Effect |
|--------|--------|
| alarm, short or long press | dismiss |
| tapping the clock | snooze for `snooze_minutes`; while no alarm rings, a tap dismisses a [login](#login) code on the display |
| other buttons | nothing |

While an alarm is snoozed, the alarm button dismisses it and the other buttons work as usual.

## Alarms

An alarm has a time (`"HH:MM"`, 24-hour), a repeat rule, an enabled flag and a silent flag:

```
"alarms": [
  {"time": "06:45", "repeat": "weekdays", "enabled": true, "silent": false},
  {"time": "09:30", "repeat": "weekend", "enabled": false, "silent": true},
  {"time": "07:00", "repeat": "mon,wed,fri", "enabled": false, "silent": false}
]
```

A silent alarm rings without a sound, so that a [Home Assistant](#home-assistant) automation on the alarm event can play something else. Everything else works as for any alarm: the display, the wake-up light, snooze, dismiss, the time-out and the events in Home Assistant. `silent` is `false` when it is missing from the file.

| `repeat` | Rings |
|----------|-------|
| `once` | at the next time the clock reaches the alarm time, then the alarm disables itself |
| `weekdays` | Monday to Friday |
| `weekend` | Saturday and Sunday |
| `daily` | every day |
| a list such as `mon,wed,fri` | on those days (`sun`, `mon`, `tue`, `wed`, `thu`, `fri`, `sat`) |

The list is a set of slots: 3 by default, as many as the file has, at least 1. Slot 1 is the button alarm, the one the buttons switch and set; the others are edited in the [web UI](#web-ui) or the file. The web UI offers up to 10 slots.

- Alarms ring only while the time is valid. An alarm whose time passed while it was not valid is not rung afterwards.
- A restart of `clockd` does not miss an alarm in the minute of the restart, and does not ring an alarm that already rang.
- Disabling or removing the ringing or snoozed alarm in the settings does not stop it; the alarm button does.
- How clock steps, time zone changes and daylight saving time affect alarms is in [Alarm scheduling](daemon-internals.md#alarm-scheduling).

### Ringing

The alarm sound is a chime generated by `clockd` itself: a rising three-note arpeggio, repeated every 2 seconds.

- The sound starts at the alarm time and rises from quiet to the set volume over the first 30 s.
- A tap on the clock snoozes: the sound stops, and after `snooze_minutes` it rings again, rising from quiet again. Snoozing can be repeated.
- The alarm button dismisses it.
- Ringing stops by itself after `ring_timeout_minutes`, counted from the start of each ringing (so also after a snooze).
- A snooze is not kept across a restart of `clockd`.
- A silent alarm plays no sound at all, also after a snooze. Whether an alarm is silent is fixed when it starts to ring: changing `silent` while it rings or is snoozed takes effect at its next ring.
- An alarm with sound pauses the [media player](#media-player) when it starts to ring. The media stays paused through snoozes and resumes when the alarm is dismissed or stops by itself. A silent alarm leaves the media playing.
- When an alarm comes due while another one rings or is snoozed, the new one takes over. It plays the chime if either of the two has sound. Of two alarms set to the same minute, only one rings, and one with sound goes first.

## Weather

With `location` set, `clockd` shows the current temperature and weather at that place, and lights the warning icon while an official weather warning is in force there. Without a location the temperature and weather icons stay blank.

`clockd` looks the place name up with Open-Meteo's geocoding and takes the first result; a name followed by a comma and a two-letter country code, such as `Bergen, NL`, only searches that country. The settings page shows the place it found under the `location` field, and the status page in its Location row, so a wrong match can be corrected with a more precise name or a country code. When `location` changes, the weather and warnings are dropped until the new name is found; until then the previous place and its time zone stay in use. A name that is not found is logged and tried again every 15 minutes.

- The temperature is rounded to whole degrees, in °C or °F (`temperature_unit`). It is blank when there is no data, or when the last answer is an hour old or older.
- The weather icons follow the weather code, and the wind icon a strong wind (see [Current weather](daemon-internals.md#current-weather)).
- The warning icon is lit while a yellow, orange or red MeteoAlarm warning for the location has started and not expired. `weather_alerts` is `"auto"` by default, which is on only in the Netherlands. Where the feed gives areas as polygons, the location is tested against them; elsewhere a warning is only found where the feed's area name matches the place name, which works for some places and not for others, see [MeteoAlarm](daemon-internals.md#meteoalarm).

With a weather entity or an alert entity set, [Home Assistant](#weather-from-home-assistant) supplies the weather or the warnings instead.

## Night light

- Holding minus for 2 seconds switches it between off and `night_light_level`. Earlier versions of `clockd` used a short press on play.
- Wake-up light: with `wake_light` on, the light fades in over `wake_light_minutes` before each enabled alarm, up to full brightness. It stays at full brightness while the alarm rings or is snoozed, and goes back to the state set with minus when the alarm is dismissed or stops by itself.
- When both apply, the brighter one wins.
- While a [login](#login) code shows, the light breathes, from off to full brightness and back every 3 seconds, and goes back to the state above when the code goes.

## Home Assistant

The clock can join [Home Assistant](https://www.home-assistant.io/) through Home Assistant's own ESPHome integration. It then shows up there as one device with the clock's sensors, buttons and alarms. Nothing needs to be installed in Home Assistant, and no key needs to be copied.

To pair:

1. Open the Home Assistant page of the [web UI](#web-ui) and press Pair. For 5 minutes the clock shows `PAIr` on its digits and waits for Home Assistant.
2. In Home Assistant, open Settings, then Devices & services. The clock should show up as discovered, under its [name](#the-clocks-name) (?). Press Add.
3. Home Assistant adds the device and gives the clock a key. `PAIr` goes away, and the web UI page says Paired.

If the clock does not show up as discovered, add it by hand within the 5 minutes: Add integration, ESPHome, and enter the clock's address as the host, with port 6053. Its name, `luna.local`, should work there as well (?).

In Home Assistant the device is named after the clock, made by Lenovo, model Smart Clock Essential. Its firmware is the build date of `clockd`, and its Visit link opens the web UI. It has a [media player](#media-player) and these sensors and events:

| Entity | Type | What it shows |
|--------|------|---------------|
| Illuminance | sensor, lux | the light level. A new value comes when the light changes by at least 0.2 lux and a tenth, at most every 10 seconds |
| Mute switch | binary sensor | on while the mute switch is set to mute |
| Alarm button, Play button, Plus button, Minus button | event | `press`: the button was pressed and let go within 2 seconds. `hold`: the button was held for 2 seconds. `hold` comes after the 2 seconds, while the button is still down |
| Tap | event | `tap`: the clock was tapped, the same tap that snoozes an alarm |
| Alarm | event | `ringing`: an alarm starts to ring, and again when a snooze is over. `snoozed`: a tap snoozed it. `dismissed`: the alarm button stopped it. `timeout`: it stopped by itself after `ring_timeout_minutes` |
| Alarm ringing | binary sensor | on while an alarm rings, off while it is snoozed and when it stopped |
| Ringing alarm | sensor | the number of the alarm that rings or is snoozed, 0 when none does. It is set before the `ringing` event is sent, so an automation started by that event can read which alarm it is. Home Assistant shows the number as `2.0`: compare it with `| int` in a template |
| Time synced | binary sensor, diagnostic | on when the clock synced its time with the time server (`time_server`, see [Settings](#settings)) in the last 3 hours. It syncs every hour |
| Wi-Fi signal | sensor, dBm, diagnostic | the strength of the Wi-Fi signal, read once a minute. A new value comes when it changes by 3 dB or more |
| Weather warning | sensor (text) | the headlines of the weather warnings in force, the ones that light the warning icon, separated by `; ` and cut to 255 characters; `none` when there is none. With an alert entity set, the text of that entity (see [Weather from Home Assistant](#weather-from-home-assistant)). See [Weather](#weather) |

For an event entity, Home Assistant shows the time of the last event as its state, and the event's type in the attribute `event_type`.

A button gives its event whatever the clock does with the press. For example, the alarm button that dismisses an alarm gives `press` as well as the alarm's `dismissed`. Two buttons pressed together give no event, so the [reset](#reset-and-setup-hotspot) gives none.

An event that happens while Home Assistant is not connected is lost: Home Assistant does not get it later. So an automation that waits for `dismissed` after `ringing` can wait forever, for example when the clock restarts while an alarm rings. Use the Alarm ringing sensor for that: it always shows what the clock does now. When the clock reconnects, Home Assistant sets the Alarm event entity from unavailable back to its last event, so a trigger on any state change of that entity runs then too: give such a trigger `not_from: unavailable`.

The device also has these controls:

| Entity | Type | What it does |
|--------|------|--------------|
| Night light | light with brightness | switches the night light on and off, as holding minus does. The brightness is `night_light_level` and is saved |
| Brightness offset | number, -9 to 9, configuration | `brightness_offset` |
| Display off below | number, 0 to 50 lux in steps of 0.1, configuration | `display_off_below_lux` |
| Volume | number, 1 to 10, configuration | `volume` |
| Time format | select, `24h` or `12h`, configuration | `time_format` |
| Temperature unit | select, `C` or `F`, configuration | `temperature_unit` |
| Weather alerts | select, `auto`, `on` or `off`, configuration | `weather_alerts` |
| Alarm 1 time, Alarm 2 time, ... | time | the alarm's time. Seconds are ignored |
| Alarm 1, Alarm 2, ... | switch | the alarm on or off |
| Alarm 1 repeat, Alarm 2 repeat, ... | select: `once`, `weekdays`, `weekend`, `daily`, `custom` | the alarm's repeat rule, see [Alarms](#alarms) |
| Alarm 1 silent, Alarm 2 silent, ... | switch | the alarm rings without a sound, see [Alarms](#alarms) |

Home Assistant lists the configuration entities in their own section of the device page.

- Each control changes the same setting as the web UI, with the same rules. A value the clock does not take, such as a volume of 2.5, changes nothing, and Home Assistant keeps showing the clock's value. The clock's log says why.
- A setting changed anywhere else, in the web UI, with the buttons or in the settings file, shows in Home Assistant within a second.
- The night light entity shows the state set with minus, not the light itself. The [wake-up light](#night-light) and the breathing during a login code work as before, and the light shows the brighter of them, so the entity can be off while the light is on.
- Alarm 1 is the button alarm: the alarm button switches it on and off, and [set mode](#set-mode) sets it. Set mode also switches its silent switch off, because an alarm set at the clock should be heard; the alarm button leaves it as it is.
- An alarm set to `once` switches itself off when it rings, and its switch goes off in Home Assistant.
- `custom` means a set of weekdays that is none of the other rules, such as `mon,wed,fri`. Such sets are made on the alarms page of the web UI. Choosing `custom` in Home Assistant changes nothing.
- There is one set of alarm entities per alarm slot. When the number of slots changes in the web UI, Home Assistant reconnects to the clock and lists the entities again. For about 5 seconds every entity of the clock shows as unavailable. The entities of a removed slot are removed from Home Assistant, and automations that use them stop working. Adding the slot again brings them back under the same names.

### Media player

The Media player entity plays audio that Home Assistant sends: a file from Home Assistant's media browser, a URL given to the `media_player.play_media` action, such as an internet radio station, and announcements (`announce: true`). Home Assistant converts all of it to FLAC at 48 kHz with its own ffmpeg before the clock gets it, so whatever that ffmpeg reads works. The clock itself plays only FLAC at 48 kHz.

- Play, pause, stop, volume and mute work from Home Assistant, and the player shows playing, paused or idle. An announcement shows as playing.
- The volume is `media_volume`, 1 to 10, separate from the alarm volume. Home Assistant shows it as 10 % to 100 %, and a volume set there is rounded to the nearest step; 0 gives 1. Mute is not saved: a restart of `clockd` unmutes.
- Play after a pause goes on where the media stopped. The clock keeps the connection to Home Assistant open while paused, because it cannot open the same media again. During a long pause a radio station may stop sending to Home Assistant (?); the clock then plays what it had received and goes idle.
- An announcement pauses the media, and the media goes on right after it.
- When the stream ends or breaks off, the player goes idle once the audio it got has played. A stream that stops sending plays silence for 10 seconds first. The clock does not try again.
- The play button pauses and resumes; + and - change `media_volume` while media plays or is paused. See [Buttons](#buttons).
- An alarm with sound pauses the media while it rings and while it is snoozed, and the media goes on when the alarm is dismissed or stops by itself. A silent alarm does not pause the media. Media sent during the alarm waits for it too. An announcement waits while the alarm rings and plays during a snooze. See [Ringing](#ringing).
- A restart of `clockd` stops the media; Home Assistant then shows the player as idle.

Music Assistant should be able to use the clock as a player (?): it reads the format the clock lists from Home Assistant and sends one endless FLAC stream to it. That was read in Music Assistant's source, not tried.

### Voice assistant

The clock is a voice satellite for Home Assistant's [Assist](https://www.home-assistant.io/voice_control/): it listens for a wake word, and Home Assistant can speak through it, ask it questions and hear the answers through the clock's microphones. When the clock connects, Home Assistant adds an Assist satellite entity for it, two Assistant selects, two Wake word selects and a Finished speaking detection select. The wake word needs a separate helper program; see [Wake word](#wake-word).

To set it up:

1. Make an Assist pipeline in Home Assistant with speech-to-text and text-to-speech (Settings, Voice assistants). Home Assistant Cloud works, or a local Whisper and Piper; see Home Assistant's guide [Create a local voice assistant](https://www.home-assistant.io/voice_control/voice_remote_local_assistant/).
2. On the clock's device page, choose that pipeline in the Assistant select. `preferred` uses the pipeline marked as preferred in Home Assistant.

What it does:

- `assist_satellite.announce` plays a message or a media file on the clock. Home Assistant plays a short chime first, unless the action has `preannounce: false`.
- `assist_satellite.start_conversation` plays a message and then listens, and Home Assistant answers what it heard. Home Assistant refuses this action when the pipeline uses its own built-in conversation agent; it needs an AI conversation agent.
- `assist_satellite.ask_question` plays a question, listens, and gives the answer it heard to the automation. When the clock cannot listen (an alarm rings, the microphones are muted, the play button was pressed), the action ends at once with the error "No answer received from the satellite".
- When the answer is itself a question, the clock listens again for the reply.

There is no button to start talking: the wake word starts a conversation.

The status LEDs show what the voice assistant does:

| LEDs | Meaning |
|------|---------|
| all four on, blue | listening; the brightness follows the sound at the microphones |
| one light moving from left to right | Home Assistant works on the answer |
| all four, rising and falling | the clock speaks; the brightness follows the speech |
| all four red for 1 second | something went wrong: Home Assistant is not connected or reported an error, or the microphones are muted |
| off | idle |

- Media that plays pauses while the clock listens and speaks, and goes on afterwards.
- Replies and announcements play at the media volume (`media_volume`).
- The play button ends a conversation or an announcement.
- An alarm with sound ends a conversation or an announcement as soon as it rings. While it rings, the clock refuses announcements and conversations; during a snooze they work. A silent alarm does not get in the way.
- With the mute switch set to mute, the microphones hear nothing. A conversation that listens ends with the red light, and `start_conversation` plays its message and then shows the red light instead of listening. Announcements still play.
- The clock keeps the microphones open while Home Assistant is connected, so that they are ready when a conversation starts. Their sound leaves the clock only while the LEDs show listening.
- When Home Assistant goes away during a conversation, the conversation ends with the red light.

### Wake word

Say the wake word, wait about half a second, then ask the question. The clock plays a short sound, the LEDs light up blue, and Home Assistant listens. The clock does not listen while its sound plays, so a question that follows at once loses its first word. With the wake sound off, the question can follow at once.

The clock knows two wake words: Okay Nabu and Hey Jarvis. Okay Nabu is trained on English, Dutch, French, German, Italian, Spanish and Swedish speech, Hey Jarvis on English. Up to two can be active at once, each with its own assistant (pipeline).

The wake word needs a helper program with the wake word models, `clockd-wakeword.tar.gz`. It is a separate download, not part of `clockd`. To install it in the web UI:

1. Open Update and choose `clockd-wakeword.tar.gz`.
2. Press Upload. The page shows the file's SHA-256.
3. Check that it matches the one published with the file, then press Install.

The clock listens within a few seconds, without a restart. Over adb, `cfw wakeword` does the same: it installs the archive of its own release, or the one given as a file or download address (`cfw wakeword clockd-wakeword.tar.gz`). `cfw install` installs it as well.

To build the file yourself on Linux, run `scripts/build_wakeword.sh`. It needs `curl` and the cross compiler `g++-arm-linux-gnueabihf` of Ubuntu or Debian, takes about 10 minutes on two cores, and writes `build/clockd-wakeword.tar.gz`, which `go run ./cmd/cfw install` and `go run ./cmd/cfw wakeword` in the repository install without further arguments.

Without the helper the clock works as before; only the wake word is off. The Home Assistant page of the web UI then says so, and the Wake word selects in Home Assistant stay unavailable.

To choose the wake words, open the clock's device page in Home Assistant:

1. Wake word: the first wake word. Assistant: the pipeline it starts.
2. Wake word 2 and Assistant 2: a second wake word with another pipeline, for example one in another language.

"No wake word" switches one off. The clock keeps the choice (`wake_words` in the settings), also while Home Assistant is away. After the install the clock listens for Okay Nabu. Right after pairing, the first Wake word select can show "No wake word" even so; choose Okay Nabu there, or reload the clock in Home Assistant.

Two settings, in Home Assistant and on the Settings page under Sound:

- Wake word sensitivity: slightly sensitive (the default), moderately sensitive or very sensitive. A more sensitive setting hears the wake word from further away and through more noise, but wakes up by mistake more often.
- Wake sound: soft (the default), rising, low or off. It plays at the media volume, 6 dB softer. To hear the three sounds: `adb shell /data/cfw/clockd -play-wake-sounds` while the clock plays nothing.

The clock does not react to the wake word:

- while it plays sound (media, a reply, an announcement, an alarm), and for 1 second after, so that its own speaker does not wake it;
- while an alarm rings, also a silent one, and during a conversation;
- while the microphones are muted, and while Home Assistant is not connected (the microphones are closed then).

### Your own wake word

Besides Okay Nabu and Hey Jarvis, the clock can listen for other microWakeWord models: one you trained yourself, or another public one from [esphome/micro-wake-word-models](https://github.com/esphome/micro-wake-word-models) (`models/v2`). A model is two files: a manifest, `name.json`, and the model itself, `name.tflite`. microWakeWord's [training notebook](https://github.com/kahrendt/microWakeWord/blob/main/notebooks/basic_training_notebook.ipynb) makes both; its author warns that a model that works well takes a lot of experimenting.

The clock takes only version 2 models (`"version": 2` in the manifest) with a feature step of 10 ms (`feature_step_size`), as all version 2 models have. The model can be up to 1 MB. As before, at most two wake words are active at once.

Each wake word needs its own file name and its own phrase (`wake_word` in the manifest). A model with the file name or the phrase of an installed one, for example a second "Okay Nabu", does not show in Home Assistant's selects, and the web page refuses it.

There are two ways to add one. Both need the wake word helper.

From Home Assistant:

1. Copy both files into the folder `custom_wake_words` in Home Assistant's configuration folder, next to `configuration.yaml`. Both files need the same name, for example `hey_clock.json` and `hey_clock.tflite`.
2. Restart Home Assistant. It reads the folder only once after a start.
3. On the clock's device page in Home Assistant, the wake word now shows in the Wake word selects. Choose it.

The clock then downloads the two files from Home Assistant, checks them and starts listening for the wake word. This takes less than a second. When the download or the check fails, the select goes back to "No wake word". The clock's log says why (`adb shell grep "wake word" /data/cfw/clockd.log`).

The clock keeps the files. The wake word keeps working while Home Assistant is away, after a restart of the clock, and after the files are removed from Home Assistant.

On the clock's web UI:

1. Open the Home Assistant page and find the card Add a wake word.
2. Choose the `.json` file as Manifest and the `.tflite` file as Model, then press Add.
3. In Home Assistant, the new wake word shows in the Wake word selects after the next change of one of the clock's Wake word selects. Reloading the clock's ESPHome entry also shows it.

The name of the `.json` file without `.json` becomes the wake word's id. It may hold letters, digits, `_`, `-` and `.`.

The Wake word card of the Home Assistant page lists the added wake words, each with a Remove button. Okay Nabu and Hey Jarvis cannot be removed. While Home Assistant is connected, a wake word that is chosen in a Wake word select cannot be removed: choose another wake word there first.

Installing `clockd-wakeword.tar.gz` again keeps the added wake words: they are in `/data/cfw/wake-words/`, apart from the helper's own models.

### Weather from Home Assistant

The clock can show a weather entity of Home Assistant instead of the weather from Open-Meteo, and light its warning icon from any entity instead of MeteoAlarm. Set them on the Home Assistant page of the web UI, or as `weather_entity` and `alert_entity` in the settings file. Nothing is needed in Home Assistant besides the entities themselves. Leave a field empty to keep Open-Meteo or MeteoAlarm.

- Weather entity: a `weather.` entity, for example from the Met.no integration. The clock shows its condition as an icon, its temperature and, from 39 km/h, the wind icon. Home Assistant may report °F or mph; the clock converts to its own `temperature_unit`.
- Alert entity: any entity. The warning icon is lit while its state is anything but `off`, `none`, `false`, zero or empty. So a binary sensor that is `on` lights it, and so does a level such as `green`; for such a sensor, make a template binary sensor in Home Assistant and choose that. The alert entity lights the icon also when `weather_alerts` is off. The Weather warning sensor shows the state, or `<entity> is on` for an entity that is `on`. The clock's own Weather warning sensor cannot be chosen.

| Condition in Home Assistant | Icons on the clock |
|-----------------------------|--------------------|
| `sunny`, `clear-night` | sun |
| `partlycloudy`, `cloudy` | cloudy |
| `fog` | fog |
| `rainy`, `pouring` | rain |
| `snowy` | snow |
| `snowy-rainy` | snow and rain |
| `hail` | snow |
| `lightning` | thunderstorm |
| `lightning-rainy` | thunderstorm and rain |
| `windy` | wind |
| `windy-variant` | cloudy and wind |
| `exceptional`, anything else | none |

A change in Home Assistant shows on the clock within a second. When a field is changed, Home Assistant reconnects to the clock, and its entities show as unavailable for about 5 seconds.

While Home Assistant supplies the entity, the clock does not ask Open-Meteo (or MeteoAlarm). When it stops:

- If Home Assistant is not connected, or the entity is `unavailable`, `unknown` or removed, the clock keeps the last values for an hour. It does the same with the last answer from Open-Meteo.
- After that hour, the clock uses Open-Meteo (or MeteoAlarm) again, if a `location` is set. Without a location, the temperature and icons go blank.
- When Home Assistant supplies the entity again, the clock switches back to it.

Right after the entity is set, and after a restart of the clock, the clock goes on with Open-Meteo (or MeteoAlarm) until Home Assistant sends the entity for the first time.

Home Assistant only sends a value when it changes. If the weather integration in Home Assistant stops updating but keeps its entity available, the clock cannot tell. It then keeps showing the old values.

The page shows under each field where the data comes from now, and when it last changed. The status page says the same in its weather rows.

The Home Assistant page shows whether Home Assistant is connected now. Unpair, on the same page, removes the key; Home Assistant then shows the device as unavailable. A [reset](#reset-and-setup-hotspot) removes the key too.

To pair with the same Home Assistant again, press Pair. Home Assistant reports that the device needs to be re-authenticated, because encryption was removed. Confirm, and it pairs again. Or delete the device in Home Assistant and pair as above.

Once paired, the clock talks to Home Assistant only encrypted, with that key. When it is not paired, it takes connections and announces itself only during the 5 minutes after Pair. In that time anyone on the network could pair with the clock before Home Assistant does.

Only Home Assistant, with the key it set when pairing, can change settings and alarms, and supply the weather and warnings. During the 5 minutes of pairing, any device on the network can connect and read the clock's states, such as the alarm times, but it cannot change them.

Not tried (?): Music Assistant, text to speech as an announcement, discovery by a Home Assistant on the clock's network (only a discovery started by hand was tried), a change of the clock's name after pairing, and flipping the real mute switch (only an injected switch event was tried).

## Stock services

At startup `clockd` stops:

- Cast and Google Assistant, with `/system/chrome/cast_cli stop cast`. This also stops `update_engine` and `crash_uploader`, which Cast's process manager starts. `clockd` checks every 10 s whether Cast runs and stops it again, because at boot Cast starts after `clockd`.
- `lenovo_alarm`, `local_alarm`, `lenovo_status`, `panel_service`, `input_service`, `mute_service`, `iot_audio`, `audio_source`, `external_control`, `fdr_notify`, `sntpd` and `collectd`, with `stop`.

It logs each one, skips those that are already stopped, and checks that `adbd`, `wpa_supplicant`, `dhcpcd`, `net_mgr`, `watchdog` and `process_monitor` still run. `sshd` is stopped or started by [developer access](#developer-access). `bluetoothtbd` and `burning` are left alone, and so is `ota_service`, which is the start script once `clockd` is installed. The services stay stopped after `clockd` exits. `start <name>` brings one back. A reboot starts all of them again, and an installed `clockd` then stops them again.

## Wi-Fi

The Wi-Fi page joins another network: the network, chosen from the list of networks in range (or "A hidden network" and its name), the password, and the two-letter code of the country the clock is in, which tells the Wi-Fi radio which channels it may use. The page fills the code in from the browser's language when the clock still has the stock `US`, and shows it for checking. It writes `/data/wifi/wpa_supplicant.conf` in the same format as `cfw wifi`, keeps the previous file as `wpa_supplicant.conf.bak`, and tells `wpa_supplicant` to reload it. The clock then leaves its current network for the new one, and the page may no longer be reachable at the old address. Like `cfw wifi`, it only supports networks with WPA2 personal (a password of 8 to 63 characters, or a 64-digit hex key) and no double quotes in the name or password.

The page loads at once and, about 4 s later, lists the networks in range; tap one to fill in the name, or type the name of a hidden network. Without JavaScript the list stays empty and the name is typed.

After saving, the clock also starts the [setup hotspot](#reset-and-setup-hotspot) until it is connected to the new network, so a wrong name or password can be corrected from a phone on the hotspot; `cfw wifi` over USB works as well. The page says so and links to the hotspot address `http://192.168.255.249/`, where the Login and Wi-Fi pages are reachable while the hotspot runs.

## DNS

The clock looks names up (the time server, Open-Meteo, MeteoAlarm) with the DNS server that the router announces over DHCP. When that server does not answer within a second, it falls back to [Quad9](https://quad9.net/) (`9.9.9.9`), a non-profit resolver that says it does not log the addresses of its users. The stock firmware asks Google's `8.8.8.8` first and `8.8.4.4` last; `clockd` takes those out, adds Quad9 instead and keeps it that way. Google's servers are still used for the first seconds after boot, until `clockd` starts, and after `cfw uninstall` plus a reboot. How the file, `/etc/resolv.conf`, is kept is in [DNS](daemon-internals.md#dns).

## Reset and setup hotspot

Holding alarm and minus together for 12 s resets the clock. The digits count down while both buttons are held; releasing either one before the end cancels it. A reset:

- writes the empty Wi-Fi configuration (no network) and removes `wpa_supplicant.conf.bak`, so the clock leaves its network;
- resets the settings and alarms to the defaults, which switches [developer access](#developer-access) off;
- logs every browser out of the web UI and clears the count of wrong login codes;
- removes the [Home Assistant](#home-assistant) key;
- starts the setup hotspot.

It does not format `/data`: `clockd`, its log and the rest of `/data` stay. Unlike the stock reset, it does not reboot and does not touch Cast's data.

### The setup hotspot

The setup hotspot is an open Wi-Fi network named `clock-setup`. It starts after a reset, when `clockd` starts with no Wi-Fi network configured (for example after a stock factory reset), and after a network was saved on the [Wi-Fi](#wi-fi) page. On it, the clock is at `http://192.168.255.249/`. That address leads to the Login page, with the code on the display, and then to the Wi-Fi page. On the hotspot the clock serves only those two pages; the other pages, on the normal network, need the login as usual.

Once a network is entered and the clock is connected to it, the hotspot stops. While it runs, anyone in range can join the open hotspot, and the code stays on the display, so whoever can see the clock can set its network.

### Joining from a phone

A phone that joins the hotspot should treat it like a hotel network with a sign-in page: it shows a prompt to sign in to the network, and that prompt opens the clock's page by itself. This is not tested with a phone yet (?); what the clock answers was checked on the clock itself, see [Setup hotspot](daemon-internals.md#setup-hotspot). The hotspot's DNS server answers every name with the clock's address, so any `http` address typed into the browser leads to the page as well.

If no prompt appears, type the address. If the page does not load because the phone keeps using mobile data on a network without internet access, switch mobile data off, or choose to stay on the network.

The sign-in page needs the `dnsmasq.conf` that `cfw install` installs. Without it there is no DNS server on the hotspot, and the address has to be typed. That is the case for a `clockd` run by hand on a stock clock, and for a clock installed before the sign-in page and updated through the Update page or `cfw push`. Run `go run ./cmd/cfw install` once, or type the address.

One phone was tried with an earlier build, before the sign-in page. The reset counted down on the digits, the phone reached the typed address once mobile data was off, and the clock connected to the entered network and stopped the hotspot.

## Exit

On `SIGTERM` or `SIGINT`, `clockd` turns the display off, so a stopped `clockd` does not leave a time on the display that no longer advances. It also stops any sound and switches the amplifier and the night light off. It stops the setup hotspot if it runs. After `kill -9` the last frame stays, and a ringing alarm keeps the amplifier on until the next start of `clockd`. After any exit, adb over the network is open within seconds until `clockd` runs again, see [Developer access](#developer-access). `clockd` switches the status LEDs off when it starts, because the stock boot animation leaves them on when `panel_service` is stopped, and again when it exits; it does not light them otherwise yet.
