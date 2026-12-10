# Home Assistant

`clockd` can join [Home Assistant](https://www.home-assistant.io/) through Home Assistant's own ESPHome integration. The clock then shows up there as one device, with its sensors, buttons, alarms and settings, a media player, and a voice assistant with a wake word. Nothing needs to be installed in Home Assistant, and no key needs to be copied.

Home Assistant is optional. Without it the clock works as described in [daemon.md](daemon.md). How each part works, and how it was verified, is in [home-assistant-internals.md](home-assistant-internals.md).

## Pairing

1. Open the Home Assistant page of the [web UI](daemon.md#web-ui) and press Pair. For 5 minutes the clock shows `PAIr` on its digits and waits for Home Assistant.
2. In Home Assistant, open Settings, then Devices & services. The clock should show up as discovered, under its [name](daemon.md#the-clocks-name) (?). Press Add.
3. Home Assistant adds the device and gives the clock a key. `PAIr` goes away, and the web UI page says Paired.

If the clock does not show up as discovered, add it by hand within the 5 minutes: Add integration, ESPHome, and enter the clock's address as the host, with port 6053. Its name, `luna.local`, should work there as well (?).

In Home Assistant the device is named after the clock, made by Lenovo, model Smart Clock Essential. Its firmware is the build date of `clockd`, and its Visit link opens the web UI.

The Home Assistant page of the web UI shows whether Home Assistant is connected now. Unpair, on the same page, removes the key; Home Assistant then shows the device as unavailable. A [reset](daemon.md#reset-and-setup-hotspot) removes the key too.

To pair with the same Home Assistant again, press Pair. Home Assistant reports that the device needs to be re-authenticated, because encryption was removed. Confirm, and it pairs again. Or delete the device in Home Assistant and pair as above.

Once paired, the clock talks to Home Assistant only encrypted, with the key Home Assistant set when pairing. Only a connection with that key can change settings and alarms, play media and supply the weather and warnings. When the clock is not paired, it takes connections and announces itself only during the 5 minutes after Pair. In those minutes any device on the network could pair with the clock before Home Assistant does. It could also connect and read the clock's states, such as the alarm times, but not change them.

## Sensors and events

| Entity | Type | What it shows |
|--------|------|---------------|
| Illuminance | sensor, lux | the light level. A new value comes when the light changes by at least 0.2 lux and a tenth, at most every 10 seconds |
| Mute switch | binary sensor | on while the mute switch is set to mute |
| Alarm button, Play button, Plus button, Minus button | event | `press`: the button was pressed and let go within 2 seconds. `hold`: the button was held for 2 seconds. `hold` comes after the 2 seconds, while the button is still down |
| Tap | event | `tap`: the clock was tapped, the same tap that snoozes an alarm |
| Alarm | event | `ringing`: an alarm starts to ring, and again when a snooze is over. `snoozed`: a tap snoozed it. `dismissed`: the alarm button stopped it. `timeout`: it stopped by itself after `ring_timeout_minutes` |
| Alarm ringing | binary sensor | on while an alarm rings, off while it is snoozed and when it stopped |
| Ringing alarm | sensor | the number of the alarm that rings or is snoozed, 0 when none does. It is set before the `ringing` event is sent, so an automation started by that event can read which alarm it is. Home Assistant shows the number as `2.0`: compare it with `| int` in a template |
| Weather warning | sensor (text) | the headlines of the weather warnings in force, the ones that light the warning icon, separated by `; ` and cut to 255 characters; `none` when there is none. With an alert entity set, the text of that entity (see [Weather from Home Assistant](#weather-from-home-assistant)). See [Weather](daemon.md#weather) |
| Time synced | binary sensor, diagnostic | on when the clock synced its time with the time server (`time_server`, see [Settings](daemon.md#settings)) in the last 3 hours. It syncs every hour |
| Wi-Fi signal | sensor, dBm, diagnostic | the strength of the Wi-Fi signal, read once a minute. A new value comes when it changes by 3 dB or more |

For an event entity, Home Assistant shows the time of the last event as its state, and the event's type in the attribute `event_type`.

A button gives its event whatever the clock does with the press. For example, the alarm button that dismisses an alarm gives `press` as well as the alarm's `dismissed`. Two buttons pressed together give no event, so the [reset](daemon.md#reset-and-setup-hotspot) gives none.

An event that happens while Home Assistant is not connected is lost: Home Assistant does not get it later. So an automation that waits for `dismissed` after `ringing` can wait forever, for example when the clock restarts while an alarm rings. Use the Alarm ringing sensor for that: it always shows what the clock does now. When the clock reconnects, Home Assistant sets the Alarm event entity from unavailable back to its last event, so a trigger on any state change of that entity runs then too: give such a trigger `not_from: unavailable`.

## Controls

| Entity | Type | What it does |
|--------|------|--------------|
| Night light | light with brightness | switches the night light on and off, as holding minus does. The brightness is `night_light_level` and is saved |
| Alarm 1 time, Alarm 2 time, ... | time | the alarm's time. Seconds are ignored |
| Alarm 1, Alarm 2, ... | switch | the alarm on or off |
| Alarm 1 repeat, Alarm 2 repeat, ... | select: `once`, `weekdays`, `weekend`, `daily`, `custom` | the alarm's repeat rule, see [Alarms](daemon.md#alarms) |
| Alarm 1 silent, Alarm 2 silent, ... | switch | the alarm rings without a sound, see [Alarms](daemon.md#alarms) |
| Volume | number, 1 to 10, configuration | the alarm volume, `volume`. The media volume is the [media player](#media-player)'s volume |
| Brightness offset | number, -9 to 9, configuration | `brightness_offset` |
| Display off below | number, 0 to 50 lux in steps of 0.1, configuration | `display_off_below_lux` |
| Time format | select, `24h` or `12h`, configuration | `time_format` |
| Temperature unit | select, `C` or `F`, configuration | `temperature_unit` |
| Weather alerts | select, `auto`, `on` or `off`, configuration | `weather_alerts` |
| Wake word sensitivity | select, configuration | `wake_word_sensitivity`, see [Wake word](#wake-word) |
| Wake sound | select, configuration | `wake_sound`, see [Wake word](#wake-word) |

Home Assistant lists the configuration entities in their own section of the device page. The voice assistant adds its own selects, see [Voice assistant](#voice-assistant).

- Each control changes the same setting as the web UI, with the same rules. A value the clock does not take, such as a volume of 2.5, changes nothing, and Home Assistant keeps showing the clock's value. The clock's log says why.
- A setting changed anywhere else, in the web UI, with the buttons or in the settings file, shows in Home Assistant within a second.
- The night light entity shows the state set with minus, not the light itself. The [wake-up light](daemon.md#night-light) and the breathing during a login code work as before, and the light shows the brighter of them, so the entity can be off while the light is on.
- Alarm 1 is the button alarm: the alarm button switches it on and off, and [set mode](daemon.md#set-mode) sets it. Set mode also switches its silent switch off, because an alarm set at the clock should be heard; the alarm button leaves it as it is.
- An alarm set to `once` switches itself off when it rings, and its switch goes off in Home Assistant.
- `custom` means a set of weekdays that is none of the other rules, such as `mon,wed,fri`. Such sets are made on the alarms page of the web UI. Choosing `custom` in Home Assistant changes nothing.
- There is one set of alarm entities per alarm slot. When the number of slots changes in the web UI, Home Assistant reconnects to the clock and lists the entities again. For about 5 seconds every entity of the clock shows as unavailable. The entities of a removed slot are removed from Home Assistant, and automations that use them stop working. Adding the slot again brings them back under the same names.
- A change from Home Assistant is saved at once. When Home Assistant changes something again within 5 seconds, the clock saves 5 seconds after the last save, with everything that came in between. A power cut in those seconds loses those changes.

## Weather from Home Assistant

The clock can show a weather entity of Home Assistant instead of the weather from Open-Meteo, and light its warning icon from any entity instead of MeteoAlarm. Set them on the Home Assistant page of the web UI, or as `weather_entity` and `alert_entity` in the [settings file](daemon.md#settings). Nothing is needed in Home Assistant besides the entities themselves. Leave a field empty to keep Open-Meteo or MeteoAlarm.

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

## Media player

The Media player entity plays audio that Home Assistant sends: a file from Home Assistant's media browser, a URL given to the `media_player.play_media` action, such as an internet radio station, and announcements (`announce: true`). Home Assistant converts all of it to FLAC at 48 kHz with its own ffmpeg before the clock gets it, so whatever that ffmpeg reads works. The clock itself plays only FLAC at 48 kHz.

- Play, pause, stop, volume and mute work from Home Assistant, and the player shows playing, paused or idle. An announcement shows as playing.
- The volume is `media_volume`, 1 to 10, separate from the alarm volume. Home Assistant shows it as 10 % to 100 %, and a volume set there is rounded to the nearest step; 0 gives 1. Mute is not saved: a restart of `clockd` unmutes.
- At the clock, a short press on play pauses and resumes, and + and - change `media_volume` while media plays or is paused. See [Buttons](daemon.md#buttons).
- Play after a pause goes on where the media stopped. The clock keeps the connection to Home Assistant open while paused, because it cannot open the same media again. During a long pause a radio station may stop sending to Home Assistant (?); the clock then plays what it had received and goes idle.
- An announcement pauses the media, and the media goes on right after it.
- When the stream ends or breaks off, the player goes idle once the audio it got has played. A stream that stops sending plays silence for 10 seconds first. The clock does not try again.
- An alarm with sound pauses the media while it rings and while it is snoozed, and the media goes on when the alarm is dismissed or stops by itself. A silent alarm does not pause the media. Media sent during the alarm waits for it too. An announcement waits while the alarm rings and plays during a snooze. See [Ringing](daemon.md#ringing).
- A restart of `clockd` stops the media; Home Assistant then shows the player as idle.

Music Assistant should be able to use the clock as a player (?): it reads the format the clock lists from Home Assistant and sends one endless FLAC stream to it. That was read in Music Assistant's source, not tried.

## Voice assistant

The clock is a voice satellite for Home Assistant's [Assist](https://www.home-assistant.io/voice_control/). It listens for a [wake word](#wake-word), sends what it hears to Home Assistant and plays the answer. Home Assistant can also speak through it and ask it questions. When the clock connects, Home Assistant adds an Assist satellite entity for it, two Assistant selects, two Wake word selects and a Finished speaking detection select.

To set it up:

1. Make an Assist pipeline in Home Assistant with speech-to-text and text-to-speech (Settings, Voice assistants). Home Assistant Cloud works, or a local Whisper and Piper; see Home Assistant's guide [Create a local voice assistant](https://www.home-assistant.io/voice_control/voice_remote_local_assistant/).
2. On the clock's device page, choose that pipeline in the Assistant select. `preferred` uses the pipeline marked as preferred in Home Assistant.

A conversation starts with the wake word; there is no button for it. From automations:

- `assist_satellite.announce` plays a message or a media file on the clock. Home Assistant plays a short chime first, unless the action has `preannounce: false`.
- `assist_satellite.start_conversation` plays a message and then listens, and Home Assistant answers what it heard. Home Assistant refuses this action when the pipeline uses its own built-in conversation agent; it needs an AI conversation agent.
- `assist_satellite.ask_question` plays a question, listens, and gives the answer it heard to the automation. When the clock cannot listen (an alarm rings, the microphones are muted, the play button was pressed), the action ends at once with the error "No answer received from the satellite".

When an answer is itself a question, the clock listens again for the reply.

The status LEDs show what the voice assistant does:

| LEDs | Meaning |
|------|---------|
| all four on, blue | listening; the brightness follows the sound at the microphones |
| one light moving from left to right | Home Assistant works on the answer |
| all four, rising and falling | the clock speaks; the brightness follows the speech |
| all four red for 1 second | something went wrong: Home Assistant is not connected or reported an error, or the microphones are muted |
| off | idle |

- Replies and announcements play at the media volume (`media_volume`). Media that plays pauses while the clock listens and speaks, and goes on afterwards.
- The play button ends a conversation or an announcement.
- An alarm with sound ends a conversation or an announcement as soon as it rings. While it rings, the clock refuses announcements and conversations; during a snooze they work. A silent alarm does not get in the way.
- With the mute switch set to mute, the microphones hear nothing. A conversation that listens ends with the red light, and `start_conversation` plays its message and then shows the red light instead of listening. Announcements still play.
- When Home Assistant goes away during a conversation, the conversation ends with the red light.
- The clock keeps the microphones open while Home Assistant is connected, so that they are ready when a conversation starts. Their sound leaves the clock only while the LEDs show listening.

## Wake word

Say the wake word, wait about half a second, then ask the question. The clock plays a short sound, the LEDs light up blue, and Home Assistant listens. The clock does not listen while its sound plays, so a question that follows at once loses its first word. With the wake sound off, the question can follow at once.

The clock knows two wake words: Okay Nabu and Hey Jarvis. Okay Nabu is trained on English, Dutch, French, German, Italian, Spanish and Swedish speech, Hey Jarvis on English. Up to two can be active at once, each with its own assistant (pipeline). Others can be added, see [Your own wake word](#your-own-wake-word).

### The wake word helper

The wake word needs a helper program with the wake word models, `clockd-wakeword.tar.gz`. It is a separate download, not part of `clockd`. `cfw install` from a release installs it (see [Installing](daemon.md#installing)). To install or update it later in the web UI:

1. Open Update and choose `clockd-wakeword.tar.gz`.
2. Press Upload. The page shows the file's SHA-256.
3. Check that it matches the one published with the file, then press Install.

The clock listens within a few seconds, without a restart. Over adb, `cfw wakeword` does the same: it installs the archive of its own release, or the one given as a file or download address (`cfw wakeword clockd-wakeword.tar.gz`).

To build the file yourself on Linux, run `scripts/build_wakeword.sh`. It needs `curl` and the cross compiler `g++-arm-linux-gnueabihf` of Ubuntu or Debian, takes about 12 minutes on two cores, and writes `build/clockd-wakeword.tar.gz`. `go run ./cmd/cfw install` and `go run ./cmd/cfw wakeword` in the repository install that file without further arguments.

Without the helper the clock works as before; only the wake word is off. The Home Assistant page of the web UI then says so, and the Wake word selects in Home Assistant stay unavailable.

### Choosing the wake words

On the clock's device page in Home Assistant:

1. Wake word: the first wake word. Assistant: the pipeline it starts.
2. Wake word 2 and Assistant 2: a second wake word with another pipeline, for example one in another language.

"No wake word" switches one off. The clock keeps the choice (`wake_words` in the settings), also while Home Assistant is away. Out of the box the clock listens for Okay Nabu. Right after pairing, the first Wake word select can show "No wake word" even so; choose Okay Nabu there, or reload the clock in Home Assistant.

Two settings, in Home Assistant and on the Settings page of the web UI under Sound:

- Wake word sensitivity: slightly sensitive (the default), moderately sensitive or very sensitive. A more sensitive setting hears the wake word from further away and through more noise, but wakes up by mistake more often.
- Wake sound: soft (the default), rising, low or off. It plays at the media volume, 6 dB softer. To hear the three sounds: `adb shell /data/cfw/clockd -play-wake-sounds` while the clock plays nothing.

### When the clock does not react

The clock does not react to the wake word:

- while it plays sound (media, a reply, an announcement, an alarm), and for 1 second after, so that its own speaker does not wake it;
- while an alarm rings, also a silent one, and during a conversation;
- while the microphones are muted, and while Home Assistant is not connected (the microphones are closed then).

## Your own wake word

Besides Okay Nabu and Hey Jarvis, the clock can listen for other microWakeWord models: one you trained yourself, or another public one from [esphome/micro-wake-word-models](https://github.com/esphome/micro-wake-word-models) (`models/v2`). A model is two files: a manifest, `name.json`, and the model itself, `name.tflite`. microWakeWord's [training notebook](https://github.com/kahrendt/microWakeWord/blob/main/notebooks/basic_training_notebook.ipynb) makes both; its author warns that a model that works well takes a lot of experimenting.

- The clock takes only version 2 models (`"version": 2` in the manifest) with a feature step of 10 ms (`feature_step_size`), as all version 2 models have. The model can be up to 1 MB.
- Each wake word needs its own file name and its own phrase (`wake_word` in the manifest). A model with the file name or the phrase of an installed one, for example a second "Okay Nabu", does not show in Home Assistant's selects, and the web page refuses it.
- At most two wake words are active at once, as before.

There are two ways to add one. Both need the [wake word helper](#the-wake-word-helper).

From Home Assistant:

1. Copy both files into the folder `custom_wake_words` in Home Assistant's configuration folder, next to `configuration.yaml`. Both files need the same name, for example `hey_clock.json` and `hey_clock.tflite`.
2. Restart Home Assistant. It reads the folder only once after a start.
3. On the clock's device page in Home Assistant, the wake word shows in the Wake word selects. Choose it.

The clock then downloads the two files from Home Assistant, checks them and starts listening for the wake word. This takes less than a second. When the download or the check fails, the select goes back to "No wake word". The clock's log says why (`adb shell grep "wake word" /data/cfw/clockd.log`). The clock keeps the files: the wake word keeps working while Home Assistant is away, after a restart of the clock, and after the files are removed from Home Assistant.

On the clock's web UI:

1. Open the Home Assistant page and find the card Add a wake word.
2. Choose the `.json` file as Manifest and the `.tflite` file as Model, then press Add.
3. In Home Assistant, the new wake word shows in the Wake word selects after the next change of one of the clock's Wake word selects. Reloading the clock's ESPHome entry also shows it.

The name of the `.json` file without `.json` becomes the wake word's id. It may hold letters, digits, `_`, `-` and `.`.

The Wake word card of the Home Assistant page lists the added wake words, each with a Remove button. Okay Nabu and Hey Jarvis cannot be removed. While Home Assistant is connected, a wake word that is chosen in a Wake word select cannot be removed: choose another wake word there first.

Installing `clockd-wakeword.tar.gz` again keeps the added wake words: they are in `/data/cfw/wake-words/`, apart from the helper's own models.

## Not tried

Not tried yet (?): discovery by a Home Assistant on the clock's network (only a discovery started by hand was tried), `luna.local` as the host in the manual step, a change of the clock's name after pairing, flipping the real mute switch (only an injected switch event was tried), Music Assistant, a file from Home Assistant's media browser, text to speech as an announcement, a real voice saying the wake word at the clock, and a model trained by a user. The full lists are in [home-assistant-internals.md](home-assistant-internals.md).
