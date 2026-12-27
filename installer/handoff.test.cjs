// Run with node --test installer/handoff.test.cjs. No browser profile or network needed.
const {test} = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const fs = require("node:fs");
const code = fs.readFileSync(require.resolve("../extension/background.js"), "utf8");
async function scenario({reject=false, mismatch=false, lost=false, canResume=false, small=false, privateJob=false}={}) {
  const log=[];
  const item={id:1,state:"in_progress",filename:"demo.bin",url:"https://example.test/download",
    cookieStoreId:privateJob?"firefox-private":"firefox-container-2",incognito:privateJob,
    canResume,totalBytes:small?1024:-1};
  let capture;
  const browser = {
    storage:{local:{get:async()=>({profile:"mock"})}},
    cookies:{getAll:async()=>[]},
    webRequest:{onSendHeaders:{addListener:fn=>capture=fn}},
    downloads:{
      onCreated:{addListener(){}},search:async()=>[item],
      pause:async()=>{log.push("pause");item.paused=true;item.state="interrupted";},
      resume:async()=>log.push("resume"),cancel:async()=>log.push("cancel"),erase:async()=>log.push("erase")
    },
    runtime:{sendNativeMessage:async (host,msg)=>{
      assert.equal(host,"draft_host");
      assert.equal(msg.Private,privateJob);
      log.push(msg.Op);
      if(msg.Op==="prepare"){
        assert.equal(msg.Source.Headers.Cookie,"session=test");
        if(reject)return {OK:false};
      }
      if(msg.Op==="commit"&&lost)throw Error("lost reply");
      return {OK:true,Settings:{ThresholdMiB:10},State:"running"};
    }}
  };
  const c=vm.createContext({browser,URL,crypto:require("node:crypto"),setTimeout,setInterval(){}});
  vm.runInContext(code,c);
  capture({...item,method:"GET",cookieStoreId:mismatch?"other":item.cookieStoreId,
    requestHeaders:[{name:"Cookie",value:"session=test"}]});
  await c.handoff(item);
  return log;
}
test("unknown size probes before cancel",async()=>assert.deepEqual(await scenario(),["list","prepare","commit","cancel","erase"]));
test("small file stays in Firefox",async()=>assert.deepEqual(await scenario({small:true}),["list"]));
test("failed probe keeps stream alive",async()=>assert.deepEqual(await scenario({reject:true}),["list","prepare"]));
test("container mismatch never leaves browser",async()=>assert.deepEqual(await scenario({mismatch:true}),[]));
test("private handoff reconciles lost commit",async()=>assert.deepEqual(await scenario({lost:true,privateJob:true,canResume:true}),["list","prepare","pause","commit","status","cancel","erase"]));
