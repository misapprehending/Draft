"use strict";
const $ = s => document.querySelector(s);
const popup = document.body.className === "popup";
let privateWindow;
const samples = [];
const options = {
  Workers:["Workers",4,8], DelayMS:["Stagger (ms)",0,5000],
  ThresholdMiB:["Threshold (MiB)",0,1048576],Concurrent:["Active jobs",1,8],
  LimitKiB:["KiB/s per file · 0 = off",0,10000000]
};
let advanced = false, previous = new Map(), last = performance.now(), busy = false;
const call = args => browser.runtime.sendNativeMessage("draft_host",{Private:privateWindow,...args});
function el(tag, parent, text, cls) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (cls) node.className = cls;
  parent.append(node);
  return node;
}
function bytes(n) {
  let u = 0;
  while (n >= 1024 && u < 4) { n /= 1024; u++; }
  return n.toFixed(u ? 1 : 0) + " " + ["B","KiB","MiB","GiB","TiB"][u];
}
function bar(parent, n, max) {
  const p = el("progress",parent);
  p.max = max; p.value = n;
}
async function action(query) {
  try {
    const r = await call(query);
    $("#message").textContent = r.OK ? "" : r.Error;
    await refresh();
  } catch { offline(); }
}
function row(parent,j,rate) {
  const card = el("article",parent);
  const top = el("div",card,undefined,"line");
  el("b",top,j.Name).title = j.Name;
  el("small",top,j.State.replaceAll("_"," "));
  if (j.State === "complete") { el("small",card,bytes(j.Size)); return; }
  bar(card,j.Done,j.Size);
  if (advanced && j.Chunks) {
    const chunks = el("div",card,undefined,"chunks");
    for (const c of j.Chunks) bar(chunks,c.Next-c.Start,c.End-c.Start);
  }
  const bottom = el("div",card,undefined,"line");
  const ops = {running:"pause",queued:"pause",paused:"resume",failed:"retry"};
  for (const op of [ops[j.State],"cancel"].filter(Boolean)) {
    el("button",bottom,op[0].toUpperCase()+op.slice(1)).onclick = () => action({Op:op,ID:j.ID});
  }
  el("small",bottom,bytes(j.Done)+" / "+bytes(j.Size)+(rate ? " · "+bytes(rate)+"/s" : ""));
  if (j.State === "needs_reauth") el("p",card,"Start this download again in Firefox to renew access.");
}
function plot() {
  const c = $("canvas"), g = c.getContext("2d");
  g.clearRect(0,0,c.width,c.height);
  g.strokeStyle="#138065"; g.lineWidth=3; g.beginPath();
  const peak = Math.max(1,...samples);
  samples.forEach((v,i) => g.lineTo((60-samples.length+i)*15,110-v/peak*102));
  g.stroke();
}
function offline() {
  $("#speed").textContent="Service unavailable";
  $("#jobs").replaceChildren(); $("#count").textContent="";
}
async function refresh() {
  if (busy || document.hidden) return;
  busy = true;
  try {
    const r = await call({Op:"list"});
    if (!r.OK) return offline();
    const now = performance.now(), next = new Map();
    let sum=0, active=0;
    const jobs = $("#jobs"), history = $("#history");
    jobs.replaceChildren(); history.replaceChildren();
    for (const j of r.Jobs || []) {
      if (j.State === "complete") {
        if (advanced && !privateWindow) row(history,j,0);
        continue;
      }
      const rate = Math.max(0,j.Done-(previous.get(j.ID) ?? j.Done))*1000/Math.max(1,now-last);
      next.set(j.ID,j.Done); sum+=rate;
      if (j.State === "running") active++;
      row(jobs,j,rate);
    }
    if (!jobs.children.length) el("div",jobs,"No active downloads","empty");
    previous=next; last=now;
    samples.push(sum); if (samples.length>60) samples.shift();
    $("#speed").textContent=bytes(sum)+"/s";
    $("#count").textContent=active+" running";
    if (advanced) plot();
    if (!$("#fields").children.length) {
      for (const [key,[title,min,max]] of Object.entries(options)) {
        const input=el("input",el("label",$("#fields"),title));
        Object.assign(input,{type:"number",name:key,min,max,required:true,value:r.Settings[key]});
      }
    }
  } catch { offline(); } finally { busy=false; }
}

$("#view").onclick=async () => {
  if (popup) {
    await browser.tabs.create({url:browser.runtime.getURL("dashboard.html")});
    window.close(); return;
  }
  advanced=!advanced;
  $("#view").textContent=advanced?"Minimal view":"Advanced view";
  $("aside").hidden=$("canvas").hidden=!advanced;
  refresh();
};
$("form").onsubmit=e=>{
  e.preventDefault();
  const Settings=Object.fromEntries([...new FormData(e.target)].map(([k,v])=>[k,Number(v)]));
  action({Op:"settings",Settings});
};
browser.windows.getCurrent().then(win => {
  privateWindow = win.incognito;
  if (privateWindow) {
    $("#label").textContent="PRIVATE DOWNLOADS";
    $("#historyTitle").hidden=true;
  }
  refresh();
  setInterval(refresh,1000);
});
