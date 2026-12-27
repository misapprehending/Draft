"use strict";

const api = globalThis.browser ?? globalThis.chrome;
const isChrome = api.runtime.getURL("").startsWith("chrome-extension:");
const id = () => crypto.randomUUID().replaceAll("-", "");

// Only the normal background context creates the profile. Split Chrome
// workers share storage.local, but never share captured request headers.
async function profileID(create = false) {
  const {profile} = await api.storage.local.get("profile");
  if (profile) return profile;
  if (!create) throw new Error("Draft profile not initialized");
  const value = id();
  await api.storage.local.set({profile:value});
  return value;
}

async function send(msg) {
  if (msg.Private) {
    const Profile = (isChrome ? "chrome/" : "firefox/") + await profileID();
    msg = {...msg, Op:"private/" + msg.Op, Profile};
  }
  return api.runtime.sendNativeMessage("draft_host", msg);
}
