"use strict";
/* The run report's page. It draws everything from the run's figures, the
   JSON in #run, and asks for nothing else. Names come from other coaches:
   text reaches the page only through el(), as text, never as HTML. */
(() => {
const RUN = JSON.parse(document.getElementById("run").textContent);
const N = RUN.names, STREETS = N.streets, HANDS = RUN.hands, OPP = RUN.opponents, ALL = RUN.tables;
const TABLES = ALL.filter(t => !t.missing && t.hands); /* those whose hands are here */
const PARTIAL = ALL.some(t => t.missing);
const RUNS = RUN.runs || []; /* of a report over several */
const SEVERAL = RUNS.length > 0;
const ONE = ALL.length === 1 && !SEVERAL;
const root = document.getElementById("app");

/* A hand is an array: its fields by place, as spots.Hand writes them. */
const TABLE = 0, NET = 1, POT = 2, POS = 3, END = 4, PRE = 5, SPOTS = 6, RIVER = 7, STYLE = 8, OTHERS = 9;
/* An opponent in a hand. */
const WHO = 0, AGAINST = 1, OWN = 2, THEIRS = 3, FOLDS = 4;
/* The bits of a style, from the lowest: put chips in, raised, could c-bet,
   did, faced a c-bet, folded to it. Of FOLDS: it folded, and the better hand;
   you folded, and the better hand. */
const VPIP = 1, IT_FOLDED_BETTER = 2, YOU_FOLDED_BETTER = 8;

/* Numbers, rounded as the run's text rounds them. */
function fixed(x, d) { /* |x| as Go's %.*f has it: by its exact value, and halfway to the even digit. toFixed goes up at halfway. */
  x = Math.abs(x);
  const s = x.toFixed(d), halfway = x * 2 ** (d + 1) % 2 === 1 && /[13579]$/.test(s);
  return (halfway ? (x - .25 / 10 ** d).toFixed(d) : s).replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}
const signed = (x, d) => { const s = fixed(x, d); return (/[1-9]/.test(s) ? (x > 0 ? "+" : "\u2212") : "") + s; };
const count = x => x.toLocaleString("en-US");
const tone = x => x > 0 ? "pos" : x < 0 ? "neg" : "";
const ordinal = n => n + (["th", "st", "nd", "rd"][n] || "th");
const share = (a, b) => b ? Math.round(100 * a / b) + "%" : "\u2014";
const plural = (n, one) => count(n) + " " + one + (n === 1 ? "" : "s");

/* Elements. A child is a node, text, or a list of children; null is none. */
function fill(e, attrs, kids) {
  for (const k in attrs) if (attrs[k] != null) e.setAttribute(k, attrs[k]);
  for (const k of kids.flat(Infinity)) if (k != null) e.append(k);
  return e;
}
const el = (tag, attrs, ...kids) => fill(document.createElement(tag), attrs, kids);
const svg = (tag, attrs, ...kids) => fill(document.createElementNS("http://www.w3.org/2000/svg", tag), attrs, kids);
const note = (...kids) => el("span", {class: "note"}, ...kids);
const num = (x, d = 1) => { const s = signed(x, d); return el("td", {class: /[1-9]/.test(s) ? tone(x) : null}, s); };
const rate = (s, unclear = s.unclear) => { const c = num(s.mean * 100); if (unclear) c.className = "unclear"; return c; }; /* a Sum's bb/100, grey if unclear */
const cells = (...texts) => texts.map(t => el("td", {}, t));

/* A table by the name people know it by: of several runs, its run's and its own number there. */
const tableName = t => SEVERAL ? `Run ${t.run}, table ${t.number}` : "Table " + t.table;
function tableNames(list) { /* "Tables 2, 3"; of several runs "Tables 1 to 4, 7 of run 1; table 1 of run 2" */
  const by = new Map();
  for (const t of list) by.set(t.run, [...by.get(t.run) || [], SEVERAL ? t.number : t.table]);
  return [...by].map(([run, ns], i) => (i ? "table" : "Table") + (ns.length === 1 ? " " : "s ") + (SEVERAL ? spans(ns) + " of run " + run : ns.join(", "))).join("; ");
}
function spans(ns) { /* 1, 2, 3, 4, 7 as "1 to 4, 7" */
  const out = [];
  for (const n of ns) { const s = out[out.length - 1]; if (s && s[1] === n - 1) s[1] = n; else out.push([n, n]); }
  return out.map(([a, b]) => a === b ? a : a + (b === a + 1 ? ", " : " to ") + b).join(", ");
}
const dated = (at, how) => { const d = new Date(at); return isNaN(d) ? "" : d.toLocaleString("en-US", {year: "numeric", month: "short", day: "numeric", ...how}); };
const CLOCK = {hour: "numeric", minute: "2-digit"};

/* The filters: a key and its value, in the address, so that Back undoes
   one. t is a table, had-/did- a street what you had and did there. */
const KEYS = ["t", ...STREETS.flatMap(s => ["had-" + s, "did-" + s]), "pre", "riv", "bl", "opp", "pos", "end"];
const streetOf = k => k.slice(4);
let F = {}, street = "flop";

function rowsOf(k) { /* the names of k's values */
  if (k === "pre") return N.first;
  if (k === "riv") return N.river;
  if (k === "pos") return N.positions;
  if (k === "end") return N.endings;
  const s = streetOf(k);
  if (k[0] === "d") return N.did[STREETS.indexOf(s)];
  return s === "preflop" ? N.dealt : N.held;
}
function valid(k, v) {
  if (!Number.isInteger(v) || v < 0) return false;
  if (k === "t") return !ONE && TABLES.some(t => t.table === v);
  if (k === "opp") return v < OPP.length;
  if (k === "bl") return v < 2 * OPP.length;
  return v < rowsOf(k).length;
}
const other = (r, i) => r[OTHERS].find(o => o[WHO] === i);
function tester(k, v) { /* whether a hand passes the filter k=v */
  switch (k) {
  case "t": return r => r[TABLE] === v;
  case "pre": return r => r[PRE] === v;
  case "pos": return r => r[POS] === v;
  case "end": return r => r[END] === v;
  case "riv": return r => r[RIVER].some(x => x[0] === v);
  case "opp": return r => { const o = r[STYLE] & VPIP && other(r, v); return !!o && (o[THEIRS] & VPIP) > 0; };
  case "bl": return r => { const o = other(r, v >> 1); return !!o && (o[FOLDS] & (v & 1 ? YOU_FOLDED_BETTER : IT_FOLDED_BETTER)) > 0; };
  }
  const at = 2 * STREETS.indexOf(streetOf(k)) + (k[0] === "d" ? 1 : 0);
  return r => r[SPOTS][at] === v;
}
function read() {
  F = {};
  for (const part of location.hash.slice(1).split("&")) {
    const [k, v] = part.split("=");
    if (KEYS.includes(k) && /^\d+$/.test(v || "") && valid(k, +v)) F[k] = +v;
  }
}
function address(k, v) { /* where k=v is set too, or no longer if it is */
  const G = {...F};
  if (v == null || G[k] === v) delete G[k]; else G[k] = v;
  return "#" + KEYS.filter(x => x in G).map(x => x + "=" + G[x]).join("&");
}

/* The filters in words. */
function say(k, v) {
  switch (k) {
  case "t": return tableName(ALL.find(t => t.table === v));
  case "pre": return N.first[v] + " before the flop";
  case "pos": return "You " + N.seated[v];
  case "end": return N.endings[v];
  case "riv": return N.river[v] + " on the river";
  case "opp": return "Pots you both played, with " + OPP[v].label;
  case "bl": return v & 1 ? "You folded a better hand to " + OPP[v >> 1].label : OPP[v >> 1].label + " folded a better hand to you";
  }
  const s = streetOf(k), what = rowsOf(k)[v];
  if (s === "preflop") return k[0] === "h" ? "Dealt: " + what.toLowerCase() : what;
  return what + (k[0] === "d" && what.includes(",") ? ", on the " : " on the ") + s;
}
function title() { /* "Middle pair on the river, called a bet, table 3" */
  const parts = []; /* [words, whether they start with a bot's name, which keeps its capital] */
  for (const s of STREETS) {
    const a = "had-" + s, b = "did-" + s;
    if (s === "preflop" && a in F && "pre" in F) parts.push([N.first[F.pre] + " with " + N.dealt_with[F[a]] + " before the flop"]);
    else if (a in F) parts.push([say(a, F[a])]);
    if (b in F) parts.push([a in F && s !== "preflop" ? rowsOf(b)[F[b]] : say(b, F[b])]);
  }
  for (const k of ["pre", "riv", "bl", "opp", "end", "pos", "t"])
    if (k in F && !(k === "pre" && "had-preflop" in F)) parts.push([say(k, F[k]), k === "bl" && !(F[k] & 1)]);
  return parts.map(([w, named], i) => i && !named ? w[0].toLowerCase() + w.slice(1) : w).join(", ");
}

/* The hands under the filters: all of them, and for each filter's own
   table those that pass every other one, so that it still shows its rows. */
let shown, without;
function sift() {
  const keys = Object.keys(F), tests = keys.map(k => tester(k, F[k]));
  shown = []; without = Object.fromEntries(keys.map(k => [k, []]));
  for (const r of HANDS) {
    let failed = null, n = 0;
    for (let i = 0; i < tests.length && n < 2; i++) if (!tests[i](r)) { n++; failed = keys[i]; }
    if (n === 0) { shown.push(r); for (const k of keys) without[k].push(r); }
    else if (n === 1) without[failed].push(r);
  }
}
const but = k => without[k] || shown;

const tooClose = (n, mean, se2) => n < 200 || Math.abs(mean) <= se2; /* too few hands, or too close to zero, to tell */

/* A hand's numbers have four decimals. They are added up as whole numbers, so that a sum halfway between two numbers shown is just that, as in the summary. */
const whole4 = x => Math.round(x * 1e4);

/* What some hands come to: how many, their net, its mean and the mean's ±, 2 standard errors (0: not known). */
class Sum {
  constructor() { this.n = this.parts = this.squares = this.pots = 0; }
  add(r) { this.count(r[NET]); this.pots += whole4(r[POT]); }
  count(net) { const x = whole4(net); this.n++; this.parts += x; this.squares += x * x; }
  get net() { return this.parts / 1e4; }
  get mean() { return this.n ? this.net / this.n : 0; }
  get pot() { return this.pots / 1e4 / this.n; } /* the average */
  get se2() { /* step by step as spots does it in Go */
    const {n, parts, squares} = this;
    return n > 1 ? 2 * Math.sqrt(Math.max(0, squares - parts * parts / n) / (n - 1) / n) / 1e4 : 0;
  }
  get unclear() { return tooClose(this.n, this.mean, this.se2); }
}
function total(hands) { const s = new Sum(); for (const r of hands) s.add(r); return s; }
function groups(k, n, of) { /* a Sum for each of n values; of(r) is a hand's, or -1 */
  const g = Array.from({length: n}, () => new Sum());
  for (const r of but(k)) { const i = of(r); if (i >= 0) g[i].add(r); }
  return g;
}

/* Tables of figures. */
function pick(k, v, ...kids) {
  return el("a", {class: "pick", href: address(k, v), "data-pick": k + "=" + v, "aria-current": F[k] === v ? "true" : null}, ...kids);
}
const row = (k, v, extra, ...kids) => el("tr", {class: "pickrow" + (F[k] === v ? " on" : "") + (extra ? " " + extra : "")}, ...kids);
const PANELS = Object.fromEntries(N.panels.map(p => [p.key, p]));
function panel(k, body, more = "", columns = PANELS[k].columns) {
  const {title, note} = PANELS[k], text = [note, more].filter(Boolean).join(" ");
  return el("section", {class: "panel"}, el("h2", {}, title),
    body.length ? el("table", {}, el("thead", {}, el("tr", {}, columns.map(h => el("th", {scope: "col"}, h)))), el("tbody", {}, body))
      : el("p", {}, "None in these hands."),
    text ? el("p", {class: "note"}, text) : null);
}
function spots(k) { /* what you had, or did, on a street */
  const at = 2 * STREETS.indexOf(streetOf(k)) + (k[0] === "d" ? 1 : 0), names = rowsOf(k), body = [];
  groups(k, names.length, r => r[SPOTS][at]).forEach((s, i) => {
    if (!s.n) return;
    const unclear = s.unclear, c = unclear ? "" : tone(s.mean);
    body.push(row(k, i, unclear ? "unclear" : "", el("td", {}, pick(k, i, names[i])), cells(count(s.n), fixed(s.pot, 0)),
      el("td", {class: c}, signed(s.mean, 2), note(pm(s.se2))), el("td", {class: c}, signed(s.net, 0))));
  });
  return panel(k, body);
}

function chart() {
  const together = !ONE && !Object.keys(F).length, lines = [];
  let sum = [0];
  if (together) {
    const by = new Map(TABLES.map(t => [t.table, [0]]));
    for (const r of shown) { const a = by.get(r[TABLE]); a.push(a[a.length - 1] + r[NET]); }
    lines.push(...by.values());
    const longest = Math.max(...lines.map(a => a.length));
    sum = Array.from({length: longest}, (_, i) => lines.reduce((s, a) => s + a[Math.min(i, a.length - 1)], 0));
  } else for (const r of shown) sum.push(sum[sum.length - 1] + r[NET]);

  const W = Math.max(280, root.clientWidth - 30), H = 340, left = 72, right = 14, top = 14, bottom = 30, last = sum.length - 1;
  let lo = 0, hi = 0;
  for (const a of [sum, ...lines]) for (const y of a) { if (y < lo) lo = y; if (y > hi) hi = y; }
  const pad = (hi - lo) * .04 || 1; lo -= pad; hi += pad;
  const X = i => left + (W - left - right) * i / Math.max(1, last), Y = y => top + (H - top - bottom) * (hi - y) / (hi - lo);
  const line = (a, attrs) => {
    const step = Math.max(1, Math.floor(a.length / 300)), at = [];
    for (let i = 0; i < a.length - 1; i += step) at.push(i);
    at.push(a.length - 1);
    return svg("polyline", {fill: "none", ...attrs, points: at.map(i => X(i).toFixed(1) + "," + Y(a[i]).toFixed(1)).join(" ")});
  };
  const label = (x, y, anchor, text) => svg("text", {x, y, "text-anchor": anchor}, text);
  const s = svg("svg", {class: "chart", viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": "Your chips over these hands: " + signed(sum[last], 0) + " bb at the end"});
  for (let i = 0; i < 5; i++) {
    const y = lo + (hi - lo) * i / 4;
    s.append(svg("line", {class: "grid", x1: left, x2: W - right, y1: Y(y), y2: Y(y)}), label(left - 8, Y(y) + 4, "end", signed(y, 0) + " bb"));
  }
  s.append(svg("line", {class: "zero", x1: left, x2: W - right, y1: Y(0), y2: Y(0)}));
  for (const a of lines) s.append(line(a, {class: "each"}));
  s.append(line(sum, {class: sum[last] < 0 ? "total down" : "total"}));
  s.append(label(left, H - 8, "start", "hand 0"), label(W - right, H - 8, "end", "hand " + count(last) + (together ? " of each table" : "")));
  const uneven = lines.some(a => a.length !== sum.length);
  return el("section", {class: "panel"}, el("h2", {}, Object.keys(F).length ? "Your chips over these hands" : "Your chips over hands"), s,
    el("p", {class: "note"}, together ? "The bold line is your total at each table\u2019s hand 1, 2, 3\u2026; the faint lines are the tables." +
      (uneven ? " A table that ended early counts on with its last total." : "")
      : ONE || "t" in F ? "In the order they were played." : "One table\u2019s hands after another\u2019s, in the tables\u2019 order."));
}

function part(first, c, ...kids) { return el("span", {class: "part " + (c || "")}, first ? null : el("span", {class: "sep"}, "\u00b7"), ...kids); }
const parts = list => list.filter(Boolean).map(([c, ...kids], i) => part(!i, c, ...kids));
/* A ±, or nothing where it isn't known: of one hand, or of hands that are all alike. */
const pm = x => x >= 1e-6 ? " \u00b1 " + (x < .05 ? "<0.1" : fixed(x, 1)) : null;
const se = x => el("span", {class: "se"}, pm(x));
const points = x => x == null ? null : ["", String(+x.toFixed(2)) + " Finish Points"];
function top() {
  const keys = KEYS.filter(k => k in F), s = total(shown), R = RUN.result;
  const table = ONE && !keys.length ? ALL[0] : keys.length === 1 && "t" in F ? ALL.find(t => t.table === F.t) : null;
  let a, b;
  if (table) {
    a = [[tone(table.net), signed(table.bb100, 1) + " bb/100", se(table.se2)], table.place ? ["", el("span", {class: "place"}, ordinal(table.place))] : null, points(table.points)];
    b = [ONE ? null : ["", SEVERAL ? tableName(table) : `Table ${table.table} of ${ALL.length}`], ["", plural(table.hands, "hand")], [tone(table.net), signed(table.net, 0) + " bb"]];
  } else if (!keys.length) {
    a = [[tone(R.net), signed(R.bb100, 1) + " bb/100", se(R.se2)], R.points == null ? null : ["", fixed(R.points, 2) + " Finish Points"]];
    b = [SEVERAL ? ["", plural(RUNS.length, "run")] : null, ["", plural(ALL.length, "table")], ["", plural(R.hands, "hand")], [tone(R.net), signed(R.net, 0) + " bb"], ["", `first at ${R.firsts} of ${ALL.length}`]];
  } else {
    a = [[tone(s.net), signed(s.net, 0) + " bb"], ["", plural(s.n, "hand")]];
    b = s.n ? [[tone(s.net), signed(s.mean, 2) + " bb a hand", se(s.se2)], ["", (100 * s.n / HANDS.length).toFixed(s.n < HANDS.length / 100 ? 2 : 0) + "% of " + (PARTIAL ? "the hands this page has" : SEVERAL ? "all these runs\u2019 hands" : "the session\u2019s hands")], ["", "average pot " + fixed(s.pot, 0) + " bb"]]
      : [["", "No hand fits all of these."]];
  }
  const box = el("section", {class: "panel summary"}, el("div", {class: "lines"}, el("div", {class: "l1"}, parts(a)), el("div", {class: "l2"}, parts(b))),
    keys.length && !table && PARTIAL ? el("p", {class: "note"}, `From the hands of ${TABLES.length} of the ${ALL.length} tables: the page can\u2019t show the others.`) : null);
  if (!keys.length) return [box, covered(), runs()];
  return [el("div", {class: "filterbar"}, el("h1", {}, title()), el("div", {class: "chips"},
    keys.map(k => el("a", {class: "fchip", href: address(k), "aria-label": "Remove: " + say(k, F[k])}, say(k, F[k]) + " \u00d7")),
    keys.length > 1 ? el("a", {class: "fclear", href: "#"}, "Show all hands") : null)), box];
}
function covered() { /* what to know first: of several runs, and which tables the page can't show, and why */
  const out = [...RUN.notes || []], gone = ALL.filter(t => t.missing);
  if (gone.length) {
    out.push(TABLES.length ? `Everything below is from the hands of ${TABLES.length} of the ${ALL.length} tables. The result above counts all ${ALL.length}.` : "No hands are left to show.");
    for (const why of new Set(gone.map(t => t.missing))) out.push(tableNames(gone.filter(t => t.missing === why)) + ": " + why);
  }
  const waits = SEVERAL ? RUNS.flatMap((r, i) => (r.not_counted || []).map(number => ({run: i + 1, number}))) : (RUN.not_counted || []).map(table => ({table}));
  if (waits.length) out.push(tableNames(waits) + (waits.length === 1 ? " has" : " have") + " no hand of your bot\u2019s in a result, so " + (waits.length === 1 ? "it isn\u2019t" : "they aren\u2019t") + " counted here.");
  return out.length ? el("section", {class: "panel covered"}, out.map(x => el("p", {}, x))) : null;
}

let listed = RUNS.length <= 5; /* a longer list of runs starts closed: the hints come after it */
function runs() { /* which run is run 2 */
  if (!SEVERAL) return null;
  const list = el("details", {class: "panel runs", open: listed ? "" : null}, el("summary", {}, el("h2", {}, plural(RUNS.length, "run"))), el("table", {},
    el("thead", {}, el("tr", {}, ["Run", "Started", "Command", "Tables", "Hands", "bb/100"].map(h => el("th", {scope: "col"}, h)))),
    el("tbody", {}, RUNS.map((r, i) => el("tr", {}, el("td", {}, String(i + 1), note(" " + r.name)), cells(dated(r.started, CLOCK), r.kind === "beginner" ? "starter" : r.kind, count(r.tables), count(r.result.hands)),
      r.result.hands ? el("td", {}, el("span", {class: tone(r.result.net)}, signed(r.result.bb100, 1)), note(pm(r.result.se2))) : el("td", {}, "\u2014"))))));
  list.addEventListener("toggle", () => { listed = list.open; });
  return list;
}

const hinted = h => `#had-${STREETS[h.street]}=${h.had}&` + (h.street ? "did-" + STREETS[h.street] : "pre") + "=" + h.did;
function hints() { /* picked over all the run's hands, so shown only with them */
  if (Object.keys(F).length) return null;
  return el("section", {class: "panel hints"}, el("h2", {}, "Where folding would have been better"),
    RUN.hints.length ? el("ol", {}, RUN.hints.map(h => el("li", {}, el("a", {href: hinted(h)}, h.text), " ", el("span", {class: "neg"}, signed(h.net, 0) + " bb"), " ",
      note(plural(h.hands, "time") + ", " + signed(h.mean, 1), pm(h.se2), " each")))) : el("p", {}, RUN.too_few ? "Too few hands to tell." : "Nothing stands out in " + (SEVERAL ? "these runs." : "this session.")),
    RUN.too_few ? null : el("p", {class: "note"}, (RUN.hints.length ? "Chips from that decision on; a fold there would be 0. A hand counts for one line only; a click shows every hand of that kind, with what the whole hand won or lost. " : "") +
      (SEVERAL ? `From ${plural(HANDS.length, "hand")} of ${plural(new Set(TABLES.map(t => t.run)).size, "run")}. It can still be luck: look for lines that come back in new runs.`
        : "One session can still be luck. Look for lines that come back.")));
}

const picker = (name, c, options, at) => el("label", {}, name + " ", el("select", {class: c}, options.map(([v, text]) => el("option", {value: v, selected: v === at ? "" : null}, text))));
const capital = s => s[0].toUpperCase() + s.slice(1);

function bluffs() {
  const c = OPP.map(() => [0, 0, 0, 0]);
  for (const r of but("bl")) for (const o of r[OTHERS]) for (let j = 0; j < 4; j++) if (o[FOLDS] & 1 << j) c[o[WHO]][j]++;
  const cell = (v, better, all) => el("td", {class: "cellpick" + (F.bl === v ? " on" : "")}, better ? pick("bl", v, count(better)) : "0", all ? note(" " + share(better, all) + " of " + count(all)) : null);
  const body = [];
  OPP.forEach((o, i) => { if (c[i][0] || c[i][2] || "bl" in F && F.bl >> 1 === i) body.push(el("tr", {}, el("td", {}, o.label), cell(2 * i, c[i][1], c[i][0]), cell(2 * i + 1, c[i][3], c[i][2]))); });
  return panel("bl", body);
}
function opponents() {
  const hands = but("opp"), me = {n: 0, c: [0, 0, 0, 0, 0, 0]}, all = OPP.map(() => ({n: 0, c: [0, 0, 0, 0, 0, 0], against: new Sum(), own: new Sum()}));
  const tally = (x, f) => { x.n++; for (let j = 0; j < 6; j++) if (f & 1 << j) x.c[j]++; };
  for (const r of hands) {
    tally(me, r[STYLE]);
    for (const o of r[OTHERS]) { const x = all[o[WHO]]; tally(x, o[THEIRS]); x.against.count(o[AGAINST]); x.own.count(o[OWN]); }
  }
  const of = (a, b) => el("td", {}, share(a, b), b ? note(" /" + count(b)) : null);
  const style = x => [cells(share(x.c[0], x.n), share(x.c[1], x.n)), of(x.c[3], x.c[2]), of(x.c[5], x.c[4])];
  /* Over all the hands it is a result that the report shows, so it is grey by that one's ±, which may be from the tables. */
  const whole = (s, r) => r && r.hands === s.n ? rate(s, tooClose(r.hands, r.bb100, r.se2)) : rate(s);
  const body = all.map((x, i) => ({x, i})).filter(({x, i}) => x.n || F.opp === i).sort((a, b) => b.x.against.net - a.x.against.net)
    .map(({x, i}) => row("opp", i, "", el("td", {}, pick("opp", i, OPP[i].label)), SEVERAL ? cells(count(x.n)) : null, style(x), num(x.against.net), rate(x.against), whole(x.own, OPP[i].own)));
  if (me.n) body.unshift(el("tr", {class: "you"}, el("td", {}, "You"), SEVERAL ? cells(count(me.n)) : null, style(me), cells("", ""), whole(total(hands), RUN.result)));
  return panel("opp", body, "Click a row for the pots you both put chips in by choice.");
}
function positions() {
  const body = [];
  groups("pos", N.positions.length, r => r[POS]).forEach((s, i) => { if (s.n) body.push(row("pos", i, "", el("td", {}, pick("pos", i, N.positions[i])), cells(count(s.n)), num(s.net), rate(s))); });
  return panel("pos", body);
}
function endings() {
  const body = [], n = but("end").length;
  groups("end", N.endings.length, r => r[END]).forEach((s, i) => { if (s.n) body.push(row("end", i, "", el("td", {}, pick("end", i, N.endings[i])), cells(count(s.n), share(s.n, n)), num(s.net))); });
  return panel("end", body);
}
function river() {
  const c = N.river.map(() => [0, 0]), body = [];
  for (const r of but("riv")) for (const [i, bb] of r[RIVER]) { c[i][0]++; c[i][1] += whole4(bb); }
  c.forEach(([n, parts], i) => { const bb = parts / 1e4; if (n) body.push(row("riv", i, "", el("td", {}, pick("riv", i, N.river[i])), cells(count(n)), N.river_says[i] ? el("td", {}, fixed(bb, 1) + " " + N.river_says[i]) : num(bb))); }); /* a fold wins or loses nothing: no sign, no colour */
  return panel("riv", body);
}
function byTable() { const g = new Map(TABLES.map(t => [t.table, new Sum()])); for (const r of but("t")) g.get(r[TABLE]).add(r); return g; }
function tables(sums) {
  const some = Object.keys(F).some(k => k !== "t"), body = [];
  for (const t of TABLES) {
    const s = sums.get(t.table);
    if (s.n) body.push(row("t", t.table, "", SEVERAL ? cells(String(t.run)) : null, el("td", {}, pick("t", t.table, "Table " + (SEVERAL ? t.number : t.table))), some ? cells(count(s.n)) : cells(ordinal(t.place), t.points == null ? "\u2014" : String(+t.points.toFixed(2))), num(s.net), num(s.mean * (some ? 1 : 100))));
  }
  return some ? panel("t", body, "", [...SEVERAL ? ["Run"] : [], "Table", "Hands", "Net bb", "bb a hand"]) : panel("t", body);
}

function draw() {
  sift();
  if (!HANDS.length) { root.replaceChildren(...top().filter(Boolean)); return; }
  const s = street, out = [...top(), hints()];
  let sums;
  if (!ONE) {
    sums = byTable();
    out.push(el("div", {class: "picker"}, picker("Show", "tables", [["", "All tables"], ...TABLES.map(t => [String(t.table), `${tableName(t)}: ${signed(sums.get(t.table).net, 0)} bb`])], "t" in F ? String(F.t) : "")));
  }
  out.push(chart(), el("div", {class: "picker"}, picker("Street", "street", STREETS.map(x => [x, capital(x)]), s)));
  out.push(el("div", {class: "pair"}, spots("had-" + s), spots("did-" + s)));
  out.push(el("p", {class: "note foot"}, "Click any row on this page to see only its hands; click it again to undo. Avg pot: the final pot in bb. Grey, here and in the tables below: too few hands (under 200) or too close to zero to tell."));
  out.push(bluffs(), opponents(), el("div", {class: "pair"}, positions(), endings(), river()));
  if (!ONE) out.push(tables(sums));
  root.replaceChildren(...out.filter(Boolean));
}

/* A row stands for its link. The keyboard keeps its place through a redraw. */
root.addEventListener("change", e => {
  const c = e.target.className;
  if (c === "street") { street = e.target.value; draw(); }
  else location.hash = address("t", e.target.value ? +e.target.value : null) || "#";
  root.querySelector("select." + c).focus({preventScroll: true});
});
root.addEventListener("click", e => {
  if (e.target.closest("a") || String(getSelection())) return;
  const at = e.target.closest("td.cellpick") || e.target.closest("tr.pickrow"), a = at && at.querySelector("a.pick");
  if (a) a.click();
});
function toStreet(was) { /* a filter just set on another street shows that street */
  const fresh = STREETS.filter(s => ["had-" + s, "did-" + s].some(k => k in F && F[k] !== was[k]));
  if (fresh.length && !fresh.includes(street)) street = fresh[fresh.length - 1];
}
addEventListener("hashchange", () => {
  const y = scrollY, was = F, at = document.activeElement, picked = at && at.dataset.pick, menu = at && at.tagName === "SELECT" && at.className;
  read(); toStreet(was); draw(); scrollTo(0, y);
  const again = picked ? root.querySelector(`[data-pick="${picked}"]`) : menu ? root.querySelector("select." + menu) : null;
  if (again) again.focus({preventScroll: true});
});
const first = SEVERAL && dated(RUNS[0].started), last = SEVERAL && dated(RUNS[RUNS.length - 1].started);
document.getElementById("sub").append([!SEVERAL ? dated(RUN.started, CLOCK) : first === last ? first : first + " to " + last,
  "against " + (OPP.length > 5 ? OPP.length + " bots" : OPP.map(o => o.label).join(", "))].filter(Boolean).join(" \u00b7 "));
let width = root.clientWidth;
addEventListener("resize", () => { if (root.clientWidth !== width) { width = root.clientWidth; draw(); } }); /* the chart is drawn to fit */
read(); toStreet({}); draw();
})();
