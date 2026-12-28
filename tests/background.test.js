"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const fs = require("node:fs");
const script = fs.readFileSync("extension/background.js", "utf8");

function browser(isChrome) {
  const handlers = {}, storage = {}, sent = [];
  let now = Date.now(), seq = 0;
  const event = key => ({addListener(fn){ handlers[key] = fn; }});
  const api = {
    runtime:{onMessage:event("message")}, extension:{inIncognitoContext:false},
    action:{setIcon(){}}, windows:{onCreated:event("window"),getAll:async()=>[]},
    webRequest:Object.fromEntries(["onSendHeaders","onHeadersReceived","onCompleted","onErrorOccurred"]
      .map(key=>[key,event(key)])),
    downloads:{onCreated:event("created"),search:async()=>[item],cancel(){},erase(){},
      pause(){item.paused=true;}},
    storage:{local:{get:async()=>storage,set:async change=>Object.assign(storage,change)}}
  };
  const item = {url:"https://sensitive.test/?key=sensitive", filename:"sensitive", id:1,
    totalBytes:2**24,incognito:false,state:"in_progress",danger:"safe",canResume:true,cookieStoreId:"store"};
  const request = {...item,requestId:"a",method:"GET",requestHeaders:[{name:"Cookie",value:"sensitive"}]};
  const context = vm.createContext({api,isChrome,URL,Date:class extends Date {static now(){return now;}},
    setInterval(){},setTimeout(fn){queueMicrotask(fn);},clearTimeout,profileID:async()=>"profile",
    id:()=>String(++seq),send:async msg=>{
      sent.push(msg);
      return {OK:true,Settings:{ThresholdMiB:10},State:"running"};
    }});
  vm.runInContext(script,context);
  async function download(change) {
    handlers.created({...item,...change});
    await new Promise(setImmediate);
    await vm.runInContext("writes",context);
  }
  function delayed() {
    handlers.onSendHeaders(request);
    handlers.onHeadersReceived({...request,statusCode:200,responseHeaders:[{name:"Content-Disposition",value:"attachment"}]});
    now+=45000;
  }
  return {handlers,storage,sent,download,delayed,request};
}
for (const chrome of [false,true]) {
  const name = chrome ? "Chrome" : "Firefox";
  test(name+" delayed attachment links service and browser IDs",async()=>{
    const b=browser(chrome);
    b.delayed();
    await b.download();
    const events=b.storage.diagnostics;
    assert.match(events.at(-1).Detail,/accepted/);
    assert.equal(events[0].ID,b.sent.find(m=>m.Op==="prepare").ID);
    assert.doesNotMatch(JSON.stringify(events),/sensitive/);
  });
  test(name+" expired and conflicting requests stay in browser",async()=>{
    const b=browser(chrome);
    b.delayed();
    b.handlers.onCompleted(b.request);
    await b.download();
    assert.match(b.storage.diagnostics.at(-1).Detail,/no matching request/);
    b.delayed();
    b.handlers.onSendHeaders({...b.request,method:"POST",requestId:"b"});
    await b.download();
    assert.match(b.storage.diagnostics.at(-1).Detail,/non-GET/);
    assert.ok(!b.sent.some(m=>m.Op==="prepare"));
  });
  test(name+" private skips excluded, bounded concurrent writes",async()=>{
    const b=browser(chrome);
    await b.download({incognito:true,url:"blob:sensitive"});
    assert.equal(b.storage.diagnostics,undefined);
    b.storage.diagnostics=Array(500).fill({});
    await Promise.all([1,2].map(id=>b.download({id,url:"blob:sensitive"})));
    assert.equal(b.storage.diagnostics.length,500);
    assert.equal(b.storage.diagnostics.filter(e=>e.Detail?.includes("blob URL")).length,2);
  });
}
