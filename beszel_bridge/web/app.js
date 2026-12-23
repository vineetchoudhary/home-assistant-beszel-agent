"use strict";

const $ = (selector, root = document) => root.querySelector(selector);
const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];
const esc = value => String(value ?? "").replace(/[&<>"']/g, char => ({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[char]));
const clone = value => structuredClone(value);
const lines = value => String(value || "").split(/\r?\n/).map(s => s.trim()).filter(Boolean);
const list = value => String(value || "").split(/[\s,]+/).map(s => s.trim()).filter(Boolean);
const titleCase = value => String(value || "").replace(/_/g, " ").replace(/^./, c => c.toUpperCase());
const validTime = value => value && !String(value).startsWith("0001-") && Number.isFinite(Date.parse(value));
const timeText = value => validTime(value) ? new Date(value).toLocaleString() : "Not received";
const ago = value => {
  if (!validTime(value)) return "Waiting for first sync";
  const seconds = Math.max(0, Math.floor((Date.now() - Date.parse(value)) / 1000));
  return seconds < 60 ? `${seconds}s ago` : seconds < 3600 ? `${Math.floor(seconds / 60)}m ago` : `${Math.floor(seconds / 3600)}h ago`;
};
const duration = value => value >= 86400 ? `${Math.round(value / 86400 * 10) / 10} days` : value >= 3600 ? `${Math.round(value / 3600 * 10) / 10} hours` : `${value}s`;
let session, saved, state, draft, page = "overview", dirty = false, busy = false;
let readingFilter = {system:"", search:"", status:"all", limit:150};
let modalContext = null, toastTimer, polling, pollPending = false, accessMode = "ingress";
const importNoticeText = "Your existing settings were imported. Manage all Bridge settings here from now on.";
const importNoticeKey = "beszel-bridge-import-notice-seen";
let importNoticeSeen = false;
try { importNoticeSeen = localStorage.getItem(importNoticeKey) === "1"; } catch { /* Keep the once-per-visit fallback when storage is unavailable. */ }
const content = $("#content"), modal = $("#modal");

async function api(path, options = {}) {
  const response = await fetch(`api/${path}`, {cache:"no-store", ...options, headers:{...(options.body ? {"Content-Type":"application/json", "X-CSRF-Token":session?.csrf || ""} : {}), ...options.headers}});
  const result = await response.json().catch(() => ({error:`The Bridge returned HTTP ${response.status}. Reload the interface.`}));
  if (response.status === 401 && result.code === "login_required") showLogin();
  if (!response.ok) throw Object.assign(new Error(result.error || "Request failed"), {code:result.code, status:response.status, fields:result.fields || {}});
  return result;
}

function toast(message, error = false) {
  const el = $("#toast"); el.textContent = message; el.className = error ? "error" : ""; el.hidden = false;
  clearTimeout(toastTimer); toastTimer = setTimeout(() => { el.hidden = true; }, error ? 9000 : 4500);
}

function profile(id) { return session.profiles.find(p => p.id === id) || session.profiles.find(p => p.id === "full"); }
function effectiveProfile(c) { return c.profile || (c.metrics?.length ? "custom" : "full"); }
function familyName(id) { return session.families.find(f => f.id === id)?.name || session.metrics.find(f => f.id === id)?.name || titleCase(id); }
function grouped(c, family) { return c.grouping?.[family] ?? c.group_entities; }
function icon(name) {
  const paths = {
    server:'<rect x="3" y="3" width="18" height="7" rx="2"/><rect x="3" y="14" width="18" height="7" rx="2"/><path d="M7 6.5h.01M7 17.5h.01"/>',
    activity:'<path d="M3 12h4l3-8 4 16 3-8h4"/>',
    plug:'<path d="M9 3v4m6-4v4M7 7h10v4a5 5 0 0 1-10 0V7Zm5 9v5"/>',
    sliders:'<path d="M4 21v-7m0-4V3m8 18v-9m0-4V3m8 18v-5m0-4V3M1 14h6m2-6h6m2 8h6"/>',
    clock:'<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
    alert:'<path d="M10.3 3.8 2.4 18a2 2 0 0 0 1.7 3h15.8a2 2 0 0 0 1.7-3L13.7 3.8a2 2 0 0 0-3.4 0Z"/><path d="M12 8v5m0 4h.01"/>',
    refresh:'<path d="M20 7v5h-5M4 17v-5h5"/><path d="M6 7a7 7 0 0 1 12-1l2 3M4 15l2 3a7 7 0 0 0 12-1"/>',
    layers:'<path d="m12 3 10 5-10 5L2 8l10-5Zm-10 9 10 5 10-5M2 16l10 5 10-5"/>',
    arrow:'<path d="M5 12h14m-5-5 5 5-5 5"/>',
    download:'<path d="M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5"/>'
  };
  return `<svg class="icon" aria-hidden="true" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">${paths[name] || paths.activity}</svg>`;
}
function badge(text, color = "neutral") { return `<span class="badge ${color}">${esc(text)}</span>`; }
function button(action, label, kind = "", extra = "") { return `<button type="button" class="button ${kind}" data-action="${action}" ${extra}>${label}</button>`; }
function notice(text, title = "", warning = false) { return `<div class="notice ${warning ? "warning" : ""}">${title ? `<strong>${esc(title)}</strong>` : ""}<p>${esc(text)}</p></div>`; }
function settingsNotice() {
  if (!state.notice) return "";
  if (state.notice !== importNoticeText) return notice(state.notice);
  return importNoticeSeen ? "" : `<div class="notice" data-import-notice><p>${esc(state.notice)}</p></div>`;
}
function heading(eyebrow, title, description, actions = "") { return `<div class="page-heading"><div><div class="eyebrow">${eyebrow}</div><h1>${title}</h1><p>${description}</p></div>${actions ? `<div class="actions">${actions}</div>` : ""}</div>`; }
function panel(title, subtitle, body, action = "") { return `<section class="panel"><div class="panel-header"><div><h2>${title}</h2>${subtitle ? `<p>${subtitle}</p>` : ""}</div>${action}</div>${body}</section>`; }
function needsAttention(e) { return !e.available && !["grouped","profile_filtered","component_filtered","system_filtered"].includes(e.code); }

function updateChrome() {
  const status = $("#bridge-status");
  const healthy = state.configured && !state.paused && state.health.hub_connected && state.health.mqtt_connected;
  const label = !state.configured ? "Setup required" : state.paused ? "Monitoring paused" : healthy ? "Bridge online" : "Waiting for connection";
  status.className = `badge ${healthy ? "green" : "amber"}`; status.textContent = label;
  $("#refresh-button").hidden = !state.configured || state.paused;
  $("#nav-count").textContent = state.systems.length;
  $("#last-updated").textContent = state.health.last_sync ? `Last sync ${ago(state.health.last_sync)}` : "";
  $("#version").textContent = `v${session.version}`;
  document.title = page === "overview" ? "Home Assistant Bridge" : `${page === "readings" ? "Reading status" : titleCase(page)} / Home Assistant Bridge`;
  $$("[data-page]").forEach(el => el.classList.toggle("active", el.dataset.page === page));
}

function render() {
  if (!state.configured) page = "settings";
  if (page === "systems") page = "overview";
  document.body.classList.toggle("setup-mode", !state.configured);
  updateChrome();
  if (page === "settings") {
    content.innerHTML = settingsPage();
    if ($("[data-import-notice]",content)) {
      importNoticeSeen = true;
      try { localStorage.setItem(importNoticeKey,"1"); } catch { /* In-memory tracking still prevents repeated notices on this visit. */ }
    }
    return;
  }
  content.innerHTML = `<div class="bridge-content">${page === "readings" ? readingsPage() : overviewPage()}</div>`;
}

function overviewPage() {
  const c = saved.config, systems = state.systems;
  const connected = (label, address, ok) => `<div class="connection-row"><span class="connection-icon">${icon(label === "Beszel Hub" ? "server" : "plug")}</span><div class="connection-text"><strong>${label}</strong><p>${esc(address)}</p></div>${badge(ok ? "Connected" : "Waiting",ok ? "green" : "amber")}</div>`;
  let html = "";
  if (state.paused) html += notice("Resume to send readings to Home Assistant.","Monitoring paused",true) + `<div class="section-gap">${button("resume","Resume monitoring","primary")}</div>`;
  else if (state.health.error) html += notice(state.health.error,"Connection needs attention",true);
  html += panel("Connections","",`<div class="panel-body connection-grid">${connected("Beszel Hub",c.hub_url,state.health.hub_connected)}${connected("MQTT broker",c.mqtt_source === "supervisor" ? "Home Assistant broker" : `${c.mqtt_host}:${c.mqtt_port}`,state.health.mqtt_connected)}</div>`);
  html += panel("Systems",`${systems.filter(s => s.enabled).length} monitored · ${profile(effectiveProfile(c)).name} by default`,systemTable(systems));
  html += `<p class="help bridge-help">Missing a reading? <a href="#readings">Check reading status</a></p>`;
  return html;
}

function systemTable(systems) {
  if (!systems.length) return `<div class="empty"><h2>Waiting for systems</h2><p>Systems shared with your Hub account will appear here.</p></div>`;
  return `<div class="table-wrap system-table"><table><thead><tr><th>System</th><th>Status</th><th>Profile</th><th></th></tr></thead><tbody>${systems.map(s => `<tr><td><div class="system-name"><span class="system-icon">${icon("server")}</span><strong>${esc(s.name)}</strong></div></td><td>${badge(!s.enabled ? "Excluded" : s.status === "up" ? "Online" : titleCase(s.status),!s.enabled ? "neutral" : s.status === "up" ? "green" : "amber")}</td><td class="cell-muted">${esc(profile(s.profile).name)}</td><td class="right">${button("system","Edit","small",`data-system="${esc(s.id)}" aria-label="Edit ${esc(s.name)}"`)}</td></tr>`).join("")}</tbody></table></div>`;
}


function reasonBadge(e) {
  const labels = {available:"Available", stale:"Stale", grouped:"Grouped", profile_filtered:"Profile filter", component_filtered:"Component filter", system_filtered:"Excluded", system_offline:"System offline", invalid_timestamp:"Invalid timestamp", clock_difference:"Clock difference", not_reported:"Not reported", mqtt_disconnected:"MQTT offline", hub_disconnected:"Hub offline", permission_denied:"Permission denied", unsupported:"Unsupported", fetch_failed:"Source error", publish_failed:"Publish failed", setup_required:"Setup required", paused:"Paused", system_missing:"Not in inventory"};
  return badge(labels[e.code] || titleCase(e.code), e.available ? "green" : e.code === "grouped" ? "blue" : ["profile_filtered","component_filtered","system_filtered"].includes(e.code) ? "neutral" : "amber");
}

function readingRows() {
  const query = readingFilter.search.toLowerCase();
  const all = state.systems.filter(s => !readingFilter.system || s.id === readingFilter.system).flatMap(s => (s.entities || []).map(e => ({...e, system:s.name, systemID:s.id})));
  const filtered = all.filter(e => (!query || `${e.name} ${e.key} ${e.system} ${e.reason}`.toLowerCase().includes(query)) && (readingFilter.status === "all" || (readingFilter.status === "attention" ? needsAttention(e) : readingFilter.status === "filtered" ? e.code.endsWith("_filtered") : e.code === readingFilter.status)));
  const rows = filtered.slice(0,readingFilter.limit).map(e => `<tr class="reading-row" data-action="reading-detail" data-system="${esc(e.systemID)}" data-key="${esc(e.key)}" tabindex="0" role="button" aria-expanded="false" aria-label="Explain ${esc(e.name)}"><td class="reading-name"><strong>${esc(e.name)}${e.optional ? `<span class="optional-label">OPTIONAL IN HA</span>` : ""}</strong><small>${esc(e.system)} · ${esc(familyName(e.family))}</small></td><td class="reading-value">${e.value ? esc(e.value) + (e.unit ? ` <span class="muted">${esc(e.unit)}</span>` : "") : "<span class=muted>—</span>"}</td><td>${reasonBadge(e)}</td><td class="cell-muted no-wrap">${ago(e.source_timestamp)}</td><td class="right cell-muted">⌄</td></tr>`).join("");
  return {rows:rows || `<tr><td colspan="5"><div class="empty"><h2>No matching readings</h2><p>Try another system or filter. Families without capability evidence appear as collection notices above.</p></div></td></tr>`, count:filtered.length};
}

function readingPagination(count) {
  return `<span id="reading-count">${Math.min(readingFilter.limit,count)} of ${count} readings</span>${count > readingFilter.limit ? button("load-readings","Show more","small") : "<span>Availability here describes the Bridge source</span>"}`;
}

function readingsPage() {
  const issues = state.systems.filter(s => !readingFilter.system || s.id === readingFilter.system).flatMap(s => (s.issues || []).map(i => ({...i, system:s.name})));
  const r = readingRows();
  return `<a class="back-link" href="#overview">← Bridge</a>` + heading("", "Reading status", "Select a reading to see why it is unavailable.", `<a class="button" href="api/diagnostics" download>${icon("download")} Download diagnostics</a>`) + `<div class="toolbar"><input id="reading-search" type="search" placeholder="Search readings, systems or reasons…" aria-label="Search readings" value="${esc(readingFilter.search)}"><select id="reading-system" aria-label="Filter system"><option value="">All systems</option>${state.systems.map(s => `<option value="${esc(s.id)}" ${readingFilter.system === s.id ? "selected" : ""}>${esc(s.name)}</option>`).join("")}</select><select id="reading-status" aria-label="Filter availability">${[["all","All readings"],["attention","Need attention"],["available","Available"],["filtered","Filtered out"],["grouped","Grouped"]].map(([v,l]) => `<option value="${v}" ${readingFilter.status === v ? "selected" : ""}>${l}</option>`).join("")}</select></div>${issues.length ? `<div class="issue-grid">${issues.map(i => `<div class="issue-card"><strong>${esc(i.system)} · ${esc(familyName(i.family))}</strong><p>${esc(i.message)}</p></div>`).join("")}</div>` : ""}${panel("Source readings", "Click a reading for its source timestamp and availability explanation", `<div class="table-wrap"><table><thead><tr><th>Reading</th><th>Latest value</th><th>Source availability</th><th>Source age</th><th></th></tr></thead><tbody id="reading-body">${r.rows}</tbody></table></div><div class="table-footer" id="reading-pagination">${readingPagination(r.count)}</div>`)}<p class="help section-gap">“Optional in HA” means the entity is disabled by default in Home Assistant. This view does not read your Home Assistant entity registry or its current enable state. Grouped readings are attributes of a status entity.</p>`;
}

function field(name, label, help = "", type = "text", full = false, config = draft) {
  const value = name === "detail_stale_after" && !config[name] ? 172800 : config[name] ?? "";
  const passwordSet = name === "hub_password" ? saved.hub_password_set : name === "home_assistant_token" ? saved.home_assistant_token_set : saved.mqtt_password_set;
  const attributes = type === "number" ? ({mqtt_port:'min="1" max="65535"',poll_interval:'min="15" max="300"',stale_after:'min="0" max="86400"',detail_stale_after:'min="3600" max="31536000"',history_retention_days:'min="0" max="365"'}[name] || "") : "";
  return `<div class="field ${full ? "full" : ""}"><label for="f-${name}">${label}</label><input id="f-${name}" name="${name}" type="${type}" value="${esc(value)}" ${attributes} ${type === "password" ? `autocomplete="new-password" placeholder="${passwordSet ? "Saved password · leave blank to keep" : "Enter password"}"` : type === "email" ? 'autocomplete="username"' : 'autocomplete="off"'}>${help ? `<p class="help">${help}</p>` : ""}</div>`;
}
function check(name, label, help, checked) { return `<div class="check-row"><input id="f-${name}" name="${name}" type="checkbox" ${checked ? "checked" : ""}><label for="f-${name}">${label}<p>${help}</p></label></div>`; }
function selectField(name,label,options,help="", config=draft) { return `<div class="field"><label for="f-${name}">${label}</label><select name="${name}" id="f-${name}">${options.map(([v,l]) => `<option value="${esc(v)}" ${String(config[name] ?? "") === String(v) ? "selected" : ""}>${esc(l)}</option>`).join("")}</select>${help ? `<p class="help">${help}</p>` : ""}</div>`; }

function connectionsForm() {
  return `<section class="form-section"><div class="section-intro"><h2>Beszel Hub</h2></div><div class="form-grid">${field("hub_url","Hub URL","For example, http://192.168.1.10:8090.","url",true)}${field("hub_email","Email","","email")}${field("hub_password","Password","","password")}</div></section><section class="form-section"><div class="section-intro"><h2>MQTT broker</h2><p>Use the same broker as Home Assistant.</p></div>${accessMode === "ingress" ? `<div class="form-grid">${selectField("mqtt_source","Broker",[["supervisor","Use Home Assistant broker"],["manual","Enter broker details"]])}</div>` : '<input type="hidden" name="mqtt_source" value="manual">'}<div id="manual-mqtt" ${accessMode !== "standalone" && draft.mqtt_source !== "manual" ? "hidden" : ""}><div class="form-grid">${field("mqtt_host","Host")}${field("mqtt_port","Port","","number")}${field("mqtt_username","Username")}${field("mqtt_password","Password","","password")}</div><div class="check-list">${check("mqtt_tls","Use TLS","Usually uses port 8883.",draft.mqtt_tls)}</div></div></section>`;
}

function customMetrics(c, name = "metric") {
  return `<div class="custom-grid">${session.families.map(f => `<label><input type="checkbox" data-${name}="${f.id}" ${(c.metrics || []).includes(f.id) ? "checked" : ""}>${esc(f.name)}</label>`).join("")}</div><details class="custom-metrics"><summary>Individual original readings</summary><p class="help">Choose individual readings for a narrower selection than a whole family.</p><div class="custom-grid">${session.metrics.map(f => `<label><input type="checkbox" data-${name}="${f.id}" ${(c.metrics || []).includes(f.id) ? "checked" : ""}>${esc(f.name)}</label>`).join("")}</div></details>`;
}

function filterEditor(filters, scope = "global") {
  filters ||= {};
  return `<div class="filter-editor" data-filter-scope="${scope}"><p>Match source names or component IDs. Use one pattern per line. <strong>*</strong> matches any characters and <strong>?</strong> matches one. Exclusions win. Names are case sensitive.</p><div class="filter-blocks">${Object.entries(filters).map(([family,f]) => `<div class="filter-block" data-filter-family="${esc(family)}"><div class="filter-heading"><strong>${esc(familyName(family))}</strong>${button("remove-filter",scope === "system" ? "Use default filter" : "Remove", "small")}</div><div class="filter-fields"><div><label>Include patterns</label><textarea data-filter-include aria-label="${esc(familyName(family))} include patterns" placeholder="Empty includes every component">${esc((f.include || []).join("\n"))}</textarea></div><div><label>Exclude patterns</label><textarea data-filter-exclude aria-label="${esc(familyName(family))} exclude patterns" placeholder="Example: veth*">${esc((f.exclude || []).join("\n"))}</textarea></div></div>${scope === "system" ? "<p class=help>This family overrides its default filter. Both fields empty allows every component.</p>" : ""}</div>`).join("")}</div><div class="inline-add"><select data-filter-add aria-label="Choose component family"><option value="">Choose a component family…</option>${session.families.filter(f => !filters[f.id] && !["memory","swap","uptime_human","system_info","package_updates","alerts","smart_attributes"].includes(f.id)).map(f => `<option value="${f.id}">${esc(f.name)}</option>`).join("")}</select>${button("add-filter","Add filter","small")}</div></div>`;
}

function monitoringForm() {
  return `<section class="form-section"><div class="section-intro"><h2>Readings</h2></div><div class="form-grid">${selectField("profile","Monitoring profile",session.profiles.map(p => [p.id,p.id === "essentials" ? "Essentials (recommended)" : p.name]),`<span id="profile-description">${esc(profile(effectiveProfile(draft)).description)}</span>`,{profile:effectiveProfile(draft)})}</div><div id="custom-selection" ${effectiveProfile(draft) !== "custom" ? "hidden" : ""}>${customMetrics(draft)}<p class="help panel-body">Select no readings to publish only system status.</p></div></section>`;
}

function advancedForm() {
  const section = (title, body) => `<details class="advanced-section"><summary>${title}</summary><div class="advanced-body">${body}</div></details>`;
  return section("Certificates and saved credentials",`<div class="form-grid">${field("hub_ca_file","Hub CA certificate","Optional PEM file under /ssl.","text",true)}${field("mqtt_ca_file","MQTT CA certificate","Optional PEM file under /ssl.","text",true)}</div><div class="check-list">${check("clear_mqtt_password","Clear saved MQTT password","For a broker with no password.",draft.clear_mqtt_password)}</div>`)
    + (accessMode === "standalone" || draft.home_assistant_url || draft.home_assistant_ca_file || saved.home_assistant_token_set ? section("Home Assistant API (optional)",`<p class="help panel-body">Only needed to enable existing optional entities or manage their history.</p><div class="form-grid">${field("home_assistant_url","Home Assistant URL","For example, http://homeassistant:8123.","url",true)}${field("home_assistant_token","Access token","Use an administrator’s long-lived access token.","password",true)}${field("home_assistant_ca_file","CA certificate","Optional PEM file under /ssl.","text",true)}</div><div class="check-list">${check("clear_home_assistant_token","Clear saved access token","Also clear the URL and CA file to disconnect.",draft.clear_home_assistant_token)}</div>`) : "")
    + section("Entity options and history",`<div class="check-list">${check("enable_all_entities","Enable optional entities","Entities you disabled yourself stay disabled.",draft.enable_all_entities)}${["smart","containers","services"].map(f => check(`group-${f}`,`Group ${familyName(f)} details`,"Keep details as attributes of one status entity.",grouped(draft,f))).join("")}</div><div class="form-grid">${field("history_retention_days","History retention (days)","0 uses Home Assistant’s default. 1–365 permanently deletes older Bridge history.","number")}</div>`)
    + section("Component filters",filterEditor(draft.component_filters))
    + section("Publishing and freshness",`<div class="check-list">${check("publish_only_changes","Publish only changed readings","Reduces repeated MQTT messages and history writes.",draft.publish_only_changes)}</div><div class="form-grid">${field("poll_interval","Update interval (seconds)","15–300. Default: 30.","number")}${field("stale_after","Reading expiry (seconds)","0 chooses automatically.","number")}${field("detail_stale_after","Detail expiry (seconds)","Default: 172800 (48 hours).","number")}</div>`)
    + section("System selection by ID",`<p class="help panel-body">You can usually select systems with Edit on the Bridge page.</p><div class="form-grid"><div class="field"><label for="include-systems">Include system IDs</label><textarea id="include-systems" name="include_systems" placeholder="Empty includes all systems">${esc((draft.include_systems || []).join("\n"))}</textarea></div><div class="field"><label for="exclude-systems">Exclude system IDs</label><textarea id="exclude-systems" name="exclude_systems">${esc((draft.exclude_systems || []).join("\n"))}</textarea></div></div>`)
    + section("Combined disk totals",`<p class="help panel-body">Exclude duplicate filesystems from combined capacity totals.</p><div class="panel-body" id="aggregate-editor">${aggregateEditor()}</div>`)
    + section("MQTT discovery",`<div class="form-grid">${field("discovery_prefix","Discovery prefix")}${field("ha_status_topic","Home Assistant status topic")}</div>`)
    + section("Troubleshooting and maintenance",`<div class="panel-body"><div class="actions"><a class="button" href="#readings">Check reading status</a><a class="button" href="api/diagnostics" download>Download diagnostics</a>${button(state.paused ? "resume" : "pause",state.paused ? "Resume monitoring" : "Pause monitoring")}</div><p class="help section-gap">Diagnostics leave out private connection and reading details.</p><div class="maintenance-danger">${button("cleanup","Remove Bridge discovery","danger")}<p class="help">Removes this Bridge’s MQTT entities and pauses monitoring. Resume to add them again.</p></div></div>`);
}

function aggregateEditor() {
  const exclusions = draft.disk_aggregate_exclude || [];
  return exclusions.map((ex,i) => `<div class="filter-block" data-aggregate="${i}"><div class="filter-fields"><div><label>System ID</label><input data-aggregate-system value="${esc(ex.system)}" list="system-ids" placeholder="15-character Hub ID"></div><div><label>Filesystem source key</label><input data-aggregate-filesystem value="${esc(ex.filesystem)}" placeholder="root or source key"></div></div>${button("remove-aggregate","Remove","link",`data-index="${i}"`)}</div>`).join("") + `<datalist id="system-ids">${state.systems.map(s => `<option value="${esc(s.id)}">${esc(s.name)}</option>`).join("")}</datalist>${button("add-aggregate","Add exclusion","small")}`;
}

function settingsPage() {
  if (!draft) draft = clone(saved.config);
  const setup = !state.configured;
  return `<section class="panel simple-settings">${heading("",setup ? "Set up Bridge" : "Settings",setup ? "Connect your Beszel Hub to Home Assistant." : "Connections and what to monitor.")}${settingsNotice()}<form id="settings-form" novalidate>${connectionsForm()}${monitoringForm()}<details class="advanced-settings"><summary>Advanced</summary>${advancedForm()}</details><div class="connection-test"><div class="actions">${button("test-connections","Test connections")}<span class="help">Checks without saving.</span></div><div id="test-results" class="test-results" hidden></div></div><div class="form-footer"><p id="save-hint">${dirty ? "You have unsaved changes" : "Blank passwords keep the saved values"}</p><div class="actions">${button("discard","Discard","",dirty ? "" : "hidden")}<button class="button primary" type="submit">${setup ? "Connect" : "Save changes"}</button></div></div></form></section>`;
}


function captureFilters(root) {
  const result = {};
  $$("[data-filter-family]",root).forEach(block => { result[block.dataset.filterFamily] = {include:lines($("[data-filter-include]",block).value),exclude:lines($("[data-filter-exclude]",block).value)}; });
  return result;
}

function captureDraft() {
  const form = $("#settings-form"); if (!form) return;
  $$("input[name], select[name], textarea[name]",form).forEach(el => {
    if (el.name.startsWith("group-")) { (draft.grouping ||= {})[el.name.slice(6)] = el.checked; return; }
    if (el.type === "radio") { if (el.checked) draft[el.name] = el.value; return; }
    draft[el.name] = el.type === "checkbox" ? el.checked : el.type === "number" ? Number(el.value) : ["include_systems","exclude_systems"].includes(el.name) ? list(el.value) : el.value;
  });
  if ($("[data-metric]",form)) draft.metrics = $$("[data-metric]:checked",form).map(el => el.dataset.metric);
  if ($("[data-filter-scope=global]",form)) draft.component_filters = captureFilters($("[data-filter-scope=global]",form));
  if ($("#aggregate-editor",form)) draft.disk_aggregate_exclude = $$("[data-aggregate]",form).map(block => ({system:$("[data-aggregate-system]",block).value.trim(),filesystem:$("[data-aggregate-filesystem]",block).value.trim()}));
}

function markDirty() {
  dirty = true;
  $("#save-hint").textContent = "You have unsaved changes";
  $('[data-action="discard"]').hidden = false;
  $("#test-results").hidden = true;
}
function requestFor(config) {
  const c = clone(config), clear = !!c.clear_mqtt_password, clearHA = !!c.clear_home_assistant_token;
  delete c.clear_mqtt_password; delete c.clear_home_assistant_token;
  const request = {revision:saved.revision,config:c};
  // Omitted optional flags also work with older running Bridge versions.
  if (clear) request.clear_mqtt_password = true;
  if (clearHA) request.clear_home_assistant_token = true;
  return request;
}


function clearFormErrors(form) {
  if (!form) return;
  $$(".form-error,.field-error",form).forEach(el => el.remove());
  $$("[aria-invalid]",form).forEach(el => { el.removeAttribute("aria-invalid"); el.removeAttribute("aria-describedby"); });
}


function lockForm(form) {
  const controls = $$("input,select,textarea,button",form).map(el => ({el,disabled:el.disabled}));
  controls.forEach(({el}) => { el.disabled = true; });
  return () => controls.forEach(({el,disabled}) => { el.disabled = disabled; });
}

function validateNumbers(form) {
  if (!form) return;
  for (const el of $$("input[type=number]",form)) {
    if (el.closest("[hidden]") || (el.value === "" && !el.validity.badInput)) continue;
    const label = $("label",el.closest(".field"))?.textContent || "This setting";
    const value = Number(el.value);
    let message;
    if (el.validity.badInput || !Number.isSafeInteger(value)) message = `${label} must be a whole number.`;
    else if (el.min !== "" && value < Number(el.min)) message = `${label} must be at least ${el.min}.`;
    else if (el.max !== "" && value > Number(el.max)) message = `${label} must be no more than ${el.max}.`;
    if (message) throw Object.assign(new Error(message),{fields:{[el.name]:message}});
  }
  for (const el of $$("input[type=url],input[type=email]",form)) {
    if (el.closest("[hidden]") || !el.validity.typeMismatch) continue;
    const label = $("label",el.closest(".field"))?.textContent || "This setting";
    const message = el.type === "email" ? `${label} must be a valid email address.` : `${label} must be a valid URL, including http:// or https://.`;
    throw Object.assign(new Error(message),{fields:{[el.name]:message}});
  }
}

function formField(form, field) {
  field = field.replace(/^config\./,"");
  const system = form.id === "system-form";
  if (field.startsWith("system_rules.")) { if (!system) return null; field = field.split(".").slice(2).join("."); }
  if (system && field === "profile") field = "system-profile";
  const input = $$("[name]",form).find(el => el.name === field);
  if (input) return input;
  if (field.startsWith("component_filters")) {
    const parts = field.split("."), root = $("[data-filter-scope]",form);
    const block = $$("[data-filter-family]",root).find(el => el.dataset.filterFamily === parts[1]) || root;
    return $(parts[2] === "exclude" ? "[data-filter-exclude]" : "[data-filter-include]",block) || $("[data-filter-add]",root);
  }
  if (field.startsWith("grouping")) { const family = ["smart","containers","services"].includes(field.split(".")[1]) ? field.split(".")[1] : "smart"; return $(`[name="${system ? "system-group-" : "group-"}${family}"]`,form); }
  if (field.startsWith("disk_aggregate_exclude")) return $("[data-aggregate-system]",form) || $("[data-action=add-aggregate]",form);
  if (system && field === "excluded_components") return $("[data-component-id]",form);
  if (field === "metrics") return $(system ? "[name=system-profile]" : "[name=profile]",form);
  if (field === "system_rules") return $(system ? "[name=system-profile]" : "[name=include_systems]",form);
  return null;
}

function showFormError(err, form) {
  if (!form) { toast(err.message,true); return; }
  clearFormErrors(form);
  const summary = document.createElement("div");
  summary.className = "form-error"; summary.setAttribute("role","alert"); summary.tabIndex = -1;
  summary.textContent = err.message;
  ($(".modal-body",form) || form).prepend(summary);
  let first;
  let fields = Object.entries(err.fields || {});
  // Earlier Bridge versions return the setting name in the message only.
  if (!fields.length) {
    const field = $$("[name]",form).find(el => err.message.includes(el.name));
    if (field) {
      const label = $("label",field.closest(".field") || field.parentElement)?.textContent;
      const message = label ? err.message.replaceAll(field.name,label) : err.message;
      summary.textContent = message; fields = [[field.name,message]];
    }
  }
  for (const [field,message] of fields) {
    const el = formField(form,field); if (!el) continue;
    for (let ancestor = el.parentElement; ancestor; ancestor = ancestor.parentElement) {
      if (ancestor.tagName === "DETAILS") ancestor.open = true;
    }
    const hint = document.createElement("p");
    hint.className = "field-error"; hint.id = `field-error-${form.id}-${form.querySelectorAll(".field-error").length}`;
    hint.textContent = message;
    el.setAttribute("aria-invalid","true"); el.setAttribute("aria-describedby",hint.id);
    (el.closest(".field") || el.parentElement).append(hint);
    first ||= el;
  }
  const target = first || summary;
  target.focus({preventScroll:true}); target.scrollIntoView?.({block:"center",behavior:"smooth"});
}

// Each refusal that the owner can confirm names the request flag that accepts it.
const connectionConfirmations = {
  cleanup_required:["cleanup_previous","Update connection identity?","Remove previous discovery and apply"],
  previous_broker_unavailable:["forget_previous","Continue without the previous broker?","Apply without it"]
};
async function saveConfiguration(config) {
  const request = requestFor(config);
  for (;;) {
    try { return await api("settings",{method:"PUT",body:JSON.stringify(request)}); }
    catch (err) {
      const [flag,title,label] = connectionConfirmations[err.code] || [];
      if (!flag || request[flag]) throw err;
      if (!await confirmAction(title,err.message,label,true)) return null;
      request[flag] = true;
    }
  }
}

async function confirmAction(title, text, label = "Continue", danger = false) {
  return new Promise(resolve => {
    modalContext = {kind:"confirm", resolve};
    $("#modal-content").innerHTML = `<div class="modal-header"><div><h2>${esc(title)}</h2></div></div><div class="modal-body"><p>${esc(text)}</p></div><div class="modal-footer">${button("cancel-confirm","Cancel")}${button("accept-confirm",esc(label),danger ? "danger" : "primary")}</div>`;
    modal.showModal();
  });
}

function closeModal() { modal.close(); modalContext = null; }

function openSystem(id) {
  const system = state.systems.find(s => s.id === id); if (!system) return;
  const rule = clone(saved.config.system_rules?.[id] || {});
  modalContext = {kind:"system",system,rule};
  renderSystemModal(system);
  modal.showModal();
}

function renderSystemModal(system) {
  const rule = modalContext.rule;
  const components = (system.components || []).map(c => {
    const id = `${c.family}:${c.identity}`;
    const excluded = rule.excluded_components?.includes(id);
    return `<label class="component-row"><span><strong>${esc(c.name || c.identity)}</strong><small>${esc(familyName(c.family))}</small></span><input type="checkbox" data-component-id="${esc(id)}" ${excluded ? "" : "checked"} aria-label="Include ${esc(c.name || c.identity)} (${esc(familyName(c.family))})"></label>`;
  }).join("");
  $("#modal-content").innerHTML = `<form id="system-form" novalidate><div class="modal-header"><h2>${esc(system.name)}</h2>${button("close-modal","✕","small",'aria-label="Close system settings"')}</div><div class="modal-body"><div class="form-grid">${selectField("enabled","Monitor this system",[["","Use default"],["true","Yes"],["false","No"]],"",{enabled:rule.enabled === undefined ? "" : String(rule.enabled)})}${selectField("system-profile","Monitoring profile",[["","Use default profile"],...session.profiles.map(p => [p.id,p.name])],"",{"system-profile":rule.profile || ""})}</div><div id="system-custom" ${rule.profile !== "custom" ? "hidden" : ""}>${customMetrics(rule,"system-metric")}</div><details class="advanced-section"><summary>Choose components</summary><div class="advanced-body"><p class="help">Uncheck components to exclude them. Name filters still apply.</p><div class="component-list">${components || '<div class="empty"><p>Components appear after the first sync.</p></div>'}</div></div></details><details class="advanced-section"><summary>Advanced</summary><div class="advanced-body"><h3>Detail grouping</h3><div class="form-grid">${["smart","containers","services"].map(f => selectField(`system-group-${f}`,familyName(f),[["",`Use default (${grouped(saved.config,f) ? "grouped" : "separate"})`],["true","Group as attributes"],["false","Separate entities"]],"",{[`system-group-${f}`]:rule.grouping?.[f] === undefined ? "" : String(rule.grouping[f])})).join("")}</div><h3>Name filters</h3>${filterEditor(rule.component_filters,"system")}<p class="help">System ID: ${esc(system.id)}</p>${button("reset-system","Use all defaults","link")}</div></details></div><div class="modal-footer"><span class="modal-error" id="system-error"></span>${button("system-readings","Check readings","",`data-system="${esc(system.id)}"`)}<button class="button primary" type="submit">Save changes</button></div></form>`;
}

function captureSystem() {
  const form = $("#system-form"); if (!form || modalContext?.kind !== "system") return;
  const rule = modalContext.rule;
  const enabled = $("[name=enabled]",form).value;
  if (enabled === "") delete rule.enabled; else rule.enabled = enabled === "true";
  rule.profile = $("[name=system-profile]",form).value;
  rule.metrics = $$("[data-system-metric]:checked",form).map(el => el.dataset.systemMetric);
  rule.grouping = {};
  ["smart","containers","services"].forEach(f => { const v = $(`[name=system-group-${f}]`,form).value; if (v !== "") rule.grouping[f] = v === "true"; });
  rule.component_filters = captureFilters($("[data-filter-scope=system]",form));
  // Keep exclusions for components that are temporarily absent from the Hub.
  const visible = new Set($$("[data-component-id]",form).map(el => el.dataset.componentId));
  const excluded = (rule.excluded_components || []).filter(id => !visible.has(id));
  excluded.push(...$$("[data-component-id]:not(:checked)",form).map(el => el.dataset.componentId));
  if (excluded.length) rule.excluded_components = excluded;
  else delete rule.excluded_components;
}

async function maintenance(action) {
  if (dirty) { toast("Save or discard your pending settings before using maintenance.",true); return; }
  if (action === "cleanup" && !await confirmAction("Remove Bridge discovery?","This removes this Bridge’s MQTT entities and pauses monitoring. Recorded history stays in Home Assistant. Resume monitoring to discover the selected entities again.","Remove discovery and pause",true)) return;
  await api("maintenance",{method:"POST",body:JSON.stringify({revision:saved.revision,action})});
  saved = await api("settings"); state = await api("state"); draft = clone(saved.config); render();
  toast(action === "refresh" ? "A fresh sync has been requested." : action === "cleanup" ? "Bridge discovery removed. Monitoring is paused." : action === "pause" ? "Monitoring paused." : "Monitoring resumed.");
}

document.addEventListener("click", async event => {
  const target = event.target.closest("[data-action]"); if (!target || (busy && !["accept-confirm","cancel-confirm"].includes(target.dataset.action))) return;
  const action = target.dataset.action;
  let unlockForm = () => {};
  if (action === "accept-confirm" || action === "cancel-confirm") { const {resolve} = modalContext; closeModal(); resolve(action === "accept-confirm"); return; }
  try {
    if (action === "logout") {
      busy = true;
      if (dirty && !await confirmAction("Discard unsaved settings?","Sign out and discard your unsaved changes?","Sign out")) return;
      await api("logout",{method:"POST",body:"{}"}); showLogin();
    }
    else if (action === "search") { location.hash = "readings"; setTimeout(() => $("#reading-search")?.focus(),0); }
    else if (action === "discard") { draft = clone(saved.config); dirty = false; render(); }
    else if (action === "system") openSystem(target.dataset.system);
    else if (action === "system-readings") { readingFilter.system = target.dataset.system; closeModal(); location.hash = "readings"; }
    else if (action === "close-modal") closeModal();
    else if (action === "add-filter" || action === "remove-filter") {
      const root = target.closest("[data-filter-scope]"), scope = root.dataset.filterScope;
      if (scope === "global") captureDraft(); else captureSystem();
      const filters = scope === "global" ? (draft.component_filters ||= {}) : (modalContext.rule.component_filters ||= {});
      if (action === "add-filter") { const family = $("[data-filter-add]",root).value; if (!family) return; filters[family] = {include:[],exclude:[]}; }
      else delete filters[target.closest("[data-filter-family]").dataset.filterFamily];
      root.outerHTML = filterEditor(filters,scope); if (scope === "global") markDirty();
    }
    else if (action === "add-aggregate" || action === "remove-aggregate") { captureDraft(); draft.disk_aggregate_exclude ||= []; if (action === "add-aggregate") draft.disk_aggregate_exclude.push({system:state.systems[0]?.id || "",filesystem:""}); else draft.disk_aggregate_exclude.splice(Number(target.dataset.index),1); $("#aggregate-editor").innerHTML = aggregateEditor(); markDirty(); }
    else if (action === "reset-system") { modalContext.rule = {}; renderSystemModal(modalContext.system); }
    else if (["refresh","pause","resume","cleanup"].includes(action)) { busy = true; target.disabled = true; await maintenance(action); }
    else if (action === "test-connections") {
      $("#test-results").hidden = true;
      clearFormErrors($("#settings-form")); validateNumbers($("#settings-form"));
      captureDraft(); busy = true; target.disabled = true; target.textContent = "Testing…";
      unlockForm = lockForm($("#settings-form"));
      const result = await api("test",{method:"POST",body:JSON.stringify(requestFor(draft))});
      const el = $("#test-results"); el.hidden = false; el.innerHTML = Object.entries(result).map(([name,r]) => `<div class="test-result ${r.ok ? "" : "fail"}"><strong>${name === "hub" ? "Beszel Hub" : name === "home_assistant" ? "Home Assistant" : "MQTT"}: </strong>${esc(r.message)}</div>`).join("");
      target.textContent = "Test connections";
    }
    else if (action === "load-readings") { readingFilter.limit += 150; render(); }
    else if (action === "reading-detail") {
      const row = target.closest("tr");
      if (row.nextElementSibling?.classList.contains("reason-row")) { row.nextElementSibling.remove(); row.setAttribute("aria-expanded","false"); return; }
      const e = state.systems.find(s => s.id === target.dataset.system)?.entities.find(e => e.key === target.dataset.key); if (!e) return;
      row.setAttribute("aria-expanded","true");
      row.insertAdjacentHTML("afterend",`<tr class="reason-row"><td colspan="5"><div class="reading-detail"><div><h3>Why this status?</h3><p>${esc(e.reason)}</p>${e.related ? `<p>Parent entity: ${esc(e.related)}</p>` : ""}<code>${esc(e.code)}</code></div><div><h3>Source timestamp</h3><p>${esc(timeText(e.source_timestamp))}</p><p class="help">Freshness limit: ${duration(e.expiry)}</p></div><div><h3>Reading identifier</h3><p>${esc(e.key)}</p>${e.optional ? '<p class="help">Optional in Home Assistant by default. Enable it in the MQTT integration if needed.</p>' : ""}</div></div></td></tr>`);
    }
  } catch (err) { unlockForm(); if (action === "test-connections") { showFormError(err,$("#settings-form")); target.textContent = "Test connections"; } else toast(err.message,true); }
  finally { unlockForm(); busy = false; target.disabled = false; }
});

document.addEventListener("input", event => {
  if (event.target.closest("#settings-form")) markDirty();
  clearFormErrors(event.target.closest("form"));
  if (event.target.id === "reading-search") {
    readingFilter.search = event.target.value; readingFilter.limit = 150;
    const r = readingRows();
    $("#reading-body").innerHTML = r.rows;
    $("#reading-pagination").innerHTML = readingPagination(r.count);
  }
});

document.addEventListener("change", event => {
  const el = event.target;
  clearFormErrors(el.closest("form"));
  if (el.closest("#settings-form")) { markDirty(); if (el.name === "mqtt_source") $("#manual-mqtt").hidden = el.value !== "manual"; if (el.name === "profile") { $("#custom-selection").hidden = el.value !== "custom"; $("#profile-description").textContent = profile(el.value).description; } }
  if (el.name === "system-profile") $("#system-custom").hidden = el.value !== "custom";
  if (el.id === "reading-system" || el.id === "reading-status") { readingFilter[el.id === "reading-system" ? "system" : "status"] = el.value; readingFilter.limit = 150; render(); }
});

document.addEventListener("submit", async event => {
  if (event.target.id === "login-form") {
    event.preventDefault();
    const submit = $("button[type=submit]",event.target); submit.disabled = true;
    try {
      await api("login",{method:"POST",headers:{"X-CSRF-Token":"login"},body:JSON.stringify({username:$("#login-username").value,password:$("#login-password").value})});
      await start();
    } catch (err) { if ($("#login-error")) $("#login-error").textContent = err.message; }
    finally { submit.disabled = false; }
    return;
  }
  if (!["settings-form","system-form"].includes(event.target.id)) return;
  event.preventDefault(); if (busy) return;
  const isSystem = event.target.id === "system-form";
  let unlockForm = () => {};
  const submit = $("button[type=submit]",event.target);
  busy = true; submit.disabled = true; submit.textContent = "Applying…";
  try {
    clearFormErrors(event.target); validateNumbers(event.target);
    let config;
    if (isSystem) { captureSystem(); config = clone(saved.config); config.system_rules ||= {}; config.system_rules[modalContext.system.id] = modalContext.rule; }
    else { captureDraft(); config = draft; }
    unlockForm = lockForm(event.target);
    const response = await saveConfiguration(config);
    if (!response) return;
    const wasSetup = !state.configured;
    saved = response; draft = clone(saved.config); dirty = false; state = await api("state");
    if (isSystem) closeModal();
    if (wasSetup) { page = "overview"; location.hash = "overview"; }
    render(); toast(state.paused ? "Settings saved. Monitoring stays paused until you resume it." : "Settings applied. The Bridge is syncing with your selection.");
  } catch (err) {
    unlockForm(); showFormError(err,event.target);
  } finally { unlockForm(); busy = false; submit.disabled = false; submit.textContent = isSystem ? "Save changes" : state?.configured ? "Save changes" : "Connect"; }
});

document.addEventListener("keydown", event => {
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k" && state?.configured && !busy && !modal.open) {
    event.preventDefault();
    location.hash = "readings";
    setTimeout(() => $("#reading-search")?.focus(),0);
  } else if ((event.key === "Enter" || event.key === " ") && event.target.matches(".reading-row")) {
    event.preventDefault();
    event.target.click();
  }
});
modal.addEventListener("cancel", event => {
  if (modalContext?.kind === "confirm") {
    event.preventDefault();
    const resolve = modalContext.resolve;
    closeModal();
    resolve(false);
  } else if (busy) {
    event.preventDefault();
  } else {
    modalContext = null;
  }
});

window.addEventListener("hashchange", async () => {
  if (!state) return;
  const next = location.hash.slice(1) || "overview";
  if (next === page) return;
  if (busy || modal.open) {
    history.replaceState(null,"",`#${page}`);
    return;
  }
  if (page === "settings" && next !== "settings" && dirty) {
    if (!await confirmAction("Discard unsaved settings?","Your changes have not been applied. Stay in Settings to save them, or discard them before leaving.","Discard changes")) { history.replaceState(null,"", "#settings"); return; }
    dirty = false; draft = clone(saved.config);
  }
  page = ["overview","systems","readings","settings"].includes(next) ? next : "overview";
  render(); window.scrollTo(0,0);
});
window.addEventListener("beforeunload", event => { if (dirty) { event.preventDefault(); event.returnValue = ""; } });

let theme;
try { theme = localStorage.getItem("beszel-bridge-theme"); } catch { /* Storage may be disabled by the browser. */ }
document.documentElement.dataset.theme = theme || (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light");
function updateThemeTooltip() { $("#theme-tooltip").textContent = `Switch to ${document.documentElement.dataset.theme === "dark" ? "light" : "dark"} theme`; }
updateThemeTooltip();
$("#theme-button").addEventListener("click", () => { const value = document.documentElement.dataset.theme === "dark" ? "light" : "dark"; document.documentElement.dataset.theme = value; updateThemeTooltip(); try { localStorage.setItem("beszel-bridge-theme",value); } catch {} });
for (const control of $$(".header-control")) {
  control.addEventListener("pointerleave", () => control.removeAttribute("data-tooltip-dismissed"));
  control.addEventListener("blur", () => control.removeAttribute("data-tooltip-dismissed"));
}
$(".main-nav").addEventListener("keydown", event => {
  if (event.key === "Escape") $$(".header-control").forEach(control => control.setAttribute("data-tooltip-dismissed",""));
});

function showLogin() {
  clearInterval(polling); session = saved = state = draft = null; dirty = false;
  if (modal.open) closeModal();
  document.body.classList.add("signed-out");
  document.body.classList.remove("setup-mode");
  $("#logout-button").hidden = true;
  $("#refresh-button").hidden = true;
  content.innerHTML = `<section class="panel login-panel"><div class="section-intro"><h1>Sign in</h1><p>Manage your Beszel Bridge.</p></div><form id="login-form"><div class="form-grid"><div class="field full"><label for="login-username">Username</label><input id="login-username" name="username" autocomplete="username" required maxlength="128" value="admin"></div><div class="field full"><label for="login-password">Password</label><input id="login-password" name="password" type="password" autocomplete="current-password" required></div><p id="login-error" class="help full" role="alert"></p><button type="submit" class="button primary">Sign in</button></div></form></section>`;
  $("#login-password").focus();
}

async function pollView() {
  if (busy || pollPending) return;
  pollPending = true;
  const activeSession = session;
  try {
    const next = await api("state");
    if (busy || session !== activeSession || next.revision < state.revision) return;
    let revisionChanged = false;
    if (next.revision !== saved.revision && !dirty && !modal.open) {
      const settings = await api("settings");
      if (busy || dirty || modal.open || session !== activeSession || settings.revision !== next.revision) return;
      saved = settings;
      draft = clone(saved.config);
      revisionChanged = true;
    }
    state = next;
    updateChrome();
    if (revisionChanged || (page !== "settings" && !modal.open && !$(".reason-row") && document.activeElement?.id !== "reading-search")) render();
  } catch {
    if (session !== activeSession) return;
    $("#bridge-status").textContent = "Connection interrupted";
    $("#bridge-status").className = "badge amber";
  } finally {
    pollPending = false;
  }
}

async function start() {
  clearInterval(polling);
  try {
    const auth = await api("auth"); accessMode = auth.mode;
    if (!auth.authenticated) { showLogin(); return; }
    session = await api("session");
    document.body.classList.remove("signed-out");
    $("#logout-button").hidden = accessMode !== "standalone";
    [saved,state] = await Promise.all([api("settings"),api("state")]);
    draft = clone(saved.config); page = location.hash.slice(1) || (!state.configured ? "settings" : "overview"); render();
    polling = setInterval(pollView,10000);
  } catch (err) { if (err.code === "login_required") return; content.innerHTML = `<div class="empty"><h2>Could not open the Bridge</h2><p>${esc(err.message)}</p><button class="button primary" id="retry-load">Try again</button></div>`; $("#retry-load").addEventListener("click",start); }
}
start();
