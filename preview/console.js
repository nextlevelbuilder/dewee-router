"use strict";
const pages = {
  overview: [
    "Operations",
    "Overview",
    "Request traffic, route health and the latest attempts in this workspace.",
    "M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z",
  ],
  traces: [
    "Operations",
    "Request traces",
    "Follow a request from its approved plan to the final attempt.",
    "M3 12h4l3-8 4 16 3-8h4",
  ],
  usage: [
    "Operations",
    "Usage & cost",
    "Inspect metered requests, prefix reuse and the coverage of price data.",
    "M4 20V9 M10 20V4 M16 20v-8 M22 20H2",
  ],
  connections: [
    "Routing",
    "Connections",
    "Inspect adapter bindings and control which demo connections are available.",
    "M9 15l6-6 M7 17l-1 1a3 3 0 0 1-4-4l4-4 M17 7l1-1a3 3 0 0 0-4-4l-4 4",
  ],
  catalog: [
    "Routing",
    "Model catalog",
    "Discover declared operations and inspect the evidence for each binding.",
    "M3 5l9-3 9 3-9 4z M3 11l9 4 9-4 M3 17l9 4 9-4",
  ],
  plans: [
    "Routing",
    "Route plans",
    "Review the candidate order, operation and attempt ceiling supplied by the host.",
    "M4 5h16 M4 12h12 M4 19h8",
  ],
  simulator: [
    "Routing",
    "Route simulator",
    "Exercise a synthetic request and inspect the resulting attempt sequence.",
    "M5 4l15 8-15 8z",
  ],
  privacy: [
    "Controls",
    "Privacy policy",
    "Inspect final-payload policy and test a synthetic redaction or block.",
    "M12 2l8 3v6q0 7-8 11-8-4-8-11V5z",
  ],
  access: [
    "Controls",
    "Access scopes",
    "Review which routes a caller may use and test the scope boundary.",
    "M5 10h14v11H5z M8 10V7a4 4 0 0 1 8 0v3",
  ],
  config: [
    "System",
    "Configuration",
    "Validate the operation bindings of a local configuration draft.",
    "M8 5l-5 7 5 7 M16 5l5 7-5 7",
  ],
  health: [
    "System",
    "Diagnostics",
    "Inspect readiness and the runtime assumptions of the standalone profile.",
    "M2 12h5l3-7 4 14 3-7h5",
  ],
};
const routes = [
  {
    id: "chat-primary",
    provider: "Atlas",
    family: "openai_compat",
    model: "atlas-chat",
    ops: ["chat", "chat_stream"],
    region: "US East",
  },
  {
    id: "chat-reserve",
    provider: "Northstar",
    family: "openai_compat",
    model: "north-chat",
    ops: ["chat", "chat_stream"],
    region: "EU West",
  },
  {
    id: "vector-local",
    provider: "Local runtime",
    family: "openai_compat",
    model: "vector-1536",
    ops: ["embedding"],
    region: "Loopback",
  },
  {
    id: "decision-local",
    provider: "Decision service",
    family: "systemone_jev",
    model: "decision-text",
    ops: ["system_one"],
    region: "EU West",
  },
];
const plans = {
  chat: ["chat-primary", "chat-reserve"],
  chat_stream: ["chat-primary", "chat-reserve"],
  embedding: ["vector-local"],
  system_one: ["decision-local"],
};
const scope = { operator: routes.map((r) => r.id), search: ["vector-local"] };
const $ = (s) => document.querySelector(s);
const enc = (v) =>
  String(v).replace(
    /[&<>"']/g,
    (c) =>
      ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[
        c
      ],
  );
const tag = (s) =>
  `<span class="tag ${["Blocked", "Stopped", "Unavailable"].includes(s) ? "bad" : ["Fallback", "Paused", "Unknown"].includes(s) ? "warn" : ["Fixture", "Skipped"].includes(s) ? "neutral" : ""}">${enc(s)}</span>`;
const btn = (s, a, v = "", cls = "") =>
  `<button class="${cls}" data-action="${a}" data-value="${enc(v)}">${enc(s)}</button>`;
const link = (id, label) => `<a class="btn" href="#${id}">${label}</a>`;
const table = (heads, rows) =>
  `<div class="tablewrap"><table><thead><tr>${heads.map((h) => `<th scope="col">${h}</th>`).join("")}</tr></thead><tbody>${rows.map((row) => `<tr>${row.map((c) => `<td>${c}</td>`).join("")}</tr>`).join("")}</tbody></table></div>`;
const panel = (title, body, more = "") =>
  `<section class="box"><div class="boxhead"><h2>${title}</h2>${more}</div>${body}</section>`;
const field = (name, id, values) =>
  `<label>${name}<select id="${id}">${values.map((v) => `<option>${enc(v)}</option>`).join("")}</select></label>`;
const metric = (label, value, note) =>
  `<div class="card"><div class="kicker">${label}</div><strong>${value}</strong><small>${note}</small></div>`;
let page = "",
  range = 24,
  seq = 0;
const paused = new Set();
const outcomes = [
  "Served",
  "Served",
  "Fallback",
  "Served",
  "Blocked",
  "Served",
  "Stopped",
];
function buildTrace(op, scenario, caller = "operator") {
  const attempts = [];
  let outcome = "Unavailable";
  let calls = 0;
  for (const id of plans[op]) {
    if (!scope[caller].includes(id) || paused.has(id)) {
      attempts.push([id, "Skipped", "Outside scope or connection paused"]);
      continue;
    }
    if (scenario === "Privacy block") {
      attempts.push([id, "Blocked", "Final payload blocked before dispatch"]);
      outcome = "Blocked";
      break;
    }
    calls++;
    if (scenario === "Primary refusal" && calls === 1) {
      attempts.push([
        id,
        "Unavailable",
        "Pre-execution refusal · eligible for fallback",
      ]);
      continue;
    }
    if (scenario === "Ambiguous outcome" || scenario === "Partial stream") {
      attempts.push([
        id,
        "Stopped",
        scenario === "Partial stream"
          ? "Output already emitted"
          : "Upstream completion is unknown",
      ]);
      outcome = "Stopped";
      break;
    }
    outcome = calls > 1 ? "Fallback" : "Served";
    attempts.push([id, "Served", "Completed"]);
    break;
  }
  return {
    id: "rq_" + (++seq).toString(16).padStart(5, "0"),
    op,
    outcome,
    attempts,
    calls,
    caller,
    age: 0,
    ms: calls ? 142 + (seq % 191) : 0,
  };
}
const logs = Array.from({ length: 168 }, (_, i) => {
  const out = outcomes[i % 7],
    op = out === "Fallback" ? "chat" : Object.keys(plans)[i % 4];
  const t = buildTrace(
    op,
    {
      Fallback: "Primary refusal",
      Blocked: "Privacy block",
      Stopped: "Ambiguous outcome",
    }[out] || "Success",
  );
  t.age = Math.floor(84 * Math.pow(i / 168, 1.4));
  return t;
});
const slice = () => logs.filter((x) => x.age < range);
function options() {
  return `<label>Time range<select id="range"><option value="24" ${range === 24 ? "selected" : ""}>Last 24 hours</option><option value="72" ${range === 72 ? "selected" : ""}>Last 72 hours</option></select></label>`;
}
function records(list) {
  return table(
    ["Request", "Operation", "Result", "Upstream calls", "Details"],
    list.map((t) => [
      `<code>${t.id}</code>`,
      t.op,
      tag(t.outcome),
      t.calls,
      btn("Inspect", "trace", t.id, "link"),
    ]),
  );
}
function overview() {
  const data = slice(),
    done = data.filter((t) =>
      ["Served", "Fallback"].includes(t.outcome),
    ).length;
  const buckets = Array.from(
    { length: 12 },
    (_, i) =>
      data.filter(
        (t) => Math.min(11, Math.floor(t.age / (range / 12))) === 11 - i,
      ).length,
  );
  const max = Math.max(...buckets, 1);
  const bars = buckets
    .map(
      (v, i) =>
        `<rect x="${i * 40 + 4}" y="${130 - (v / max) * 110}" width="26" height="${(v / max) * 110}" rx="3" fill="${i === 11 ? "var(--accent-ink)" : "var(--accent)"}"><title>${v} requests</title></rect>`,
    )
    .join("");
  return `<div class="stats">${metric("Requests", data.length, "Selected window")}${metric("Completed", Math.round((done / data.length) * 100) + "%", "Includes fallback success")}${metric("Fallbacks", data.filter((t) => t.outcome === "Fallback").length, "Reserve route served")}${metric("Connections", `${4 - paused.size} / 4`, "Available in demo")}</div><div class="split">${panel("Request volume", `<svg class="plot" viewBox="0 0 480 145" preserveAspectRatio="none" role="img" aria-label="${enc(buckets.join(", "))} requests in 12 successive intervals"><path d="M0 30h480 M0 80h480 M0 130h480" stroke="var(--rule)" fill="none"/>${bars}</svg><div class="legend"><span>−${range} hours</span><span>Requests per ${range / 12}h</span><span>Now</span></div>`)}${panel(
    "Operation mix",
    Object.keys(plans)
      .map((op) => {
        const n = data.filter((t) => t.op === op).length;
        return `<div class="row"><code>${op}</code><span>${n}</span></div><div class="bar"><i style="width:${(100 * n) / data.length}%"></i></div>`;
      })
      .join(""),
  )}</div>${panel("Recent requests", records(data.slice(0, 5)), link("traces", "All traces →"))}`;
}
function traces() {
  return panel(
    "Trace explorer",
    `<div class="controls"><label>Request or operation<input id="query" type="search" placeholder="Search requests"></label>${field("Result", "filter", ["All", "Served", "Fallback", "Blocked", "Stopped", "Unavailable"])}</div><div id="results"></div>`,
  );
}
function traceResults() {
  const q = $("#query").value.toLowerCase(),
    f = $("#filter").value;
  const rows = slice().filter(
    (t) => (t.id + " " + t.op).includes(q) && (f === "All" || f === t.outcome),
  );
  $("#results").innerHTML = rows.length
    ? records(rows)
    : "<p>No requests match these filters.</p>";
}
function usage() {
  const data = slice();
  const known = data.filter(
    (t) => ["Served", "Fallback"].includes(t.outcome) && t.op !== "system_one",
  );
  const reads = known.filter((t) => t.op.startsWith("chat")).length * 128;
  return `<div class="stats">${metric("Priced requests", known.length, "Synthetic usage reports")}${metric("Known cost", "$" + (known.length * 0.002).toFixed(3), "Priced subset only")}${metric("Prefix reads", reads, "Provider-reported tokens")}${metric("Price coverage", Math.round((100 * known.length) / data.length) + "%", "Of selected requests")}</div>${panel(
    "Accounting breakdown",
    table(
      ["Operation", "Requests", "Reported prefix reads", "Known cost"],
      Object.keys(plans).map((op) => {
        const n = known.filter((t) => t.op === op).length;
        return [
          op,
          data.filter((t) => t.op === op).length,
          op.startsWith("chat") ? n * 128 : "Unknown",
          n ? "$" + (n * 0.002).toFixed(3) : "Unknown",
        ];
      }),
    ),
    btn("Export CSV", "export"),
  )}`;
}
function connections() {
  return `<div class="cards">${routes.map((r) => panel(r.provider, `<p><code>${r.id}</code></p><p class="desc">${r.family} · ${r.region}</p><div class="row">${tag(paused.has(r.id) ? "Paused" : "Available")}${btn(paused.has(r.id) ? "Resume" : "Pause", "pause", r.id)}</div>`)).join("")}</div>`;
}
function catalog() {
  return panel(
    "Bindings",
    `${field("Filter by operation", "operation", ["All", ...Object.keys(plans)])}<div id="models"></div>`,
  );
}
function models() {
  const op = $("#operation").value;
  $("#models").innerHTML = table(
    ["Model", "Adapter", "Operations", "Evidence"],
    routes
      .filter((r) => op === "All" || r.ops.includes(op))
      .map((r) => [
        btn(r.model, "model", r.id, "link"),
        r.family,
        r.ops.join(" · "),
        tag("Fixture"),
      ]),
  );
}
function planView() {
  return `<div class="cards">${Object.entries(plans)
    .map(([op, ids]) =>
      panel(
        op,
        `<div class="eyebrow">Candidate order</div>${ids.map((id, i) => `<div class="row"><span class="num">${i + 1}. ${id}</span>${tag(paused.has(id) ? "Paused" : "Available")}</div>`).join("")}<p class="desc">Up to ${ids.length} upstream attempt${ids.length > 1 ? "s" : ""}.</p>${btn("Simulate plan", "plan", op, "link")}`,
      ),
    )
    .join("")}</div>`;
}
function simulator() {
  return `<div class="split">${panel("Request setup", `<div class="formgrid">${field("Operation", "sim-op", Object.keys(plans))}${field("Caller scope", "sim-caller", Object.keys(scope))}${field("Upstream scenario", "scenario", ["Success", "Primary refusal", "Privacy block", "Ambiguous outcome", "Partial stream"])}${btn("Run simulation →", "run", "", "primary")}</div>`)}${panel("Attempt sequence", `<div id="sequence" aria-live="polite" class="desc">Run a scenario to inspect its ordered attempts. Each simulation adds a trace to this workspace.</div>`)}</div>`;
}
function attemptView(t) {
  const served = t.attempts.find(([, status]) => status === "Served");
  return `<div class="row">${tag(t.outcome)}<code>${t.id}</code></div><p class="desc">Policy demo-v1 · ${t.op} plan · host priority order</p>${t.attempts.map(([id, s, why], i) => `<div class="row"><div><small>Candidate ${i + 1}</small><h3>${id}</h3><small>${why}</small></div>${tag(s)}</div>`).join("")}<p>${t.calls} upstream call${t.calls===1?"":"s"} · ${t.caller} scope</p><p class="desc">Completed route: ${served ? served[0] : "None"}</p>`;
}
function privacy() {
  return `<div class="split">${panel("Policy inspector", `<p>Test the reserved marker <code>DEMO_SECRET</code> against this synthetic rule. Use sample text only.</p><div class="formgrid">${field("Action on match", "action", ["Block", "Redact", "Monitor"])}<label>Sample payload<textarea id="payload">Summarize DEMO_SECRET for the operator.</textarea></label>${btn("Inspect sample", "inspect", "", "primary")}</div>`)}${panel("Inspection result", `<div id="inspection" aria-live="polite">Waiting for a sample.</div>`)}</div>`;
}
function access() {
  return panel(
    "Scope inspector",
    `<div class="controls">${field("Caller scope", "caller", Object.keys(scope))}</div><div id="grants"></div>`,
  );
}
function grants() {
  const who = $("#caller").value;
  $("#grants").innerHTML = table(
    ["Route", "Provider", "Permission"],
    routes.map((r) => [
      r.id,
      r.provider,
      tag(scope[who].includes(r.id) ? "Allowed" : "Blocked"),
    ]),
  );
}
function config() {
  return panel(
    "Operation bindings",
    `<p class="desc">Edit this preview subset of a standalone configuration. Validate before applying any production configuration.</p><label>Route draft<textarea id="draft" spellcheck="false"></textarea></label><div class="controls">${btn("Validate draft", "validate", "", "primary")}${btn("Load incompatible example", "invalid")}</div><div id="validation" role="status"></div>`,
  );
}
function health() {
  return panel(
    "Readiness checks",
    `<div id="healthdata"></div>`,
    btn("Run checks", "health"),
  );
}
function healthData() {
  const n = routes.filter((r) => !paused.has(r.id)).length;
  $("#healthdata").innerHTML = table(
    ["Check", "Evidence", "Status"],
    [
      [
        "Route availability",
        `${n} of 4 connections available`,
        tag(n ? "Ready" : "Unavailable"),
      ],
      ["Contract", "v1alpha1", tag("Fixture")],
      ["Provider network", "Offline preview", tag("Skipped")],
    ],
  );
}
const renders = {
  overview,
  traces,
  usage,
  connections,
  catalog,
  plans: planView,
  simulator,
  privacy,
  access,
  config,
  health,
};
function render(focus = false) {
  page = location.hash.slice(1);
  if (!Object.hasOwn(pages, page)) page = "overview";
  const [group, title, description] = pages[page];
  document.title = title + " · Dewee Router";
  $("#navigation").innerHTML = Object.entries(pages)
    .map(
      ([id, [g, t, , path]], i, list) =>
        `${!i || list[i - 1][1][0] !== g ? `<div class="group">${g}</div>` : ""}<a href="#${id}" ${page === id ? 'aria-current="page"' : ""}><svg aria-hidden="true" viewBox="0 0 24 24" class="icon"><path d="${path}"/></svg>${t}</a>`,
    )
    .join("");
  $("#content").innerHTML =
    `<div class="eyebrow">${group}</div><div class="intro"><div><h1>${title}</h1><p>${description}</p></div>${["overview", "usage", "traces"].includes(page) ? options() : ""}</div>${renders[page]()}`;
  if (page === "traces") traceResults();
  if (page === "catalog") models();
  if (page === "access") grants();
  if (page === "health") healthData();
  if (page === "config")
    $("#draft").value = JSON.stringify(
      routes.map(({ id, family, ops }) => ({ id, family, ops })),
      null,
      2,
    );
  if (focus) {
    $("#content").focus();
    window.scrollTo(0, 0);
  }
}

const viewStates = {
  Empty: "This view has no records in the selected workspace.",
  Loading: "Waiting for the operator service to return this view.",
  Denied: "Your operator identity lacks permission to read this view.",
  Failed: "The operator service could not load this view.",
  Stale: "Last successful demo snapshot · 12 minutes ago. Refresh to resume."
};
function showViewState(state) {
  $("#detail").close();
  render();
  if (state === "Ready") return;
  const intro = $(".intro");
  if (state !== "Stale") {
    while (intro.nextElementSibling) intro.nextElementSibling.remove();
  } else {
    $("#content").querySelectorAll("button, select, input, textarea").forEach(el => el.disabled = true);
  }
  intro.insertAdjacentHTML("afterend",panel(state,`<p role="status">${viewStates[state]}</p>`,btn("Restore demo view","restore")));
  document.querySelector('[data-action="restore"]').focus();
}
let timer;
function notify(s) {
  $("#notice").textContent = s;
  clearTimeout(timer);
  timer = setTimeout(() => ($("#notice").textContent = ""), 3000);
}
function modal(title, body) {
  $("#dialog-content").innerHTML = `<h2 id="dialog-title">${title}</h2>${body}`;
  $("#detail").showModal();
}
function validate() {
  const dst = $("#validation");
  try {
    const list = JSON.parse($("#draft").value);
    if (!Array.isArray(list) || !list.length)
      throw Error("Supply at least one route.");
    const ids = new Set(),
      allowed = {
        openai_compat: ["chat", "chat_stream", "embedding", "model_discovery"],
        systemone_jev: ["system_one"],
        systemone_clef: ["system_one"],
      };
    for (const r of list) {
      if (!r || typeof r.id !== "string" || !r.id.trim() || ids.has(r.id))
        throw Error("Each route requires a unique ID.");
      ids.add(r.id);
      if (
        !Object.hasOwn(allowed, r.family) ||
        !Array.isArray(r.ops) ||
        !r.ops.length ||
        r.ops.some((op) => !allowed[r.family].includes(op))
      )
        throw Error(`Incompatible operation or adapter on ${r.id}.`);
    }
    dst.className = "message";
    dst.textContent = `Valid bindings for ${ids.size} routes. Provider entitlement requires separate verification.`;
  } catch (e) {
    dst.className = "message error";
    dst.textContent = e.message;
  }
}
document.addEventListener("click", (e) => {
  const b = e.target.closest("[data-action]");
  if (!b) return;
  const { action: a, value: v } = b.dataset;
  if (a === "view-states") modal("Preview display states", `<p class="desc">Choose a state for this screen.</p><div class="controls">${["Ready", ...Object.keys(viewStates)].map(s=>btn(s,"set-state",s)).join("")}</div>`);
  if (a === "set-state") showViewState(v);
  if (a === "restore") render(true);
  if (a === "trace") {
    const t = logs.find((x) => x.id === v);
    modal("Request detail", attemptView(t));
  }
  if (a === "model") {
    const r = routes.find((x) => x.id === v);
    modal(
      "Model detail",
      `<p>${r.model} · ${r.provider}</p><div class="row"><span>Verification</span>${tag("Fixture")}</div><p>Operations: ${r.ops.join(", ")}. Live entitlement has not been tested in this preview.</p>`,
    );
  }
  if (a === "pause") {
    paused.has(v) ? paused.delete(v) : paused.add(v);
    render();
    document.querySelector(`[data-value="${v}"]`)?.focus();
    notify("Connection availability updated");
  }
  if (a === "run") {
    const op = $("#sim-op").value,
      s = $("#scenario").value;
    if (s === "Partial stream" && op !== "chat_stream") {
      $("#sequence").textContent =
        "Choose chat_stream to simulate partial output.";
      return;
    }
    const t = buildTrace(op, s, $("#sim-caller").value);
    logs.unshift(t);
    $("#sequence").innerHTML = attemptView(t);
  }
  if (a === "plan") {
    location.hash = "simulator";
    pendingOp = v;
  }
  if (a === "health") {
    healthData();
    notify("Local readiness checks completed");
  }
  if (a === "invalid")
    $("#draft").value = JSON.stringify(
      [{ id: "vector-local", family: "systemone_jev", ops: ["embedding"] }],
      null,
      2,
    );
  if (a === "validate") validate();
  if (a === "inspect") {
    const txt = $("#payload").value,
      mode = $("#action").value,
      matched = txt.includes("DEMO_SECRET");
    $("#inspection").textContent = !txt.trim()
      ? "Enter sample text."
      : !matched
        ? "Allowed · No marker matched."
        : mode === "Block"
          ? "Blocked · 1 rule matched. No upstream call."
          : mode === "Redact"
            ? "Redacted · " + txt.replaceAll("DEMO_SECRET", "[redacted]")
            : "Monitor · Marker matched. Audit contains the rule ID only.";
  }
  if (a === "export") {
    const rows = slice().map((t) => {
      const priced =
        ["Served", "Fallback"].includes(t.outcome) && t.op !== "system_one";
      return [
        t.id,
        t.op,
        t.outcome,
        t.calls,
        priced ? 2000 : "",
        priced && t.op.startsWith("chat") ? 128 : "",
        priced ? "demo_estimate" : "unknown",
      ].join(",");
    });
    const blob = new Blob(
        [
          "request,operation,outcome,upstream_calls,cost_usd_micros,prefix_read_tokens,provenance\n" +
            rows.join("\n"),
        ],
        { type: "text/csv" },
      ),
      url = URL.createObjectURL(blob),
      l = document.createElement("a");
    l.href = url;
    l.download = "dewee-demo-usage.csv";
    l.click();
    setTimeout(() => URL.revokeObjectURL(url), 500);
  }
});
document.addEventListener("change", (e) => {
  if (e.target.id === "range") {
    range = Number(e.target.value);
    render();
    $("#range").focus();
  }
  if (e.target.id === "operation") models();
  if (e.target.id === "caller") grants();
  if (e.target.id === "filter") traceResults();
});
document.addEventListener("input", (e) => {
  if (e.target.id === "query") traceResults();
});
$("#menu").onclick = () =>
  $("#menu").setAttribute(
    "aria-expanded",
    String($("#sidebar").classList.toggle("open")),
  );
let pendingOp = "";
window.addEventListener("hashchange", () => {
  $("#sidebar").classList.remove("open");
  $("#menu").setAttribute("aria-expanded", "false");
  render(true);
  if (pendingOp && page === "simulator") {
    $("#sim-op").value = pendingOp;
    pendingOp = "";
  }
});
render();
