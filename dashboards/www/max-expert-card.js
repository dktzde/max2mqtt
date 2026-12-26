/*
 * max-expert-card.js – Lovelace card "custom:max-expert-card" (popup "Expert"): device settings of all MAX! thermostats
 *
 * Changes are not sent one by one. Change a field → Home Assistant remembers it (yellow, old value next to it) → "Write" sends
 * everything together, otherwise Home Assistant sends it after a waiting time. "Discard" forgets the waiting changes.
 * Storage, waiting time, checks and sending: packages/max_expert.yaml (the card itself stores nothing).
 *
 * OPTIONS
 *   devices   – required: [{name: "Kitchen", rf: "0A1B2C"}, …] in display order
 *   lists     – required: per setting {title, field, entity, options?, unit?, second?}
 *                 field   = name in max2mqtt (e.g. boost_duration)
 *                 entity  = domain + suffix (e.g. number.boost_duration → number.max_<rf>_boost_duration)
 *                 options = [[value, text], …] → select instead of a number field
 *                 unit    = text behind the field (else the unit of the entity)
 *                 second  = second field in the same row: {title, field, entity, options?, unit?} (e.g. day + hour)
 *   sensor    – stored changes (default sensor.max_expert_pending)
 *   change / write / discard – scripts (default script.max_expert_…)
 *   duty_cycle – duty cycle sensor, shown in the header (empty = hidden)
 *   duty_limit – input_number with the duty cycle limit: select "limit … %" next to it (empty = hidden); above it the changes wait
 *   columns_from_px – two lists side by side from this card width on (default 640)
 *   header_top_px   – distance at which the header sticks while scrolling (default 42 = below the Bubble Card popup header)
 *   result_min      – how long "Confirmed …" is shown after sending, minutes (default 15)
 */
class MaxExpertCard extends HTMLElement {
  setConfig(config) {
    if (!Array.isArray(config.devices) || !config.devices.length) throw new Error("devices missing");
    if (!Array.isArray(config.lists) || !config.lists.length) throw new Error("lists missing");
    this._config = {
      sensor: "sensor.max_expert_pending",
      change: "script.max_expert_change",
      write: "script.max_expert_write",
      discard: "script.max_expert_discard",
      duty_cycle: "",
      duty_limit: "",
      columns_from_px: 640,
      header_top_px: 42,
      result_min: 15,
      ...config,
    };
    this._local = new Map(); // "rf|field" → {value, until}: just entered, not yet visible in the sensor
    this._open = new Set(); // running calls of "change"; "Write" waits for them
    this._build();
    if (this._hass) this._render();
  }

  set hass(hass) {
    const old = this._hass;
    this._hass = hass;
    if (!this._inputs) return;
    // Only work when one of our own entities changed (hass is set on every state change)
    if (!old || this._ids.some((id) => old.states[id] !== hass.states[id])) this._render();
  }

  connectedCallback() {
    // Refresh time dependent texts ("Confirmed …" disappears) without state changes
    this._tick = setInterval(() => this._hass && this._render(), 30000);
  }

  disconnectedCallback() {
    clearInterval(this._tick);
  }

  getCardSize() {
    return 6 * this._config.lists.length;
  }

  getGridOptions() {
    return { columns: "full" };
  }

  // ── Build (once; afterwards only values change, a focused field is never replaced) ──
  _build() {
    if (!this.shadowRoot) this.attachShadow({ mode: "open" });
    const c = this._config;
    this.shadowRoot.innerHTML = `
      <style>
        :host { display: block; container-type: inline-size; }
        .header {
          position: sticky; top: ${Number(c.header_top_px) || 0}px; z-index: 2; margin-bottom: 12px; padding: 10px 12px;
          background: var(--card-background-color, #fff); color: var(--primary-text-color, #000);
          border: 1px solid var(--divider-color, #ccc); border-radius: var(--ha-card-border-radius, 12px);
        }
        .buttons { display: flex; flex-wrap: wrap; gap: 8px; align-items: center; }
        button {
          font: inherit; font-size: 15px; min-height: 40px; padding: 0 14px; border-radius: 6px; cursor: pointer;
          border: 1px solid var(--divider-color, #ccc); background: transparent; color: var(--primary-text-color, #000);
        }
        button.primary:not(:disabled) { background: var(--primary-color, #03a9f4); border-color: transparent; color: var(--text-primary-color, #fff); }
        button:disabled { opacity: 0.45; cursor: default; }
        button:focus-visible, input:focus-visible, select:focus-visible { outline: 2px solid var(--primary-color, #03a9f4); outline-offset: 1px; }
        .duty_cycle { margin-left: auto; display: flex; align-items: center; gap: 6px; font-size: 13px; color: var(--secondary-text-color, #666); white-space: nowrap; font-variant-numeric: tabular-nums; }
        .status { margin-top: 8px; font-size: 14px; line-height: 1.35; color: var(--secondary-text-color, #666); }
        .status.ok { color: var(--success-color, #43a047); }
        .status.error, .message { color: var(--error-color, #db4437); }
        .message { font-size: 14px; }
        .message:not(:empty) { margin-top: 6px; }
        .lists { display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; }
        @container (min-width: ${Number(c.columns_from_px) || 640}px) { .lists { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
        ha-card { padding: 12px 14px; }
        h3 { margin: 0 0 6px; font-size: 16px; font-weight: 500; color: var(--primary-text-color, #000); }
        .row { display: flex; align-items: center; gap: 8px; min-height: 40px; }
        .name { flex: 1; min-width: 0; font-size: 14px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
        .old { font-size: 13px; color: var(--secondary-text-color, #666); white-space: nowrap; font-variant-numeric: tabular-nums; }
        input, select {
          box-sizing: border-box; width: 84px; height: 34px; font: inherit; font-size: 16px; text-align: right; padding: 0 8px;
          border-radius: 6px; border: 1px solid var(--divider-color, #ccc); font-variant-numeric: tabular-nums;
          background: var(--ha-color-form-background, var(--secondary-background-color, #eee)); color: var(--primary-text-color, #000);
        }
        select { text-align: left; }
        .duty_cycle select { width: auto; height: 30px; font-size: 14px; }
        .double .name { display: flex; flex-direction: column; }
        .double .old { font-size: 12px; }
        .part { display: flex; align-items: center; gap: 6px; }
        .double select { width: 78px; }
        .double input { width: 50px; }
        .unit { width: 26px; font-size: 13px; color: var(--secondary-text-color, #666); }
        .pending input, .pending select { background: #ffd54f; border-color: #ffb300; color: #212121; }
        .error input, .error select { border: 2px solid var(--error-color, #db4437); }
      </style>
      <div class="header">
        <div class="buttons">
          <button type="button" class="primary" id="write">Write</button>
          <button type="button" id="discard">Discard</button>
          <label class="duty_cycle"><span id="duty_cycle"></span><select id="limit" hidden></select></label>
        </div>
        <div class="status" role="status"></div>
        <div class="message" role="alert"></div>
      </div>
      <div class="lists"></div>`;
    const q = (s) => this.shadowRoot.querySelector(s);
    this._k = { write: q("#write"), discard: q("#discard"), duty_cycle: q("#duty_cycle"), limit: q("#limit"), status: q(".status"), message: q(".message") };
    this._k.write.addEventListener("click", () => this._write());
    this._k.discard.addEventListener("click", () => this._discard());
    this._k.limit.addEventListener("change", () => this._setLimit());

    this._inputs = [];
    this._rows = [];
    const lists = q(".lists");
    for (const l of c.lists) {
      const card = document.createElement("ha-card");
      const title = document.createElement("h3");
      title.textContent = l.title;
      card.appendChild(title);
      for (const g of c.devices) {
        const rf = String(g.rf).toUpperCase();
        const row = document.createElement(l.second ? "div" : "label"); // label only with one field (else ambiguous)
        row.className = l.second ? "row double" : "row";
        const name = document.createElement("span");
        name.className = "name";
        name.textContent = g.name;
        const old = document.createElement("span");
        old.className = "old";
        if (l.second) name.appendChild(old); // two fields: old value below the name, else too wide on a phone
        row.append(name, ...(l.second ? [] : [old]));
        card.appendChild(row);
        const fields = [l, ...(l.second ? [l.second] : [])].map((t) => this._buildField(t, g, rf));
        row.append(...fields.map((f) => f.row));
        this._inputs.push(...fields);
        this._rows.push({ old, fields });
      }
      lists.appendChild(card);
    }
    this._ids = [c.sensor, c.write, ...[c.duty_cycle, c.duty_limit].filter(Boolean), ...this._inputs.map((f) => f.id)];
  }

  // One input with unit (l = entry of lists or its second)
  _buildField(l, g, rf) {
    const [domain, suffix] = l.entity.split(".");
    const f = { rf, field: l.field, options: l.options, fixed: l.unit, id: `${domain}.max_${rf.toLowerCase()}_${suffix}`, key: `${rf}|${l.field}`, name: g.name, title: l.title };
    f.row = document.createElement("span");
    f.row.className = "part";
    f.input = document.createElement(l.options ? "select" : "input");
    if (l.options) {
      for (const [value, text] of l.options) f.input.add(new Option(text, String(value)));
    } else {
      // Text field with number keyboard: comma and dot work, no change by scrolling (possible with type=number)
      f.input.type = "text";
      f.input.inputMode = "decimal";
      f.input.enterKeyHint = "done";
      f.input.autocomplete = "off";
      f.input.maxLength = 6;
      f.input.addEventListener("focus", () => f.input.select());
      f.input.addEventListener("keydown", (e) => {
        if (e.key === "Enter" && !e.isComposing) f.input.blur(); // triggers "change"
        if (e.key === "Escape") {
          f.input.value = this._text(f, f.shown);
          f.input.blur();
          e.stopPropagation(); // else the popup closes
        }
      });
      f.input.addEventListener("blur", () => this._render());
    }
    f.input.addEventListener("change", () => this._changed(f));
    f.unit = document.createElement("span");
    f.unit.className = "unit";
    f.input.setAttribute("aria-label", `${l.title} ${g.name}`);
    f.row.append(f.input, ...(l.unit === "" ? [] : [f.unit]));
    return f;
  }

  // ── Values ──
  _store() {
    const a = (this._hass.states[this._config.sensor] || {}).attributes || {};
    return { pending: a.pending || {}, result: a.result || {}, due: a.due || "" };
  }

  _number(text) {
    const t = String(text).trim().replace(",", ".");
    return t !== "" && Number.isFinite(Number(t)) ? Number(t) : null;
  }

  // Device value: text (select) or number; null = unknown
  _actual(f) {
    const s = this._hass.states[f.id];
    if (!s || s.state === "unknown" || s.state === "unavailable") return null;
    const z = this._number(s.state);
    return z === null ? s.state : z;
  }

  _text(f, value) {
    if (value === null || value === undefined) return "";
    if (f.options) return (f.options.find(([w]) => String(w) === String(value)) || [0, String(value)])[1];
    return String(value);
  }

  _running() {
    return (this._hass.states[this._config.write] || {}).state === "on";
  }

  // ── Display ──
  _render() {
    const m = this._store();
    const now = Date.now();
    for (const f of this._inputs) {
      const actual = this._actual(f);
      const stored = (m.pending[f.rf] || {})[f.field];
      const local = this._local.get(f.key);
      if (local && (local.value === (stored === undefined ? actual : stored) || now > local.until)) this._local.delete(f.key);
      const l = this._local.get(f.key);
      const pending = l ? l.value !== actual : stored !== undefined;
      const value = l ? l.value : stored !== undefined ? stored : actual;
      f.shown = value;
      f.row.classList.toggle("pending", pending);
      f.row.classList.toggle("error", pending && (m.result[f.rf] || {}).ok === false);
      f.differs = pending && actual !== null && actual !== value;
      f.actual = actual;
      f.input.disabled = actual === null;
      f.input.title = actual === null ? "Device value unknown" : "";
      const unit = f.fixed !== undefined ? f.fixed : ((this._hass.states[f.id] || {}).attributes || {}).unit_of_measurement || "";
      if (f.unit.textContent !== unit) f.unit.textContent = unit;
      if (this.shadowRoot.activeElement === f.input && !f.options) continue; // being typed: do not overwrite
      if (f.options) {
        // Show a device value that is not in the options
        if (value !== null && ![...f.input.options].some((o) => o.value === String(value))) f.input.add(new Option(String(value), String(value)));
        f.input.value = value === null ? "" : String(value);
      } else {
        const t = this._text(f, value);
        if (f.input.value !== t) f.input.value = t;
      }
    }
    for (const z of this._rows) {
      const values = z.fields.map((f) => this._text(f, f.actual) + (z.fields.length > 1 && f.fixed ? ` ${f.fixed}` : ""));
      const text = z.fields.some((f) => f.differs) ? `now ${values.join(" ")}` : "";
      if (z.old.textContent !== text) z.old.textContent = text;
    }
    this._renderHeader(m, now);
  }

  _renderHeader(m, now) {
    const count = Object.values(m.pending).reduce((n, w) => n + Object.keys(w).length, 0);
    const changes = count === 1 ? "1 change" : `${count} changes`;
    const running = this._running();
    const two = (z) => String(z).padStart(2, "0");
    const clock = (t) => `${two(new Date(t).getHours())}:${two(new Date(t).getMinutes())}`;
    const names = (ok) =>
      Object.entries(m.result)
        .filter(([, e]) => e.ok === ok && (!ok || now - new Date(e.time).getTime() < this._config.result_min * 60000))
        .map(([rf, e]) => ({ time: e.time, reason: e.reason, name: (this._config.devices.find((g) => String(g.rf).toUpperCase() === rf) || { name: rf }).name }));
    const bad = names(false);
    const good = names(true);
    const error = bad.map((x) => `${x.name} ${x.reason}`).join(", ");
    const f = this._duty();
    // due, but no room below the limit (or duty cycle unknown): Home Assistant waits and then goes on by itself
    const waitsForDuty = count > 0 && m.due && new Date(m.due).getTime() <= now && f.full;
    let text = "No changes.";
    let cls = "";
    if (running) text = count ? `Sending … ${changes} not confirmed yet.` : "Sending …";
    else if (waitsForDuty) {
      text = `${changes} waiting for the duty cycle (`;
      // 100/60 % become free per minute
      text += f.actual === null ? "unknown)." : `${f.actual} % + ${f.room} % needed, limit ${f.limit} %), going on at about ${clock(now + Math.max(1, (f.actual + f.room - f.limit) * 0.6) * 60000)}.`;
      if (error) text += ` Last: ${error}.`;
    } else if (count && m.due) {
      text = `${changes} waiting, sending at ${clock(m.due)}.`;
      if (error) text += ` Last: ${error}.`;
    } else if (count) {
      text = `${error || "Not sent"}. "Write" again or "Discard".`;
      cls = "error";
    } else if (good.length) {
      text = `Confirmed ${clock(good[good.length - 1].time)}: ${good.map((x) => x.name).join(", ")}.`;
      cls = "ok";
    }
    if (this._k.status.textContent !== text) this._k.status.textContent = text;
    this._k.status.className = `status ${cls}`;
    const any = count > 0 || this._local.size > 0;
    this._k.write.disabled = running || !any;
    this._k.discard.disabled = running || !any;
    this._k.duty_cycle.textContent = !this._config.duty_cycle ? "" : `Duty cycle ${f.actual === null ? "?" : f.actual} %${f.g ? ", limit" : ""}`;
    this._renderLimit(f);
  }

  // Duty cycle, limit and the room one thermostat needs; full = nothing is sent
  _duty() {
    const s = this._hass.states;
    const actual = this._config.duty_cycle && s[this._config.duty_cycle] ? this._number(s[this._config.duty_cycle].state) : null;
    const g = this._config.duty_limit ? s[this._config.duty_limit] : null;
    const limit = g ? this._number(g.state) : null;
    const room = Number(((s[this._config.sensor] || {}).attributes || {}).duty_room) || 9; // the attribute is missing before the first change
    return { actual, g, limit, room, full: limit !== null && (actual === null || actual + room > limit) };
  }

  _renderLimit(f) {
    const e = this._k.limit;
    e.hidden = !f.g;
    if (!f.g) return;
    if (!e.options.length) {
      const a = f.g.attributes;
      for (let w = a.min; w <= a.max; w += a.step) e.add(new Option(`${w} %`, String(w)));
    }
    if (this.shadowRoot.activeElement !== e && f.limit !== null) e.value = String(f.limit);
  }

  async _setLimit() {
    try {
      await this._hass.callService("input_number", "set_value", { entity_id: this._config.duty_limit, value: Number(this._k.limit.value) });
    } catch (err) {
      this._notify(`Limit not changed: ${err && err.message ? err.message : err}`);
    } finally {
      this._k.limit.blur();
      this._render();
    }
  }

  _notify(text) {
    this._k.message.textContent = text;
    clearTimeout(this._notifyTimer);
    if (text) this._notifyTimer = setTimeout(() => (this._k.message.textContent = ""), 20000);
  }

  // ── Actions ──
  async _changed(f) {
    const raw = f.input.value;
    const num = this._number(raw);
    const value = f.options ? (typeof f.options[0][0] === "number" ? Number(raw) : raw) : num;
    if (value === null) {
      this._notify(`${f.title} ${f.name}: "${raw}" is not a number.`);
      f.input.value = this._text(f, f.shown);
      return;
    }
    if (value === f.shown) return;
    this._notify("");
    this._local.set(f.key, { value, until: Date.now() + 15000 });
    this._render();
    const call = this._callScript(this._config.change, { rf: f.rf, field: f.field, value });
    this._open.add(call);
    try {
      const a = await call;
      if (a.ok !== true) throw new Error(a.message);
      // The sensor follows shortly after the answer; from then on Home Assistant is right again
      const l = this._local.get(f.key);
      if (l && l.value === value) l.until = Date.now() + 3000;
      setTimeout(() => this._render(), 3100);
    } catch (err) {
      const l = this._local.get(f.key);
      if (l && l.value === value) this._local.delete(f.key);
      this._notify(`${f.title} ${f.name}: ${err && err.message ? err.message : err}`);
    } finally {
      this._open.delete(call);
      this._render();
    }
  }

  async _callScript(script, data) {
    const r = await this._hass.callService("script", script.slice(7), data, undefined, false, true);
    return (r && r.response) || {};
  }

  async _write() {
    this._k.write.disabled = true; // against double taps until the script state arrives
    this._k.discard.disabled = true;
    try {
      await Promise.allSettled([...this._open]); // let the last input be stored first
      // turn_on returns at once, sending takes some seconds per thermostat
      await this._hass.callService("script", "turn_on", { entity_id: this._config.write });
    } catch (err) {
      this._notify(`Write not started: ${err && err.message ? err.message : err}`);
    }
    setTimeout(() => this._render(), 1500);
  }

  async _discard() {
    try {
      await Promise.allSettled([...this._open]);
      this._local.clear();
      await this._hass.callService("script", this._config.discard.slice(7), {});
      this._notify("");
    } catch (err) {
      this._notify(`Discard not possible: ${err && err.message ? err.message : err}`);
    }
    this._render();
  }
}

customElements.define("max-expert-card", MaxExpertCard);
window.customCards = window.customCards || [];
window.customCards.push({ type: "max-expert-card", name: "MAX! Expert settings", description: "Collect device settings of all MAX! thermostats and write them together" });
