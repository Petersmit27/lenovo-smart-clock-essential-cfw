# Home Assistant internals

How `clockd`'s Home Assistant parts work and how they were verified: the ESPHome native API, the media player and the voice assistant with its wake word. How to use them is in [home-assistant.md](home-assistant.md). The rest of `clockd` is in [daemon-internals.md](daemon-internals.md).

## ESPHome native API

`clockd` speaks the ESPHome native API on TCP port 6053, so Home Assistant's ESPHome integration takes the clock for an ESPHome device. `internal/esphome` is the server: framing, the Noise handshake, the protobuf subset, the messages and the entities. `cmd/clockd/homeassistant.go` holds the key, the pairing window, the entities with what feeds them, and the web UI page.

The protocol was read on 2026-12-08 in three places:

- aioesphomeapi 46.30.0, the client library of Home Assistant 2026.12.1: `_frame_helper/noise.py`, `_frame_helper/plain_text.py`, `connection.py`, `client.py`, and the message definitions in `api_pb2.py`;
- Home Assistant 2026.12.1, `homeassistant/components/esphome/`: `config_flow.py`, `manager.py`, `entry_data.py`, `entity.py`, `sensor.py`, `binary_sensor.py`, `event.py`, `light.py`, `number.py`, `select.py`, `switch.py`, `time.py`, and on 2026-12-09 `media_player.py` and `ffmpeg_proxy.py`;
- ESPHome's `dev` branch of that day: `api_frame_helper_noise.cpp`, `api_frame_helper_plaintext.cpp`, `api_connection.cpp`, `api_server.cpp`, `api.proto`, `mdns_component.cpp` and `noise.h`.

### Framing

| Session | Frame |
|---------|-------|
| plaintext | `00`, the body length as a varint, the message type as a varint, the protobuf body |
| Noise | `01`, the payload length as 2 bytes big-endian, the payload. After the handshake the payload is encrypted; inside it are the message type (2 bytes), the body length (2 bytes) and the body |

The first byte of a connection decides. `01` starts a Noise handshake. `00` is a plaintext session, taken only while the clock waits to pair. A paired clock answers `00` with the Noise frame `01` `Bad indicator byte`, as ESPHome's Noise code does; aioesphomeapi reports that as "Connection requires encryption". Any other first byte closes the connection.

The Noise handshake is `Noise_NNpsk0_25519_ChaChaPoly_SHA256`, done with `github.com/flynn/noise`:

1. The client sends a hello frame. aioesphomeapi sends it empty, `01 00 00`. Its length (2 bytes) and its payload follow `NoiseAPIInit` in the prologue, which is therefore `NoiseAPIInit\0\0`.
2. The clock answers with its hello: `01` (the protocol it chose), the device name, `00`, the MAC of `wlan0` as 12 lowercase hex digits, `00`. aioesphomeapi reads the name and MAC from it, also when the handshake then fails.
3. The client sends `00` and the first handshake message (its ephemeral key and a tag, 48 bytes).
4. The clock answers `00` and the second message (48 bytes). From then on the client sends with the first cipher state of the split, the clock with the second.

A handshake that fails gets a frame with `01` and the reason, then the connection closes. `Handshake MAC failure`, the reason for a wrong key, is the text aioesphomeapi reports as "Invalid encryption key".

### Protobuf

`internal/esphome/proto.go` encodes varints, length-delimited fields (strings, bytes) and fixed32 fields (floats, entity keys), and leaves out zero values, as proto3 does. The decoder also skips fixed64 fields. There is no generated code and no protobuf library.

### Messages

| Type | Message from the client | The clock |
|------|-------------------------|-----------|
| 1 | `HelloRequest` | `HelloResponse` (2): API version 1.10, `clockd <build date>`, the device name |
| 3 | `AuthenticationRequest` | ignores it. Home Assistant 2026.12.1 still sends it; ESPHome dropped passwords in 2026.1 |
| 5 | `DisconnectRequest` | `DisconnectResponse` (6), then closes |
| 7 | `PingRequest` | `PingResponse` (8) |
| 9 | `DeviceInfoRequest` | `DeviceInfoResponse` (10), below |
| 11 | `ListEntitiesRequest` | one list message per [entity](#entities): `ListEntitiesBinarySensorResponse` (12), `...LightResponse` (15), `...SensorResponse` (16), `...SwitchResponse` (17), `...TextSensorResponse` (18), `...NumberResponse` (49), `...SelectResponse` (52), `...MediaPlayerResponse` (63), `...TimeResponse` (103) or `...EventResponse` (107); then `ListEntitiesDoneResponse` (19) |
| 20 | `SubscribeStatesRequest` | a state message for each state it has, another one at every change: `BinarySensorStateResponse` (21), `LightStateResponse` (24), `SensorStateResponse` (25), `SwitchStateResponse` (26), `TextSensorStateResponse` (27), `NumberStateResponse` (50), `SelectStateResponse` (53), `MediaPlayerStateResponse` (64) or `TimeStateResponse` (104); and an `EventResponse` (108) for each event from then on |
| 32, 33, 51, 54, 65, 105 | `LightCommandRequest`, `SwitchCommandRequest`, `NumberCommandRequest`, `SelectCommandRequest`, `MediaPlayerCommandRequest`, `TimeCommandRequest` | passes the command to the entity, only in a session encrypted with the key; see [Controls](#controls) and [Media player](#media-player) |
| 38 | `SubscribeHomeAssistantStatesRequest` | one `SubscribeHomeAssistantStateResponse` (39) per state the clock wants, only in a session encrypted with the key; see [Weather and alerts from Home Assistant](#weather-and-alerts-from-home-assistant) |
| 40 | `HomeAssistantStateResponse` | kept when it is one of the states asked for, in a session that got them |
| 89, 91, 92, 119, 121, 123 | `SubscribeVoiceAssistantRequest`, `VoiceAssistantResponse`, `VoiceAssistantEventResponse`, `VoiceAssistantAnnounceRequest`, `VoiceAssistantConfigurationRequest`, `VoiceAssistantSetConfiguration` | see [Voice assistant](#voice-assistant), only in a session encrypted with the key |
| 124 | `NoiseEncryptionSetKeyRequest` | `NoiseEncryptionSetKeyResponse` (125), see [Pairing](#pairing) |
| other | | ignored, with a line in the `-debug` log. Home Assistant 2026.12.1 sends 34 (subscription to its actions) after connecting; it needs no answer |

Before the hello only a ping or a disconnect is taken; anything else closes the connection.

The API version is 1.10. In aioesphomeapi 46.30.0 and Home Assistant 2026.12.1, below 1.6 lights use the old color fields, and below 1.10 the voice assistant features come from an old field. From 1.14 on the object id may be left out. From 1.15 on Home Assistant asks for `DeviceCapabilities` (149) after the device info and waits for the answer, which `clockd` does not give. Below 1.11 the media player's features are made up from its `supports_pause` field; from 1.11 on they come from its `feature_flags` field (see [Media player](#media-player)). So 1.10 covers the lights, the media player and the voice assistant, and stays below 1.15.

`DeviceInfoResponse`:

| Field | Value |
|-------|-------|
| `name` | `device_name` |
| `mac_address` | the MAC of `wlan0`, in capitals with colons; Home Assistant's unique id for the device |
| `esphome_version` | the build date of `clockd`; Home Assistant shows it as the firmware |
| `model`, `manufacturer` | `Smart Clock Essential`, `Lenovo` |
| `webserver_port` | 80, which gives the device a Visit link to the web UI |
| `api_encryption_supported` | true |
| `api_encryption_provisionable` | true while the clock is not paired |
| `voice_assistant_feature_flags` | 53, see [Voice assistant](#voice-assistant) |
| `friendly_name`, `project_name` | empty |

With `friendly_name` empty, Home Assistant names the device after `name`, with a capital: `Luna`. `project_name` stays empty because Home Assistant splits it at the first dot into the manufacturer and the model it shows (`async_get_manufacturer_model` in `manager.py`); a project name would replace Lenovo and Smart Clock Essential, and one without a dot fails there (?, read in the source, not tried).

### Entities

| Object id | Type | Device class | Unit, decimals, state class | Category | Event types |
|-----------|------|--------------|-----------------------------|----------|-------------|
| `illuminance` | sensor | `illuminance` | lx, 1, measurement | | |
| `mute` | binary sensor | | | | |
| `alarm_button`, `play_button`, `plus_button`, `minus_button` | event | `button` | | | `press`, `hold` |
| `tap` | event | | | | `tap` |
| `alarm` | event | | | | `ringing`, `snoozed`, `dismissed`, `timeout` |
| `alarm_ringing` | binary sensor | | | | |
| `ringing_alarm` | sensor | | 0 | | |
| `time_synced` | binary sensor | | | diagnostic | |
| `wifi_signal` | sensor | `signal_strength` | dBm, 0, measurement | diagnostic | |
| `weather_warning` | text sensor | | | | |

The names are the object ids in words: `Illuminance`, `Mute switch`, `Alarm button`, `Wi-Fi signal` and so on. The controls are listed in [Controls](#controls). An entity's key in the API is the 32-bit FNV-1 hash of its object id, so it stays the same across restarts. Home Assistant 2026.12.1 builds the entity's unique id from the device's MAC and the entity's name (`build_unique_id` in aioesphomeapi's `model.py`, version 3: `<MAC>/0/sensor/Illuminance`), so renaming an entity in `clockd` would give Home Assistant a new entity and orphan the old one. Home Assistant calls them `sensor.luna_illuminance`, `binary_sensor.luna_mute_switch`, `event.luna_alarm_button` and so on.

States and events are sent differently, as in ESPHome:

- A state (sensor, binary sensor) is kept by the server. A client gets each state when it subscribes and then every change; a value equal to the last one is not sent again.
- An event is not kept. It goes to the sessions subscribed at that moment, in the order of firing, and is lost for a client that is not connected. Home Assistant's `entry_data.py` passes on every `EventResponse`, also one equal to the previous (it skips equal states, but not events).
- Each session has a queue of 16 events. When it is full, because the client does not read, further events for that session are dropped, with a line in the `-debug` log. Firing an event never waits for the network, so the buttons and the alarms behave the same whether Home Assistant is connected, slow or gone.
- One goroutine per session sends both. Events keep their order among themselves. Before an event the goroutine sends every state that was set before the event was fired, so the `ringing_alarm` sensor arrives before its `ringing` event (unit test `TestSensorsAndEvents`, and measured against Home Assistant, see [Verification](#verification)). A state set after an event may still arrive before it: at a dismissal, the sensor's `0` came before the `dismissed` event 11 times out of 13 and after it twice.

Because events are lost while Home Assistant is not connected, the `alarm` event alone cannot tell whether an alarm rings now: after a restart of `clockd` during a ring, Home Assistant's last `alarm` event stays `ringing` (measured, see [Verification](#verification)). The binary sensor `alarm_ringing` is there for that: the main loop sets it every round from the alarm's state, and as a state it is sent again at every connect.

What feeds them:

- `illuminance`: the light level rounded to 0.1 lux, sent when it changed by at least 0.2 lux and by a tenth of the last value sent, and at most every 10 s. Without that margin a dark room, where the reading moves between 0.0 and 0.1 lux, gave Home Assistant a new value every 10 to 15 s. The value is a 32-bit float, so Home Assistant stores 0.6 as `0.600000023841858` and shows it with one decimal.
- `mute`: the switch read with `EVIOCGKEY` at start, then each key event of the switch (see [hardware.md](hardware.md#mute-switch)). It has no state when the keypad cannot be opened.
- the button events: the presses of [`buttons.Presses`](daemon-internals.md#button-presses), a short press as `press` and a long press as `hold`, before the main loop acts on them. A long press is reported at 2 s while the key is still down. The reset chord and presses of two keys together give none.
- `tap`: every tap that the [tap detector](daemon-internals.md#tap-detection) reports, whether or not an alarm rings. Moving or picking up the clock is not reported: the detector takes it as one long spike and drops it, so there is no movement event.
- `alarm`: `ringing` when an alarm starts and when a snooze ends, `snoozed` on a tap while it rings, `dismissed` on the alarm button while it rings or is snoozed, `timeout` after `ring_timeout_minutes`. A [reset](daemon-internals.md#reset) while it rings stops it without an event; the reset unpairs anyway.
- `time_synced`: on while the last successful sync with the [time server](daemon-internals.md#time-server) is less than 3 hours old (a sync every hour, so two may fail). A time set from a browser does not count.
- `weather_warning`: with an alert entity set, the text of that entity (see [Weather and alerts from Home Assistant](#weather-and-alerts-from-home-assistant)); otherwise the headlines of the [MeteoAlarm](daemon-internals.md#meteoalarm) warnings in force now, as long as the warning icon would show them (`weather_alerts` on, data less than an hour old), each headline once, joined with `; ` and cut to 255 characters, Home Assistant's limit for a state. `none` otherwise.
- `wifi_signal`: the level of `wlan0` in `/proc/net/wireless` (the fourth column, `-56.` for -56 dBm), read once a minute and sent when it moved by 3 dB or more from the last value sent; no value while the line is missing or not negative, and Home Assistant keeps the last one. The web UI's status page reads the same file. On the clock that value matched `wpa_cli signal_poll`'s `RSSI` in 6 readings 3 s apart (-56 to -60 dBm). It also changes without `wpa_cli`, by 1 to 5 dB from one reading to the next 4 s later. Reading it costs a file read a minute, also when the clock is not paired.

### Controls

| Object id | Type | Range, options | Category | Setting |
|-----------|------|----------------|----------|---------|
| `night_light` | light, color mode brightness (3) | brightness 0 to 1 | | on: the state set by holding minus; brightness: `night_light_level` / 255 |
| `brightness_offset` | number | -9 to 9, step 1 | config | `brightness_offset` |
| `display_off_below_lux` | number, lx | 0 to 50, step 0.1 | config | `display_off_below_lux` |
| `volume` | number | 1 to 10, step 1 | config | `volume` |
| `time_format` | select | `24h`, `12h` | config | `time_format` |
| `temperature_unit` | select | `C`, `F` | config | `temperature_unit` |
| `weather_alerts` | select | `auto`, `on`, `off` | config | `weather_alerts` |
| `wake_word_sensitivity` | select | `slightly sensitive`, `moderately sensitive`, `very sensitive` | config | `wake_word_sensitivity` |
| `wake_sound` | select | `soft`, `rising`, `low`, `off` | config | `wake_sound` |
| `alarm_<n>_time` | time | hour and minute | | slot n's time |
| `alarm_<n>` | switch | | | slot n's enabled flag |
| `alarm_<n>_repeat` | select | `once`, `weekdays`, `weekend`, `daily`, `custom` | | slot n's repeat rule |
| `alarm_<n>_silent` | switch | | | slot n's silent flag |

The ranges and options are the constants and lists of `internal/settings` that the settings file and the web UI check, so there is one copy of them. `display_off_below_lux` has an upper limit of 50 lux, because a number in Home Assistant needs one. 50 lux is where the second-brightest step of the [brightness curve](daemon-internals.md#brightness) starts; room light with lamps on reads about 2 lux. A settings file with more than 50 gets the default, 0.5, with a line in the log, and the web UI refuses it. The light lists only the color mode brightness: with API 1.10, Home Assistant reads `supported_color_modes` and ignores the legacy flags (`supported_color_modes_compat` in aioesphomeapi's `model.py`); it sends the brightness as 0 to 1. Home Assistant offers flash and transition for every ESPHome light with brightness; the clock ignores both. `weather_alerts` is a select rather than a switch, because `auto` is a third state that a switch cannot show.

The command path:

1. The session's reader gets the command. In a plaintext session or a Noise session with the zero key, that is while pairing, it is refused and logged at most once a minute. A command for an unknown key, or of the wrong kind for its entity, is ignored with a line in the `-debug` log. A select command with an option that is not in the list is ignored.
2. The entity's callback in `cmd/clockd/homeassistant.go` turns it into the text the web UI's forms send: a number as its shortest decimal (`7`, `0.1`, `NaN`), the light's brightness as `round(brightness × 255)`, an alarm time as `HH:MM`. Seconds of a time are dropped.
3. It goes to the main loop as a `request` on the same channel as the web UI's forms, and the loop checks it with `settings.Apply` for settings and with `MinuteOfDay.UnmarshalText` and `Days.UnmarshalText` for alarms, as the forms are checked. NaN, infinities, a volume of 2.5, an hour of 24 or more, an alarm slot that no longer exists: all are refused there.
4. A refused command changes nothing and is logged with the reason. Home Assistant does not change its state for a command (its `number.py`, `select.py`, `switch.py`, `light.py` and `time.py` only send the command and wait for a state), so it keeps showing the clock's value. Sending the same state again would not help: `entry_data.py` drops a state equal to the last one.
5. An accepted command changes the settings at once and is saved at once, unless the last save for a command is less than 5 s old. Then the save waits until 5 s after that one and takes every change that came in the meantime. A save for any other reason (a button, the web UI, a ringing alarm) also saves a waiting change, `SIGTERM` saves it before `clockd` exits, and a change of the settings file on disk drops it; Home Assistant then gets the file's values.

`custom` in the repeat select stands for any set of days that is not one of the four rules. Choosing it from Home Assistant is refused, and the select keeps its state.

States go the other way through one call: every round of the main loop (twice a second, and after each request) calls `setControls` with the settings, the night light's state and the warning text. When they differ from the last round's, it builds every control's state and the server sends the ones that changed; otherwise it only compares (15 µs on the clock, against 0.45 ms for building the states; Go benchmarks run on the clock). So a change from the web UI, the buttons, set mode, the settings file, a `once` alarm that switches itself off, or Home Assistant itself reaches Home Assistant the same way.

The alarm entities follow the number of slots in the settings. When it changes, the server gets the new list and sends a `DisconnectRequest` to every session, as when the key is set. Home Assistant lists the entities only when it connects (`device_info_and_list_entities` in `manager.py`); when it reconnects, `async_static_info_updated` in `entity.py` adds the new ones and removes from its entity registry the ones that are no longer listed. The unique id comes from the name (`<MAC>/0/switch/Alarm 4`), so a slot that comes back gets its old entity ids again.

Limits for the controls, against a client that has the key and misbehaves:

- commands are taken one at a time, at most every 50 ms over all sessions; the reader of the session waits, so a flood fills the socket buffers and delays the commands, Home Assistant's included, but not the main loop;
- commands write the settings file at most once per 5 s, also under a steady flood. The file is about 1 KB. `/data` is UBIFS on 476 erase blocks of 248 KiB with 4 KiB pages; the highest erase count in `/sys/class/ubi/ubi8/max_ec` was 240 on 2026-12-08. How many erase cycles the NAND takes is not known (?), so the limit guards against an automation that loops, not against normal use;
- out-of-range and non-finite values, unknown options and keys and long strings are refused before or in the main loop, as above. Messages stay below the 8 KiB limit of every session.

### Media player

The entity `media_player`, named `Media player`, is listed with `ListEntitiesMediaPlayerResponse` (63): `supports_pause` (field 8) set, and two `supported_formats` (field 9), both `flac`, 48000 Hz, 2 channels, `sample_bytes` 2, the first with purpose default (0) and the second with purpose announcement (1). Its state is `MediaPlayerStateResponse` (64): state idle (1), playing (2) or paused (3), `volume` as `media_volume` / 10, and `muted`. Read on 2026-12-09 in Home Assistant 2026.12.1 (`esphome/media_player.py`, `esphome/ffmpeg_proxy.py`) and aioesphomeapi 46.30.0 (`model.py`, `client.py`):

- Below API 1.11, aioesphomeapi gives the player play media, browse media, stop, volume set, mute and announce, and pause and play when `supports_pause` is set (`feature_flags_compat`). That is everything the clock does, so it stays at 1.10. At 1.11 the field `feature_flags` (11) would be used instead; it would add turn on and off, volume step, enqueue, repeat and clear playlist, none of which the clock does. Measured: Home Assistant showed `supported_features` 1200653, which is pause, volume set, mute, play media, stop, play, browse media and announce.
- Home Assistant maps the states idle, playing, paused, off and on, but has no state for announcing (`_STATES` in `media_player.py`), so the clock reports playing during an announcement, as ESPHome does.
- For a URL, Home Assistant hands the clock a URL of its own ffmpeg proxy, `/api/esphome/ffmpeg_proxy/<device>/<random>.flac`, made absolute with Home Assistant's internal URL. It picks the first format with purpose default, or for an announcement the first with purpose announcement. The proxy needs no login and runs `ffmpeg -i <url> -f flac -ar 48000 -ac 2 -sample_fmt s16 ... pipe:`, and streams ffmpeg's output without a `Content-Length`. So a radio station is one endless FLAC stream, and a file one that ends. `extra: {bypass_proxy: true}` in `play_media` skips the proxy; Music Assistant does that and sends its own stream in the first listed format (read in Music Assistant 2.10.15, not tried).
- `MediaPlayerCommandRequest` (65) carries `has_command`/`command` (3), `has_volume`/`volume` (5), `has_media_url`/`media_url` (7) and `has_announcement`/`announcement` (9). A URL with the announcement flag is an announcement; any other URL replaces the media, also with `command` enqueue (8), because the clock keeps no queue. Commands play (0), pause (1), stop (2), mute (3), unmute (4) and toggle (5) act on the player, volume up (6) and down (7) change `media_volume` by one; repeat, clear playlist and turn on or off do nothing. A volume becomes `round(volume × 10)`, held to 1 to 10, so 0 gives 1.
- The volume goes to the main loop as a change of `media_volume`, like the other [controls](#controls), and is saved with the same 5 s rule. Mute and the other commands go to the main loop as a request for the player and are not saved. The URL is logged without its query, because Home Assistant signs media URLs with a token there.

How the clock plays it is in [Media](#media).

### Weather and alerts from Home Assistant

The settings `weather_entity` and `alert_entity` make the clock ask Home Assistant for entity states, as an ESPHome device does with `homeassistant` sensors. Read on 2026-12-08 in aioesphomeapi 46.30.0 (`client.py`: `subscribe_home_assistant_states_and_services`, `client_base.py`, message ids 38, 39 and 40 in `core.py`, fields in `api_pb2`) and Home Assistant 2026.12.1 (`manager.py`: `async_on_state_subscription`, `_send_home_assistant_state`, `_send_home_assistant_state_event`):

- After connecting, Home Assistant sends `SubscribeHomeAssistantStatesRequest` (38, no fields) together with 20 and 34. It keeps listening for `SubscribeHomeAssistantStateResponse` (39: `entity_id` 1, `attribute` 2, `once` 3) for the whole session.
- For each subscription it sends the current state at once, then each change, as `HomeAssistantStateResponse` (40: `entity_id` 1, `state` 2, `attribute` 3). For an attribute it sends the attribute as text (`str()` in Python; booleans as `on`/`off`).
- It sends nothing when the entity does not exist, or the attribute is missing. When the entity or the attribute is removed later, it sends `None`. It sends nothing again while the value stays the same, so there is no periodic resend.
- The integration's "allow the device to perform Home Assistant actions" option applies to actions only, not to these subscriptions.

What the clock asks for: with a weather entity, its state (the condition) and the attributes `temperature`, `temperature_unit`, `wind_speed` and `wind_speed_unit`; with an alert entity, its state. `once` is never set. Home Assistant asks for the list only when it connects, so a changed list ends the sessions with a `DisconnectRequest`, as a changed list of entities does, and Home Assistant connects again about 5 s later.

Limits:

- The clock answers 38 only in a session encrypted with the key. A plaintext or zero-key session in the pairing window gets no subscriptions, and its states are ignored, so it cannot feed the clock weather.
- A state is kept only from a session that got the subscriptions, and only for an entity and attribute asked for. It is kept as at most 255 printable characters; messages are at most 8 KiB anyway.
- The states sit in a map in `internal/esphome`. The main loop reads it once per round (twice a second) and makes no request of its own, so a flood of states does not wake the main loop. Nothing of it is saved. Each change of values is one line in the log, so a flood that keeps changing them writes at most two lines a second per entity.
- When the last session that got the subscriptions ends, the states are dropped; Home Assistant sends them all again when it reconnects.
- Numbers are taken only when finite and at most 1000 in size, so `nan`, `inf` or `1e300` cannot reach the conversion to whole degrees.

Conversion (`internal/weather/homeassistant.go`): temperature from `°C` or `°F` to °C (the two units Home Assistant has for a weather entity); wind from `km/h`, `m/s`, `mph`, `kn`, `ft/s` or `Beaufort` (0.836 × B^1.5 m/s, so force 6 is 44 km/h and lights the wind icon, force 5 is 34 km/h and does not) to km/h. These are the units Home Assistant's weather entities allow (`VALID_UNITS_TEMPERATURE` and `VALID_UNITS_WIND_SPEED` in its `weather/const.py`, plus kelvin). A missing value, an unknown unit or a value that is not a number leaves the temperature digits blank or the wind icon off; the condition icons still show. The condition is mapped to icons by the table in [daemon.md](home-assistant.md#weather-from-home-assistant). It follows the mapping of Open-Meteo's codes where the two meet (Home Assistant's own `open_meteo` integration maps codes 0 and 1 to `sunny`, 2 to `partlycloudy`, 3 to `cloudy`, 45 and 48 to `fog`, and so on); `clear-night` shows the sun, as WMO code 0 does at night. The display has no hail or night icon: `hail` shows snow.

The alert rule: a state of `off`, `none`, `false` (any case), a number equal to zero (`0`, `0.0`) or empty is no warning; any other known state is one, with the state as its text. `on` says nothing by itself, so its text is `<entity> is on`.

The clock's own `sensor.<device_name>_weather_warning` is refused as alert entity by the settings check, also when `device_name` is changed to match. Home Assistant builds that id with `slugify("<device_name> Weather warning")`, which turns hyphens into underscores: checked with its `slugify` for `luna`, `m-five` and `my-clock-2`, and on the test Home Assistant for a device named `mfive`. An entity renamed in Home Assistant gets past the check. That loop is harmless: with a test server on the host and the test Home Assistant on 2026-12-08, the own sensor as alert entity stayed at `none`, and an echo of a text gives the same text.

Staleness, in `cmd/clockd/weather.go` (`haFeed`): Home Assistant counts as vouching for its values while a session that got the subscriptions is open and the entity's state is known, that is not `unavailable`, `unknown` or `None`. The values of the last such round are kept, with that time as their age. Before the first such round, after a start of `clockd` or with a newly set entity, Home Assistant is not the source yet and the poller goes on, so a clock that starts while Home Assistant is away shows Open-Meteo's weather at once (unit test `TestWeatherFeed`, and measured on the clock, see below).

- Home Assistant is the source for an hour after it last vouched. In that hour the clock shows its last values, if any, and the poller does not ask Open-Meteo or MeteoAlarm. This is the same hour after which Open-Meteo data is blanked, so a value is never shown more than an hour after its source last stood by it.
- After that hour, the clock uses Open-Meteo or MeteoAlarm data again, which the poller then fetches at once, if `location` is set. As soon as Home Assistant vouches again, it is the source again. Switching to Open-Meteo needs an hour without Home Assistant, so the sources cannot flap.
- Home Assistant cannot tell the clock that a weather integration stopped updating while its entity stays available; the clock then shows the old values for as long as that lasts.
- The hour is measured on Go's monotonic clock, so the time sync after a boot does not shorten or stretch it.
- Home Assistant sends the state and each attribute as separate messages. A round that falls between them would show the new condition with the old temperature, or no temperature after a reconnect, for half a second (?, not seen: the messages of one change arrived within the same round in every test).

The clock logs each switch (`weather: from Home Assistant's weather.home, Open-Meteo is not asked`, `weather: no values from Home Assistant's weather.home, Open-Meteo is asked`) and each change of values (`weather from weather.home: -3.4 °C, condition rainy, icons rain+wind, wind 45 km/h`).

The bytes were checked against aioesphomeapi 46.30.0's `api_pb2` (`SerializeToString` of `SubscribeHomeAssistantStateResponse` with and without an attribute, and of the `HomeAssistantStateResponse` messages its client sends), in `internal/esphome/subscribe_test.go`.

Checked without the clock on 2026-12-08: `clockd`'s Home Assistant code (`loadHomeAssistant`, `states`, `updateFeeds`, `shownWeather`, `setControls`) ran in a throwaway Go test on the host, and the test Home Assistant 2026.12.1 paired with it as a second ESPHome device. States were set through Home Assistant's REST API and the display bytes and states were logged every 200 ms:

- the state and the 4 attributes arrived within a second of connecting; alert `on`, `Red: storm <b>&` and `0` gave the expected text and warning bit;
- `unavailable` set without attributes: Home Assistant sent `None` for every attribute, and the last values stayed;
- -0.4 °C showed `0` without a minus; `12,5` left the digits blank; 99.5 °F showed `38`; Beaufort 6 lit the wind icon;
- an entity deleted in Home Assistant: `None` for the state and the attributes; an entity that did not exist when Home Assistant connected: nothing, then all values as soon as it was created;
- a restart of Home Assistant: the session ended, the states were dropped, and the last values stayed while it came back;
- aioesphomeapi's own client with the key: without a subscription request, nothing changed; with one, it got the 6 subscriptions (`attribute` empty for the state) and its states replaced Home Assistant's until Home Assistant sent a change. Any client with the key is trusted that far.

Verified on the clock on 2026-12-08 against Home Assistant 2026.12.1 with a template weather entity driven by `input_select` and `input_number` helpers, an `input_boolean` and an `input_text` as alert entities, and the display bytes from the `-debug` log (second chip; byte 1 the ones digit, byte 3 minus `01`, hundreds `06`, °F `08`, °C `10`, fog `20`, warning `40`; byte 4 sun `01`, cloudy `02`, wind `04`, snow `08`, rain `10`, thunderstorm `20`):

| Step | Result |
|------|--------|
| both entities set on the Home Assistant page | `asking for 6 states`, the session ended, Home Assistant connected again 5 s later, the weather 1 s after that; `weather: from Home Assistant's weather.test, Open-Meteo is not asked` and the same for MeteoAlarm. On 2026-12-09 the log had no `GET` line for 20.5 minutes after that, past the 15-minute poll, without `-debug` and with it |
| every condition at 5 °C, wind 10 km/h | byte 4: `sunny`, `clear-night` `01`; `partlycloudy`, `cloudy` `02`; `rainy`, `pouring` `10`; `snowy`, `hail` `08`; `snowy-rainy` `18`; `fog` byte 3 `30` (°C and fog); `lightning` `20`; `lightning-rainy` `30`; `windy` `04`; `windy-variant` `06`; `exceptional` `00` |
| -3.4, -15, -0.4, 99.5, 150, 199, 200, -199.6 °C, clock in °C | `-3`, `-15`, `0`, `100`, `150`, `199` with minus and hundreds as needed; 200 and -199.6 left the digits and unit blank |
| 40, -30, 93.4 °C, clock in °F | `104`, `-22`, blank (200 °F) |
| Home Assistant switched to US customary units (`temperature: 104`, `-22`, `26` °F; wind in mph), clock in °F, then in °C | `104`, `-22`, `26` °F; `-3` °C |
| wind 38.9 and 39 km/h | wind icon off, on. In mph Home Assistant rounds 39 km/h to 24.23 mph, 38.99 km/h, so the icon stayed off |
| six temperature changes, read on `/status.json` from another computer | 0.14 to 0.59 s after the service call returned |
| the weather entity `unavailable` | the last values stayed on the display; the page said `weather.test is unavailable; the last values are shown until` an hour later |
| `input_boolean` alert on, off | warning bit `40` on and off; `sensor.luna_weather_warning` `input_boolean.test_storm is on`, then `none`, both before the display was read 2.5 s after the change |
| `input_text` alert `Orange wind warning <b>&`, then `none` | warning on, the sensor showed the text unchanged; then off and `none` |

Verified on the clock on 2026-12-09 with the committed build, the same entities and Home Assistant, the display bytes from the `-debug` log and the page and `/status.json` read with `curl`:

| Step | Result |
|------|--------|
| alert state set to each of `Red: storm`, `green`, `on` | warning bit `40` on; the Weather warning sensor showed `Red: storm`, `green`, `input_text.test_warning is on` |
| alert state set to each of `0`, `0.0`, ` 0 `, `off`, `OFF`, `none`, `false`, empty | warning bit off, the Weather warning sensor `none` |
| alert `unavailable` and `unknown` set through the REST API while `Red: storm` was shown | the warning and the sensor stayed; the page said `input_text.test_warning is unavailable; the last values are shown until` an hour after the last known state |
| refusals on the page: `sensor.outside`, `weather`, `weather.`, `weather.test!` as weather entity; `sensor.luna_weather_warning` (also in capitals and with spaces around it), `input_text`, a space in the id, `_x.y`, `a.b.c`, `sensor.x_`, `sensor.ü`, `sensor..x`, a newline, 257 characters as alert entity | each 400 with the reason, the settings file unchanged (same `md5sum`); a POST without a session went to `/login`, one with a foreign `Origin` got 403 |
| the clock's other entities as alert entity: `binary_sensor.luna_alarm_ringing`, `binary_sensor.luna_time_synced` | taken; off and `none`, then the warning on and the sensor `binary_sensor.luna_time_synced is on`, steady |
| entities that do not exist set on the page | Open-Meteo and MeteoAlarm fetched at once and shown; the page said `Waiting for Home Assistant (Home Assistant sent nothing for weather.nope: check that the entity exists); Open-Meteo is used until it sends.` |
| entities made through the REST API, set on the page, then deleted in Home Assistant | 12 °C, sun and the warning shown; after the deletion the display stayed, the sensor kept `Red: storm`, the page named the entity and said the last values are shown until an hour later (the build of that day worded it `weather.tmp is None`; it now says `weather.tmp no longer exists in Home Assistant`); no log line |
| `ha-test` stopped while it was the source (`docker stop`), the clock not restarted | the page said `Home Assistant is not connected; the last values are shown until` an hour after the session ended; no `GET` and the same display for 59 minutes; exactly one hour after the session ended the switch to Open-Meteo (and MeteoAlarm) was logged, both fetched in the same second, Open-Meteo's values and no warning on the display, the page said `Home Assistant has given nothing for an hour (Home Assistant is not connected), so Open-Meteo is used until it does.` |
| `ha-test` started again | 2 s after Home Assistant connected, `weather: from Home Assistant's weather.test, Open-Meteo is not asked` and the same for MeteoAlarm; its values and the warning back on the display |
| `clockd` restarted while `ha-test` was stopped | the time and Open-Meteo's temperature and icons on the display 1 s after the start, both feeds fetched; the page said `Waiting for Home Assistant (Home Assistant is not connected); Open-Meteo is used until it sends.` After `docker start`, Home Assistant's values 2 s after it connected, and no `GET` in the 16 minutes that followed |
| `clockd` restarted with `ha-test` running | `asking for 6 states` at the start, Home Assistant connected 3 s later and the values came 1 s after that. The poll at the start had begun before: the Open-Meteo request was 1 s before Home Assistant's values, and the MeteoAlarm request in the same second as them |
| both fields cleared on the page | `asking for 0 states`, Open-Meteo and MeteoAlarm fetched in the same second and shown; no note on the page |
| `docker logs ha-test` over the whole run | no line about the clock or the ESPHome integration; only the warning for the test's custom component and, after the first `docker stop`, the recorder's warning that the database was not shut down cleanly |

CPU and memory with Home Assistant as the source are in the table under [Resource use](daemon-internals.md#resource-use).

### Pairing

| State | Port 6053 | Takes | `_esphomelib._tcp` TXT records |
|-------|-----------|-------|--------------------------------|
| not paired | closed | nothing | not announced |
| pairing window, 5 minutes | open | plaintext, and Noise with the all-zero key | `version=<build date>`, `mac=<12 hex digits>`, `network=wifi`, `api_encryption_supported=Noise_NNpsk0_25519_ChaChaPoly_SHA256`, `api_provisioning=zero-psk` |
| paired | open | Noise with the key | `version`, `mac` and `network` as above, `api_encryption=Noise_NNpsk0_25519_ChaChaPoly_SHA256` |

These are the TXT records of ESPHome's `mdns_component.cpp` that Home Assistant reads, without the ones that describe ESPHome firmware (`config_hash`, `platform`, `board`). The service goes into the [mDNS](daemon-internals.md#mdns) responder's list when a window opens or the clock is paired, and leaves it otherwise; a change of the TXT records sends a goodbye for the old record and announces the new one.

The key is only taken from a `NoiseEncryptionSetKeyRequest` in a Noise session with the zero key, while the window is open: base64 of 32 bytes that are not all zero. Over plaintext it is refused, so the key never crosses the network unencrypted; ESPHome still takes it there, with a warning that this ends in 2027.2.0, and Home Assistant 2026.12.1 uses the zero-key session when the device info says `api_encryption_provisionable`. A paired session cannot change the key either.

When the key is taken, `clockd` writes `/data/cfw/homeassistant.json` with the key in base64 (`{"noise_psk": "..."}`, mode 600, through a temporary file, `fsync` and rename like the [settings file](daemon-internals.md#settings-file)), closes the window and answers success. 100 ms later it sends a `DisconnectRequest` to every session, closes them, and from then on takes only the new key, as ESPHome's `api_server.cpp` does. At start a file that cannot be read, or whose key is not 32 bytes, is logged and counts as not paired.

Unpair in the web UI, a [reset](daemon-internals.md#reset) and the end of a window without pairing all close the port and end the sessions. Unpair and the reset also remove the file. The window opens only from the web UI, behind the [login](daemon-internals.md#login), and not on the setup hotspot, which serves only the Login and Wi-Fi pages.

Home Assistant's `config_flow.py` has two ways in, and both end in the same key exchange. Discovery (`async_step_zeroconf`) aborts without a `mac` TXT record. It takes the unique id from `mac` and the name from `friendly_name` or the host name; with `api_encryption` in the TXT records it skips plaintext. The manual step (`async_step_user`) takes the host and port. Both go on to `_async_try_fetch_device_info`. Without `api_encryption`, it fetches the device info in plaintext and creates the entry. The integration then sends the key itself (`_handle_dynamic_encryption_key` in `manager.py`).

### Limits

Against a peer on the network that does not follow the protocol:

- at most 4 sessions at a time. A fifth connection ends a session that has not said hello yet, so silent connections cannot keep Home Assistant out; when all 4 have said hello, the new connection is closed at once;
- the handshake and the hello within 20 s of the connection;
- after the hello, a session ends after 2 minutes without a message. `clockd` pings each session every minute, as ESPHome does. aioesphomeapi pings only after 20 s without a message from the clock, so while the light level changes it does not ping at all;
- a write that takes more than 10 s ends the session;
- handshake frames of at most 128 bytes and messages of at most 8 KiB, as ESPHome's limits for the handshake and for small devices; a larger length ends the session before anything is read;
- two goroutines per session, one reading, one sending state changes, events and pings;
- at most 16 events queued per session, see [Entities](#entities);
- refused sessions are logged at most once a minute.

### Verification

Against Home Assistant 2026.12.1 in a container on another computer, which reached the clock through a router and a VPN, so without mDNS. The flows were driven through Home Assistant's REST and WebSocket API, the web UI with `curl` and the login code read from the `-debug` log.

| Step | Result |
|------|--------|
| not paired, no window | `dig @<address> -p 5353 _esphomelib._tcp.local PTR` got no answer, `_services._dns-sd._udp.local PTR` only `_http._tcp.local.`; port 6053 closed |
| Pair in the web UI | 303 back to the page, which said "Waiting for Home Assistant" and the end time; `home assistant: pairing window open for 5m0s`; the next display write `73 77 30 50 00 00 / 00 00 00 00 00 00, control ff`: `PAIr`, no icons, full brightness; `netstat` showed 6053 |
| `dig` in the window | PTR `luna._esphomelib._tcp.local.`, SRV `0 0 6053 luna.local.`, TXT with the records in the table above |
| Home Assistant's manual step with the address and port 6053 | `create_entry`, title `luna`. In the clock's log: a plaintext session of the flow; a plaintext session of the integration; a Noise session with the zero key; `key set`; the sessions closed; 6 s later a Noise session with the key that stayed. The page said Paired, with Home Assistant connected; the TXT record had `api_encryption`; the digits showed the time again; the file had mode 600 |
| the device in Home Assistant | name `Luna`, manufacturer Lenovo, model Smart Clock Essential, firmware `2026-12-08`, configuration URL `http://<address>:80`; entity `sensor.luna_illuminance` in lx, device class illuminance |
| values | 0.0 lux in the dark room; with a login code on the display the night light breathes and the sensor read 0.5 to 0.6 lux; Home Assistant's history had 0.0, 0.6, 0.5, 0.6, 11 s apart |
| aioesphomeapi 46.30.0 inside the container, paired | plaintext: `RequiresEncryptionAPIError` "Connection requires encryption"; the zero key: `InvalidEncryptionKeyAPIError` with `received_name=luna` and the MAC; Home Assistant's key: API 1.10, the device info above, the sensor and a state |
| `killall clockd`, restarted by the start script | `home assistant: paired, listening on port 6053`, and Home Assistant connected with its key 1 s after the start. A restart of Home Assistant reconnected as well |
| Unpair in the web UI | the file gone, port 6053 closed, a goodbye for the 4 records of the service; Home Assistant showed the sensor `unavailable` |
| Pair, and no pairing for 5 minutes | `home assistant: pairing window closed without pairing, port 6053 closed` exactly 5 minutes later, a goodbye, no PTR answer, the time back on the digits. During the window Home Assistant, which still had the old key, got `Handshake MAC failure`, fetched the device info in plaintext and started a re-authentication flow, step `reauth_encryption_removed_confirm` |
| Pair, and that flow confirmed | `reauth_successful`; the clock got a key over the zero-key session and Home Assistant reconnected with it |
| discovery | the entry deleted, Unpair, Pair. A small test integration in that Home Assistant started the ESPHome flow with source `zeroconf` (`hass.config_entries.flow.async_init`) with the host name, port and TXT records that `dig` read from the clock. The flow stopped at `discovery_confirm`, titled `luna`, with the MAC as unique id; confirmed, it created the entry and paired as above |

The sensors and events were checked the same way on 2026-12-08, with a script in the container that printed every `state_changed` of the clock's entities from Home Assistant's WebSocket API. Buttons were injected with `sendevent` into `/dev/input/event0`, taps with `rawwrite` into `/dev/input/event1` (see [hardware.md](hardware.md#accelerometer-mir3da)).

| Step | Result |
|------|--------|
| the encoding | the Go tests compare the list, state and event messages with the bytes that aioesphomeapi 46.30.0's `api_pb2` classes give for the same values, one per entity type; the message ids 12, 21, 107 and 108 and the field numbers were read from the same classes |
| `clockd` started with the new entities | Home Assistant reconnected by itself and added the 9 new entities, with the device classes, units, categories and event types of the table above; no new line in Home Assistant's log |
| plus held 3 s, then minus, play twice, alarm twice, short presses (150 ms) | `hold` for the plus button 2 s after the key went down, then `press` for each of the others, each in the same second as its press line in the `-debug` log (the log has whole seconds) |
| alarm held 3 s | `hold`; set mode opened and closed by itself 30 s later |
| a tap | `tap` |
| an alarm with `snooze_minutes` and `ring_timeout_minutes` 1, volume 1: a tap 10 s after it started, the alarm button 10 s after the snooze ended; a second alarm left alone | `ringing`, `tap` and `snoozed`, `ringing` 60 s later, `press` for the alarm button and `dismissed`; then `ringing` and `timeout` 60 s later. Each in the same second as its line in the clock's log |
| mute | `off` with the switch as it is. A key-down of the switch (`KEY_POWER`, 116) injected with `sendevent`, then a key-up 3 s later: `on`, then `off`. Flipping the real switch was not tried |
| Wi-Fi signal | -56, -61, -55, -59 dBm over 10 minutes; by hand, `/proc/net/wireless` and `wpa_cli signal_poll` both read -57 |
| time synced | `on` |
| a second client, paired with Home Assistant's key through aioesphomeapi, subscribed and then stopped with `SIGSTOP`; 40 play presses, 300 ms apart | all 40 handled in the clock's log at the usual pace (the night light on and off, as play did then), all 40 events in Home Assistant, none dropped for the stopped client (they fit in the socket buffers); the stopped client's session ended when it was killed |
| `clockd` restarted | the same 10 entities in Home Assistant's entity registry, none twice; the event entities kept the time of their last event; no new line in Home Assistant's log |
| an alarm snoozed twice with taps, then the alarm button while snoozed (second check, same day) | `ringing`, `snoozed`, `ringing`, `snoozed`, then `press` for the alarm button and `dismissed` |
| `clockd` stopped with `killall` 6 s into a ring; the start script started it again 4 s later | the entities went `unavailable`, then back; the `alarm` entity came back with its last event, `ringing`. The new `clockd` did not ring that alarm again, so no further `alarm` event came |

The controls were checked on 2026-12-08 against the same Home Assistant, through its REST API (service calls and states), with the same `state_changed` script running, and on the clock with the settings file, the log and `/sys/class/leds/night_light/brightness`.

| Step | Result |
|------|--------|
| the encoding | the Go tests compare every new list and state message with aioesphomeapi 46.30.0's `api_pb2` for the same values, and decode the command messages its client builds (`light_command` with brightness and transition, `number_command` with 7 and NaN, `select_command`, `switch_command`, `time_command` 06:45:30 and 99:00). The message ids and field numbers were read from the same classes |
| `clockd` started with the controls | Home Assistant reconnected by itself and added 17 entities (3 slots), with the ranges, steps, unit, options and categories of the table above, and states equal to the settings file; no new line in Home Assistant's log |
| `number.set_value` volume 3, brightness offset -2, display off below 1.3; `select.select_option` 12h, F, alerts off | each in the log (`home assistant: volume 3`), in the settings file, and back in Home Assistant's state; the display showed the time without a leading zero and the temperature in °F |
| `light.turn_on` with brightness 128, `light.turn_off`, `light.turn_on` without brightness, `light.turn_on` with `brightness_pct` 10 and a transition | the LED at 128, 0, 128, 26; Home Assistant's state on 128, off, on 128, on 26; the transition was ignored |
| `time.set_value` 06:45:30 for alarm 3, its repeat to `weekend`, alarm 2's repeat to `custom` | alarm 3 at 06:45, weekend; `custom` refused in the log, Home Assistant kept `once` |
| out of range through Home Assistant | volume 11, display off below 1e30, time 25:00, option `36h`: refused by Home Assistant itself (HTTP 400). Volume 2.5 and NaN reached the clock and were refused there; Home Assistant kept 3. Brightness 300 was cut to 255 by Home Assistant and taken |
| a client with Home Assistant's key, through aioesphomeapi: NaN, ±infinity, ±1e38, 0.5 and 11 for the volume and the display-off level; an option of 8000 characters and one with a NUL; times 99:00, 4294967295:4294967295, 23:60, 24:00; switch commands for unknown keys and a number command for a switch; brightness NaN, -1 and 1e38 | all refused with a log line, the long and the NUL option ignored in silence, the unknown keys in the `-debug` log; 0.5 and 11 lux were valid and taken. `clockd` kept running, `VmRSS` 15.2 MB before and after |
| the settings page of the web UI: volume 8, 24h, C, brightness offset 1, display off 0.5, alerts auto | Home Assistant followed within the second |
| minus twice, alarm short twice, injected | volume 7, then 6, alarm 1 on, then off, each in Home Assistant in the same second as the log line |
| with `setControls` skipping unchanged rounds: minus, alarm short, play, alarm short, play, injected; a whole settings file with another volume pushed, moved in place and synced | each in Home Assistant within 2 s of the injection (the REST API read 1 s after); the volume from the file within 2 s |
| set mode, injected: alarm held 3 s, plus, play three times | `Alarm 1 time` 08:00 and `Alarm 1` on in Home Assistant |
| the alarms page, 3 slots to 4 and back to 3 | the clock sent a disconnect; Home Assistant reconnected 5 s later and had `switch.luna_alarm_4` and the other two; back to 3, they were gone from the entity registry. Every entity of the clock was `unavailable` for those 5 s; no new line in Home Assistant's log |
| alarm 2 set from Home Assistant to two minutes ahead and switched on, volume 1, `snooze_minutes` 1; a tap 12 s into the ring, the alarm button 5 s after the snooze ended | `alarm_ringing` on 0.5 s after the `ringing` event, `Alarm 2` off at the same moment (a `once` alarm), `alarm_ringing` off with `snoozed`, on 0.5 s after the second `ringing`, off with `dismissed` |
| 100 `number.set_value` calls for the volume; Home Assistant took them in 0.5 s | taken at 20 a second over 5 s. The settings file was replaced twice (its inode, polled every 0.2 s on the clock): with the first command, and 5 s later with the last value. In the `-debug` log the light sensor was read once a second and the display written twice a second (the colon), as without commands |
| volume 3, then 2, from Home Assistant within a second; `clockd` killed with `kill -9` right after | the file had 3, saved with the first command; the 2 was lost. The start script started `clockd` again, and Home Assistant showed 3 when it reconnected 2 s later |
| 1000 commands from a client with the key in 0.05 s, with the first build of the controls (saves 5 s after a change) | taken at 20 a second over 50 s, the settings file written every 5 s (10 times), `VmRSS` 15.2 to 15.6 MB |

`alarm_ringing` comes 0.5 s after the `ringing` event because the main loop sets it at the start of a round, before the round that starts the alarm ends.

Each command wakes the main loop for a round. Before a fix on 2026-12-08, a round woken by anything but the half-second timer counted as a once-a-second round whenever the timer's count was even. Key events and commands then made the loop read the light sensor and write the display again, up to 20 times a second during the flood of the first build. A press and release of a button could also count as two of the three readings that a new brightness step needs (?, not measured). Now only the timer's rounds count, as the 100 calls above show.

Without the ping from the clock, Home Assistant lost the connection every 2 minutes while the light level changed between 0.0 and 0.1 lux every 10 to 15 s: the sensor's history showed `unavailable` at each drop. With it, one session stayed up for 8 minutes, until the next restart of `clockd`, and the next one for 5 minutes, while the value changed 12 times; `unavailable` showed only at the restart.

Against a peer on the network, measured from another computer while paired: 300 connections in 18 s, each sending one of ten malformed starts (no bytes, varints of 11 bytes, lengths of 65535, a client hello of 129 bytes, random handshake bytes, an HTTP request) and then closing or waiting 0.5 s. `clockd` had 15 open files and 14.9 MB resident before and after. A Noise client sending one byte a second was closed after 20 s. With Home Assistant connected and 6 silent connections opened, 3 were taken; aioesphomeapi with the key then connected, and one silent connection was closed for it. A client name with `<script>`, a newline, an escape character and 5000 more characters showed escaped on the Home Assistant page, without the control characters and cut to 64 characters, and so in the log. A hello of more than 8 KiB ends the session.

In a pairing window, aioesphomeapi 46.30.0: a key sent over plaintext was refused; two zero-key sessions setting different keys at the same time: one was taken, the other refused; after that the zero key and plaintext were refused, the first key connected and the second did not.

Home Assistant's own log had one warning during each pairing, "Connection requires encryption", about 5 s after the key was set: a plaintext attempt by Home Assistant just before the Noise sessions that worked (?, which part of Home Assistant makes it was not looked into).

The unit tests cover the protobuf encoding, the framing, a full handshake with `flynn/noise` as the client, pairing, the refusals, the limits, the window expiry, the key file and Unpair; for the controls, commands refused over plaintext and the zero key and taken with the key, a changed entity list ending the sessions, and the path through the main loop: a command over plaintext refused, commands checked, applied, saved at once and then once more for the rest of a burst, and sent back as states, refused ones changing nothing, a web UI change and button presses sent as states, a command for a removed slot refused. A reset with a key was not run on the clock: it calls the same Unpair, which the unit tests cover.

The silent switches were checked on 2026-12-09 without the clock: the Home Assistant code of `clockd` (the server, `setControls`, the main loop's `change` and the alarms page) ran on a Linux computer as a second device, with a settings file and key file of its own, against the same Home Assistant 2026.12.1 in a container.

| Step | Result |
|------|--------|
| paired with the build before the switches, then that build replaced by the new one with the same key and a settings file without `silent` | the file loaded without a problem. Home Assistant reconnected and added `switch.<name>_alarm_1_silent` to `_alarm_3_silent`, unique ids `<MAC>/0/switch/Alarm 1 silent` and so on, all `off`. The 28 entities from before kept their entity ids and unique ids (the entity registry compared before and after) |
| `switch.turn_on` for Alarm 2 silent | `home assistant: alarm 2 silent on` in the log, `"silent": true` for slot 2 in the file, the state `on` |
| the alarms page posted with slot 1 silent ticked and slot 2 not | the file and Home Assistant followed: 1 on, 2 off |
| Alarm 3 silent switched on from Home Assistant, then the alarms page saved with a snapshot from before that, slot 3 unchanged on the page | slot 3 stayed silent, the other change on the page (slot 2's time) was taken |
| `switch.turn_off` for Alarm 1 silent, the process stopped and started again | the file had 1 off, 3 on; Home Assistant showed the same after it reconnected, the entity registry was unchanged |
| the alarms page, 3 slots to 4 | `switch.<name>_alarm_4_silent` added with the other three entities of slot 4 |

The unit tests cover:

- the flag in the file: missing reads as `false`, saved as `"silent"`;
- the switch as a command and as a state, the alarms page and its snapshot;
- with a recording player in place of the speaker: a silent alarm that rings, is snoozed, comes back and is dismissed, with only stops sent to the player; a silent alarm taking over from one with sound, and the other way round, and both at the same minute in either slot order, with the chime played in each case;
- set mode saving slot 1 with `silent` off, and the alarm button keeping it.

The silent alarm and the `ringing_alarm` sensor were then checked on the clock on 2026-12-09, paired with the same Home Assistant:

- Alarms were set from Home Assistant. Taps were injected with `rawwrite`, the alarm and play buttons with `sendevent`.
- A script on the clock read gpio-453 in `/sys/kernel/debug/gpio` and the night light's `brightness` every 250 ms.
- The microphones were recorded during the rings (16 kHz, both channels). The first 3 s of each recording are the capture settling and are left out below.
- A script in the container printed every `state_changed` of the clock's entities with Home Assistant's time. An automation on the `alarm` event entity's change to `ringing` fired an event carrying `states('sensor.<name>_ringing_alarm')`.
- Settings: volume 1, `snooze_minutes` 1, `ring_timeout_minutes` 2, `wake_light` on with `wake_light_minutes` 1.

| Step | Result |
|------|--------|
| pairing with the new build, settings file without `silent` | the file loaded without a line about it in the log. Home Assistant kept the 28 entity ids and unique ids and added `switch.<name>_alarm_1_silent` to `_alarm_3_silent` and `sensor.<name>_ringing_alarm` |
| alarm 2 silent, 2 minutes ahead | `alarm 2: ringing for Wed 14:32 CET, silent` and no `audio: amplifier on` line. gpio-453 read `lo` in all 753 readings, from 75 s before the alarm to 45 s after the dismissal. The recording stayed at the quiet room's level, -84 to -85 dBFS RMS, for the 33 s after the alarm time |
| the display and the light during that ring | the alarm icon bit (second chip, byte 2, bit 0) was set in one frame and clear in the next, every second, while the alarm rang and while it was snoozed; the display stayed lit. The night light rose from 1 at 60 s before the alarm to 255 at the alarm time, stayed at 255 during the snooze and went to 0 at the dismissal |
| the same ring in Home Assistant | `ringing_alarm` `2.0`, then the `alarm` event `ringing`, then `alarm_ringing` `on` 0.5 s later and Alarm 2 `off` (a once alarm) |
| a tap 25 s after the alarm | `alarm 2: snoozed for 1 minutes`. Home Assistant got `alarm_ringing` `off` and the `snoozed` event; `ringing_alarm` stayed `2.0` |
| the end of the snooze | `alarm 2: snooze over`, the `ringing` event, `alarm_ringing` `on`. Still no amplifier line, gpio-453 `lo`, the recording at the quiet room's level |
| the alarm button | `alarm 2: dismissed`; `alarm_ringing` `off`, `ringing_alarm` `0.0`, the `press` and `dismissed` events |
| alarm 1 with sound at volume 1, for comparison | `audio: amplifier on`, gpio-453 `hi` from 2 s after the alarm time. The chime's peaks every 2 s rose from the room's level to -72 dBFS RMS at 31 s, with -83 dBFS between them |
| 17 `ringing` events: 7 rings a minute apart alternating alarm 1 (sound) and alarm 2 (silent), and the rings of the other steps | at each of the 15 rings that changed `ringing_alarm`, the sensor's new value came earlier in the stream than the `ringing` event, 0.5 to 4.5 ms earlier by Home Assistant's time. The automation's template read the ringing alarm's number every time, also after a snooze, when the sensor did not change |
| alarm 1 with sound ringing, silent alarm 2 due a minute later | `alarm 2: ringing for Wed 14:46 CET`, without `, silent`. gpio-453 stayed `hi`, and the amplifier went off 30 s after the dismissal. The chime started its 30 s rise from quiet again at the takeover: -75 dBFS RMS before it, the room's level in the 16 s recorded after it |
| alarm 1 with sound snoozed by a tap, silent alarm 2 due during the snooze | the amplifier went off 30 s after the snooze. At the alarm time `alarm 2: ringing for Wed 14:49 CET`, without `, silent`, then `audio: amplifier on` and gpio-453 `hi` from 2 s after |
| alarms 1 and 2 at the same minute: 1 silent and 2 with sound, then 1 with sound and 2 silent | the one with sound rang each time, with `audio: amplifier on` and gpio-453 `hi` from 2 s after; the other one did not ring |
| Alarm 1 silent on, then set mode: alarm held 2.6 s, play pressed three times | `set mode: alarm 1 set to 14:53 once, on`. Home Assistant showed Alarm 1 `on` and Alarm 1 silent `off` |
| Alarm 1 silent on, then two short presses on the alarm button | `alarm 1: 14:53 once, off, silent`, then `on, silent`. Alarm 1 silent stayed `on` in Home Assistant |
| the alarms page posted with slot 1's Silent switch off, then slot 2's off and on again | each post showed `Saved.` and the switches as posted; Home Assistant followed within 2 s |
| `clockd` restarted with silent off, on, on for slots 1 to 3 | `settings: alarm 3 07:00 once, off, silent` in the log; Home Assistant showed `off`, `on`, `on` again 3 s after the start |

Home Assistant's own log had no warning or error from the pairing to the end.

- Home Assistant shows the sensor's state as `2.0`, not `2`. A template that compares it with a whole number needs `| int`.
- A silent ring that starts less than 30 s after a sound finds the amplifier still on. It only stops the sound, so the amplifier stays on until those 30 s are over: after a dismissal 20 s before a silent alarm, the log had `audio: amplifier off` 10 s into the silent ring (gpio-453 was not read then).

Not tried (?): discovery by a Home Assistant that sees the clock's mDNS, `luna.local` as the host in the manual step, a change of `device_name` after pairing, the Visit link, and Home Assistant versions other than 2026.12.1.

## Media

Three parts play the [media player](#media-player)'s URLs:

- `internal/media` fetches a URL with Go's HTTP client (redirects followed, at most 10) and decodes it with `github.com/mewkiz/flac` v1.0.14 (Unlicense), frame by frame from the response body. Anything but status 200, a body that does not start as FLAC, or a sample rate other than 48000 Hz ends the stream with an error. The channels of each frame are averaged into one, scaled to -1 to 1, and each frame is sent on as one slice; Home Assistant's ffmpeg writes frames of 4608 samples, 96 ms. The channel to the player holds 8 frames, so a stream holds at most the response's read buffer, one frame being decoded, 8 waiting and the player's 85 ms of ALSA buffer, whatever its length. When no data arrives for 10 s while the decoder waits for it, the fetch ends with `the stream stalled`; the time a full channel waits for the speaker does not count. A panic in the decoder is recovered and ends the stream with an error.
- The player in `internal/audio` has two stream slots next to the sound: the media and an announcement. A sound always wins over both, and an announcement wins over the media. A stream that does not play is not read, and the one below goes on after it without closing the device. The media can also be held (`HoldMedia`): it is not read, and the device closes when nothing else plays. The device is opened for a stream only when its first samples have arrived, so a URL that never delivers leaves the amplifier off. When the stream that plays runs dry, the player writes silence and keeps the amplifier on. When it ends, the player reports the end; if nothing else is to play, it drains the device, closes it and switches the amplifier off as after a sound. Both streams have one gain (`SetStreamGain`), 0 while muted. When opening the device or a write fails, both streams are dropped, unlike the alarm, which is tried again.
- `cmd/clockd/media.go` belongs to the main loop: the URL, whether the person paused it, whether an alarm holds it, the announcement and mute. After every change the loop calls `update`, which sets the hold (paused or held by an alarm) and starts or cancels the fetch of each slot to match. Each URL is fetched once. A pause or an alarm holds the media: its fetch waits with the connection open, and Home Assistant's ffmpeg waits with it. Play goes on where it stopped. A fetch reports its end on a channel the main loop waits on, with the id of its URL or announcement; an end with an id that is no longer fetched is ignored. The end of the media sets the player to idle; the end of an announcement lets the media go on.

Home Assistant's proxy URLs cannot be opened again once their first connection has ended (read in `esphome/ffmpeg_proxy.py` of 2026.12.1, measured on the clock): a conversion is marked finished when its connection ends, and the next proxy URL Home Assistant makes for the device drops the finished ones; a request for a dropped one gets `400 Invalid proxy URL`. Home Assistant keeps at most 2 conversions per device and stops the oldest one beyond that. An earlier build of `clockd` closed the connection at a pause, an alarm or an announcement and opened the URL again afterwards; the media then ended with `HTTP 400 Bad Request` after an announcement during a pause or an alarm, and after the first or second announcement over playing media. ESPHome's own media player also keeps the connection open while paused (the proxy's comments say so).

The alarm never waits for the media. A ringing alarm calls `Play` as before, and the chime takes the speaker from the streams at the next period. The media code in the main loop only sends requests on the player's buffered channel and starts goroutines; the network and the decoder run in the fetch goroutines.

Alarms: a ring with sound holds the media from its start until it is dismissed or times out, also through snoozes. A new URL during that time is fetched at once and held. An announcement is fetched at once too; it waits behind the chime while the alarm rings and plays during a snooze (the snooze case read in the code, not tried). A silent ring does not hold the media, because a silent alarm is meant for an automation that plays something else, perhaps on this player.

`announce(url, done)` plays a URL over the media and calls `done` with whether it played to its end; the [voice assistant](#voice-assistant) plays its replies and announcements with it. The play button and Home Assistant's pause end an announcement, with `done(false)`. `converse(true)` holds the media for a conversation, `converse(false)` lets it go on; Home Assistant shows the media player as paused meanwhile.

### Verification

The unit tests decode FLAC files written with the same library's encoder from an `httptest` server: a file to its end, a redirect, an endless stream cut by the caller, the player's `done`, a stall before and after the header, and the refusals (status 404, an MP3 body, 44.1 kHz, a cut file, an `ftp` URL). The player's tests run a stream against a fake device: a sound taking over a stream and the stream going on after it, a stream without samples leaving the device closed, an alarm during a stalled stream, a stream dropped when the device fails, `Close` ending a stream, an announcement over media, and held media left unread with the device closed; the random test of the player plays streams among its sounds. A second random test starts a looped alarm over each state a stream can be in (none, waiting for its first samples, run dry, playing, ending in the same periods, closed, stopped, held, under an announcement), sometimes with a new stream right after the alarm, and checks that the alarm's level is written within 30 ms, always with gpio-453 high, and that nothing else is written after it. The main loop's tests use a fake fetch: the commands (a pause and a resume keep the one fetch), announcements over media, an announcement during an alarm (`done` called once), an alarm holding media until dismissal or time-out, the buttons, and a command from Home Assistant. The protobuf bytes of the media player's messages were compared with those aioesphomeapi 46.30.0 encodes and decodes for the same values.

On the clock on 2026-12-09, against Home Assistant 2026.12.1 in a container on another computer. The clock could not open connections to that computer, so Home Assistant's port was forwarded to the clock's `127.0.0.1:8123` through an SSH tunnel (`ssh -R` to the clock's Dropbear) and Home Assistant's internal URL set to that address; the tunnel holds about 16 s of audio in its buffers. A shell loop on the clock read gpio-453, the number of files under `/dev/snd` that `clockd` held open, its CPU ticks and its `VmRSS` twice a second; `clockd -record` recorded the microphones. Media volume 3 or lower; the alarm at volume 3.

| Check | Result |
|-------|--------|
| entities before and after the update, read from Home Assistant's entity registry | the same 32, plus `media_player.luna_media_player`; `supported_features` 1200653, state idle, volume 0.5 |
| a 4 s 1 kHz WAV file through `media_player.play_media` | playing for about 4 s, then idle; `audio: amplifier on`, `media: idle`, `audio: amplifier off`; gpio-453 high and one file open only while it played; at the microphones -51.7 dBFS against a floor of -60 |
| an internet radio station (MP3, 128 kbit/s): play, pause, play, volume 0.2, mute, unmute, volume 0.3, stop | Home Assistant's state after each: playing, paused, playing, volume 0.2, muted, unmuted, volume 0.3, idle. At the microphones about -49 dBFS playing, -52 at volume 0.2, -60 paused, muted or stopped. Paused and stopped: gpio-453 low, no file open |
| the play button, short press, with the radio playing, then again, with the earlier build that opened the URL again | paused (gpio-453 low, no file open), then playing again live; Home Assistant followed. With no media: nothing, the night light stayed off |
| plus and minus | with the radio playing: `media_volume` 2 to 3 and back, Home Assistant 0.2 and 0.3, no tone. Idle: the alarm volume one step and back, each with the tone |
| minus held 2.6 s | the night light to `night_light_level`, held again to 0; with the radio playing the same, and the radio went on |
| an announcement (the 4 s WAV, `announce: true`) over the radio, with the earlier build that opened the URL again | Home Assistant showed playing throughout. During the tone the 1 kHz component at the microphones was -49.2 dBFS and the whole band -51.7, as for the tone alone, so the radio was silent; the radio came back about 1 s after the tone |
| an alarm 2 minutes ahead, set through Home Assistant, during the radio, with the earlier build that opened the URL again | `alarm 3: ringing` and `media: held for the alarm` in the alarm's second; the radio's level at the microphones fell from -50 to -59 dBFS within 0.2 s of the alarm time and the chime rose from there as usual; Home Assistant showed paused. Between the chime's notes the quietest 0.1 s of each 2 s was -60 to -64 dBFS, the floor, for the whole 45 s of ringing. Dismissed with the alarm button: `media: the alarm is over`, the radio back at the microphones 1.1 s later, Home Assistant playing. gpio-453 stayed high throughout |
| current build: a 300 s 440 Hz WAV as media, two announcements (a 4 s 1 kHz WAV) one after the other, a pause, an announcement while paused, play, stop | Home Assistant playing, playing, paused, paused, playing, idle; the media went on after each announcement and after the pause, and Home Assistant's log had one ffmpeg run for the media in all of it. The earlier build went idle with `HTTP 400 Bad Request` after the first announcement in the same sequence |
| current build, recorded at the microphones: the 440 Hz media, a 1 kHz announcement after 4 s | 440 Hz at -57 dBFS, then within one 0.5 s window 1 kHz at -64 and 440 Hz below -94 for the 4 s of the announcement, then 440 Hz back at -57 in the next window |
| current build: an alarm 2 minutes ahead during the 440 Hz media, an announcement 3 s into the ring, dismissed 10 s into the ring | `media: held for the alarm` at the ring, Home Assistant paused, then playing from the announcement on; after the dismissal the announcement and then the media played (Home Assistant playing, the amplifier on without a break until stop); with no media, the announcement played after the dismissal for 4 s and the amplifier went off |
| current build: the 440 Hz media paused for 5 minutes, then play | playing again at once, `audio: amplifier on` in the second of the play, no new ffmpeg run; the connection through the tunnel stayed open for the 5 minutes |
| Home Assistant's ffmpeg stopped (`SIGSTOP`) | `media: the stream stalled` and idle 26 s later (the tunnel's buffer, then the 10 s), amplifier off, gpio-453 low |
| Home Assistant's ffmpeg killed | idle about 16 s later, once the buffered audio had played; no error in the log, because the proxy ended the response cleanly. Amplifier off, gpio-453 low |
| `clockd` restarted while playing | `audio: amplifier off` at the exit; Home Assistant reconnected and showed idle |
| 15 minutes of the radio, without `-debug` | Home Assistant playing throughout, gpio-453 high and one file open; at the microphones -52.8 dBFS median in 50 ms windows. The music has quiet passages down to the floor, so a gap in the sound could not be told from them; see the tone below. CPU 14.6 % of one core (126 s in 867 s: user 102 s, system 24 s), against about 2 % idle; `VmRSS` 16.4 to 16.9 MB from the second minute to the 16th, with no growth |
| 15 minutes of a 1 kHz tone (a 920 s FLAC file at -3 dBFS, in Home Assistant's `www` folder), without `-debug` | at the microphones the 1 kHz component in each of 45449 windows of 20 ms over 909 s was between -32.7 and -32.5 dBFS, so not one window had a gap. CPU 10.3 % of one core over 792 s (user 58 s, system 24 s); `VmRSS` 16.5 to 16.9 MB, no growth. At the end of the file `media: idle` and `audio: amplifier off` in the same second, gpio-453 low and no file open |

Decoding alone takes a small part of that CPU time: 35.5 s of the radio's FLAC from Home Assistant's proxy decoded in 2.7 s of CPU on the clock, 7.6 % of a core (a test program with the same library). The rest is the HTTP read, the player's mixing and the writes to the device (?, not profiled on the clock).

`docker logs` of that Home Assistant had no error or warning caused by the media player; the only warning from the clock was one `Connection requires encryption` during the pairing.

Not tried (?): Music Assistant, text to speech, a file from Home Assistant's media browser, a station that redirects, a stream that is not 48 kHz from `bypass_proxy`, a radio station paused for a long time, an announcement during a snooze, and Wi-Fi dropping during playback.

## Voice assistant

`clockd` is a voice satellite of Home Assistant's Assist over the [ESPHome native API](#esphome-native-api), like ESPHome's `voice_assistant` component on a Home Assistant Voice PE. Three parts:

- `internal/esphome/voice.go`: the messages.
- `cmd/clockd/satellite.go`: the conversation's states, in the main loop.
- `cmd/clockd/microphone.go`: the microphones, in their own goroutine.

The replies and announcements play through the [media player's](#media) `announce`. A conversation starts with the [wake word](#wake-word), from Home Assistant (`start_conversation`, `ask_question`), or from `kill -USR1` on `clockd`, a test trigger. No button starts one.

The protocol was read on 2026-12-09 in aioesphomeapi 46.30.0 (`api_pb2.py`, `client.py`, `model.py`), Home Assistant 2026.12.1 (`esphome/assist_satellite.py`, `assist_satellite/entity.py`, `assist_pipeline/pipeline.py`) and ESPHome's `voice_assistant.cpp` and `api.proto`.

### Messages

| Type | Direction | Message | The clock |
|------|-----------|---------|-----------|
| 89 | from Home Assistant | `SubscribeVoiceAssistantRequest` | the session becomes the one that runs the voice assistant; a newer session takes over from an older one. Home Assistant sends it after the entities, with `flags` 1 (audio over the API connection). Unsubscribing or the session's end ends a conversation |
| 90 | to Home Assistant | `VoiceAssistantRequest` | `start` true, `flags` 1 (`USE_VAD`), `audio_settings` with `volume_multiplier` 1, and the wake word's phrase, empty for a run without one. `start` false stops a run |
| 91 | from | `VoiceAssistantResponse` | the run started, or `error` true |
| 92 | from | `VoiceAssistantEventResponse` | a step of the run, with name and value pairs; below |
| 106 | to | `VoiceAssistantAudio` | 512 samples of 16-bit mono at 16 kHz (32 ms, 1024 bytes), as ESPHome sends them |
| 119 | from | `VoiceAssistantAnnounceRequest` | the URL of the message, the text, the URL of the preannouncement and `start_conversation` |
| 120 | to | `VoiceAssistantAnnounceFinished` | a reply or an announcement has ended, `success` false when it did not play to its end |
| 121, 122 | from, to | `VoiceAssistantConfigurationRequest`, `...Response` | the wake words available (id, phrase, trained languages, from the installed manifests), the active ones, and how many may be active: 2. The request's list of Home Assistant's own wake word models is ignored |
| 123 | from | `VoiceAssistantSetConfiguration` | the active wake words, kept when the clock has them, at most 2, and saved as `wake_words`. There is no answer; Home Assistant sends 121 right after it |

All of them are taken only in a session encrypted with the key; 91, 92 and 119 only from the session that subscribed. The device info's `voice_assistant_feature_flags` is 53: voice assistant (1), audio over the API (4), announce (16) and start conversation (32). Without the speaker flag (2), Home Assistant sends every reply as a URL. That flag would have Home Assistant stream the audio over the API connection. The media player then plays the URLs, as for a Voice PE.

Events used:

| Event | The clock |
|-------|-----------|
| `RUN_START` (1) | keeps `url`, the reply's URL when Home Assistant streams the text-to-speech |
| `STT_VAD_END` (12), `STT_END` (4) | stops sending the microphones, thinking |
| `INTENT_PROGRESS` (100) | with `tts_start_streaming` 1, plays the URL from `RUN_START` at once |
| `INTENT_END` (6) | keeps `continue_conversation` for the follow-up |
| `TTS_END` (8) | plays `url`, unless the streamed reply already plays |
| `RUN_END` (2) | idle, unless a reply plays |
| `ERROR` (0) | logs `code` and `message`, idle, red light |

Read in Home Assistant 2026.12.1 and seen on the clock: Home Assistant ignores a conversation id from the device. It sets the satellite back to idle when 120 arrives. When the announcement asked for a conversation, it waits for 120 before it starts the run. It refuses `start_conversation` while the pipeline uses its built-in conversation agent. With no wake words offered (no helper installed), its wake word selects stay unavailable.

### States

| State | LEDs | Microphones | Ends with | Timeout |
|-------|------|-------------|-----------|---------|
| idle | off | open while subscribed, not sent | | |
| starting | steady | not sent | 91: listening; 91 with an error: idle, red | 5 s |
| listening | steady, following the microphones' level | sent | `STT_VAD_END` or `STT_END`: thinking | 30 s |
| thinking | sweep | not sent | the reply's URL: replying; `RUN_END`: idle | 1 min |
| replying | pulse, following the reply's level | not sent | the reply's end: 120, then a follow-up run or idle | 5 min |
| announcing | pulse, following the level | not sent | the announcement's end: 120, then a run if asked, or idle | 5 min |

- A start is refused, with the red light, while Home Assistant is not subscribed, an alarm with sound rings, the microphones are muted, or they have not settled. A second start during a conversation is ignored.
- A timeout sends a stop (90 with `start` false) or 120 with `success` false, and shows the red light.
- An `ERROR` event, the session's end, or a reply that does not play also show the red light.
- An announcement during a conversation ends it without a message, as on ESPHome. Home Assistant ends its own run before it announces, and it waits for the announcement's 120 from the moment it sends 119, so a 120 for the reply that was cut off would end the new announcement's wait at once.
- When an announcement asked for a conversation and none follows (the alarm, the play button, a timeout, muted microphones, an announcement that did not play), the clock sends a start and at once a 106 with `end` true. Home Assistant runs a pipeline without audio, which ends with `stt-no-text-recognized`. Without that run, `assist_satellite.ask_question` would wait for ever, and Home Assistant would refuse every later announcement on the clock as busy (read in `assist_satellite/entity.py`: the answer comes only with a run's `RUN_END`, without a timeout).
- A follow-up starts a new run right after 120, without the media going on in between. When the microphones are muted by then, the conversation ends with the red light.
- The play button sends a stop or 120 with `success` false; Home Assistant shows idle.
- The media is held from the start to the end: `converse(true)` and `converse(false)`.

Alarms: the main loop gives the satellite whether an alarm with sound rings (not snoozed, not silent) at every tick. A ring ends the conversation or announcement at once, with a stop or 120 with `success` false, and while it rings, starts get the red light and announcements an immediate 120 with `success` false (and the empty run above when they asked for a conversation). The alarm takes the speaker from the announcement through the player anyway, so the reply is not heard over it.

Mute: the main loop reads the mute switch's key state every tick. Muted while starting or listening ends the run with a stop and the red light; a muted start is refused. An announcement plays while muted; if it asked for a conversation, the red light shows after it instead.

### Microphones

The microphones stay open from Home Assistant's subscription to the session's end, because they need 2.5 s to settle after opening and a run should listen at once. Audio leaves the clock only while listening; the rest of the time each chunk is read and dropped. When opening them fails, the feed tries again every 10 s. At exit they are closed, which sets their gain back.

While the speaker sounds (from `audio: amplifier on` to `audio: amplifier off`), chunks are sent as silence: the speaker reaches the microphones louder than a voice, and Home Assistant's voice activity detection would take it for speech (?). The chunks are queued without waiting; the session holds 64 messages, 2 s of audio, and drops chunks beyond that, with a line in the `-debug` log.

The LEDs' level: while listening, the microphones' level from -60 dBFS (the floor at the +24 dB gain) to -25 dBFS; while the clock speaks, the announcement's level before the volume from -45 to -15 dBFS. The player computes that level per period, so the LEDs follow what plays, not what was fetched.

For tests, `-mic-file FILE` sends a WAV file (16-bit mono, 16 kHz) in place of the microphones at the start of each run, then the microphones.

### Verification

The unit tests (`cmd/clockd/satellite_test.go`, `microphone_test.go`, `internal/esphome/voice_test.go`) cover:

- the bytes of every voice message, compared with those aioesphomeapi 46.30.0 encodes and decodes for the same values, and the device info with the feature flags;
- that a plaintext session cannot subscribe, a second subscriber takes over and the end of a session is reported;
- the configuration request and set;
- with fakes: a conversation, a streamed reply, a follow-up, refused starts, errors, every timeout, alarms in each state, announcements with and without a preannouncement and a conversation after it, mute, the play button, and the end of the session;
- with the real media player and alarm clock: the media held through a conversation, an alarm ending it, starts allowed during a snooze;
- the microphone feed with a fake microphone: the file in place of the microphones, silence while the speaker sounds, the LED levels, closing; and the WAV reader, also with ffmpeg's sizes of `0xFFFFFFFF` on 32-bit.

On the clock on 2026-12-09, against Home Assistant 2026.12.1 in a container, through the same SSH tunnel as for the [media player](#media), with local Whisper and Piper (Wyoming containers) and, for `start_conversation`, a custom conversation agent that repeats what it heard, and once asks a question back after "ask me". Questions came from WAV files made with that Piper (`-mic-file`). Media volume 3; the alarm volume unchanged.

| Test | Result |
|------|--------|
| the clock connected | Home Assistant made an Assist satellite entity (`supported_features` 3: announce and start conversation), the Assistant selects with the pipelines, a Finished speaking detection select, and the Wake word selects as unavailable. `microphones open` in the log |
| `assist_satellite.announce` | the chime, then the message; Home Assistant showed responding, then idle after about 5.3 s; `audio: amplifier off` and gpio-453 low after it |
| `kill -USR1` with the real microphones, nobody speaking | Home Assistant's debug recording of the run had the room's floor, about -60 dBFS; after 15 s Home Assistant ended it with `stt-no-text-recognized`; the clock went idle |
| `kill -USR1` with "What time is it?" | Whisper heard " What time is it?"; the reply played; Home Assistant showed listening, processing, responding and idle, idle 7.9 s after the start. Repeated with `-debug`, the LED frames were: steady at full blue (`24 0a 66` on all four) at the start; while listening all four, blue between 37 (`0d 04 25`, the quiet floor) and 102 of 255 with the file's level (6 before the floor was raised the same day); while thinking one or two LEDs lit, the spot moving from the first to the fourth; while replying all four, blue between 0 and 92 with the reply's level; then all off |
| `start_conversation` with the repeating agent | the start message, listening, the repeated question played, idle |
| "Ask me something." | the agent's question played, the clock listened again at once, the second answer played, idle |
| the same with a 300 s tone playing as media | the media paused from the start to the end of the conversation, also between the two runs, and went on afterwards (`media: the voice assistant is done`). Home Assistant showed paused, and playing while a reply played, as for any announcement |
| `assist_satellite.ask_question` | the question played, the clock listened, and the action returned `sentence` " What time is it?" |
| Whisper's container stopped | `stt-stream-failed` at once, idle |
| Piper's container stopped | a reply Piper had made before came from Home Assistant's cache and played; a new one got `HTTP 500` from Home Assistant, `the reply did not play to its end`, idle, and the red frame (`00 66 00` on all four) for 1 s |
| Home Assistant's container stopped during listening | idle and `microphones closed` within a second; after the restart Home Assistant subscribed again and the microphones opened |
| Home Assistant's container killed during listening | `Home Assistant went away during the conversation`, idle, `microphones closed` in the same second |
| an alarm during listening | `voice: an alarm ends the listening` in the alarm's second; Home Assistant idle 0.5 s later. During the ring a start and an announcement were refused, the announcement action returning at once |
| an alarm during a long announcement | `voice: an alarm ends the announcing` in the alarm's second; the announcement action returned then |
| a conversation during that alarm's snooze | listening, reply, idle as without an alarm |
| `assist_satellite.ask_question`, the play button during its question | before the fix of the same day the action never returned, and every later announcement failed at once with Home Assistant's `SatelliteBusyError` until `clockd` reconnected. With the empty run: the action returned "No answer received from the satellite" in the button's second, and the next announcement played |
| `assist_satellite.announce` while a reply plays | the reply stopped and the announcement played; the action returned after 4.8 s, when it had played (before the fix: after 0.0 s, on the 120 sent for the reply) |
| an alarm during listening with Home Assistant frozen (`docker pause`) 4 s before | `voice: an alarm ends the listening` and `audio: amplifier on` in the alarm's second; dismissed 20 s later; after `docker unpause` the next conversation worked |
| three runs with the real microphones that Home Assistant ended after about 2 s without anyone speaking | the same floor of about -60 dBFS as a run that ran its full 15 s; Home Assistant's own VAD (`pymicro_vad`, run on its debug recordings) scored the short ones 0.4 to 0.9 and the long one at most 0.01, so there was sound in the room that it took for speech (?, nobody listened to the recordings) |
| CPU and memory, without `-debug` | see [Resource use](daemon-internals.md#resource-use): the open microphones cost about 2.5 % of one core, listening about 4 % more |

### Wake word

The wake word runs in a helper program, `wakeword`, next to `clockd`: the official microWakeWord runtime is C++ (TensorFlow Lite Micro and its feature front end), and `clockd` stays pure Go. The helper does the same as ESPHome 2026.11's `micro_wake_word` component; `clockd` starts it, feeds it the microphones and acts on what it hears.

#### The helper

`wakeword/wakeword.cc`, about 240 lines:

```
wakeword MODEL CUTOFF WINDOW ARENA STEP [MODEL CUTOFF WINDOW ARENA STEP]...
```

It reads 16-bit little endian mono samples at 16 kHz from standard input until its end. For each model: the `.tflite` file, the probability cutoff (0 to 1), the sliding window size, the tensor arena size and the feature step in ms, all from the model's manifest. All models share one feature front end, so they need the same step; every v2 model has 10 ms. It writes `ready` once the models are loaded, then a line per detection with the model's file name without `.tflite`, the average probability over the window and the position in the input in seconds: `okay_nabu 0.979 4.64`. Errors go to standard error, which `clockd` logs.

What it copies from ESPHome (`micro_wake_word.cpp`, `streaming_model.cpp`, `preprocessor_settings.h` of 2026.11.2):

- the front end's settings: 30 ms window, 40 channels from 125 to 7500 Hz, noise reduction, PCAN gain control and log scale with ESPHome's values, and the conversion of each feature to int8;
- the 20 operations of the op resolver, and 20 resource variables;
- the streaming inference: each feature vector goes into row `step % stride` of the input, and the model runs when the stride is full (every 30 ms for both models);
- the detection: the sum of the last `WINDOW` probabilities above `cutoff × 255 × WINDOW`, with the cutoff quantized as `int(cutoff × 255)`; after loading and after its own detection a model waits until 100 features in a row were below the cutoff.

Two differences: the tensor arena is twice the manifest's size and the variable arena 4096 bytes instead of 1024 (ESPHome tries 1, 1.5 and 2 times; memory is no concern here), and there is no voice activity model.

#### Build

`scripts/build_wakeword.sh` downloads pinned sources, checks their SHA-256 and builds with Ubuntu's cross compiler (`g++-arm-linux-gnueabihf` 13.3): the TensorFlow Lite Micro sources that Espressif's own CMake list names, with the reference kernels, and the feature front end's 21 C files, `-O2` for the Cortex-A53 with NEON and hard float, linked statically. No CMake, no other library.

| Source | Version | Licence |
|--------|---------|---------|
| `espressif/esp-tflite-micro` (TensorFlow Lite Micro, with flatbuffers, gemmlowp, ruy and kissfft) | v1.3.3.1, commit `78e5532e`, the version ESPHome 2026.11 pins | Apache-2.0; kissfft BSD-3-Clause |
| `esphome-libs/esp-micro-speech-features` | v1.2.3, commit `351c4c69` | Apache-2.0 |
| `esphome/micro-wake-word-models`, `models/v2/hey_jarvis` | commit `40ff33f5` | Apache-2.0 for the code, the weights and the manifests, per its `NOTICE` (added 2026-10-01) |
| Okay Nabu: `okay_nabu.json` and `.tflite` of the release `okay_nabu_20241226.3` of `kahrendt/microWakeWord` | release assets, SHA-256 pinned | the repository is Apache-2.0 (GitHub's licence API and its `LICENSE` at the tag's commit `4665173c`); the release names no licence of its own, so the repository's is assumed for the model (?) |
| the GNU C library, linked in | Ubuntu's `libc6-dev-armhf-cross` 2.39 | LGPL-2.1-or-later |

The licences were checked by reading the `LICENSE`, `COPYING` and `NOTICE` files in the downloaded sources. The archive carries them in `wakeword-models/licenses/`, with a README naming the sources. A statically linked C library under the LGPL asks that a user can relink the program with another version of it; the helper's source and build script are in the repo for that (?, not a legal review). The release workflow builds the archive in `ubuntu:24.04` with the same packages, so a release carries the glibc of that image's `libc6-dev-armhf-cross`, named in the archive's README. Its source is Ubuntu's `glibc` source package of that version. Whether a release should also offer that source, or the object files for relinking, next to the archive is open (?, not a legal review).

The build took 12 minutes on a 2-core VPS; a change of `wakeword.cc` alone rebuilds in 20 s, because the script keeps the other objects. The helper is 583,280 bytes stripped. The script writes `build/clockd-wakeword.tar.gz` (449,452 bytes): `wakeword`, and `wakeword-models/` with the two manifests and models and the licences. Unpacked on the clock: `/data/cfw/bin/wakeword` and `/data/cfw/bin/wakeword-models/`. Nothing of it is committed: the models are 52 and 81 kB and could be under Apache-2.0, but they belong with the helper, which is a download.

The Okay Nabu model is the one the Home Assistant Voice PE firmware uses (`home-assistant-voice.yaml` on its `dev` branch, read on 2026-12-09), not the v2 `okay_nabu` of `micro-wake-word-models`. The Voice PE's has cutoff 0.85 and seven trained languages (`en`, `nl`, `fr`, `de`, `it`, `es`, `sv`), 80,824 bytes and a tensor arena of 37,000 bytes; the v2 one has cutoff 0.97 and English only. The older model missed clean speech too often; see Verification. The build script and its pinned checksums produce an archive whose helper is byte for byte the same as before the model change (`cmp`).

#### In `clockd`

`cmd/clockd/wakeword.go`:

- The models are the `*.json` manifests in `/data/cfw/bin/wakeword-models` and in `/data/cfw/wake-words` (see [Added wake words](#added-wake-words)) of type `micro`, version 2, with their `.tflite` next to them; the id is the manifest's file name. A manifest that does not qualify, and one with a tensor arena above 4 MB or a sliding window above 1000, is logged and left out. `clockd` reads them again when the helper's or a directory's modification time or size changes, checked every second and when Home Assistant sets the wake words, and starts the helper again.
- The helper runs while Home Assistant is subscribed to the voice assistant (the microphones are open then) and an active wake word has a model, with the active models in the order of `wake_words`. A change of the arguments (wake words, sensitivity) stops it and starts it again.
- Audio: the microphone reader hands every 32 ms chunk, once the microphones have settled (2.5 s after opening), to a buffered channel of 16 chunks, without waiting; a full channel drops the chunk, with one log line per helper start. A goroutine writes the channel into the helper's standard input. While the speaker sounds the chunks are not handed on at all, so the helper never hears the clock's own sound.
- The helper is started with `Pdeathsig` `SIGKILL`, from a goroutine locked to its thread, so it dies with `clockd` also when `clockd` is killed; at a normal exit `clockd` kills it first. It also ends at the end of its input.
- The models can come from Home Assistant or a browser, so the helper parses them without root: started as root, it reads the model files, then switches to uid and gid 65534 with no supplementary groups and `PR_SET_NO_NEW_PRIVS`, and only then checks each model with the flatbuffers `Verifier` of TensorFlow Lite (`VerifyModelBuffer`) and loads it. The kernel clears the parent death signal at the switch, so the helper sets `SIGKILL` again and exits when its parent changed meanwhile. The clock has no `/etc/passwd`; the uid needs none. The verifier checks the file's structure only: a well-formed model can still hold values that TensorFlow Lite Micro does not check (?), which is why the switch matters.
- A helper that exits is started again after 1 s, then 2, 4 and so on up to 5 minutes, back to 1 s after one that ran 5 minutes. A missing helper is logged once (`no helper at /data/cfw/bin/wakeword; the wake word is off`) and not retried until the files change.
- A detection goes to the main loop, which finds the model by the helper's name for it (the `.tflite` file's name) among the active wake words; a detection of a helper that ran with other wake words is ignored. It is also ignored, with a log line, while an alarm rings (silent or not, not snoozed), the microphones are muted, the speaker sounds or sounded less than 1 s ago, a conversation or announcement runs, Home Assistant is not subscribed, or the microphones have not settled. Otherwise `satellite.start` sends the start request with the model's phrase, and when that started a run the wake sound plays.
- Sensitivity: the cutoffs of the Voice PE firmware (`apply_wake_word_sensitivity` in `home-assistant-voice.yaml`, read 2026-12-09) for slightly, moderately and very sensitive: Okay Nabu 0.85, 0.69 and 0.56, Hey Jarvis 0.97, 0.92 and 0.83. The firmware's comments give the false wake-ups per hour it measured on the Dinner Party Corpus for each. They apply only when the manifest's cutoff is the first of these, so to the same models; any other model goes down from its manifest's cutoff by Hey Jarvis's steps, 0.05 and 0.14. ESPHome itself has no sensitivity, only a settable cutoff per model.
- The wake sounds are made in code (`tones.go`): soft, one 988 Hz tone of 0.2 s; rising, 659 then 988 Hz, 0.25 s; low, a 523 Hz tick of 0.15 s; each with a 10 ms attack and an exponential decay, at the media volume's gain less 6 dB (-35 dBFS peak at media volume 5).

Home Assistant: the configuration response lists every model (id, phrase, trained languages), the active ones that have a model, and 2 as the maximum (`settings.MaxWakeWords`). A set configuration keeps the known ids, at most 2, and passes them to the main loop, which saves them as `wake_words` like any change from Home Assistant and keeps only those that have a model; the session answers the next request with that once the main loop is done (at most 1 s later). Home Assistant picks the pipeline whose wake word select shows the phrase in the start request (`esphome/assist_satellite.py`, 2026.12.1). The selects Wake word sensitivity and Wake sound are ordinary setting selects. The API version stays 1.10: nothing here needs more.

Hidden flags for tests: `-wake-file FILE` replaces the microphones with a WAV file (16-bit mono, 16 kHz) at each `kill -USR2`, for the wake word and Home Assistant alike; `-wake-ungated` hands the helper the microphones also while the speaker sounds, and logs what it hears then; `-play-wake-sounds` plays the three sounds at the settings' media volume and exits. With `-debug` the log has microseconds.

#### Verification

Unit tests (`cmd/clockd/wakeword_test.go`, `update_test.go`, `internal/esphome/voice_test.go`, `internal/settings`): the manifests (a v1 manifest and one without its model are left out), the helper's arguments for each sensitivity (the Voice PE's cutoffs for its two models, the steps for another model), order and step, which model a detection belongs to, the configuration; the supervision with the test binary as a fake helper (start, a detection, a helper that exits and is started again after 1 s, a helper that stops reading while 1000 chunks are handed on in under 100 ms and dropped, new arguments, stop); a missing helper; the reasons a detection is ignored; the microphone feed's hand-over and `-wake-file`; the archive upload (a text file as helper; entries `../evil`, `wakeword-models/../../evil`, an absolute path, an entry outside the two names, an entry twice; a symlink, a hard link, a device and a fifo; 8 MB unpacked, 65 entries, a broken gzip stream: all refused with nothing left behind; a good one installed in place of an old models directory; an install whose SHA-256 is not the pending upload's refused, for the binary too); the settings; and the bytes of the configuration response with two active wake words and of the set configuration, compared with aioesphomeapi 46.30.0's `api_pb2`. `go test -race ./...`, `go vet ./...` and `gofmt -l` were clean, and the ARM build passed.

On the clock on 2026-12-09, against Home Assistant 2026.12.1 in a container (`ha-test`) through the SSH tunnel, with local Whisper (`base-int8`) and Piper and the repeating test agent as a second pipeline, `clockd` mostly with `-debug`. These tests ran with the v2 Okay Nabu model (cutoff 0.97); the ones after the change to the Voice PE's model follow below.

| Test | Result |
|------|--------|
| the helper alone, the six public test files of `OHF-Voice/pymicro-wakeword` joined with silence (28.4 s) | Okay Nabu at 4.64, 8.24, 12.11 and 16.70 s, Hey Jarvis at 20.36, 23.96 and 26.87 s, none crossed: the same as the research build on the VPS and the clock, and under `qemu-arm-static` on the VPS. 3.20 s CPU with both models (11.3 % of one core), 1.75 s with Okay Nabu alone (6.2 %); `VmRSS` and `VmHWM` 748 kB |
| first pairing | Home Assistant listed both wake words and Okay Nabu as active (its debug log: `Received satellite configuration`), but its first Wake word select showed No wake word; after a reload of the config entry it showed Okay Nabu, and the same again on 2026-12-09 and 2026-12-10. Home Assistant's select learns the configuration only through a callback it registers when it is added, and does not ask for the current one (`esphome/select.py`, `entry_data.py`, 2026.12.1), so a configuration that arrives before the select is added is missed. The clock listened for Okay Nabu either way |
| `-wake-file` with Okay Nabu, 0.3 s of silence and "What time is it?" (Piper), `kill -USR2`, five times | heard four times (probability 0.97 or 0.98, the cutoff is 0.97); Whisper heard " What time is it?" each time; reply, idle. The one miss was the first replacement after a restart (?) |
| the same, times in the `-debug` log | the wake word's speech ends 3.90 s into the file; heard 4.18 s after the signal, so about 0.25 s after the end of the speech. LEDs on 0.1 ms after, amplifier on 1.6 ms after, Home Assistant's run started (`voice: listening`) 23 ms after, the first chunk sent 27 ms after, amplifier off 301 ms after: the chunks of those 0.3 s go out as silence |
| the question 0.1, 0.4 and 0.7 s after the end of the wake word's speech, twice each | 0.1 s: " time is it?", "What" lost both times; 0.4 and 0.7 s: " What time is it?". Words spoken before the wake word is heard are not sent: no audio from before the start is buffered |
| Hey Jarvis chosen in Wake word 2 with the Echo pipeline in Assistant 2, from Home Assistant | `home assistant: wake words ["okay_nabu" "hey_jarvis"]`, the helper started again with both within 8 ms, `wake_words` saved in the settings. Hey Jarvis from the file: heard (0.99, 1.00), and the two runs were in the Echo pipeline's debug list; Okay Nabu afterwards ran in the Home Assistant pipeline |
| a restart of `clockd` | the selects kept both, the helper started with both after Home Assistant subscribed again |
| sensitivity from Home Assistant: very, moderately, slightly | the helper started again with cutoffs 0.83, 0.92 and 0.97 within 4 ms of each change |
| `kill -9` of the helper | `helper exited (signal: killed); starting it again in 1s`, started 1.0 s later, and Hey Jarvis was heard again |
| `kill -9` of `clockd` | the helper was gone 0.3 s later; the start script started `clockd`, which started a new helper |
| `killall clockd` | `helper stopped`, no `wakeword` process left |
| helper removed | `helper not installed` and once `no helper at /data/cfw/bin/wakeword; the wake word is off`, nothing more in the next 45 s; the Home Assistant page said the helper is not installed |
| the archive uploaded on the Update page with `curl` | the page showed the SHA-256 that `sha256sum` printed on the computer; Install put the helper and models in place; `clockd` read them and started the helper 1 s later, without a restart |
| the six test phrases played as media from the clock's own speaker, `-wake-ungated` | media volume 3: none heard; 5: 1 of 7 (Hey Jarvis); 5 and very sensitive: 2 of 7. The speaker reaches the microphones through the case, not like a voice across a room, so this says little about a person at a distance; it only shows the path from the microphones to the helper works |
| the same, media volume 5, very sensitive, gated (normal) | nothing heard: the helper gets no audio while the speaker sounds |
| 15 minutes of NPO Radio 1 as media at volume 3, `-wake-ungated`, slightly sensitive, both wake words | no detection |
| 15 minutes of the quiet room after it, both wake words | no detection |
| an alarm (sound, volume unchanged) due 20 ms after the wake word was heard | heard at 19:47:59.983, start request sent, the wake sound started; the alarm rang at 19:48:00.003, which ended the start (`voice: an alarm ends the starting`); dismissed 3 s later, idle |
| `clockd -play-wake-sounds` next to the running `clockd`, media volume 3 | the three sounds, each with the amplifier on for about 1 s; gpio-453 low afterwards |
| after the room test | `Dummy Power` off and gpio-453 low |

Why the model was changed. On the VPS, the x86 build of the same helper source got each Okay Nabu test file after 5 s of room noise recorded on the clock, started at 15 different offsets of 32 samples (the hand-over in 512-sample chunks moves the 160-sample feature step against the speech by that much from one replay to the next):

| Files | v2 Okay Nabu, cutoff 0.97 | Voice PE's Okay Nabu, cutoff 0.85 |
|-------|---------------------------|-----------------------------------|
| the five Okay Nabu files of the test rig (Piper) and `okay_nabu_1` of `pymicro-wakeword` | heard at 13 of 15 offsets each, average probability 0.969 to 0.982 | heard at 15 of 15, 0.875 to 0.935 |

So the old model sat at its cutoff, and whether it heard the same file depended on where the replay fell on the feature grid; that explains the miss above (not the restart). Hey Jarvis heard its five files at all 15 offsets, 0.969 to 0.999. On the clock, `-wake-file` with the same file ten times, 22 s apart: the old model 7 of 10, of which two were replays while the reply of the one before still played, so 7 of 8; the new model 10 of 10.

False wake-ups: 19 minutes of NPO Radio 1 (Dutch talk and music), fetched with `ffmpeg` and fed to the x86 helper: no detection from either Okay Nabu model or Hey Jarvis at any of the three sensitivities.

On the clock on 2026-12-09 and 2026-12-10, with the Voice PE's Okay Nabu:

| Test | Result |
|------|--------|
| the archive on the Update page | the SHA-256 shown matched `sha256sum`; an install form with another SHA-256 was refused ("another file was uploaded since this page was shown"); with the right one the helper started again with `okay_nabu.tflite 0.85 5 37000 10` 0.4 s later |
| hostile archives on the Update page: a symlink to `/system/bin`, `wakeword-models/../../../cfw/evil`, `/data/cfw/evil`, 200 MB of zeros | each refused with `not a wake word archive: ...`; no file outside `/data/cfw/bin/`, nothing left in it |
| `scripts/wakeword_push.sh` (now `cfw wakeword`, which runs the same commands on the clock) with an archive without `wakeword-models/` | refused, the archive and the unpacked directory removed on the clock, the installed helper and models untouched (the first version of the script had moved the models aside and stopped) |
| `-wake-file` with Okay Nabu and "What time is it?", ten times in a row, 22 s apart, on the final build | heard 10 of 10 (0.87 to 0.93), Whisper " What time is it?" each time |
| the question 0.1 s after the end of the wake word, wake sound off, three times | " What time is it?" each time |
| the same with the soft wake sound, three times | " time is it?" twice, " I miss it." once: the microphones send silence while the sound plays. The Voice PE waits 300 ms after its own wake sound before it starts a run (`home-assistant-voice.yaml`) |
| Okay Nabu with the Home Assistant pipeline, Hey Jarvis in Wake word 2 with the Echo pipeline | `home assistant: wake words ["okay_nabu" "hey_jarvis"]`, the helper started again with both; Hey Jarvis from the file heard twice (0.99), both runs in the Echo pipeline's debug list, the Okay Nabu runs in the Home Assistant pipeline's |
| an alarm due 0.16 s after the wake word was heard | heard at 07:23:59.845, listening from 59.866; the alarm rang at 07:24:00.001 and ended the listening; dismissed with the alarm button 3 s later, idle |
| `kill -9` of the helper | started again 1.0 s later |
| `kill -9` of `clockd` | the helper was gone 0.5 s later; the start script started `clockd` (without flags), which started a new helper; no zombie in `ps` |

Resource use with `-debug` (which costs `clockd` CPU of its own), Home Assistant connected, the microphones open, nothing playing:

| Run | `clockd` | helper |
|-----|----------|--------|
| 600 s, both wake words | 33.4 s CPU, 5.6 % of one core, `VmRSS` 15.8 to 16.2 MB | 70.5 s, 11.7 %, 748 kB |
| 300 s, no wake word (helper stopped) | 13.2 s, 4.4 %, 15.7 MB | |

Without `-debug`, on 2026-12-10, with the Voice PE's Okay Nabu, the same conditions:

| Run | `clockd` | helper |
|-----|----------|--------|
| 300 s, Okay Nabu and Hey Jarvis | 16.5 s CPU, 5.5 % of one core, `VmRSS` 13.2 to 13.8 MB | 43.9 s, 14.6 %, 748 kB |
| 300 s, Okay Nabu alone | 16.3 s, 5.4 %, 13.8 to 13.9 MB | 28.4 s, 9.5 %, 748 kB |

The new Okay Nabu costs more than the v2 one (6.2 % of one core on the test files); the clock has four cores.

What nobody has tried: a real voice saying the wake word at the clock, near or across a room; false wake-ups over days of normal life; the wake sounds by ear; the mute switch with the wake word; a second Home Assistant session taking over while the helper runs.

### Added wake words

`cmd/clockd/wakeadd.go`, and the configuration messages in `internal/esphome/voice.go`.

#### From Home Assistant

Home Assistant 2026.12.1 lists the files of `<config>/custom_wake_words/` in every configuration request (121) as external wake words (`async_get_custom_wake_words` in `esphome/assist_satellite.py`, read on 2026-12-10): for each `<id>.json` with an `<id>.tflite` next to it and the keys `type` and `wake_word`, the id (the file name), the phrase, `trained_languages`, `model_type` (the manifest's `type`), the `.tflite`'s size and SHA-256 in hex, and the URL `<internal URL>/api/esphome/wake_words/<id>.json`. It reads the folder once per start (`@singleton`; a pair of files added while `ha-test` ran was not offered in the next configuration request). The folder is served as a static path without a token; the path exists only once the ESPHome integration is set up (HTTP 404 before the clock was paired with `ha-test`, 200 after, with `curl`). Home Assistant's own documentation does not describe the folder (its page on wake words covers openWakeWord, read on 2026-12-10).

ESPHome does not use the list: its `on_voice_assistant_configuration_request` ignores the request's fields in 2026.11.2 and on `dev` of 2026-12-09 (`api_connection.cpp`). `micro_wake_word` on `dev` can add and remove models at run time (`add_runtime_model`), but nothing in the API calls it. So the clock follows only Home Assistant's side.

| Step | What the clock does |
|------|---------------------|
| configuration request | keeps the session's offers; the answer lists the installed models, then each offer of type `micro` whose id and phrase (ignoring case) no installed model and no earlier offer has. Home Assistant's selects show phrases and map them back to ids by phrase, so two wake words with one phrase would make one of them unreachable |
| set configuration | for each requested id, at most 2: an offer of the session goes to `fetchWakeWord`, which does nothing when the id is installed; a failed download leaves the id out with a log line `esphome: wake word <id> from Home Assistant: <reason>`. An id that is neither installed nor offered is left out. The downloads of one set configuration share 3 s: Home Assistant asks for the configuration right after it and waits 5 s for the answer (`_CONFIG_TIMEOUT_SEC`). Then the main loop saves the ids and reloads the models, and the session answers the next request. Meanwhile the session reads nothing, so Home Assistant's pings and voice messages wait up to about 4 s; aioesphomeapi 46.30.0 closes a session only after 90 s without a pong (`KEEP_ALIVE_TIMEOUT_RATIO` 4.5 times the 20 s ping). The main loop, and so the alarms, do not wait for a download (measured, below) |
| configuration request after it | the active ids are those the main loop kept, so the select shows "No wake word" for one that failed: Home Assistant's select keeps an option only when its id is in the answer's active list (`esphome/select.py`) |

Only a session encrypted with the clock's key takes voice messages at all, so only the paired Home Assistant can cause a download. `fetchWakeWord`:

- refuses a model above 1 MB (the shipped ones are 52 to 81 kB), a URL that is not `http` or `https`, has a user name, or does not end in `.json`;
- makes every connection to the session's peer address and the URL's port, whatever host the URL names, so the URL cannot point the download at another computer; the host name is not looked up, so a name the clock cannot resolve, such as `homeassistant.local`, works too, and is still used for `Host` and for TLS;
- refuses redirects, uses no proxy, and reads at most 64 kB of manifest and one byte more than the size Home Assistant gave;
- fetches the manifest, then `<id>.tflite` next to it, the file Home Assistant measured (not the manifest's `model` field, which can name another file);
- checks the model's size and SHA-256 against Home Assistant's, then hands both to `addWakeWord`.

A hostile file can only end up as data for the helper: nothing downloaded is executed, the manifest goes through the same check as the shipped ones, and the model is loaded by the helper in a test run first (below).

#### From the web UI

`POST /homeassistant/wakeword` takes a form with the files `manifest` and `model` (up to 64 kB and 1 MB; the request up to 1.1 MB), behind the login like every page. The manifest's file name without `.json` is the id. `POST /homeassistant/wakeword/remove` with `id` removes an added wake word, and refuses any other id. It refuses one that is in `wake_words` while a Home Assistant session is connected, because the clock cannot tell Home Assistant's select that it is gone (Home Assistant asks for the configuration only when it connects and after a set configuration). Without a connection it removes the files and the id from `wake_words`, and the select shows "No wake word" after the next connection. There is no SHA-256 step as for binaries: a model is data, chosen by the person at the browser.

#### Storage and checks

`addWakeWord`, under one lock for both ways:

1. The id must match `[A-Za-z0-9][A-Za-z0-9_.-]{0,63}`.
2. The manifest must be a JSON object. Its `model` is set to `<id>.tflite`; the other keys are kept.
3. Both files are written and synced in a new directory `/data/cfw/.wake-addNNN`, on the same file system, so that a refused model does not change `/data/cfw/wake-words/` and does not restart the helper. Directories left by an earlier attempt, for example after a power cut, are removed first.
4. The manifest is checked as the shipped ones are (also: a sliding window of at most 1000), and must have a feature step of 10 ms, because the helper runs all models with one front end.
5. The id and the phrase (ignoring case) must not be installed yet, in either directory: nothing replaces an installed wake word, and the shipped ones cannot be overwritten or removed. To replace an added one, remove it first.
6. The helper loads the model: `wakeword <model> <cutoff> <window> <arena> 10` with an empty input must print `ready`, within 3 s; then it is killed, and `clockd` waits at most 1 s more for its output to close. Only the first kilobyte of its output is kept. A model that fails the verifier, or crashes the helper, ends only the test run, a separate process, and its message becomes the error. Without the helper this step is skipped.
7. The `.tflite`, then the `.json` are renamed into `/data/cfw/wake-words/`, and the file system is synced.

`/data/cfw/wake-words/` is not touched by the archive install, which replaces only `/data/cfw/bin/wakeword` and `/data/cfw/bin/wakeword-models/`. The archive's models come first: an added model with the id or the phrase of one of them is logged and left out.

#### Verification

Unit tests: `internal/esphome/voice_test.go` (`TestVoiceExternalWakeWords`: a configuration request with three offers, from aioesphomeapi 46.30.0's `api_pb2` in `ha-test`, and the answer's bytes compared with the same library's: the offer with an installed phrase and the one of another type are not listed; a set configuration fetches the offered id from 127.0.0.1 with a deadline; a failed fetch leaves it out), `cmd/clockd/wakeadd_test.go` (ids `../evil` and `bad id`, an installed id and an installed phrase in other case, feature step 20, a version 1 manifest, a manifest that is not JSON, `null` and `[1]` as manifest, a model that crashes the fake helper: each refused with nothing left, also no stage directory, and a stage directory left from before removed; a good one stored with `model` rewritten and the other keys kept; an added model with a shipped id left out; removal of a shipped, a path-like and an unknown id refused; the download from an `httptest` server: a peer address where nothing answers (the deadline), a wrong hash, a size above 1 MB, a `file:` URL, a longer body than announced, a redirect, a body that stalls (ended by the deadline in 0.3 s), a 404; a good download from a URL that names another address, made to the peer; an installed id fetched again without a request), and the web form (a model above 1 MB, a shipped id, a good one listed on the page with its Remove button, the removal of a shipped id refused as not added, the removal of an active one without Home Assistant taking it out of `wake_words`).

A configuration request made with aioesphomeapi's `api_pb2` with 60 offers (26.5 kB), phrases in Latin with accents, Japanese, Cyrillic, with an emoji and one of 300 characters, and one offer with the phrase `Okay Nabu`: the clock's answer, parsed by the same library, listed Okay Nabu and the 59 others with their phrases and languages unchanged (the long phrase in full). Phrases are passed back as Home Assistant sent them, because its selects map a phrase back to an id by exact match.

On the clock on 2026-12-10, against `ha-test` (Home Assistant 2026.12.1) with Whisper, Piper and the Echo pipeline; `ha-test`'s internal URL set to `http://127.0.0.1:8123`, reached from the clock through `ssh -R`, and the clock's API port reached by `ha-test` through `ssh -L` on the VPS, so that the clock sees Home Assistant at 127.0.0.1, the host in its URLs. The stand-in for a model of one's own: `alexa` of `esphome/micro-wake-word-models` `models/v2` (55,856 bytes); its test file `tests/alexa/1.wav` of `OHF-Voice/pymicro-wakeword`, followed by 0.3 s of silence and "What time is it?" (Piper).

| Test | Result |
|------|--------|
| `alexa.json` and `.tflite` in `custom_wake_words/`, Home Assistant restarted, the clock paired | both Wake word selects offered Alexa, Hey Jarvis and Okay Nabu |
| Okay Nabu in Wake word, Alexa in Wake word 2 (Echo pipeline) | `wake word: alexa (Alexa) downloaded from 127.0.0.1, 55856 bytes, SHA-256 9011a815...`, the helper started again with `okay_nabu.tflite` and `/data/cfw/wake-words/alexa.tflite 0.90 5 22348 10`; the select showed Alexa. In Home Assistant's debug log 169 and 189 ms from `Set active wake words` to `Received satellite configuration` for two downloads, test run included |
| the test file through `-wake-file`, `kill -USR2` | `alexa heard (0.95)`, Whisper " What time is it?", the run in the Echo pipeline's debug list (Assistant 2), none in the Home Assistant pipeline's |
| a restart of `clockd` | the helper started with Okay Nabu and Alexa once Home Assistant subscribed, the selects kept both, no download |
| `ha-test` stopped, `clockd` restarted, `ha-test` started | with Home Assistant away: `3 models`, `wake_words` still held `alexa`; once it was back the helper started with both, no download |
| `truncated` (the first 20,000 bytes of the model), Home Assistant restarted, chosen in Wake word 2 | before the verifier: `the wake word helper cannot load the model (signal: aborted)` with the flatbuffers assertion `i < size()`; with it: `(exit status 1) .../truncated.tflite: not a TensorFlow Lite model`. The select went back to No wake word; `clockd` kept its pid |
| `garbage` (30,000 random bytes) | before the verifier `(signal: segmentation fault)`; with it `not a TensorFlow Lite model`, the same outcome |
| `mismatch`: the model replaced in `custom_wake_words/` after Home Assistant had read the folder | `... has 55856 bytes and SHA-256 162e413f..., not the 55856 bytes and 9011a815... Home Assistant gave`; No wake word |
| Alexa removed on the web page while not chosen, Alexa chosen in Home Assistant 0.1 s later | the first build took Alexa as installed, because the main loop had not read the models again yet, made it active without a download, and the answer then had no Alexa (No wake word); fixed by sending every offered id to `fetchWakeWord`, which looks at the files. With the fix: downloaded again, Alexa shown |
| removing Alexa on the web page while chosen and Home Assistant connected | HTTP 400 with the message to choose another wake word first |
| Hey Mycroft (`models/v2/hey_mycroft`) added on the web page with `curl` | stored, `4 models`, listed with a Remove button, request 0.09 s; the same again refused (`installed already`); a manifest with `garbage.tflite` refused with the helper's segmentation fault; nothing left in `/data/cfw/wake-words/` |
| Hey Mycroft in Home Assistant | not in the selects' options until the next configuration request, which a change of Wake word 2 caused; then chosen, and the helper started with it |
| resource use, 300 s without `-debug`, Home Assistant connected, the microphones open, nothing playing, Okay Nabu and Alexa active | `clockd` 16.5 s CPU, 5.5 % of one core, `VmRSS` 14.8 to 15.3 MB; helper 45.5 s, 15.2 %, 748 kB (Okay Nabu and Hey Jarvis: 14.6 %, above) |
| `clockd-wakeword.tar.gz` installed again on the Update page | the shipped models replaced, `/data/cfw/wake-words/` unchanged, the helper started again with Okay Nabu and Alexa |
| the helper with the verifier and the switch to uid 65534, run by `clockd` and by hand as root | `/proc/<pid>/status`: `Uid: 65534 65534 65534 65534`, `Gid` the same, `Groups:` empty; Okay Nabu's test file detected (0.883 at 3.98 s, as before), Alexa through `-wake-file` heard (0.92) and the question reached Whisper |
| `kill -9` of `clockd` while the helper ran as uid 65534 | the helper was gone 0.3 s later, no zombie; the start script started `clockd` again, and it started a new helper |
| an alarm due while a download stalls: Alexa served through a proxy on the VPS at 10 kB/s, chosen in Home Assistant 1.5 s before the alarm minute | the alarm rang at the minute (`ringing` logged 36 ms after it), `Alarm ringing` was on in Home Assistant 0.6 s after it, the download ended at its 3 s deadline (`context deadline exceeded`), and the select went back to No wake word; the alarm button dismissed it as usual |
| the web form with `curl`: no session, an `Origin` of another site, `Sec-Fetch-Site: cross-site` | 303 to `/login`, 403, 403; the same for the removal |
| the web form: manifest file names `../evil.json`, `.hidden.json`, `...json`, `okay_nabu.json`, `x.txt`; phrase `OKAY nabu` or `alexa` under another name; manifest `null`; a 1.2 MB model; 30,000 random bytes as model | `evil` stored (the browser's path is dropped); the others refused with a message; the request above 1.1 MB with `http: request body too large`; the random model refused by the verifier in 0.09 s, without a helper restart |
| the same model added twice at once | one stored, the other refused as installed already |
| removing `okay_nabu`, `../bin/wakeword-models/okay_nabu` and an unknown id | `no added wake word` each |

What nobody has tried: a model really trained by the user; a Home Assistant whose internal URL is a host name, or another address than the one the clock sees it at, such as a container's own address (the download goes to the address the clock sees, so it should work (?)); `https`, where the certificate must be valid for the URL's host (?).
