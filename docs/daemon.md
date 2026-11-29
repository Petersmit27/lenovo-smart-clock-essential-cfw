# clockd

`clockd` (`cmd/clockd`) is a replacement for the stock clock face and alarm clock. It stops the stock services that drive the display, then shows the time and weekday, keeps the time synced with its own SNTP client, dims the display with the light sensor, rings alarms through the speaker, shows the outside temperature, a weather icon and official weather warnings, and handles the buttons, the night light and tapping the clock to snooze. A web UI on the clock shows its status and edits the settings and alarms. It works without Cast or Google's setup. It needs the internet only for a time server and, when a location is set, for the weather from Open-Meteo and the warnings from MeteoAlarm.

It does not start at boot. It runs when started by hand over adb, and a reboot brings back every stock service.

## Building and running

`scripts/clockd_push.sh` builds the binary, copies it to `/data/cfw/clockd`, stops a running `clockd` and starts the new one in the background:

```
scripts/clockd_push.sh            # normal logging
scripts/clockd_push.sh -debug     # also log every display write, light reading, key event and night light level
```

By hand, the same steps are:

```
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath \
    -ldflags="-s -w -X main.buildDate=$(date -u +%F)" -o build/clockd ./cmd/clockd
adb push build/clockd /data/cfw/clockd
adb shell 'cd /data/cfw && setsid nohup ./clockd >>clockd.log 2>&1 </dev/null & sleep 2'
```

The build date is used to recognise a clock that lost its time (see [Time](#time)). Without `-X main.buildDate` it is 2026-01-01.

`clockd` runs in the foreground and logs to standard error, with timestamps in UTC. Started as above, the log is `/data/cfw/clockd.log`. Without `-debug` it gets a few lines per hour, about four lines per weather update every 15 minutes, and a line per button press, tap, alarm and amplifier switch; with `-debug` about three lines per second. `killall clockd` stops it.

| Option | Default | Meaning |
|--------|---------|---------|
| `-debug` | off | log every display write, light reading, key event, press and night light level |

Its memory and CPU use are in [Resource use](#resource-use).

## Settings

`/data/cfw/settings.json` is a JSON object with the settings and the alarms. When the file does not exist, `clockd` writes it with the defaults, so every key is there to edit. Keys missing from the file keep their default; an invalid value is logged and replaced by its default. A value of the wrong JSON type (for example `"1"` for `brightness_offset`), or an alarm with a time or repeat rule that cannot be read, rejects the whole file, and the previous settings stay in use. Unknown keys are ignored.

`clockd` also writes the file itself when an alarm is changed with the buttons, a "once" alarm disables itself, the volume changes, an alarm rings (`last_alarm`), or `location` is resolved (the `location_` keys). It then writes every key, so a file that lacked some keys has all of them afterwards.

| Key | Type | Default | Meaning |
|-----|------|---------|---------|
| `time_format` | string | `"24h"` | `"24h"`, or `"12h"` with AM/PM |
| `time_zone` | string | `""` | IANA zone name, for example `"Europe/Amsterdam"`. Empty uses the zone of the location, and without a location the system zone, `/etc/localtime` |
| `time_server` | string | `""` | host name or address of an NTP server. Empty uses the server from DHCP if there is one, otherwise `pool.ntp.org` |
| `brightness_offset` | integer | `0` | shifts the brightness curve by this many steps, -9 to 9 |
| `display_off_below_lux` | number | `0` | turns the display off below this light level in lux; 0 never does |
| `volume` | integer | `5` | alarm and button sound volume, 1 to 10, see [Volume](#volume) |
| `snooze_minutes` | integer | `9` | snooze length, 1 to 60 |
| `ring_timeout_minutes` | integer | `15` | an alarm stops ringing by itself after this time, 1 to 120 |
| `night_light_level` | integer | `64` | night light brightness when switched on with the play button, 1 to 255 |
| `wake_light` | boolean | `false` | fade the night light in before each alarm |
| `wake_light_minutes` | integer | `15` | how long the wake-up light fades in, 1 to 120 |
| `alarms` | list | 3 slots, `07:00`, `once`, off | the alarm slots, see [Alarms](#alarms) |
| `last_alarm` | string | absent | written by `clockd`: the time of the last alarm that rang, so that a restart does not ring it again |
| `location` | string | `""` | place name for the weather, for example `"Utrecht"`, or with a country code, `"Utrecht, NL"`. Empty: no weather and no weather warnings. See [Location](#location) |
| `location_query`, `location_place`, `location_latitude`, `location_longitude`, `location_country`, `location_time_zone` | string, number | `""`, `0` | written by `clockd`: the `location` text that was resolved, the place it was resolved to, its coordinates, ISO country code and time zone |
| `temperature_unit` | string | `"C"` | `"C"` or `"F"` |
| `weather_alerts` | string | `"auto"` | the warning icon for MeteoAlarm warnings: `"on"`, `"off"`, or `"auto"`, which is on for a location in the Netherlands and off elsewhere |

Settings and alarms are changed in the [web UI](#web-ui), or by editing the file:

```
adb pull /data/cfw/settings.json
# edit settings.json
adb push settings.json /data/cfw/settings.json
```

`clockd` checks the file's modification time and size every second and reloads it when either changes; no restart is needed. A file that is not valid JSON is logged and the previous settings stay in use. `clockd` writes the file atomically (a temporary file in the same directory, `fsync`, rename).

With `time_zone` empty, the zone is the location's (`location_time_zone`) when a location is set. The system zone is what Cast's setup chose, and `America/Los_Angeles` after a factory reset (see [stock-firmware.md](stock-firmware.md#time)). A named zone comes from the clock's `/usr/share/zoneinfo` (2022 data) when it is there, and from the time zone database embedded in `clockd` otherwise, so any IANA name works.

## Web UI

`clockd` serves a web UI on port 80, at `http://<address>/`, where the address is the one the clock got from DHCP (shown by the router, or by `adb shell ip addr show wlan0`). The host name is not announced on the network. Port 80 is free once Cast is stopped: with `clockd` running, `netstat -tlnp` on the clock shows `clockd` on port 80, SSH on 22 and adb on 5555 listening on the network.

There is no authentication: anyone on the network can change the settings and alarms. Form posts that a browser sends from another web site are refused (HTTP 403), so a web page cannot change the clock through a visitor's browser; anyone on the network can still use the pages directly. With root access enabled (`factory_mode=0`), adb as root on port 5555 and passwordless root over SSH are open on the network anyway (see [access.md](access.md)).

The pages are plain HTML with one stylesheet, all embedded in `clockd`, and nothing is loaded from the internet. The forms work without JavaScript; the status page uses a few lines of it to refresh its values.

| Page | Path | Shows and sets |
|------|------|----------------|
| Status | `/` | the values below, refreshed every 2 s |
| Settings | `/settings` | every key of the settings file except the alarms, `last_alarm` and the `location_` keys; the place that `location` was resolved to is shown under it |
| Alarms | `/alarms` | each alarm slot: time, on or off, and the weekdays it repeats on; the number of slots, 1 to 10 |

The status page shows:

| Row | Source |
|-----|--------|
| Time | the system time in the set time zone, marked "not valid" until the time is [valid](#validity) |
| Last sync | the time of the last successful sync since `clockd` started |
| Time zone | the `time_zone` setting, the location's zone, or "system zone", with its abbreviation and UTC offset |
| Wi-Fi signal | the signal level of `wlan0` from `/proc/net/wireless`, in dBm |
| Home Assistant | "not set up" |
| Light | the light level, the brightness step before the offset, and the brightness |
| Proximity | `in_proximity_raw` of the light sensor |
| Accelerometer | `axis_data` of the accelerometer |
| Buttons down | the buttons that are held, from the key state (`EVIOCGKEY`) |
| Mute switch | on or off |
| Night light | its level, or off |
| Alarm | the slot that is ringing or snoozed, and until when |
| Location | the place that `location` was resolved to, with its coordinates and time zone, "not found yet", or "not set" |
| Weather | the temperature, WMO weather code and wind speed, the provider and the age of the data |
| Weather alerts | the warnings for the location that have not expired, with their start and end, the provider and the age of the data; "off" when `weather_alerts` is off |

`/status.json` gives the same values as a JSON object of strings, keyed by row (`time`, `sync`, `zone`, `wifi`, `ha`, `light`, `proximity`, `accel`, `buttons`, `mute`, `nightlight`, `alarm`, `location`, `weather`, `alerts`). Below the table the page names Open-Meteo and MeteoAlarm as the sources of the weather and the warnings, with their licence, CC BY 4.0.

A form is checked with the same rules as the settings file, but an invalid value rejects the whole form instead of being replaced by its default: the page lists the problems and returns HTTP 400. The settings page keeps what was entered; the alarms page shows the saved alarms again. A value that is not a number is reported before the range checks run. A form that is accepted is saved to the settings file and applied at once, without a restart, like a change to the file. The settings page changes only the keys it shows and the alarms page only the alarms; `last_alarm` is kept. Each form sends every field it shows, so a change made with the buttons after the page was loaded (the volume, the button alarm) is overwritten when the form is saved. On the alarms page an alarm with no weekday ticked rings once; the named rules (`weekdays`, `weekend`, `daily`) are written to the file for the matching sets of days. Slots added by raising the number of alarms start at 07:00, off.

Every accepted change is logged, followed by all settings:

```
settings changed in the web UI
settings: time_format 12h, time_zone "Europe/Amsterdam" (Europe/Amsterdam), time_server "pool.ntp.org", brightness_offset 1, display_off_below_lux 0.5
...
settings: alarm 2 06:30 mon,wed,fri, on
```

### Setting the time from a browser

While the time is not valid, for example after a power cut on a network without internet access, the status page offers a button that sets the clock to the browser's time. The button is only there when the page was loaded while the time was not valid; the refreshed values do not add or remove it. It sends `POST /set-time` with the browser's `Date.now()` in milliseconds as `unix_ms`, so this part needs JavaScript. The time then counts as valid, as after a sync, and `clockd` keeps trying its time server. The request is refused while the time is valid, so a browser with a wrong clock cannot change a synced time, and a time before the build date or more than 10 years after it is refused too (checked in the unit tests, not on the clock).

Tested on the clock: with `time_server` set to an unreachable address and the system time set to 2015 with `date -s`, the status page showed "not valid" and the button; a `POST /set-time` with the host's time set the clock and logged a line such as

```
time set from a browser to 2026-01-15T06:30:12Z; time valid: true
```

and the same request afterwards was refused with "the clock already has a valid time".

## Display

The display is driven through the two TM1652 chips on `/dev/ttyS2` and `/dev/ttyS3` (protocol and bit map in [hardware.md](hardware.md#clock-display-tm1652)). `clockd` sets both ports to 19200 baud, 8 data bits, odd parity, 1 stop bit, raw, and reads the settings back, so it does not depend on `lenovo_alarm` having configured them.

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
| warning | while a weather warning is in force, see [Weather warnings](#weather-warnings) |

Until the time is valid, the digits show `--:--` with a steady colon, and no weekday, AM/PM, temperature or weather icons.

Both chips are written at least once per second, like the stock firmware, and at once when anything on the display or the brightness changes; with the blinking colon that is every half second. A write is a data frame to each chip, then the brightness byte to each chip, with 5 ms of silence on the line after each, because the TM1652 takes a frame after more than 3 ms of silence.

The digits also show the button alarm while it is being set (see [Set mode](#set-mode)), and for 3 s after a button press: the button alarm's time after the alarm button, and the volume (for example `   5`, right-aligned, no colon) after + or -.

The `internal/display` package can set every icon of the bit map by name, digits, spaces and dashes on the time digits, the temperature digits (-199 to 199) and the brightness, independently of the clock face.

## Time

### Validity

There is no battery-backed RTC, so after a power cut the clock starts at 2015-01-01 (see [stock-firmware.md](stock-firmware.md#time)).

- At startup, the system time is trusted if it is not before the build date. After a reboot without power loss the time comes from the virtual RTC and is trusted; after a power cut it is 2015 and is not.
- A time that is not trusted becomes valid with the first successful sync.
- A time before the build date is never valid, even after a sync.

### Server

| `time_server` | Servers tried, in order |
|---------------|-------------------------|
| set | that server only |
| empty | the NTP servers from the DHCP lease (option 42), then `pool.ntp.org` |

`dhcpcd` (version 6.8.2) keeps the last DHCP reply for Wi-Fi in `/tmp/dhcp/dhcpcd-wlan0.lease`, as the raw DHCP message. `clockd` reads option 42 from it. The clock's `dhcpcd` has no configuration file, and its embedded option definitions do not request option 42: `strings /bin/dhcpcd` shows `define 42 array ipaddress ntp_servers` without `request`, while routers and DNS servers have it. So a DHCP server only includes it if it sends it unasked (?, not confirmed with a packet capture). `dhcpcd -U wlan0` prints nothing on the clock.

### Sync

`clockd` has its own SNTP client (RFC 4330, version 4, UDP port 123; 5 s for the connection including the DNS lookup, and 5 s for the reply). `sntpd` is stopped (see [Stock services](#stock-services)).

- It syncs at startup and then every hour.
- After a failure it retries after 10 s, then doubles the wait up to 5 minutes, until a sync works.
- When the system time jumps by more than 2 s compared to the monotonic clock, for example after `date -s`, it syncs at once. So does a change of `time_server`.
- A result before the build date counts as a failed sync, so a broken server cannot set the clock back.
- It sets the system time with `settimeofday` when the offset is more than 50 ms, and leaves the clock alone otherwise. The virtual RTC follows the system time: `/sys/class/rtc/rtc0/since_epoch` matched `date +%s` after a sync.

Every sync is logged with the server, the offset and the round trip:

```
time synced with pool.ntp.org: offset -4h18m29.47121s, round trip 7.696ms, clock stepped
```

## Brightness

`clockd` reads the STK3311 light sensor every second (`in_illuminance_raw` x `in_illuminance_scale`, see [hardware.md](hardware.md#light-and-proximity-sensor-stk3311)) and picks a step of this curve:

| Step | From lux | Duty | Current | Brightness byte |
|------|----------|------|---------|-----------------|
| 0 | 0 | 1/16 | 2/8 | `89` |
| 1 | 0.5 | 2/16 | 2/8 | `49` |
| 2 | 1 | 3/16 | 2/8 | `c9` |
| 3 | 2 | 4/16 | 2/8 | `29` |
| 4 | 4 | 4/16 | 4/8 | `2d` |
| 5 | 8 | 6/16 | 4/8 | `6d` |
| 6 | 15 | 10/16 | 4/8 | `5d` |
| 7 | 50 | 12/16 | 6/8 | `3b` |
| 8 | 150 | 15/16 | 6/8 | `fb` |
| 9 | 500 | 15/16 | 8/8 | `ff` |

The curve is anchored on the measurements in [hardware.md](hardware.md): `5d`, the stock brightness, for room light (217 raw at scale 0.1, ~22 lux, from the light sensor table), `89` ("very dim" in the display section) for a dark room, and `ff` ("clearly brighter") for bright light. The steps in between are ordered by duty x current; whether each one looks brighter than the one before was not checked.

- A step changes only when the level is 25 % past the boundary, so the display does not flicker between two steps.
- A new step is applied after three readings in a row agree on it, so the display follows a change of light within 3 s, and one or two odd readings, such as a hand passing over the sensor, do not change it.
- `brightness_offset` moves the result up or down by whole steps, limited to steps 0 and 9.
- With `display_off_below_lux` set, the display turns off (brightness byte `01`) below that level and back on once the level is 25 % above it.

The display's own light changes the reading by at most one count (see [hardware.md](hardware.md#light-and-proximity-sensor-stk3311)), so the brightness does not feed back into it.

Each change of brightness is logged:

```
brightness duty 4/16 current 4/8 (light 6.7 lux, step 4, offset 0)
```

## Weather

With `location` set, `clockd` shows the current temperature and weather at that place, and lights the warning icon while an official weather warning is in force there. Without a location there is no weather and no warnings, and the temperature and weather icons stay blank.

### Location

`location` is a place name. `clockd` looks it up with Open-Meteo's [geocoding API](https://open-meteo.com/en/docs/geocoding-api) (`https://geocoding-api.open-meteo.com/v1/search`, English names) and takes the first result. A name followed by a comma and a two-letter country code, such as `Bergen, NL`, only searches that country. The result is stored in the settings file, so `clockd` does not look it up again at the next start:

| Key | Example |
|-----|---------|
| `location_query` | `Rotterdam`: the `location` text this place was found for |
| `location_place` | `Rotterdam, Rotterdam Municipality, South Holland, The Netherlands`: the place, the administrative areas it lies in from small to large, and the country |
| `location_latitude`, `location_longitude` | `51.9225`, `4.47917` |
| `location_country` | `NL` (ISO 3166-1 code) |
| `location_time_zone` | `Europe/Amsterdam` |

- The settings page shows the place under the `location` field, and the status page in its Location row, so a wrong match can be seen and corrected with a more precise name or a country code.
- The place counts as found only while `location_query` equals `location`. When they differ, because `location` was changed in the web UI or in the file, also while `clockd` was not running, `clockd` drops the weather and warnings and looks up the new name at once. A name that is not found is logged (`location "Xyz": no place named "Xyz"`) and looked up again every 15 minutes.
- Until the new name is found, the previous place and its time zone stay in use, so a misspelled name or a lookup without internet does not move the clock to another time zone; the settings and status pages then say that the new name is being looked up or was not found, and which place is still in use.
- While `time_zone` is empty, the clock uses `location_time_zone`. A `time_zone` set by hand takes precedence.

The lookup is logged:

```
GET https://geocoding-api.open-meteo.com/v1/search?count=1&format=json&language=en&name=Rotterdam: 200 OK, 839 bytes in 198ms
location "Rotterdam" is Rotterdam, Rotterdam Municipality, South Holland, The Netherlands (51.9225, 4.4792, NL, Europe/Amsterdam)
```

### Current weather

The weather comes from [Open-Meteo](https://open-meteo.com/), which needs no account or API key: the forecast API with `current=temperature_2m,weather_code,wind_speed_10m` for the location's coordinates and Open-Meteo's default choice of weather models. It gives the temperature at 2 m in °C, a WMO weather code and the wind speed at 10 m in km/h.

`clockd` asks every 15 minutes, and at once when the time becomes valid, when the location is resolved, and when `location` or `weather_alerts` change. Each request and its result are logged:

```
GET https://api.open-meteo.com/v1/forecast?latitude=51.9225&longitude=4.4792&current=temperature_2m,weather_code,wind_speed_10m: 200 OK, 406 bytes in 426ms
weather: 4.5 °C, WMO code 45, icons fog, wind 13 km/h
```

The weather code selects the icons:

| WMO codes | Icons |
|-----------|-------|
| 0 | sun |
| 1, 2 | sun and cloudy |
| 3 | cloudy |
| 45, 48 | fog |
| 51 to 67, 80 to 82 | rain |
| 71 to 77, 85, 86 | snow |
| 95 to 99 | thunderstorm |
| others | none |

The wind icon is lit as well when the wind speed is 39 km/h or more: force 6 on the Beaufort scale, "strong breeze" (39 to 49 km/h), the first force the scale calls strong.

The temperature:

- is rounded to whole degrees, and converted to °F when `temperature_unit` is `"F"`, with the °C or °F icon lit;
- uses the minus sign below zero and the two halves of the hundreds "1" from 100 up (see [hardware.md](hardware.md#clock-display-tm1652)), so the digits show -199 to 199; a value outside that range leaves the digits and the unit blank, while the weather icons are still shown;
- is blank, with the weather icons, when there is no data, and when the last answer is an hour old or older, so three missed updates in a row blank it. The age is measured on the monotonic clock, so setting the system time does not change it.

Tested on the clock with `-debug`: for Rotterdam at 4.5 °C and code 45, the second chip got `00 6d 0c 70 00 01` (ones digit `5`, byte 3 = °C, fog and warning), and for Höxter in °F at 1.9 °C (35.4 °F) and code 61, `4f 6d .. 48 10 01` (`35`, °F and warning, rain).

### Weather warnings

The warnings come from [MeteoAlarm](https://meteoalarm.org/), which collects the warnings of the European national weather services, KNMI's among them. Its Atom feeds need no API key; the data is licensed under CC BY 4.0, and the status page names MeteoAlarm as its source.

`weather_alerts` switches them: `"on"`, `"off"`, or `"auto"` (the default), which is on when `location_country` is `NL` and off elsewhere. While it is on, `clockd` fetches the feed of the location's country together with the weather, every 15 minutes:

```
https://feeds.meteoalarm.org/feeds/meteoalarm-legacy-atom-<country>
```

with the country names that [feeds.meteoalarm.org](https://feeds.meteoalarm.org/) lists (`netherlands`, `germany`, `united-kingdom`, `republic-of-north-macedonia`, ...; 39 countries). For a location in a country without a feed, `clockd` makes no request and the status page says `no MeteoAlarm feed for <country code>`.

The feed has one entry per warning and area, with the CAP fields of the warning as `cap:` elements: area description, onset, expiry, message type, and either one or more `cap:polygon` (latitude,longitude pairs) or a `cap:geocode` with an `EMMA_ID` code. `clockd` keeps an entry when:

- its level is yellow, orange or red. The level is the first word of the entry's title (`Yellow Fog Warning issued for The Netherlands - ...`), because the Atom feed carries MeteoAlarm's awareness level nowhere else. `cap:severity` does not follow it: in the German feed, entries titled Orange had severity Moderate, and entries titled Yellow had Minor or Moderate. Green entries, which mean no warning, are skipped;
- its message type is not `Cancel`, and it has not expired;
- its area contains the location, see below.

The warning icon is lit while one of the kept warnings has started and not expired, as long as the last answer from the feed is less than an hour old. The status page lists the kept warnings with their start and end, including those that start later.

#### Matching the location to the feed's areas

| Entry has | Match | Countries whose feeds carried it when checked |
|-----------|-------|------------------------|
| `cap:polygon` | the location's coordinates lie inside one of the polygons (ray casting, latitude and longitude taken as plane coordinates) | Estonia, Israel, Netherlands, Norway, Slovenia, Sweden, Ukraine, United Kingdom, and some entries of Iceland |
| `cap:geocode` only | the area description is, ignoring case, one of the names in `location_place` | the other feeds that had entries, among them Germany, Belgium, France, Austria, Spain, Italy, Poland and the other entries of Iceland |

The polygons of the `EMMA_ID` codes would allow a point test for every country, but MeteoAlarm only gives them out through its metadata API, which needs an API key (`https://api.meteoalarm.org/metadata/v1/regions` answers 401 without one). So for entries without polygons the names are compared. This only works where the feed's area name is exactly one of the names that Open-Meteo's geocoding (GeoNames, in English) gives for the place; where the names differ, no warning is shown, without any error or log line.

- Matched: Höxter, tested on the clock (`Höxter, Kreis Höxter, Regierungsbezirk Detmold, North Rhine-Westphalia, Germany`) matched the three warnings for `Kreis Höxter` in the German feed (3.4 MB, 2225 entries), and nothing else; Strasbourg matched the French feed's `Bas-Rhin`.
- Tested misses: Traunstein (geocoded `Landkreis Traunstein`, feed `Kreis Traunstein`), Ulm (`Stadtkreis Ulm`, feed `Alb-Donau-Kreis und Stadt Ulm`), Hamburg (`Hamburg, Freie und Hansestadt`, feed `Hansestadt Hamburg`), Nancy (`Meurthe et Moselle`, feed `Meurthe-et-Moselle`).
- Spain, Poland and Italy: the names checked differ, so no warnings match. Spain uses forecast zones (`La Mancha toledana`), Poland names such as `Dolnośląskie Province Jaworski County`, Italy Italian region names (`Emilia e Romagna`, where GeoNames has `Emilia-Romagna`).
- Belgium (provinces such as `Liège`), Austria (districts such as `Imst`) and the other countries were not checked.

In the Netherlands the warnings are given for groups of provinces (`Western Netherlands and parts of: North Brabant`) with polygons, and the polygon test decides. Tested with a sample of the Dutch feed (`internal/weather/testdata/meteoalarm.atom`, used by the unit test): Rotterdam and Utrecht lie inside the polygon of a yellow fog warning for the west, Groningen does not. On the clock, Rotterdam matched that warning in the live feed.

The polygon test treats coordinates as flat, which is exact enough for areas the size of provinces.

### HTTPS

The weather, the warnings and the geocoding are fetched over HTTPS, so `clockd` makes these requests only while the time is [valid](#validity): without a valid time, certificates cannot be checked. When the time becomes valid, it fetches at once. Tested: with `time_server` set to an unreachable address and the system time set to 2015, `clockd` started and made no request for 60 s; one second after the time was synced again, it fetched the weather and the warnings. The same held while running: after `date -s` to 2015, no request was made until the time was synced again.

The clock's root certificates (`/etc/ssl/certs/ca-certificates.crt`) are from 2022 and are not updated. `clockd` uses its own instead: it embeds Mozilla's root certificates from the Go module `golang.org/x/crypto/x509roots/fallback`, and the line `//go:debug x509usefallbackroots=1` in `cmd/clockd/main.go` makes Go use them in place of the system's. They are as new as the module version in `go.mod`; `go get golang.org/x/crypto/x509roots/fallback@latest` and a new build update them. Tested on the clock, with the system roots replaced by one unrelated certificate (`SSL_CERT_FILE` pointing at a file with that certificate and `SSL_CERT_DIR` at an empty directory): the requests worked, and with `GODEBUG=x509usefallbackroots=0` added they failed with `x509: certificate signed by unknown authority`. `SSL_CERT_FILE` alone does not show this, because Go then still reads `/etc/ssl/certs/`. The clock's own bundle also verified Open-Meteo and MeteoAlarm when checked.

Every request has a timeout of 30 s for the whole exchange and the `User-Agent` `smart-clock-cfw clockd`. It sends nothing but the place name or the coordinates. The weather and the warnings are fetched one after the other, so a request that times out delays the next one by up to 30 s (the timeout was not tested on the clock). A failed request is logged, the data of the other provider is still used, and the request is made again at the next 15-minute poll.

## Alarms

An alarm has a time (`"HH:MM"`, 24-hour), a repeat rule and an enabled flag:

```
"alarms": [
  {"time": "06:45", "repeat": "weekdays", "enabled": true},
  {"time": "09:30", "repeat": "weekend", "enabled": false},
  {"time": "07:00", "repeat": "mon,wed,fri", "enabled": false}
]
```

| `repeat` | Rings |
|----------|-------|
| `once` | at the next time the clock reaches the alarm time, then the alarm disables itself |
| `weekdays` | Monday to Friday |
| `weekend` | Saturday and Sunday |
| `daily` | every day |
| a list such as `mon,wed,fri` | on those days (`sun`, `mon`, `tue`, `wed`, `thu`, `fri`, `sat`) |

The list is a set of slots: 3 by default, as many as the file has, at least 1. Slot 1 is the button alarm, the one the buttons switch and set (see [Buttons](#buttons)); the others are edited in the [web UI](#web-ui) or the file. The web UI offers up to 10 slots.

When alarms ring:

- Only while the time is valid (see [Validity](#validity)). An alarm whose time passed while the time was not valid is not rung afterwards: the search for due alarms starts again at the moment the time becomes valid.
- Every half second `clockd` looks for an enabled alarm whose time lies between the previous check and now, in the `time_zone` that is set at that moment. A change of time zone or of the alarms in the file takes effect at the next check. When the clock steps forward over an alarm time, for example after a sync, the alarm rings late; when it steps back, an alarm that already rang does not ring again, because the search never starts before `last_alarm`.
- A change of time zone to the west can ring a daily alarm a second time on the same morning: a 07:00 alarm that rang in `Europe/Amsterdam` rings again at 07:00 after `time_zone` is changed to `Europe/London`, an hour later.
- A settings reload that disables or removes the alarm that is ringing or snoozed does not stop the ringing or the snooze; the alarm button does.
- After a start, the search begins at the start of the current minute, so an alarm is not missed when `clockd` restarts in its minute, but not before `last_alarm`, so an alarm that rang before the restart does not ring again. Tested on the clock: started 5 s before an alarm, it rang; restarted 21 s after the alarm had rung, it did not ring again.
- When an alarm time does not exist on a day because of daylight saving time, the alarm rings at the same time one hour later; when it exists twice, at the first.
- A "once" alarm is disabled in the file when it starts ringing.

Tested on the clock: an alarm set for 2 minutes ahead rang at its minute, disabled itself in the file and set `last_alarm`. With the system time set to 2015 (not valid) and syncing blocked through `time_server`, an alarm passed; after syncing again, 25 s after the alarm time, it did not ring.

## Buttons

Short and long presses are told apart in software, because the kernel only reports key down and key up (see [hardware.md](hardware.md#buttons-and-mute-switch)). Press lengths are measured from the time `clockd` reads each event, on the monotonic clock: the kernel's event timestamps follow the system time, which jumps when it is set.

- A short press is reported when the key comes up within 2 s.
- A long press is reported when the key has been held for 2 s, while it is still down (checked every half second), and the key gives nothing when it comes up. A key released after 2 s but before that check gives the long press on release.
- A key that is down together with another key gives neither.

The long press length is chosen, not copied: `input_service` counts long presses in 50 ms steps (`delay50msCount`, `longPressCnt` in `strings`), but the count is not visible in its strings.

### While no alarm rings

| Button | Effect |
|--------|--------|
| alarm, short press | switches the button alarm (slot 1) on or off; its time is shown for 3 s, with the alarm icon showing the new state |
| alarm, long press | [set mode](#set-mode) for the button alarm |
| +, - | volume up or down by one; the level is shown for 3 s and a short tone plays at that level |
| play | night light on (at `night_light_level`) or off |
| alarm and minus, held 12 s | logged (`buttons: alarm and minus held for 12s`); there is no reset yet |

The volume tone comes from the speaker 3 s after the first press, because the amplifier only gives sound 3 s after it is switched on (see [Audio](#audio)); further presses within 30 s sound at once.

### Set mode

Set mode edits the button alarm:

1. The hours blink. + and - change them by one, play confirms.
2. The minutes blink. + and - change them by one, play confirms.
3. The weekday icons blink and show the repeat rule: one day (once, the day the alarm will ring), Monday to Friday (weekdays), Saturday and Sunday (weekend), or all seven (daily). + and - cycle through these four, play confirms. An alarm with another set of days from the file keeps it unless + or - is pressed.

After the third confirmation the alarm is saved and switched on. A short press on alarm, or 30 s without a press, leaves set mode without saving. In 12-hour format the hours show with AM or PM. Holding a key does not repeat it.

### While an alarm rings

| Action | Effect |
|--------|--------|
| alarm, short or long press | dismiss |
| tapping the clock | snooze for `snooze_minutes` |
| other buttons | nothing |

While an alarm is snoozed, the alarm button dismisses it and the other buttons work as usual.

## Ringing

The alarm sound is a chime generated by `clockd` itself (no sound files): a rising A major arpeggio (880, 1109 and 1319 Hz, a quarter of a second apart, each a bell-like note with a 250 ms decay), repeated every 2 seconds. The volume tone is the 1319 Hz note alone, 0.3 s long.

- The sound starts 3 s after the alarm time, when the amplifier is ready, and its level rises from 30 dB below the set volume to the set volume over the first 30 s, evenly in decibels.
- A tap snoozes: the sound stops, and after `snooze_minutes` it rings again, starting again from the low level. Snoozing can be repeated.
- The alarm button dismisses it.
- Ringing stops by itself after `ring_timeout_minutes`, counted from the start of each ringing (so also after a snooze).
- A snooze is not kept across a restart of `clockd`.

Measured with the microphones at volume 2: the chime rose from below the noise floor to its full level (~-80 dBFS at the microphones, 2.5 s averages) in the first 30 s and then stayed level; with `ring_timeout_minutes` 1 it stopped 60 s after the alarm time. A tap 10 s into the ringing stopped the sound at once, the alarm rang again 60 s later with `snooze_minutes` 1, and the alarm button dismissed it.

### Tap detection

Taps are read from the `accelerometer` input device (`/dev/input/event1`, ~120 reports per second, see [hardware.md](hardware.md#accelerometer-mir3da)). For each report `clockd` takes the length of the acceleration vector and its deviation from a running average (an exponential average over 32 reports, ~0.27 s, which follows the slightly different lengths of 499 to 526 counts in different positions).

| Threshold | Value |
|-----------|-------|
| a spike starts | deviation of 25 counts (~0.05 g) or more |
| it ends | after 30 reports (~0.25 s) below 25 counts |
| it is a tap when | its peak is above 80 counts (~0.16 g) and it lasted at most 36 reports (~0.3 s) |

Moving the clock gives deviations that last longer, or several deviations without a quiet gap between them, which make one long spike; short movements stay below the peak threshold. A tap is reported ~0.25 s after it, at the end of the quiet period.

`clockd` writes `1` to the accelerometer's `enable` file (`/sys/class/input/event1/device/enable`) when it starts, in case it was left switched off.

The thresholds come from a recording on the clock (`internal/tap/testdata/phases.txt`, used by the unit test): at rest, held tilted in a hand, laid on each side, tapped on top 3 times and knocked on the table next to it 3 times. The spikes in it, as the detector measures them:

| Spike | Length, reports | Peak deviation, counts |
|-------|-----------------|------------------------|
| tap on top | 6 to 13 | 102 to 199 |
| knock on the table | 22 to 31 | 422 to 581 |
| short movements while holding or laying down the clock, and the table settling after a knock | 1 to 32 | 27 to 67 |
| longer movements: holding, laying down, setting upright (90 reports) | 57 to 215 | 63 to 318 |

The peak threshold is what rejects the short movements, with a margin of 13 counts; the length limit rejects the longer ones. The detector finds all six taps and knocks and nothing else in that recording. The knocks look longer and stronger here than in [hardware.md](hardware.md#accelerometer-mir3da) (~0.14 s, up to ~400 counts), because the detector measures the deviation from the running average, including the ringing until 25 counts, while the earlier analysis measured the deviation from the 1 g baseline in 0.1 s bins.

The stock `lenovo_alarm` reads the Android properties `vendor.gsensor.tap.mintime`, `vendor.gsensor.tap.maxtime`, `vendor.gsensor.peakthreshold` and `vendor.gsensor.duty.threshold` as well as `vendor.gsensor.filter.threshold` and `vendor.gsensor.dumpdata` (names from `strings /bin/lenovo_alarm`). Its log strings (`aml_process_single_tap`, `aml_process_double_tap`, `snooze moment ,ignore single tap`) show that the stock firmware handles single and double taps for snoozing. `getprop` shows none of the properties on the clock and their defaults are not in the binary's strings, so the values above are chosen from the recording, not taken from the stock firmware.

## Audio

`clockd` drives the speaker through the ALSA kernel interface directly, without `libasound`: it opens `/dev/snd/pcmC0D2p` (`hw:AMLAUGESOUND,2`) and sets it up with ioctls, see [hardware.md](hardware.md#alsa-from-a-static-program). The stream is 2 channels, 48 kHz, `S32_LE`, with periods of 1024 frames (21 ms) and a buffer of 4096 frames (85 ms). Both channels carry the same samples.

`internal/audio` plays one sound at a time: a mono clip with a gain, optionally looped and with a rising level at the start. A new sound replaces the one that is playing. On a write error to the device it closes the device, switches the amplifier off and drops the sound.

### Amplifier

The amplifier is switched with the `Dummy Power` mixer control, through `/dev/snd/controlC0`. It gives sound only 2 to 3 s after it is switched on (see [hardware.md](hardware.md#speaker)), so:

- When a sound starts and the amplifier is off, `clockd` switches it on, opens the PCM device and writes 3 s of silence before the sound.
- After the last sound ends, it keeps the amplifier on and the device open for 30 s, so that a following sound (the next volume tone, a snooze ending soon) does not wait again, then closes the device and switches the amplifier off.
- When it switches the amplifier off less than 3 s after switching it on (only when `clockd` exits right after a sound started), it switches it off again after the 3 s, because of the driver bug that otherwise leaves gpio-453 high.
- At start (in the background, with the same second write after 3 s) and at exit it switches the amplifier off.

Tested: a 1 kHz tone at -40 dBFS on both channels came out of the speaker 3 s after the amplifier was switched on, at -62 dBFS at the microphones; switching `Dummy Power` off with `amixer` while the tone kept playing removed it (-62 dBFS to below -96 dBFS). Eight start-play-close cycles of 1 s each, which all switched off within the delay, left gpio-453 `lo`.

### Volume

The speaker has no hardware volume, so `clockd` multiplies the samples. The clips are normalised to full scale and `volume` sets their peak level:

| `volume` | 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8 | 9 | 10 |
|----------|---|---|---|---|---|---|---|---|---|----|
| peak level, dBFS | -45 | -41 | -37 | -33 | -29 | -25 | -21 | -17 | -13 | -9 |

Steps of 4 dB. Only volumes 1 and 2 were played on the clock (the higher levels are uncomfortably loud close by), so how loud the upper levels are in a bedroom is not tested.

## Night light

The night light is set through `/sys/class/leds/night_light/brightness` (0 to 255, see [hardware.md](hardware.md#night-light)). `clockd` sets it to 0 at start and at exit.

- The play button switches it between off and `night_light_level`.
- Wake-up light: with `wake_light` on, the light fades in over `wake_light_minutes` before each enabled alarm, from 1 to 255, along a square curve (a quarter of full brightness halfway), because low levels look brighter than they are. It stays at 255 while the alarm rings or is snoozed, and goes back to the play button's state when the alarm is dismissed or stops by itself.
- When both apply, the brighter one wins.

Tested with `wake_light_minutes` 1: the log showed level 1 at 60 s before the alarm, 64 at 30 s, 255 at the alarm time, and 0 after dismissing; reading `brightness` gave the same values.

## Stock services

At startup `clockd` stops:

- Cast and Google Assistant, with `/system/chrome/cast_cli stop cast`. This also stops `update_engine` and `crash_uploader`, which Cast's process manager starts.
- `lenovo_alarm`, `local_alarm`, `lenovo_status`, `panel_service`, `input_service`, `mute_service`, `iot_audio`, `audio_source`, `external_control`, `fdr_notify`, `sntpd` and `collectd`, with `stop`.

It logs each one, skips those that are already stopped, and checks that `adbd`, `wpa_supplicant`, `dhcpcd`, `net_mgr`, `watchdog`, `process_monitor` and `sshd` still run. `ota_service`, `bluetoothtbd` and `burning` are left alone.

The services stay stopped after `clockd` exits. `start <name>` brings one back, and a reboot brings back all of them.

## Exit

On `SIGTERM` or `SIGINT`, `clockd` blanks both chips and sets the brightness byte to `01` (display off), so a stopped `clockd` does not leave a time on the display that no longer advances. It also stops any sound, switches the amplifier off and the night light off. After `kill -9` the last frame stays, and a ringing alarm keeps the amplifier on until the next start of `clockd`. The status LEDs are not touched.

## Resource use

Measured over 600 s without `-debug`, with all the services above stopped, no alarm ringing, the amplifier off and no requests to the web UI:

| Measure | Value |
|---------|-------|
| CPU time | 13.2 s (user 5.6 s, system 7.6 s), 2.2 % of one core |
| memory (`VmRSS`) | 9.4 to 10.0 MB a few seconds after start, 12.6 MB after 10 minutes |
| threads | 9 to 10 |
| binary size | 10.4 MB |

Most of the CPU time goes to reading the accelerometer's ~120 reports per second: in an earlier run of 620 s, `clockd` without the web UI used 1.9 % of one core, and 0.4 % with the sensor switched off through its `enable` file. During that run Wi-Fi stayed connected (`wpa_state=COMPLETED`) and the clock did not reboot.

With the web UI polled for 601 s (`/status.json` every 2 s and the status page every 10 s, 291 requests from another computer on the Wi-Fi, none failed), `clockd` used 13.8 s of CPU time (user 5.9 s, system 8.0 s), 2.3 % of one core, and `VmRSS` went from 9.0 MB to 12.7 MB. The median response time measured with `curl -w '%{time_total}'` was 27 ms, 95 % were below 130 ms, and the slowest took 0.98 s. A single page load took 10 to 40 ms.

With a location in the Netherlands, so that the weather and the warnings are fetched every 15 minutes, `clockd` used 42.0 s of CPU time over 1926 s (2.2 % of one core), and `VmRSS` stayed between 14.6 and 15.3 MB from the first minute to the 32nd, with a peak (`VmHWM`) of 15.5 MB. The polls were 15 minutes apart in the log. The Dutch feed is about 70 kB. The German feed is 3.4 MB and is read into memory whole: after fetching it, `VmRSS` was 17.9 MB, with a peak of 21.1 MB.

## Code

| Path | Content |
|------|---------|
| `cmd/clockd` | the daemon: main loop, clock face, alarms, set mode, chime, stopping the stock services |
| `cmd/clockd/web.go`, `cmd/clockd/web/` | the web UI: handlers and HTML templates |
| `cmd/clockd/weather.go` | polling the weather and the warnings, and showing them on the display |
| `internal/display` | frames, digits, icons by name, temperature digits, brightness byte, serial ports |
| `internal/buttons` | `gpio_keypad`: current key state (`EVIOCGKEY`), key down/up events, and short presses, long presses and the reset chord |
| `internal/audio` | ALSA PCM and `Dummy Power` through ioctls, sound player, amplifier handling |
| `internal/tap` | accelerometer events and the tap detector |
| `internal/brightness` | light sensor and brightness curve |
| `internal/timesync` | SNTP client, DHCP lease, periodic sync |
| `internal/settings` | settings file and the alarm model |
| `internal/weather` | Open-Meteo geocoding and current weather, MeteoAlarm feed, area matching |
| `scripts/clockd_push.sh` | build, install and restart |
