"use strict";

const recent = [];
const allowed = ["Cookie", "Authorization", "Referer", "User-Agent"];
const privateContext = isChrome && api.extension.inIncognitoContext;
const profileReady = privateContext ? null : profileID(true);
const cleanURL = url => url.split("#")[0];

// Chrome splits private workers. Firefox shares one background page across windows.
const icons = new Map();
let iconTimer, checking = false, requested = false;

async function updateIcons() {
  clearTimeout(iconTimer);
  if (checking) {
    requested = true;
    return;
  }
  checking = true;
  let pending = false;
  try {
    const windows = isChrome ? [{incognito:privateContext}] : await api.windows.getAll();
    for (const key of icons.keys()) {
      if (!windows.some(w => w.id === key)) icons.delete(key);
    }
    await profileReady;
    for (const Private of new Set(windows.map(w => w.incognito))) {
      let active = false;
      try {
        const result = await send({Op:"list", Private});
        const jobs = result.OK && result.Jobs || [];
        active = jobs.some(j => j.State === "running");
        pending ||= active || jobs.some(j => j.State === "queued");
      } catch { /* Restore the default icon if the service is offline. */ }
      const path = active ? "downloading.png" : isChrome ? "draft.png" : "draft.svg";
      for (const w of windows) {
        if (w.incognito !== Private || icons.get(w.id) === path) continue;
        try {
          if (isChrome) await api.action.setIcon({path});
          else await api.browserAction.setIcon({path, windowId:w.id});
          icons.set(w.id, path);
        } catch { /* The window may have closed. */ }
      }
    }
  } finally {
    checking = false;
    if (requested || pending) iconTimer = setTimeout(updateIcons, requested ? 0 : 2000);
    requested = false;
  }
}

api.runtime.onMessage.addListener(message => {
  if (message?.type === "refreshIcon") updateIcons();
});
if (!isChrome) api.windows.onCreated.addListener(updateIcons);
updateIcons();

// Pin a small number of active attachment responses while a Save As prompt is open.
// Never persist request data or reuse a pinned request after another matching request.
const attachments = new Map();
function prune() {
  for (const [key, r] of attachments)
    if (Date.now() - r.time > 120000) attachments.delete(key);
  while (recent.length && (Date.now() - recent[0].time > 30000 || recent.length > 512))
    recent.shift();
}
setInterval(prune, 5000);

api.webRequest.onSendHeaders.addListener(d => {
  const headers = {};
  for (const h of d.requestHeaders || []) {
    const key = allowed.find(k => k.toLowerCase() === h.name.toLowerCase());
    if (key && h.value) headers[key] = h.value;
  }
  const url = cleanURL(d.url), privacy = isChrome ? privateContext : d.incognito;
  for (const [key, r] of attachments)
    if (r.url === url && r.private === privacy && r.store === d.cookieStoreId) attachments.delete(key);
  recent.push({url, requestId:d.requestId, store: d.cookieStoreId, private: privacy,
    method: d.method, headers, time: Date.now()});
  prune();
}, {urls: ["http://*/*", "https://*/*"]}, isChrome ? ["requestHeaders", "extraHeaders"] : ["requestHeaders"]);

const httpFilter = {urls:["http://*/*","https://*/*"]};
api.webRequest.onHeadersReceived.addListener(d => {
  if (d.statusCode !== 200 || !d.responseHeaders?.some(h =>
      h.name.toLowerCase() === "content-disposition" && /^\s*attachment\b/i.test(h.value))) return;
  prune();
  const matches = recent.filter(r => r.url === cleanURL(d.url) &&
    r.private === (isChrome ? privateContext : d.incognito) && (isChrome || r.store === d.cookieStoreId));
  const r = matches[0];
  if (matches.length !== 1 || r.requestId !== d.requestId || r.method !== "GET") return;
  attachments.set(d.requestId, r);
  if (attachments.size > 32) attachments.delete(attachments.keys().next().value);
}, httpFilter, ["responseHeaders"]);
for (const event of [api.webRequest.onCompleted, api.webRequest.onErrorOccurred])
  event.addListener(d => { attachments.delete(d.requestId); }, httpFilter);

let writes = Promise.resolve();
function log(trace, detail, warn = false) {
  console[warn ? "warn" : "info"](trace.label, trace.stage, detail);
  if (!trace.persist) return;
  const entry = {Time:new Date().toISOString(), ID:trace.id, Stage:trace.stage,
    Detail:detail, Download:trace.download};
  writes = writes.then(async () => {
    const {diagnostics = []} = await api.storage.local.get("diagnostics");
    await api.storage.local.set({diagnostics:[...diagnostics.slice(-499), entry]});
  }).catch(() => console.warn("Draft could not save diagnostics"));
}

// Only emit fixed reasons. Exceptions and native replies can contain sensitive data.
const serviceReasons = new Set([
  "Unknown download size", "Probed size below or at threshold", "Browser and server sizes differ",
  "Probe unsafe redirect", "Probe HTTPS downgrade", "Probe invalid URL",
  "Probe encoded response", "Probe DNS lookup failed", "Probe TLS certificate rejected",
  "Probe network request failed", "Probe response ended early", "Probe canceled",
  "Probe denied (HTTP 401/403/410)", "Probe timed out", "Probe returned encoded content",
  "Probe resource changed or invalid range", "Probe range unavailable",
  "Unsupported download", "Probe failed", "Ineligible size", "Queue full",
  "Duplicate ID", "Already active", "User token unavailable", "Private profile required",
  "Unexpected profile", "Unknown job", "Invalid action"
]);
const rejection = reply => serviceReasons.has(reply.Error) || /^Probe (HTTP [0-9]{3}|Windows error [0-9]{1,10})$/.test(reply.Error)
  ? reply.Error : "service rejected request";

function inactive(item) {
  if (!item) return "download disappeared";
  if (item.paused) return "already paused";
  if (item.state === "complete") return "already complete";
  if (item.state !== "in_progress") return "no longer in progress";
}

async function source(item, skip, trace) {
  prune();
  const url = new URL(item.url);
  if (url.username || url.password) return skip("credentials in URL");
  if (!isChrome && !item.cookieStoreId) return skip("missing cookie store");
  if (typeof item.incognito !== "boolean") return skip("unknown privacy context");
  const matches = recent.filter(r => r.url === cleanURL(item.url) &&
    (isChrome || r.store === item.cookieStoreId) && r.private === item.incognito);
  if (!matches.length) {
    const pinned = [...attachments.values()].filter(r => r.url === cleanURL(item.url) &&
      (isChrome || r.store === item.cookieStoreId) && r.private === item.incognito);
    if (pinned.length === 1) {
      matches.push(pinned[0]);
      attachments.delete(pinned[0].requestId);
      log(trace, "matched active attachment outside recent cache");
    }
  }
  if (!matches.length) return skip(recent.some(r => r.url === cleanURL(item.url))
    ? "request context mismatch" : "no matching request in recent cache");
  if (matches.some(r => r.method !== "GET")) return skip("non-GET request");
  if (matches.some(r => JSON.stringify(r.headers) !== JSON.stringify(matches[0].headers)))
    return skip("conflicting request headers");
  const headers = {...matches[0].headers};
  if (!isChrome && !headers.Cookie) {
    trace.stage = "cookie lookup";
    const cookies = await api.cookies.getAll({url: url.origin, storeId: item.cookieStoreId});
    if (cookies.some(c => c.partitionKey || c.firstPartyDomain || c.storeId !== item.cookieStoreId))
      return skip("partitioned or mismatched cookies");
    if (cookies.length) headers.Cookie = cookies.map(c => c.name + "=" + c.value).join("; ");
  }
  trace.stage = "profile";
  const profile = await (profileReady ?? profileID());
  return {URL: cleanURL(item.url), Headers: headers,
    Scope: [profile,item.cookieStoreId ?? "chrome",item.incognito].join("/")};
}

async function handoff(item, trace) {
  const skip = reason => log(trace, "skipped: " + reason);
  if (!/^https?:\/\//i.test(item.url)) return skip(/^blob:/i.test(item.url) ? "blob URL" : "non-HTTP URL");
  if (inactive(item)) return skip(inactive(item));
  if (isChrome && item.incognito !== privateContext) return skip("wrong Chrome privacy context");
  if (!item.filename) {
    trace.stage = "filename";
    // A download can be created before the browser chooses its target.
    for (let n = 0; !item.filename && n < 20; n++) {
      await new Promise(resolve => setTimeout(resolve, 100));
      [item] = await api.downloads.search({id:item.id});
      if (inactive(item)) return skip(inactive(item));
    }
  }
  if (isChrome && item.danger !== "safe") return skip("Chrome safety check did not pass");
  const name = item.filename?.split(/[\\/]/).pop();
  if (!name) return skip("missing filename");
  trace.stage = "source";
  // The observer event can arrive a tick after downloads.onCreated.
  if (!recent.some(r => r.url === cleanURL(item.url)))
    await new Promise(resolve => setTimeout(resolve, 150));
  const sourceData = await source(item, skip, trace);
  if (!sourceData) return;
  const key = {ID: trace.id, Private: item.incognito};
  let paused = false, committed = false, pending = false;
  try {
    trace.stage = "settings";
    const config = await send({Op:"list", Private:item.incognito});
    if (!config.OK) return skip(rejection(config));
    if (item.totalBytes >= 0 &&
        item.totalBytes <= config.Settings.ThresholdMiB * 1048576) return skip("at or below " + config.Settings.ThresholdMiB + " MiB threshold");
    trace.stage = "before prepare";
    const [current] = await api.downloads.search({id:item.id});
    if (inactive(current)) return skip(inactive(current));
    trace.stage = "prepare";
    const prepared = await send({...key, Op:"prepare", Name:name,
      Source:sourceData, Size:current.totalBytes ?? -1});
    if (!prepared.OK) return skip(rejection(prepared));
    trace.stage = "after prepare";
    pending = true;
    // Firefox can turn an early pause into an irreversible cancellation.
    // Keep its stream alive while probing, especially on one-shot URLs.
    let [check] = await api.downloads.search({id:item.id});
    if (inactive(check)) return skip(inactive(check));
    if (isChrome && check.danger !== "safe") return skip("Chrome safety check did not pass");
    if (check.canResume || isChrome) {
      trace.stage = "pause";
      await api.downloads.pause(item.id);
      paused = true;
      [check] = await api.downloads.search({id:item.id});
      if (!check) return skip("download disappeared");
      if (check.state === "complete") return skip("already complete");
      if (!check.paused) return skip("pause failed");
      if (isChrome && !check.canResume) return skip("cannot resume");
    }
    // Commit is idempotent. Resolve a lost reply before giving up the browser's copy.
    for (let attempt=0; attempt<3 && !committed; attempt++) {
      trace.stage = attempt === 1 ? "status" : "commit";
      try {
        const reply = await send({...key, Op:trace.stage});
        committed = reply.OK && ["queued","running","complete"].includes(reply.State);
        if (!committed) log(trace, reply.OK ? "unexpected state" : rejection(reply), true);
      } catch { log(trace, "no reply", true); }
    }
    if (!committed) return skip("commit unconfirmed");
    trace.stage = "cancel browser copy";
    await api.downloads.cancel(item.id);
    pending = paused = false;
    log(trace, "accepted by Draft");
    trace.stage = "erase browser history";
    updateIcons();
    await api.downloads.erase({id:item.id});
  } finally {
    if (pending) {
      const op = committed ? "cancel" : "abort";
      try {
        const reply = await send({...key, Op:op});
        if (!reply.OK) log(trace, op + ": " + rejection(reply), true);
      } catch { log(trace, op + ": no reply", true); }
      if (paused) await api.downloads.resume(item.id).catch(() => log(trace, "resume failed", true));
    }
  }
}
api.downloads.onCreated.addListener(item => {
  const trace = {label: "[Draft handoff #" + item.id + "]", stage: "created",
    id:id(), download:item.id, persist:item.incognito === false && !privateContext};
  log(trace, "observed " + (isChrome ? "Chrome" : "Firefox") +
    (item.totalBytes > 0 ? " (" + item.totalBytes + " bytes)" : " (size unknown)"));
  handoff(item, trace).catch(error => {
    // Classify known browser errors without storing arbitrary exception strings.
    const message = String(error?.message || "");
    let reason = "failed";
    if (/native (messaging )?(host|application).*not found|no such native application/i.test(message))
      reason = "native host missing";
    else if (/native (messaging )?(host|application).*exited|disconnected port/i.test(message))
      reason = "native host disconnected";
    else if (/permission|access denied|forbidden/i.test(message)) reason = "permission denied";
    else if (/invalid download|download.*not found/i.test(message)) reason = "download disappeared";
    log(trace, reason, true);
  });
});
