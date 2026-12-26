/*
 * max-thermostats-card.js – three Lovelace cards for MAX! thermostats connected through max2mqtt
 *   custom:max-thermostats-card       – table with two compact rows per thermostat
 *       row 1: name · actual · valve % (in brackets) · setpoint with −/+      row 2: Auto | Manual · Boost · Prog · extra buttons
 *   custom:max-thermostat-device-card – content of the "device" popup: state, vacation (until, °C), switch off with confirmation
 *   custom:max-thermostat-boost-card  – content of the "boost" popup: duration and valve opening for this one boost
 *
 * Boost: one tap = normal boost, double tap = popup "boost". While a one-time boost runs, a single tap opens the popup.
 * −/+ only changes the display (yellow); ONE radio command is sent send_after_s after the last tap (duty cycle, valve travel).
 *   It stays yellow until the thermostat confirms. In auto mode the value is valid until the next switching point.
 * Auto while already in auto: back to the week programme. Off and vacation: −/+, Manual and Boost are locked, Auto ends both.
 * Colours: grey = normal, blue = auto, yellow = manual / waiting / battery low, orange = boost or active extra,
 *   red = off, radio error, unavailable, command not confirmed.
 *
 * OPTIONS
 *   max-thermostats-card:
 *     title        – heading on the left
 *     devices      – [{name, entity, battery, link, vacation, blocked?: [[from, to], …], device, valve, prog, boost?: {navigation_path},
 *                      extras?: [{name, entity, off, icon_on?, icon_off?, state_entity?, show_state?, navigation_path}]}]
 *                    extras: orange while the state of state_entity (else entity) is not "off"; icon_on/icon_off follow entity on/off;
 *                    show_state = show the state instead of the name while active
 *     values       – [{entity, name, unit?, decimals?, yellow_from?, red_from?, navigation_path?}] row of values, also without devices
 *     boost_end    – sensor with the attribute end {climate: time} (packages/max_thermostats.yaml)
 *     boost_once   – sensor of the one-time boosts, attribute running (packages/max_boost_once.yaml)
 *     double_ms    – how long "Boost" waits for the second tap, milliseconds (default 250)
 *     send_after_s – seconds after the last −/+ until sending (default 2)
 *     wait_min     – how long a sent value stays yellow without confirmation, minutes (default 3)
 *     error_min    – how long "not confirmed" is shown, minutes (default 60)
 *     temp_min / temp_max / step – limits for −/+ (default 5 / 30.5 / 0.5 °C)
 *   max-thermostat-device-card: entity, name, vacation, dark (true = dark theme), vacation_script (default script.max_vacation_set)
 *   max-thermostat-boost-card: entity, name, vacation, boost_once, duration_max, duration_step (min), valve_min, valve_step (%),
 *     durations / valves (quick buttons), start_script, end_script (default script.max_boost_start / script.max_boost_stop), error_min
 */
const MT_STYLE = `
  :host { display: block; --mt-yellow: var(--accent-color, #e0a030); --mt-orange: #e67e22; --mt-red: var(--error-color, #e05555);
          --mt-blue: var(--primary-color, #5b9bd5); --mt-grey: var(--secondary-text-color, #8a929b); --mt-line: var(--divider-color, #2c3238); }
  button { font: inherit; cursor: pointer; touch-action: manipulation; -webkit-tap-highlight-color: transparent; color: var(--primary-text-color, #000);
           background: var(--secondary-background-color, #eee); border: 1px solid var(--mt-line); border-radius: 4px; box-sizing: border-box; }
  button:disabled { opacity: .35; cursor: default; }
  button:focus-visible, input:focus-visible { outline: 2px solid var(--mt-blue); outline-offset: 1px; }
  [hidden] { display: none !important; }`;

const mtNumber = (z, n = 1) => (z === null || z === undefined || z === "" || !Number.isFinite(Number(z)) ? "–" : Number(z).toFixed(n));
const mtGone = (s) => !s || s.state === "unavailable" || s.state === "unknown";

// Run an action through Home Assistant (navigate opens the Bubble popup, more-info the detail dialog)
function mtAction(el, config) {
  el.dispatchEvent(new CustomEvent("hass-action", { bubbles: true, composed: true, detail: { config, action: "tap" } }));
}

// State of a thermostat: kind = gone | vacation | off | boost | auto | manual
// Vacation is shown as "off", only the vacation end tells them apart. Boost is always shown as "heat".
function mtState(hass, g) {
  const s = hass.states[g.entity];
  if (mtGone(s)) return { kind: "gone", a: {} };
  const a = s.attributes;
  if (s.state === "off") {
    const u = hass.states[g.vacation];
    return mtGone(u) || !u.state ? { kind: "off", a } : { kind: "vacation", a, until: u.state };
  }
  if (a.preset_mode === "boost") return { kind: "boost", a };
  return { kind: s.state === "auto" ? "auto" : "manual", a };
}

// "2026-12-24 05:00" → "05:00" (within the next 24 h), else "24 Dec 05:00", short: "24 Dec"
function mtUntil(text, short) {
  const d = new Date(String(text).replace(" ", "T"));
  if (Number.isNaN(d.getTime())) return String(text);
  const two = (z) => String(z).padStart(2, "0");
  const clock = `${two(d.getHours())}:${two(d.getMinutes())}`;
  const day = `${d.getDate()} ${d.toLocaleString("en", { month: "short" })}`;
  return d.getTime() - Date.now() < 86400000 ? clock : short ? day : `${day} ${clock}`;
}

// Last command not confirmed (max2mqtt, attribute command_status)? → short text, else ""
function mtError(a, minutes) {
  const c = a.command_status;
  if (!c || !["not_acknowledged", "not_sent"].includes(c.state)) return "";
  if (Date.now() - new Date(c.at).getTime() > minutes * 60000) return "";
  return c.reason === "duty_cycle" ? "duty cycle full" : "not confirmed";
}

// One-time boost of this thermostat: {phase: new|running|restore, duration, valve, end (Unix seconds), stop, …} or null
function mtBoostOnce(hass, sensor, entity) {
  return (((hass.states[sensor] || {}).attributes || {}).running || {})[entity] || null;
}

// 90 → "1 h 30 min"
function mtDuration(min) {
  const h = Math.floor(min / 60);
  return [h ? `${h} h` : "", min % 60 || !h ? `${min % 60} min` : ""].filter(Boolean).join(" ");
}

class MaxThermostatsCard extends HTMLElement {
  setConfig(config) {
    if (!Array.isArray(config.devices) && !Array.isArray(config.values)) throw new Error("devices or values missing");
    this._config = { title: "", devices: [], values: [], boost_end: "", boost_once: "", double_ms: 250, send_after_s: 2, wait_min: 3, error_min: 60, temp_min: 5, temp_max: 30.5, step: 0.5, ...config };
    this._set = new Map(); // entity → {value, timer, until}: chosen with −/+; timer = not sent yet, until = waiting for confirmation
    this._mode = new Map(); // entity → {kind, until}: Auto/Manual/Boost tapped, not confirmed yet
    this._build();
    if (this._hass) this._render();
  }

  set hass(hass) {
    const old = this._hass;
    this._hass = hass;
    if (!this._rows) return;
    // Only work when one of our own entities changed (hass is set on every state change)
    if (!old || this._ids.some((id) => old.states[id] !== hass.states[id])) this._render();
  }

  connectedCallback() {
    // Remaining boost time and waiting times go on without state changes
    this._tick = setInterval(() => this._hass && this._render(), 15000);
    this._onHidden = () => document.visibilityState === "hidden" && this._sendAll();
    document.addEventListener("visibilitychange", this._onHidden);
  }

  disconnectedCallback() {
    clearInterval(this._tick);
    document.removeEventListener("visibilitychange", this._onHidden);
    this._sendAll(); // leaving the page before the waiting time is over: do not lose the chosen value
  }

  getCardSize() {
    return 1 + 2 * this._config.devices.length;
  }

  getGridOptions() {
    return { columns: "full" };
  }

  // ── Build (once; afterwards only texts and classes change) ──
  _build() {
    if (!this.shadowRoot) this.attachShadow({ mode: "open" });
    const c = this._config;
    this.shadowRoot.innerHTML = `<style>${MT_STYLE}
      ha-card { padding: 4px 8px 6px; container-type: inline-size; font-variant-numeric: tabular-nums; color: var(--primary-text-color, #000); }
      .values { display: flex; flex-wrap: wrap; gap: 2px 18px; padding: 6px 0; font-size: 15px; }
      .value { border: 0; background: none; padding: 4px 0; white-space: nowrap; }
      .value span { color: var(--mt-grey); font-size: 13px; }
      .r1 { display: grid; grid-template-columns: minmax(0, 1fr) 40px 40px 122px; align-items: center; column-gap: 6px; }
      .head { font-size: 12px; color: var(--mt-grey); padding: 6px 0 4px; }
      .head b { font-size: 15px; font-weight: 500; color: var(--primary-text-color, #000); }
      .head .re { text-align: right; } .head .mi { text-align: center; }
      .g { border-top: 1px solid var(--mt-line); padding: 5px 0 7px 8px; margin-left: -8px; border-left: 3px solid transparent; }
      .g.red { border-left-color: var(--mt-red); } .g.yellow { border-left-color: var(--mt-yellow); }
      .name, .actual, .valve { border: 0; background: none; padding: 0; min-height: 40px; }
      .name { text-align: left; min-width: 0; display: flex; flex-direction: column; justify-content: center; line-height: 1.2; }
      .name .n { font-size: 15px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
      .name .n::after { content: " ›"; color: var(--mt-grey); }
      .name .st { font-size: 12px; color: var(--mt-grey); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
      .name .st.red { color: var(--mt-red); } .name .st.yellow { color: var(--mt-yellow); } .name .st.orange { color: var(--mt-orange); }
      .actual, .valve { text-align: right; font-size: 15px; }
      .valve { color: var(--mt-grey); }
      .set { display: grid; grid-template-columns: 40px 1fr 40px; align-items: center; }
      .set button { height: 40px; font-size: 20px; line-height: 1; padding: 0; }
      .set span { text-align: center; font-size: 17px; font-weight: 500; }
      .set span.pending { color: var(--mt-yellow); } .set span.red { color: var(--mt-red); } .set span.quiet { color: var(--mt-grey); }
      .r2 { display: flex; gap: 6px; margin-top: 4px; align-items: center; }
      .r2 button { height: 34px; padding: 0 9px; font-size: 14px; white-space: nowrap; color: var(--mt-grey); }
      .r2 .mode { display: flex; }
      .r2 .mode button:first-child { border-radius: 4px 0 0 4px; } .r2 .mode button:last-child { border-radius: 0 4px 4px 0; border-left: 0; }
      .r2 .auto.on { background: var(--mt-blue); border-color: var(--mt-blue); color: var(--text-primary-color, #fff); }
      .r2 .manual.on { background: var(--mt-yellow); border-color: var(--mt-yellow); color: #212121; }
      .r2 .pending { color: var(--mt-yellow); box-shadow: inset 0 0 0 1px var(--mt-yellow); }
      .r2 .orange { color: var(--mt-orange); border-color: var(--mt-orange); }
      .r2 ha-icon { --mdc-icon-size: 16px; display: inline-flex; vertical-align: -3px; }
      .r2 .batt { margin-left: auto; padding: 0 4px; border: 0; background: none; color: var(--mt-yellow); }
      @container (max-width: 400px) {
        .r1 { grid-template-columns: minmax(0, 1fr) 38px 38px 118px; column-gap: 5px; } .set { grid-template-columns: 38px 1fr 38px; }
        .r2 { gap: 5px; } .r2 button { padding: 0 8px; } .r2 .boost.orange .long { display: none; }
      }
      @container (max-width: 345px) { .name .n { font-size: 14px; } .r2 button { padding: 0 6px; font-size: 13px; } }
      .message { color: var(--mt-red); font-size: 14px; } .message:not(:empty) { padding: 6px 0; }
      </style><ha-card><div class="values"></div><div class="table"></div><div class="message" role="alert"></div></ha-card>`;
    const q = (s) => this.shadowRoot.querySelector(s);
    this._message = q(".message");
    this._values = c.values.map((w) => {
      const b = this._button("value", "", () => mtAction(this, w.navigation_path ? this._nav(w) : { entity: w.entity, tap_action: { action: "more-info" } }));
      b.innerHTML = "<span></span> <b></b> <span></span>";
      const [name, num, unit] = b.children;
      name.textContent = w.name;
      unit.textContent = w.unit || "";
      num.style.fontWeight = 500;
      q(".values").appendChild(b);
      return { w, num };
    });
    q(".values").hidden = !c.values.length;
    this._rows = [];
    const t = q(".table");
    if (c.devices.length) {
      const head = document.createElement("div");
      head.className = "r1 head";
      head.innerHTML = '<b></b><span class="re">Actual</span><span class="re">Valve</span><span class="mi">Set</span>';
      head.firstChild.textContent = c.title;
      t.appendChild(head);
    }
    for (const g of c.devices) t.appendChild(this._buildRow(g));
    this._ids = [c.boost_end, c.boost_once, ...c.values.map((w) => w.entity)];
    for (const g of c.devices) this._ids.push(g.entity, g.battery, g.link, g.vacation, ...(g.extras || []).flatMap((x) => [x.entity, x.state_entity]));
    this._ids = [...new Set(this._ids.filter(Boolean))];
  }

  _nav(target) {
    return { tap_action: { action: "navigate", navigation_path: target.navigation_path } };
  }

  _button(cls, text, onClick, hint) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = cls;
    b.textContent = text;
    if (hint) b.setAttribute("aria-label", hint);
    b.addEventListener("click", onClick);
    return b;
  }

  _buildRow(g) {
    const el = (tag, cls) => Object.assign(document.createElement(tag), { className: cls });
    const z = { g, el: el("div", "g") };
    const r1 = el("div", "r1");
    z.name = this._button("name", "", () => mtAction(this, this._nav(g.device)), `${g.name}: device, vacation, off`);
    const n = el("span", "n");
    n.textContent = g.name;
    z.status = el("span", "st");
    z.name.append(n, z.status);
    const toValve = () => mtAction(this, this._nav(g.valve));
    z.actual = this._button("actual", "", toValve);
    z.valve = this._button("valve", "", toValve);
    const set = el("div", "set");
    z.minus = this._button("", "−", () => this._adjust(g, -1), `${g.name} colder`);
    z.set = el("span", "");
    z.plus = this._button("", "+", () => this._adjust(g, 1), `${g.name} warmer`);
    set.append(z.minus, z.set, z.plus);
    r1.append(z.name, z.actual, z.valve, set);
    const r2 = el("div", "r2");
    const mode = el("div", "mode");
    z.auto = this._button("auto", "Auto", () => this._setMode(g, "auto"));
    z.manual = this._button("manual", "Manual", () => this._setMode(g, "manual"));
    mode.append(z.auto, z.manual);
    z.boost = this._button("boost", "", () => this._boostTap(g));
    r2.append(mode, z.boost, this._button("prog", "Prog", () => mtAction(this, this._nav(g.prog)), `${g.name} week programme`));
    z.extras = (g.extras || []).map((x) => {
      const b = this._button("extra", "", () => mtAction(this, this._nav(x)));
      const icon = x.icon_on ? document.createElement("ha-icon") : null;
      const text = document.createElement("span");
      if (icon) b.append(icon, " ");
      b.append(text);
      r2.append(b);
      return { x, b, icon, text };
    });
    z.batt = this._button("batt", "", () => mtAction(this, { entity: g.battery, tap_action: { action: "more-info" } }), `${g.name}: battery low`);
    const bi = document.createElement("ha-icon");
    bi.setAttribute("icon", "mdi:battery-alert-variant-outline");
    z.batt.append(bi);
    r2.append(z.batt);
    z.el.append(r1, r2);
    this._rows.push(z);
    return z.el;
  }

  // ── Display ──
  _render() {
    const s = this._hass.states;
    for (const { w, num } of this._values) {
      const e = s[w.entity];
      const v = mtGone(e) ? null : Number(e.state);
      num.textContent = mtNumber(v, w.decimals || 0);
      num.style.color = v !== null && w.red_from && v >= w.red_from ? "var(--mt-red)" : v !== null && w.yellow_from && v >= w.yellow_from ? "var(--mt-yellow)" : "";
    }
    for (const z of this._rows) this._renderRow(z, s);
  }

  _renderRow(z, s) {
    const g = z.g;
    const now = Date.now();
    const { kind, a, until } = mtState(this._hass, g);
    const p = this._set.get(g.entity);
    // During a boost the setpoint also ends the boost: wait for that, too
    if (p && !p.timer && ((a.temperature === p.value && kind !== "boost") || now > p.until)) this._set.delete(g.entity);
    const m = this._mode.get(g.entity);
    // Confirmed: mode reached AND max2mqtt no longer waits (auto while in auto = back to the programme does not change the mode)
    if (m && ((kind === m.kind && (now > m.since + 4000) && (a.command_status || {}).state !== "pending") || now > m.until)) this._mode.delete(g.entity);
    const choice = this._set.get(g.entity);
    const waiting = this._mode.get(g.entity);
    const locked = ["gone", "off", "vacation"].includes(kind);

    z.actual.textContent = mtNumber(a.current_temperature);
    z.valve.textContent = a.valve_position === undefined || a.valve_position === null ? "–" : `(${Math.round(a.valve_position)})`;
    z.set.textContent = kind === "gone" ? "–" : kind === "off" ? "Off" : mtNumber(choice ? choice.value : a.temperature);
    z.set.className = kind === "off" ? "red" : choice ? "pending" : kind === "vacation" ? "quiet" : "";
    z.minus.disabled = z.plus.disabled = locked;

    z.auto.className = `auto${kind === "auto" ? " on" : ""}${waiting && waiting.kind === "auto" ? " pending" : ""}`;
    z.manual.className = `manual${kind === "manual" ? " on" : ""}${waiting && waiting.kind === "manual" ? " pending" : ""}`;
    z.auto.disabled = kind === "gone";
    z.manual.disabled = locked; // coming from "off", manual mode would stay at 4.5 °C
    z.auto.setAttribute("aria-pressed", kind === "auto");
    z.manual.setAttribute("aria-pressed", kind === "manual");

    z.boost.disabled = locked;
    const once = mtBoostOnce(this._hass, this._config.boost_once, g.entity);
    const onceSending = once && (once.phase === "new" || (once.phase === "running" && once.stop));
    z.boost.className = `boost${kind === "boost" ? " orange" : ""}${onceSending || (waiting && waiting.kind === "boost") ? " pending" : ""}`;
    const left = kind === "boost" ? this._boostLeft(s, g.entity, now) : "";
    const html = left ? `<span class="long">Boost </span>${left}` : "Boost";
    if (z.boost.innerHTML !== html) z.boost.innerHTML = html;

    for (const { x, b, icon, text } of z.extras) {
      const st = s[x.state_entity || x.entity];
      const active = !mtGone(st) && st.state !== (x.off || "off");
      b.classList.toggle("orange", active);
      if (icon) icon.setAttribute("icon", (s[x.entity] || {}).state === "on" ? x.icon_on : x.icon_off);
      const t = active && x.show_state ? st.state.charAt(0).toUpperCase() + st.state.slice(1) : x.name;
      if (text.textContent !== t) text.textContent = t;
    }
    const battLow = (s[g.battery] || {}).state === "on";
    z.batt.hidden = !battLow;

    // One status line below the name, the most important wins
    const error = choice || waiting ? "" : mtError(a, this._config.error_min);
    const linkError = (s[g.link] || {}).state === "on";
    let status = ["", ""];
    if (kind === "gone") status = ["unavailable", "red"];
    else if (error) status = [error, "red"];
    else if (linkError) status = ["radio error", "red"];
    else if (choice || waiting || onceSending) status = [choice && choice.timer ? "chosen" : "sending …", "yellow"];
    else if (kind === "off") status = ["switched off", "red"];
    else if (kind === "vacation") status = [`Vacation until ${mtUntil(until, true)}`, ""];
    z.status.textContent = status[0];
    z.status.hidden = !status[0];
    z.status.className = `st ${status[1]}`;
    z.el.className = `g ${status[1] === "red" ? "red" : kind === "manual" ? "yellow" : ""}`;
  }

  _boostLeft(s, entity, now) {
    const once = mtBoostOnce(this._hass, this._config.boost_once, entity);
    if (once && once.phase === "running") {
      const m = Math.ceil((once.end * 1000 - now) / 60000);
      return m > 0 ? (m >= 60 ? `${Math.floor(m / 60)}:${String(m % 60).padStart(2, "0")} h` : `${m} min`) : "ending";
    }
    const e = ((s[this._config.boost_end] || {}).attributes || {}).end || {};
    if (!e[entity]) return "";
    const min = Math.ceil((new Date(e[entity]).getTime() - now) / 60000);
    return min > 0 ? `${min} min` : "ending";
  }

  _notify(text) {
    this._message.textContent = text;
    clearTimeout(this._notifyTimer);
    if (text) this._notifyTimer = setTimeout(() => (this._message.textContent = ""), 20000);
  }

  // ── Actions ──
  // −/+: next allowed value; blocked ranges are skipped
  _nextValue(g, from, direction) {
    const c = this._config;
    let w = Math.round((from + direction * c.step) / c.step) * c.step;
    while ((g.blocked || []).some(([a, b]) => w >= a && w <= b)) w += direction * c.step;
    return w < c.temp_min || w > c.temp_max ? null : w;
  }

  _adjust(g, direction) {
    const { kind, a } = mtState(this._hass, g);
    if (["gone", "off", "vacation"].includes(kind)) return;
    const p = this._set.get(g.entity);
    const from = p ? p.value : Number(a.temperature);
    if (!Number.isFinite(from)) return;
    const value = this._nextValue(g, from, direction);
    if (value === null) return;
    if (p) clearTimeout(p.timer);
    const next = { value, timer: setTimeout(() => this._sendSet(g), this._config.send_after_s * 1000) };
    this._set.set(g.entity, next);
    this._render();
  }

  async _sendSet(g) {
    const p = this._set.get(g.entity);
    if (!p || !p.timer) return;
    clearTimeout(p.timer);
    p.timer = null;
    const { kind, a } = mtState(this._hass, g);
    // Tapped back to the old value: send nothing. Except during a boost (the setpoint ends it) or while another setpoint command is pending.
    if ((a.temperature === p.value && kind !== "boost" && (a.command_status || {}).state !== "pending") || ["gone", "off", "vacation"].includes(kind)) {
      this._set.delete(g.entity);
      return this._render();
    }
    p.until = Date.now() + this._config.wait_min * 60000;
    this._render();
    try {
      await this._hass.callService("climate", "set_temperature", { entity_id: g.entity, temperature: p.value });
    } catch (err) {
      if (this._set.get(g.entity) === p) this._set.delete(g.entity);
      this._notify(`${g.name}: setpoint not sent (${(err && err.message) || err}).`);
      this._render();
    }
  }

  _sendAll() {
    for (const g of this._config ? this._config.devices : []) if ((this._set.get(g.entity) || {}).timer) this._sendSet(g);
  }

  // One tap = normal boost (after double_ms), two taps = popup "boost"
  _boostTap(g) {
    if (!g.boost) return this._setMode(g, "boost");
    this._taps = this._taps || new Map();
    const t = this._taps.get(g.entity);
    const once = mtBoostOnce(this._hass, this._config.boost_once, g.entity);
    if (t || (once && once.phase !== "restore")) {
      clearTimeout(t);
      this._taps.delete(g.entity);
      return mtAction(this, this._nav(g.boost));
    }
    this._taps.set(g.entity, setTimeout(() => {
      this._taps.delete(g.entity);
      this._setMode(g, "boost");
    }, this._config.double_ms));
  }

  async _setMode(g, kind) {
    const { kind: actual } = mtState(this._hass, g);
    const m = this._mode.get(g.entity);
    if (actual === "gone" || (m && m.kind === kind) || (actual === kind && kind === "manual")) return; // against double taps (duty cycle)
    const p = this._set.get(g.entity);
    if (p && kind !== "manual") {
      clearTimeout(p.timer); // auto and boost: the setpoint just chosen is void
      this._set.delete(g.entity);
    }
    const next = { kind, since: Date.now(), until: Date.now() + this._config.wait_min * 60000 };
    this._mode.set(g.entity, next);
    this._render();
    setTimeout(() => this._hass && this._render(), 4500);
    try {
      if (kind === "boost") await this._hass.callService("climate", "set_preset_mode", { entity_id: g.entity, preset_mode: "boost" });
      else await this._hass.callService("climate", "set_hvac_mode", { entity_id: g.entity, hvac_mode: kind === "auto" ? "auto" : "heat" });
    } catch (err) {
      if (this._mode.get(g.entity) === next) this._mode.delete(g.entity);
      this._notify(`${g.name}: ${kind} not sent (${(err && err.message) || err}).`);
      this._render();
    }
  }
}

class MaxThermostatDeviceCard extends HTMLElement {
  setConfig(config) {
    if (!config.entity) throw new Error("entity missing");
    this._config = { vacation_script: "script.max_vacation_set", error_min: 60, name: "", ...config };
    this._build();
    if (this._hass) this._render();
  }

  set hass(hass) {
    const old = this._hass;
    this._hass = hass;
    if (!this._e) return;
    if (!old || [this._config.entity, this._config.vacation].some((id) => old.states[id] !== hass.states[id])) this._render();
  }

  getCardSize() {
    return 5;
  }

  getGridOptions() {
    return { columns: "full" };
  }

  _build() {
    if (!this.shadowRoot) this.attachShadow({ mode: "open" });
    this.shadowRoot.innerHTML = `<style>${MT_STYLE}
      ha-card { padding: 12px 14px; font-size: 15px; font-variant-numeric: tabular-nums; }
      .state { font-size: 17px; font-weight: 500; } .state.red { color: var(--mt-red); } .state.yellow { color: var(--mt-yellow); } .state.orange { color: var(--mt-orange); }
      h3 { margin: 16px 0 6px; font-size: 13px; font-weight: 500; color: var(--mt-grey); }
      .field { display: flex; align-items: center; justify-content: space-between; gap: 10px; min-height: 46px; }
      input { font: inherit; font-size: 16px; height: 40px; box-sizing: border-box; padding: 0 8px; border-radius: 4px; border: 1px solid var(--mt-line);
              background: var(--ha-color-form-background, var(--secondary-background-color, #eee)); color: var(--primary-text-color, #000); min-width: 0; }
      input[type=datetime-local] { width: 215px; color-scheme: ${this._config.dark ? "dark" : "light"}; } input.t { width: 84px; text-align: right; }
      .buttons { display: flex; flex-wrap: wrap; gap: 8px; margin-top: 8px; }
      .buttons button { min-height: 42px; padding: 0 16px; }
      button.primary { background: var(--mt-blue); border-color: var(--mt-blue); color: var(--text-primary-color, #fff); }
      button.danger { color: var(--mt-red); border-color: var(--mt-red); background: transparent; }
      .question { margin-top: 8px; line-height: 1.35; }
      .message { font-size: 14px; } .message:not(:empty) { margin-top: 8px; } .message.red { color: var(--mt-red); }
      </style><ha-card>
        <div class="state"></div>
        <h3>Vacation</h3>
        <div class="inputs">
          <label class="field"><span>Until</span><input id="until" type="datetime-local" step="1800"></label>
          <label class="field"><span>Temperature °C</span><input id="temp" class="t" type="text" inputmode="decimal" enterkeyhint="done" autocomplete="off" maxlength="5"></label>
        </div>
        <div class="buttons"><button type="button" class="primary" id="start">Start vacation</button><button type="button" id="end">End vacation</button></div>
        <h3>Radiator</h3>
        <div class="buttons"><button type="button" class="danger" id="off">Switch off</button><button type="button" class="primary" id="on">Switch on (auto)</button></div>
        <div class="question" hidden><span></span>
          <div class="buttons"><button type="button" class="danger" id="yes">Yes, switch off</button><button type="button" id="no">Cancel</button></div></div>
        <div class="message" role="status"></div>
      </ha-card>`;
    const q = (s) => this.shadowRoot.querySelector(s);
    this._e = { state: q(".state"), inputs: q(".inputs"), until: q("#until"), temp: q("#temp"), start: q("#start"), end: q("#end"), off: q("#off"), on: q("#on"), question: q(".question"), message: q(".message") };
    const e = this._e;
    e.question.firstElementChild.textContent = `Really switch off ${this._config.name}? The week programme will no longer run.`;
    e.start.addEventListener("click", () => this._vacation());
    e.end.addEventListener("click", () => this._mode("auto", "Sent: end vacation."));
    e.on.addEventListener("click", () => this._mode("auto", "Sent: switch on."));
    e.off.addEventListener("click", () => this._ask(true));
    q("#no").addEventListener("click", () => this._ask(false));
    q("#yes").addEventListener("click", () => {
      this._ask(false);
      this._mode("off", "Sent: switch off.");
    });
    e.temp.addEventListener("keydown", (ev) => ev.key === "Enter" && e.temp.blur());
  }

  _ask(show) {
    this._asking = show;
    this._render();
  }

  _render() {
    const e = this._e;
    const { kind, a, until } = mtState(this._hass, this._config);
    const set = `${mtNumber(a.temperature)} °C`;
    const text = {
      gone: "Unavailable", off: "Switched off", vacation: `Vacation: ${set} until ${mtUntil(until)}`,
      boost: "Boost running", auto: `Auto, setpoint ${set}`, manual: `Manual, setpoint ${set}`,
    }[kind];
    const error = mtError(a, this._config.error_min);
    const pending = (a.command_status || {}).state === "pending";
    e.state.textContent = text + (pending ? " · sending …" : error ? ` · last command: ${error}` : "");
    e.state.className = `state ${kind === "gone" || kind === "off" || (error && !pending) ? "red" : kind === "manual" || pending ? "yellow" : kind === "boost" ? "orange" : ""}`;
    e.inputs.hidden = e.start.hidden = kind === "vacation";
    e.end.hidden = kind !== "vacation";
    e.start.disabled = kind === "gone" || !!this._busy;
    if (kind === "off" || kind === "gone") this._asking = false;
    e.off.hidden = kind === "off" || !!this._asking;
    e.off.disabled = kind === "gone";
    e.on.hidden = kind !== "off";
    e.question.hidden = !this._asking;
    // Set defaults once (never overwrite input): in 24 h on the half hour, eco temperature of the thermostat
    if (!e.until.value) {
      const d = new Date(Math.ceil((Date.now() + 86400000) / 1800000) * 1800000);
      e.until.value = new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
    }
    if (!e.temp.value && a.eco_temp && this.shadowRoot.activeElement !== e.temp) e.temp.value = String(a.eco_temp);
  }

  _notify(text, red) {
    this._e.message.textContent = text;
    this._e.message.className = `message${red ? " red" : ""}`;
    clearTimeout(this._notifyTimer);
    this._notifyTimer = setTimeout(() => (this._e.message.textContent = ""), 30000);
  }

  async _mode(hvac, text) {
    try {
      await this._hass.callService("climate", "set_hvac_mode", { entity_id: this._config.entity, hvac_mode: hvac });
      this._notify(text);
    } catch (err) {
      this._notify(`Not sent: ${(err && err.message) || err}`, true);
    }
  }

  async _vacation() {
    const t = Number(this._e.temp.value.trim().replace(",", "."));
    if (!this._e.temp.value.trim() || !Number.isFinite(t)) return this._notify("Temperature missing.", true);
    if (!this._e.until.value) return this._notify("End missing.", true);
    this._busy = true;
    this._render();
    try {
      const r = await this._hass.callService("script", this._config.vacation_script.slice(7), { thermostat: this._config.entity, until: this._e.until.value, temperature: t }, undefined, false, true);
      const a = (r && r.response) || {};
      this._notify(a.message || "No answer from the script.", a.ok !== true);
    } catch (err) {
      this._notify(`Not sent: ${(err && err.message) || err}`, true);
    } finally {
      this._busy = false;
      this._render();
    }
  }
}

class MaxThermostatBoostCard extends HTMLElement {
  setConfig(config) {
    if (!config.entity) throw new Error("entity missing");
    this._config = { name: "", boost_once: "sensor.max_boost_once", duration_max: 240, duration_step: 5, valve_min: 5, valve_step: 5,
      durations: [15, 30, 60, 120, 240], valves: [25, 50, 75, 100], start_script: "script.max_boost_start", end_script: "script.max_boost_stop", error_min: 60, ...config };
    this._choice = {}; // chosen by the user: duration, valve; empty = normal values of the thermostat
    this._build();
    if (this._hass) this._render();
  }

  set hass(hass) {
    const old = this._hass;
    this._hass = hass;
    if (!this._e) return;
    if (!old || [this._config.entity, this._config.boost_once].some((id) => old.states[id] !== hass.states[id])) this._render();
  }

  connectedCallback() {
    this._choice = {}; // popup opened again: start from the normal values
    if (this._hass && this._e) this._render();
    this._tick = setInterval(() => this._hass && this._render(), 15000);
  }

  disconnectedCallback() {
    clearInterval(this._tick);
  }

  getCardSize() {
    return 6;
  }

  getGridOptions() {
    return { columns: "full" };
  }

  _build() {
    if (!this.shadowRoot) this.attachShadow({ mode: "open" });
    const c = this._config;
    const part = (id, title, min, max, step) => `<div class="head"><label for="${id}">${title}</label><b id="${id}w"></b></div>
        <input id="${id}" type="range" min="${min}" max="${max}" step="${step}"><div class="choice" id="${id}k"></div>`;
    this.shadowRoot.innerHTML = `<style>${MT_STYLE}
      ha-card { padding: 12px 14px 14px; font-size: 15px; font-variant-numeric: tabular-nums; }
      .state { font-size: 17px; font-weight: 500; } .state.red { color: var(--mt-red); } .state.yellow { color: var(--mt-yellow); } .state.orange { color: var(--mt-orange); }
      .head { display: flex; justify-content: space-between; align-items: baseline; margin-top: 18px; }
      .head label { color: var(--mt-grey); } .head b { font-size: 22px; font-weight: 500; }
      input[type=range] { width: 100%; height: 40px; margin: 0; accent-color: var(--mt-orange); touch-action: pan-y; }
      .choice, .buttons { display: flex; gap: 6px; }
      .choice button { flex: 1 1 0; min-width: 0; min-height: 40px; padding: 0 2px; font-size: 14px; color: var(--mt-grey); }
      .choice button.on { color: var(--mt-orange); border-color: var(--mt-orange); }
      .buttons { flex-wrap: wrap; margin-top: 20px; } .buttons button { min-height: 44px; padding: 0 16px; }
      button.primary { background: var(--mt-orange); border-color: var(--mt-orange); color: #212121; }
      .hint { margin-top: 8px; font-size: 14px; color: var(--mt-yellow); }
      .message { font-size: 14px; } .message:not(:empty) { margin-top: 8px; } .message.red { color: var(--mt-red); }
      </style><ha-card><div class="state"></div>
        ${part("duration", "Duration", c.duration_step, c.duration_max, c.duration_step)}
        ${part("valve", "Valve opening", c.valve_min, 100, c.valve_step)}
        <div class="hint" hidden></div>
        <div class="buttons"><button type="button" class="primary" id="start"></button><button type="button" id="end">Stop boost</button></div>
        <div class="message" role="status"></div></ha-card>`;
    const q = (s) => this.shadowRoot.querySelector(s);
    this._e = { state: q(".state"), hint: q(".hint"), start: q("#start"), end: q("#end"), message: q(".message"), fields: {} };
    for (const [id, list, text] of [["duration", c.durations, mtDuration], ["valve", c.valves, (v) => `${v} %`]]) {
      const field = q(`#${id}`);
      const choose = (v) => {
        this._choice[id] = Number(v);
        this._render();
      };
      field.addEventListener("input", () => choose(field.value));
      const buttons = list.map((v) => {
        const b = document.createElement("button");
        b.type = "button";
        b.textContent = text(v);
        b.addEventListener("click", () => choose(v));
        q(`#${id}k`).append(b);
        return { v, b };
      });
      this._e.fields[id] = { field, buttons, text, value: q(`#${id}w`) };
    }
    this._e.start.addEventListener("click", () => this._call(c.start_script, this._values()));
    this._e.end.addEventListener("click", () => this._call(c.end_script, {}));
  }

  // Chosen, else values of the running one-time boost, else normal values of the thermostat
  _values() {
    const a = (this._hass.states[this._config.entity] || {}).attributes || {};
    const once = mtBoostOnce(this._hass, this._config.boost_once, this._config.entity);
    const from = !once ? { duration: a.boost_duration, valve: a.boost_value }
      : once.phase === "restore" ? { duration: once.old_duration, valve: once.old_valve } : once;
    const c = this._config;
    return { duration: this._choice.duration || Math.max(Number(from.duration) || 15, c.duration_step), valve: this._choice.valve || Math.max(Number(from.valve) || 80, c.valve_min) };
  }

  _render() {
    const e = this._e;
    const { kind, a } = mtState(this._hass, this._config);
    const once = mtBoostOnce(this._hass, this._config.boost_once, this._config.entity);
    const sending = once && (once.phase === "new" || (once.phase === "running" && once.stop));
    const error = (((this._hass.states[this._config.boost_once] || {}).attributes || {}).error || {})[this._config.entity];
    const state = kind === "gone" ? ["Unavailable", "red"]
      : kind === "off" ? ["Switched off, no boost possible", "red"]
      : kind === "vacation" ? ["On vacation, no boost possible", "yellow"]
      : sending ? [once.phase === "new" ? `Sending boost ${once.valve} % …` : "Stopping boost …", "yellow"]
      : once && once.phase === "running" ? [`Boost running until ${mtUntil(new Date(once.end * 1000).toISOString())} (${once.valve} %)`, "orange"]
      : kind === "boost" ? ["Normal boost running", "orange"]
      : ["No boost", ""];
    const recent = error && !sending && Date.now() - error.time * 1000 < this._config.error_min * 60000;
    e.state.textContent = state[0] + (recent ? ` · ${error.text}` : "");
    e.state.className = `state ${recent ? "red" : state[1]}`;
    const w = this._values();
    for (const [id, f] of Object.entries(e.fields)) {
      if (Number(f.field.value) !== w[id]) f.field.value = w[id];
      f.value.textContent = f.text(w[id]);
      f.field.setAttribute("aria-valuetext", f.text(w[id]));
      for (const { v, b } of f.buttons) b.classList.toggle("on", v === w[id]);
    }
    const capped = Number.isFinite(Number(a.max_valve)) && a.max_valve !== null && Number(a.max_valve) < w.valve;
    e.hint.hidden = !capped;
    e.hint.textContent = capped ? `The valve currently opens ${Math.round(a.max_valve)} % at most (maximum valve setting).` : "";
    const boost = kind === "boost" || (once && once.phase !== "restore");
    e.start.textContent = boost ? "Restart" : "Start boost";
    e.start.disabled = ["gone", "off", "vacation"].includes(kind) || !!this._busy;
    e.end.hidden = !boost;
    e.end.disabled = kind === "gone" || !!this._busy || !!(once && once.stop);
  }

  _notify(text, red) {
    this._e.message.textContent = text;
    this._e.message.className = `message${red ? " red" : ""}`;
    clearTimeout(this._notifyTimer);
    this._notifyTimer = setTimeout(() => (this._e.message.textContent = ""), 30000);
  }

  async _call(script, data) {
    this._busy = true;
    this._render();
    try {
      const r = await this._hass.callService("script", script.slice(7), { thermostat: this._config.entity, ...data }, undefined, false, true);
      const a = (r && r.response) || {};
      this._notify(a.message || "No answer from the script.", a.ok !== true);
    } catch (err) {
      this._notify(`Not sent: ${(err && err.message) || err}`, true);
    } finally {
      this._busy = false;
      this._render();
    }
  }
}

customElements.define("max-thermostats-card", MaxThermostatsCard);
customElements.define("max-thermostat-device-card", MaxThermostatDeviceCard);
customElements.define("max-thermostat-boost-card", MaxThermostatBoostCard);
window.customCards = window.customCards || [];
window.customCards.push({ type: "max-thermostats-card", name: "MAX! Thermostats", description: "Compact MAX! thermostats: actual, valve, setpoint, auto/manual, boost" });
