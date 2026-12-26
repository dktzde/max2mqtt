# MAX! to MQTT Bridge App Repository

<p align="center">
   <img src="logo.png" width="300" alt="Home Assistant app MAX! to MQTT Bridge">
</p>

Coming from MAX! Cube integration? Your Cube can stay – see "Replacing a MAX! Cube" below.

If you find this project useful, consider starring the repository! ⭐

## Start here: gateway_id

MAX! devices only accept commands from the gateway address they were paired with. Set `gateway_id` **before the first start**:

- **Replacing a MAX! Cube:** use the Cube's RF address – no re-pairing needed. Read it from the Cube (`nc <cube-ip> 62910`, first line `H:<serial>,<rf-address>,…`) or from the radio (`log_level: debug`, `dst=` of thermostat/window messages). Then switch the Cube off forever – or, better, flash it with a-culfw and use it as the CUL for this app (see below).
- **Your Cube can stay:** flashed with [a-culfw](https://github.com/heliflieger/a-culfw/tree/master/culfw/Devices/CUBe) (build "CUBe"), the MAX! Cube works as a network CUL – set `serial_port: tcp://<cube-ip>:2323`. I followed this guide (German): [MaxCube mit CULFW flashen](https://tinkerblog167403696.wordpress.com/maxcube-mit-culfw-flashen/). **Note the Cube's RF address before flashing** – flashing erases the Cube firmware forever.
- **Coming from FHEM:** use the address of your `CUL_MAX` device.
- **New installation:** any unused 6-digit hex value (e.g. `123456`), then pair all devices.

Step-by-step guide: [Start here: gateway_id](max2mqtt/README.md#start-here-gateway_id).

This repository contains the MAX! to MQTT Bridge Home Assistant app (called add-on before 2026). 

A lightweight Go bridge: CUL (USB or TCP, 868 MHz MAX! protocol) to Home Assistant via MQTT discovery. Why I built it: see "Kurzgeschichte" below.

```yaml
serial_port: "tcp://192.168.1.50:2323"
baud_rate: 38400   # unused for TCP
mqtt_broker: "tcp://homeassistant.local:1883"
gateway_id: "0A1B2C"   # old Cube / FHEM address, see above
```

See [App ReadMe](max2mqtt/README.md) and [Documentation](max2mqtt/DOCS.md).

The app is built for `amd64` and `aarch64`. Every pull request and every push to `main` test-builds it for both, each on a GitHub runner of that architecture, and checks the image. **I have no `aarch64` hardware (such as a Raspberry Pi) to test on myself**, so on `aarch64` only these automatic test builds check the app, not a real device.

## Good to know: a new setpoint during vacation mode

A new setpoint during vacation mode ends the vacation and leaves the thermostat in **manual mode** for good. The bridge does not correct this automatically, because it cannot know what you want: go on with the vacation at the new temperature, or end it and return to the week program. To change the temperature, send `max/<id>/vacation/set` again with the new temperature and the end date; to end the vacation, send `off` there or choose `auto`.

## Week profile card (pre-release)

Edit the week programme of your thermostats as a curve in the dashboard: [max-week-profile-card](https://github.com/dktzde/max-week-profile-card) (HACS, type Dashboard). Drag steps and edges, edit Mon–Fri or Sat–Sun at once, send only the changed days and see per day whether the thermostat confirmed it. It reads the `programme` attribute of max2mqtt and writes through its week profile entities. Still a pre-release – feedback welcome.

## Example dashboard

My dashboard for the thermostats, with popups for expert settings and batteries: [dashboards/](dashboards/README.md).

## Kurzgeschichte & Danksagung
Max Heizkörperthermostate nutze ich schon sehr lange. Meist sind sie zuverlässig - nur nach einiger Zeit ließ sich der Urlaubsmodus nicht mehr schreiben. Begonnen habe ich mit [MAX! Remote](https://github.com/jutzig/max-remote) auf dem Handy. Danke [Johannes](https://github.com/jutzig) für diese tolle Software. Dann bin ich bei Home Assistant gelandet. Mit der Original Integration und den [Verbesserungen](https://github.com/MassiPi/maxcube) von [MassiPi](https://github.com/MassiPi) und [mir](https://github.com/dktzde/maxcube) wurde es schon ganz benutzbar. Jedoch ist der Cube immer noch instabil, obwohl ich den schon per Zeitschaltuhr täglich neu starte. CUN (also flashen des MAX Cube, sodass er stabiler läuft - ging mir schon länger durch den Kopf) - Ein guter Start ist [MAX-via-Cul](https://github.com/powerpaul17/maxcul) wird jedoch kaum noch gepflegt. [FHEM](https://github.com/KastB/addon-fhem) als Home Assistant Addon oder Homegear gingen mir durch den Kopf blieben jedoch liegen, da ich den Aufwand scheute und Homegear wohl auch nicht mehr intensiv gepflegt wird. Nach einiger Recherche kam ich auf die Idee das ein Addon (heute App) der geeignetere Weg gegenüber einer Integration ist. Als Vorlage habe ich mich viel an der [MAX Integration](https://wiki.fhem.de/wiki/MAX) von FHEM orientiert. Danke an dieser Stelle auch an [Peter](https://github.com/pwurbs/max2mqtt) und [Dad-Ju](https://github.com/Dad-Ju/max2mqtt) für die tolle Vorarbeit. Jetzt habe ich die ersten Verbesserungen eingebaut, die es dort noch nicht gibt (senden von Wochenprogrammen als Mo-Fr-Gruppe) und darauf bin ich tatsächlich auch stolz. 

Dank auch an [Bouni](https://github.com/Bouni/max-cube-protocol) für die Protokollreferenz. 


## History of the software

Who made what, newest first. Full list with dates: [CHANGELOG](max2mqtt/CHANGELOG.md).

**This fork, [dktzde/max2mqtt](https://github.com/dktzde/max2mqtt)** (since 2026-10-24):

- **v1.12.0** (2026-12-26) — New option `auto_pairing` (default off): known or all devices pair without the pairing window, the stored week profile is sent again after pairing. Firmware version and serial number of the devices
- **v1.11.1** (2026-12-23) — New option `keep_mode_after_boost` (default off): a setpoint during a boost keeps auto or manual mode, preset `none` keeps a changed setpoint, attribute `mode_before_boost`. In v1.11.0 this was always on
- **v1.10.0** (2026-12-14) — Eco push button as event entity (comfort/eco), battery and RF error
- **v1.9.2** (2026-11-18) — Display Mode only for wall thermostats
- **v1.9.1** (2026-11-18) — Notifications name the device (Home Assistant name and radio address)
- **v1.9.0** (2026-11-18) — "Forget Device" button; unacked notification also removed after a restart
- **v1.8.0** (2026-11-17) — Failure reasons (no Ack vs. duty cycle), garbled CUL lines dropped, new devices only from trusted telegrams, no WakeUp before SetTemperature
- **v1.7.2** (2026-11-14) — Dependencies updated (Go 1.26, Alpine 3.24), Dependabot
- **v1.7.1** (2026-11-14) — Reconnect a CUL that stops answering
- **v1.7.0** (2026-11-10) — Commands wait for the device's Ack and are resent, `config_status` attribute
- **v1.6.3** (2026-11-08) — Actual temperature unknown in vacation mode
- **v1.6.2** (2026-11-05) — Week profile acknowledgement per day (`programme_status`)
- **v1.6.0 and v1.6.1** (2026-11-02) — Week profile day groups: Mon–Fri, Sat–Sun or the whole week in one message
- **v1.5.2** (2026-11-01) — Week profile messages wait for the device's Ack and are resent up to 3 times
- **v1.5.1** (2026-11-01) — Config changes and setpoints are confirmed only by the Ack for their own telegram (message counter)
- **v1.5.0** (2026-11-01) — Credit maximum taken from the CUL (a-culfw 3600), Duty Cycle sensor and week profile reserve follow it
- **v1.4.3** (2026-10-28) — Week profile messages are never discarded and keep a credit reserve for direct commands (`week_profile_reserve_percent`)
- **v1.4.2** (2026-10-28) — Week profile messages wait up to 120 minutes, Home Assistant notification after 60 minutes
- **v1.4.1** (2026-10-28) — Week profile messages wait up to 60 minutes for duty cycle credits
- **v1.4.0** (2026-10-28) — Drop-in replacement for the MAX! Cube integration: device data kept across restarts, Cube style climate attributes (valve_position, programme, ...), Cube presets (Window Open, On, none)
- **v1.3.7** (2026-10-28) — Unknown config values are no longer overwritten with defaults (import/set topics), week profile per day and in MAX! Cube format
- **v1.3.6** (2026-10-28) — Commands wait for duty cycle credits, bridge availability for all entities, Duty Cycle and TX Credits sensors
- **v1.3.5** (2026-10-28) — Fixes: preset after boost, boost no longer sets 30 °C, actual temperature 0 ignored, auto follows the week program
- **v1.3.4** (2026-10-26) — Vacation mode (temperature until date/time) via `max/<id>/vacation/set`, "Vacation Until" sensor
- **v1.3.3** (2026-10-25) — Auto-Ack (`Za`), valve position sensor, RF error sensor, shutter contacts (window/battery/RF error)

**[Dad-Ju/max2mqtt](https://github.com/Dad-Ju/max2mqtt)** (2026-10-15 to 2026-10-16):

- **v1.2.0** (2026-10-15) — Network CUL: `serial_port: tcp://host:port` (baud unused)
- **v1.3.0 to v1.3.2** (2026-10-16) — Full device configuration in HA (temps, valve, presets, week profile) with CUL Ack/push confirmation (no polling), SetTemperature fixes

**Original by [pwurbs/max2mqtt](https://github.com/pwurbs/max2mqtt)** (December 2025 to January 2026):

- **v1.0.0 and v1.1.0** — the bridge itself: CUL to MQTT, wall and radiator thermostats, duty cycle management, pairing and association

---

*I use about 10 MAX! thermostats in my home. This app was built with the help of [Claude Code in Home Assistant](https://github.com/dktzde/hass-claude-code) and is used and tested every day.*
