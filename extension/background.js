"use strict";

const recent = [];
const allowed = ["Cookie", "Authorization", "Referer", "User-Agent"];
const privateContext = isChrome && api.extension.inIncognitoContext;
const profileReady = privateContext ? null : profileID(true);
const cleanURL = url => url.split("#")[0];

function prune() {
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
  recent.push({url: cleanURL(d.url), store: d.cookieStoreId, private: isChrome ? privateContext : d.incognito,
    method: d.method, headers, time: Date.now()});
  prune();
}, {urls: ["http://*/*", "https://*/*"]}, isChrome ? ["requestHeaders", "extraHeaders"] : ["requestHeaders"]);

async function source(item) {
  prune();
  const url = new URL(item.url);
  if (url.username || url.password || (!isChrome && !item.cookieStoreId) || typeof item.incognito !== "boolean")
    return null;
  const matches = recent.filter(r => r.url === cleanURL(item.url) &&
    (isChrome || r.store === item.cookieStoreId) && r.private === item.incognito);
  if (!matches.length || matches.some(r => r.method !== "GET" ||
      JSON.stringify(r.headers) !== JSON.stringify(matches[0].headers))) return null;
  const headers = {...matches[0].headers};
  if (!isChrome && !headers.Cookie) {
    const cookies = await api.cookies.getAll({url: url.origin, storeId: item.cookieStoreId});
    if (cookies.some(c => c.partitionKey || c.firstPartyDomain || c.storeId !== item.cookieStoreId))
      return null;
    if (cookies.length) headers.Cookie = cookies.map(c => c.name + "=" + c.value).join("; ");
  }
  const profile = await (profileReady ?? profileID());
  return {URL: cleanURL(item.url), Headers: headers,
    Scope: [profile,item.cookieStoreId ?? "chrome",item.incognito].join("/")};
}

async function handoff(item) {
  if (!/^https?:\/\//i.test(item.url) || item.state !== "in_progress" || item.paused) return;
  if (isChrome) {
    if (item.incognito !== privateContext) return;
    // Chrome may create the item before it selects a target filename.
    for (let n = 0; !item.filename && n < 20; n++) {
      await new Promise(resolve => setTimeout(resolve, 100));
      [item] = await api.downloads.search({id:item.id});
      if (!item || item.paused || item.state !== "in_progress") return;
    }
    if (!item.filename || item.danger !== "safe") return;
  }
  const name = item.filename.split(/[\\/]/).pop();
  if (!name) return;
  // The observer event can arrive a tick after downloads.onCreated.
  if (!recent.some(r => r.url === cleanURL(item.url)))
    await new Promise(resolve => setTimeout(resolve, 150));
  const sourceData = await source(item);
  if (!sourceData) return;
  const key = {ID: id(), Private: item.incognito};
  let paused = false, committed = false, pending = false;
  try {
    const config = await send({Op:"list", Private:item.incognito});
    if (!config.OK || (item.totalBytes >= 0 &&
        item.totalBytes <= config.Settings.ThresholdMiB * 1048576)) return;
    const [current] = await api.downloads.search({id:item.id});
    if (!current || current.paused || current.state !== "in_progress") return;
    const prepared = await send({...key, Op:"prepare", Name:name,
      Source:sourceData, Size:current.totalBytes ?? -1});
    if (!prepared.OK) return;
    pending = true;
    // Firefox can turn an early pause into an irreversible cancellation.
    // Keep its stream alive while probing, especially on one-shot URLs.
    let [check] = await api.downloads.search({id:item.id});
    if (!check || check.paused || check.state !== "in_progress" ||
        (isChrome && check.danger !== "safe")) {
      return;
    }
    if (check.canResume || isChrome) {
      await api.downloads.pause(item.id);
      paused = true;
      [check] = await api.downloads.search({id:item.id});
      if (!check || !check.paused || check.state === "complete" ||
          (isChrome && !check.canResume)) return;
    }
    // Commit is idempotent. Resolve a lost reply before giving up the browser's copy.
    for (let attempt=0; attempt<3 && !committed; attempt++) {
      try {
        const reply = await send({...key, Op:attempt === 1 ? "status" : "commit"});
        committed = reply.OK && ["queued","running","complete"].includes(reply.State);
      } catch (_) { /* retry with the same ID */ }
    }
    if (!committed) return;
    await api.downloads.cancel(item.id);
    pending = paused = false;
    await api.downloads.erase({id:item.id});
  } finally {
    if (pending) {
      try { await send({...key, Op:committed ? "cancel" : "abort"}); } catch (_) {}
      if (paused) await api.downloads.resume(item.id).catch(() => {});
    }
  }
}
api.downloads.onCreated.addListener(item => {
  handoff(item).catch(() => console.warn("Draft handoff unavailable"));
});
