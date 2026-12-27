"use strict";

const recent = [];
const allowed = ["Cookie", "Authorization", "Referer", "User-Agent"];
const send = msg => browser.runtime.sendNativeMessage("draft_host", msg);
const id = () => crypto.randomUUID().replaceAll("-", "");
const cleanURL = url => url.split("#")[0];

function prune() {
  while (recent.length && (Date.now() - recent[0].time > 30000 || recent.length > 512))
    recent.shift();
}
setInterval(prune, 5000);

browser.webRequest.onSendHeaders.addListener(d => {
  const headers = {};
  for (const h of d.requestHeaders || []) {
    const key = allowed.find(k => k.toLowerCase() === h.name.toLowerCase());
    if (key && h.value) headers[key] = h.value;
  }
  recent.push({url: cleanURL(d.url), store: d.cookieStoreId, private: d.incognito,
    method: d.method, headers, time: Date.now()});
  prune();
}, {urls: ["http://*/*", "https://*/*"]}, ["requestHeaders"]);

async function source(item) {
  prune();
  const url = new URL(item.url);
  if (url.username || url.password || !item.cookieStoreId || typeof item.incognito !== "boolean")
    return null;
  const matches = recent.filter(r => r.url === cleanURL(item.url) &&
    r.store === item.cookieStoreId && r.private === item.incognito);
  if (!matches.length || matches.some(r => r.method !== "GET" ||
      JSON.stringify(r.headers) !== JSON.stringify(matches[0].headers))) return null;
  const headers = {...matches[0].headers};
  if (!headers.Cookie) {
    const cookies = await browser.cookies.getAll({url: url.origin, storeId: item.cookieStoreId});
    if (cookies.some(c => c.partitionKey || c.firstPartyDomain || c.storeId !== item.cookieStoreId))
      return null;
    if (cookies.length) headers.Cookie = cookies.map(c => c.name + "=" + c.value).join("; ");
  }
  const {profile} = await profileReady;
  return {URL: cleanURL(item.url), Headers: headers,
    Scope: [profile,item.cookieStoreId,item.incognito].join("/")};
}

const profileReady = browser.storage.local.get("profile").then(async data => {
  if (!data.profile) {
    data.profile = id();
    await browser.storage.local.set(data);
  }
  return data;
});

async function handoff(item) {
  if (!/^https?:\/\//i.test(item.url) || item.state !== "in_progress" || item.paused) return;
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
    const [current] = await browser.downloads.search({id:item.id});
    if (!current || current.paused || current.state !== "in_progress") return;
    const prepared = await send({...key, Op:"prepare", Name:name,
      Source:sourceData, Size:current.totalBytes ?? -1});
    if (!prepared.OK) return;
    pending = true;
    // Firefox can turn an early pause into an irreversible cancellation.
    // Keep its stream alive while probing, especially on one-shot URLs.
    let [check] = await browser.downloads.search({id:item.id});
    if (!check || check.paused || check.state !== "in_progress") {
      return;
    }
    if (check.canResume) {
      await browser.downloads.pause(item.id);
      paused = true;
      [check] = await browser.downloads.search({id:item.id});
      if (!check || !check.paused || check.state === "complete") return;
    }
    // Commit is idempotent. Resolve a lost reply before giving up Firefox's copy.
    for (let attempt=0; attempt<3 && !committed; attempt++) {
      try {
        const reply = await send({...key, Op:attempt === 1 ? "status" : "commit"});
        committed = reply.OK && ["queued","running","complete"].includes(reply.State);
      } catch (_) { /* retry with the same ID */ }
    }
    if (!committed) return;
    await browser.downloads.cancel(item.id);
    pending = paused = false;
    await browser.downloads.erase({id:item.id});
  } finally {
    if (pending) {
      try { await send({...key, Op:committed ? "cancel" : "abort"}); } catch (_) {}
      if (paused) await browser.downloads.resume(item.id).catch(() => {});
    }
  }
}
browser.downloads.onCreated.addListener(item => {
  handoff(item).catch(() => console.warn("Draft handoff unavailable"));
});
