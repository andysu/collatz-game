"use strict";
// CAL observer page: reads the server-sent stream and draws the field,
// the records table and the event feed. It never changes the world.

const MAX_EVENTS_SHOWN = 150;
const MAX_RECORDS_SHOWN = 100;
const fmt = new Intl.NumberFormat("uk-UA");
const $ = (id) => document.getElementById(id);

const canvas = $("field");
const ctx = canvas.getContext("2d");
const statusEl = $("status");
const pauseBtn = $("pause");

let snap = null;          // last applied snapshot
let byCell = new Map();   // "x,y" -> cell array
let paused = false;
let held = null;          // latest message received while paused
let heldEvents = [];      // events received while paused
let heldRecords = null;
let lastEventN = 0;       // highest event number already shown
let selected = null;      // {x, y}
let detailID = 0;         // organism shown in the detail panel
let connection = "connecting";

// --- colours -------------------------------------------------------------

function hue(founder) { return (founder * 137.508) % 360; }

// Energy as a share of the reproduction threshold (linear, capped at 1).
function energyLevel(energy) {
  const max = snap ? Math.max(snap.config.reproduce_threshold, 2) : 2;
  return Math.min(1, Math.max(energy, 0) / max);
}

function cellColor(founder, energy) {
  return `hsl(${hue(founder).toFixed(1)} 70% ${(25 + 45 * energyLevel(energy)).toFixed(1)}%)`;
}

// Ukrainian plural of "тік": 1 тік, 2 тіки, 5 тіків, 21 тік.
function ticks(n) {
  const d = n % 10, h = n % 100;
  const word = d === 1 && h !== 11 ? "тік" : d >= 2 && d <= 4 && (h < 12 || h > 14) ? "тіки" : "тіків";
  return `${fmt.format(n)} ${word}`;
}

function cssVar(name) {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

// --- field ---------------------------------------------------------------

function resizeCanvas() {
  const r = canvas.getBoundingClientRect();
  const dpr = window.devicePixelRatio || 1;
  const w = Math.max(1, Math.round(r.width * dpr));
  const h = Math.max(1, Math.round(r.height * dpr));
  if (canvas.width !== w || canvas.height !== h) {
    canvas.width = w;
    canvas.height = h;
  }
  draw();
}

function draw() {
  const W = canvas.width, H = canvas.height;
  ctx.fillStyle = cssVar("--card");
  ctx.fillRect(0, 0, W, H);
  if (!snap) return;
  const { width, height, slots } = snap.config;
  const cw = W / width, ch = H / height;
  const gap = Math.min(cw, ch) >= 8 ? Math.max(1, Math.round((window.devicePixelRatio || 1))) : 0;
  ctx.fillStyle = cssVar("--empty");
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width && y * width + x < slots; x++) { // the last row may be partly unused
      ctx.fillRect(Math.round(x * cw), Math.round(y * ch), Math.ceil(cw) - gap, Math.ceil(ch) - gap);
    }
  }
  // Occupied cells: fill colour (family, energy) plus an outline, so that a
  // cell whose colour is close to the empty colour is still visible.
  const edge = cssVar("--cell-edge");
  const ew = Math.max(1, Math.round(Math.min(cw, ch) / 12));
  const sel = selected && byCell.get(`${selected.x},${selected.y}`);
  const family = sel ? sel[3] : -1;
  for (const c of snap.cells) {
    const x = Math.round(c[0] * cw), y = Math.round(c[1] * ch);
    const w = Math.ceil(cw) - gap, h = Math.ceil(ch) - gap;
    ctx.fillStyle = edge;
    ctx.fillRect(x, y, w, h);
    ctx.fillStyle = cellColor(c[3], c[4]);
    ctx.fillRect(x + ew, y + ew, w - 2 * ew, h - 2 * ew);
    if (c[3] === family) { // mark the selected organism's family with a dot
      const r = Math.max(1.5, Math.min(cw, ch) / 6);
      ctx.fillStyle = edge;
      ctx.beginPath();
      ctx.arc(x + w / 2, y + h / 2, r, 0, 2 * Math.PI);
      ctx.fill();
    }
  }
  if (selected) {
    // Two rings (card colour outside, focus colour inside) stay visible on any cell colour.
    const lw = Math.max(2, Math.round(Math.min(cw, ch) / 8));
    const x = selected.x * cw, y = selected.y * ch, w = cw - gap, h = ch - gap;
    ctx.lineWidth = lw;
    ctx.strokeStyle = cssVar("--card");
    ctx.strokeRect(x + lw / 2, y + lw / 2, w - lw, h - lw);
    ctx.strokeStyle = cssVar("--focus");
    ctx.strokeRect(x + lw * 1.5, y + lw * 1.5, w - 3 * lw, h - 3 * lw);
  }
}

function describeField() {
  if (!snap) return;
  let label = `Поле ${snap.config.width}×${snap.config.height} — проєкція ${fmt.format(snap.config.slots)} місць популяції, організмів: ${fmt.format(snap.cells.length)}.`;
  if (selected) label += ` Вибрано місце ${selected.y * snap.config.width + selected.x}.`;
  canvas.setAttribute("aria-label", label);
}

function select(x, y) {
  if (!snap) return;
  const { width, height, slots } = snap.config;
  const s = { x: ((x % width) + width) % width, y: ((y % height) + height) % height };
  if (s.y * width + s.x >= slots) return; // no such slot in the projection
  selected = s;
  draw();
  describeField();
  updateDetail(true);
}

canvas.addEventListener("click", (e) => {
  if (!snap) return;
  const r = canvas.getBoundingClientRect();
  select(Math.floor((e.clientX - r.left) / r.width * snap.config.width),
         Math.floor((e.clientY - r.top) / r.height * snap.config.height));
});

canvas.addEventListener("keydown", (e) => {
  if (!snap) return;
  const s = selected || { x: 0, y: 0 };
  const moves = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };
  if (moves[e.key]) {
    e.preventDefault();
    select(s.x + (selected ? moves[e.key][0] : 0), s.y + (selected ? moves[e.key][1] : 0));
  } else if (e.key === "Enter" || e.key === " ") {
    e.preventDefault();
    select(s.x, s.y);
  }
});

// --- detail panel --------------------------------------------------------

function row(dt, dd) {
  return `<dt>${dt}</dt><dd>${dd}</dd>`;
}

function esc(s) {
  return String(s).replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[ch]));
}

async function updateDetail(force) {
  const box = $("detail");
  if (!selected || !snap) return;
  const cell = byCell.get(`${selected.x},${selected.y}`);
  if (!cell) {
    if (force || detailID !== 0) {
      detailID = 0;
      box.innerHTML = `<p class="muted">Місце ${selected.y * snap.config.width + selected.x} порожнє.</p>`;
    }
    return;
  }
  const id = cell[2];
  if (id === detailID && !force) {
    const e = $("d-energy"), a = $("d-age");
    if (e) e.textContent = fmt.format(cell[4]);
    if (a) a.textContent = ticks(snap.stats.tick - Number(a.dataset.born));
    return;
  }
  detailID = id;
  let o;
  try {
    const res = await fetch(`/api/organism/${id}`);
    if (!res.ok) throw new Error(res.status === 404 ? "організм уже не живий" : `помилка ${res.status}`);
    o = await res.json();
  } catch (err) {
    if (detailID === id) box.innerHTML = `<p class="muted">o${id}: ${esc(err.message)}.</p>`;
    return;
  }
  if (detailID !== id) return; // another cell was selected meanwhile
  const swatch = `<span class="swatch" id="d-swatch"></span>`;
  box.innerHTML =
    `<dl>` +
    row("ID", `o${o.id}`) +
    row("Засновник", `${swatch}o${o.founder}`) +
    row("Батько", o.parent ? `o${o.parent}` : "—") +
    row("Покоління", fmt.format(o.generation)) +
    row("Народився", `тік ${fmt.format(o.born)}`) +
    row("Вік", `<span id="d-age" data-born="${o.born}">${ticks(o.age)}</span>`) +
    row("Місце", fmt.format(o.slot)) +
    row("Енергія", `<span id="d-energy">${fmt.format(o.energy)}</span>`) +
    row("Рекорди", fmt.format(o.records)) +
    row("Геном", `${fmt.format(o.genome_len)} інструкцій, ${esc(o.genome_hash.slice(0, 12))}…`) +
    `</dl><details><summary>Код геному</summary><pre class="genome">${esc(o.genome)}</pre></details>`;
  $("d-swatch").style.background = cellColor(o.founder, o.energy); // CSP forbids inline style attributes
}

// --- records and events --------------------------------------------------

function renderRecords(records) {
  const body = $("records");
  if (!records.length) {
    body.innerHTML = `<tr><td colspan="5" class="muted">Рекордів ще немає.</td></tr>`;
    return;
  }
  body.innerHTML = records.slice(0, MAX_RECORDS_SHOWN).map((r) =>
    `<tr><td class="num">${fmt.format(r.tick)}</td><td class="metric">${esc(r.metric).replaceAll("_", "_<wbr>")}</td>` +
    `<td class="start" title="${esc(r.start)}">${esc(r.start)}</td><td class="num">${esc(r.value)}</td>` +
    `<td class="num">o${r.organism}</td></tr>`).join("");
}

const deathCause = { energy: "енергія", age: "вік" };

function shortNumber(s) {
  return s.length > 24 ? `${s.slice(0, 10)}…${s.slice(-6)} (${s.length} цифр)` : s;
}

function eventText(e) {
  const o = `o${e.organism}`;
  switch (e.kind) {
    case "found": return ["засновник", `${o} на місці ${e.slot}`];
    case "immigrate": return ["іммігрант", `${o} на місці ${e.slot}`];
    case "birth": return ["народження", `${o} від o${e.parent}, покоління ${e.generation}, мутацій ${(e.mutations || e.module_mutations || []).length}`];
    case "birth_failed": return ["невдале народження", `${o}: ${e.attempts} спроб, ${e.cause}`];
    case "death": return ["загибель", `${o}, причина: ${deathCause[e.cause] || e.cause}, вік ${fmt.format(e.age || 0)}` +
      (e.life ? `, нащадків ${fmt.format(e.life.children)}, рекордів ${fmt.format(e.life.records)}` : "")];
    case "record": return ["рекорд", `${o}: ${e.record.metric} = ${e.record.value}`];
    case "level": return ["рівень", `${e.task.family}: відкрито рівень ${e.task.level} (${e.task.level * 8} біт)`];
    case "certificate": return ["сертифікат", `${o}: клас ${shortNumber(e.task.answer[0])} mod 2^${e.task.answer[2]} спускається`];
    case "candidate": return ["кандидат", `${o}: ${shortNumber(e.number)} не спустилося нижче себе за бюджет кроків`];
    default: return [e.kind, o];
  }
}

function addEvents(events) {
  const list = $("events");
  const fresh = events.filter((e) => e.n > lastEventN);
  if (!fresh.length) return;
  lastEventN = fresh[fresh.length - 1].n;
  const frag = document.createDocumentFragment();
  for (const e of fresh.slice(-MAX_EVENTS_SHOWN).reverse()) {
    const [kind, text] = eventText(e);
    const li = document.createElement("li");
    li.innerHTML = `<span class="t">${fmt.format(e.tick)}</span><span class="k">${kind}</span> ${esc(text)}`;
    frag.appendChild(li);
  }
  list.insertBefore(frag, list.firstChild);
  while (list.children.length > MAX_EVENTS_SHOWN) list.removeChild(list.lastChild);
}

// --- stream --------------------------------------------------------------

const stopReason = { ticks: "усі тіки виконано", extinct: "популяція вимерла", interrupted: "перервано", error: "помилка" };
const freezeTrigger = {
  schedule: "за розкладом", population: "загроза вимирання", stagnation: "застій",
  dominance: "домінування родини", economy: "перекіс економіки",
};

function setStatus() {
  let state = connection, text;
  if (snap && snap.stopped === "frozen") {
    state = "frozen";
    const why = (snap.freeze || []).map((t) => freezeTrigger[t] || t).join(", ");
    text = `FROZEN · тік ${fmt.format(snap.stats.tick)} · ${why}. Рішення: продовжити (-resume), гілка (-branch) або архів (-archive-run)`;
  } else if (snap && snap.stopped) {
    state = "stopped";
    text = `Запуск завершено (${stopReason[snap.stopped] || snap.stopped}) · тік ${fmt.format(snap.stats.tick)}`;
  } else if (connection === "lost") {
    text = "Зв'язок утрачено, повторне підключення…";
  } else if (paused) {
    state = "paused";
    text = `Оновлення призупинено · тік ${fmt.format(snap ? snap.stats.tick : 0)}`;
  } else if (snap) {
    text = `Наживо · тік ${fmt.format(snap.stats.tick)}`;
  } else {
    text = "Підключення…";
  }
  statusEl.dataset.state = state;
  if (statusEl.textContent !== text) statusEl.textContent = text;
}

function apply(msg) {
  snap = msg;
  byCell = new Map(msg.cells.map((c) => [`${c[0]},${c[1]}`, c]));
  const s = msg.stats;
  const families = new Set(msg.cells.map((c) => c[3])).size;
  const set = (id, v) => { $(id).textContent = fmt.format(v); };
  set("s-tick", s.tick);
  set("s-population", s.population);
  set("s-families", families);
  set("s-births", s.births);
  set("s-deaths", s.deaths);
  set("s-immigrants", s.immigrants);
  set("s-records", s.records);
  set("s-niches", msg.niches);
  $("legend-max").textContent = `поріг розмноження ${fmt.format(msg.config.reproduce_threshold)}`;
  resizeCanvas();
  describeField();
  updateDetail(false);
}

function onState(ev) {
  const msg = JSON.parse(ev.data);
  connection = "live";
  if (paused) {
    held = msg;
    heldEvents.push(...msg.events);
    if (heldEvents.length > MAX_EVENTS_SHOWN) heldEvents = heldEvents.slice(-MAX_EVENTS_SHOWN);
    if (msg.records) heldRecords = msg.records;
  } else {
    apply(msg);
    addEvents(msg.events);
    if (msg.records) renderRecords(msg.records);
  }
  setStatus();
}

pauseBtn.addEventListener("click", () => {
  paused = !paused;
  pauseBtn.setAttribute("aria-pressed", String(paused));
  pauseBtn.textContent = paused ? "Продовжити оновлення" : "Призупинити оновлення";
  if (!paused && held) {
    apply(held);
    addEvents(heldEvents);
    if (heldRecords) renderRecords(heldRecords);
    held = null; heldEvents = []; heldRecords = null;
  }
  setStatus();
});

const source = new EventSource("/api/stream");
source.addEventListener("state", onState);
source.addEventListener("error", () => {
  if (snap && snap.stopped) { source.close(); return; } // the run is over; keep the final picture
  connection = "lost";
  setStatus();
});

new ResizeObserver(resizeCanvas).observe(canvas);
window.matchMedia("(prefers-color-scheme: dark)").addEventListener("change", draw);
