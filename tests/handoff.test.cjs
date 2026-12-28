// Run with node --test tests/handoff.test.cjs. No browser profile or network needed.
const {test} = require("node:test");
const assert = require("node:assert/strict");
const vm = require("node:vm");
const fs = require("node:fs");
const code = fs.readFileSync(require.resolve("../extension/bridge.js"), "utf8") + "\n" + fs.readFileSync(require.resolve("../extension/background.js"), "utf8");
async function scenario({chrome=false, missing=false, conflict=false, failCommit=false, unsafe=false, reject=false, mismatch=false, lost=false, canResume=false, small=false, privateJob=false}={}) {
  const log=[];
  const item={id:1,state:"in_progress",filename:"demo.bin",url:"https://example.test/download",
    cookieStoreId:privateJob?"firefox-private":"firefox-container-2",incognito:privateJob,
    canResume,totalBytes:small?1024:-1};
  if (chrome) {
    delete item.cookieStoreId;
    item.danger = unsafe ? "dangerous" : "safe";
    item.canResume = true;
  }
  let capture;
  const event={addListener(){}};
  const browser = {
    windows:{onCreated:event,getAll:async()=>[]}, action:{setIcon(){}},
    extension:{inIncognitoContext:privateJob},storage:{local:{get:async()=>({profile:"mock"})}},
    cookies:{getAll:async()=>[]},
    webRequest:{onSendHeaders:{addListener:fn=>capture=fn},onHeadersReceived:event,
      onCompleted:event,onErrorOccurred:event},
    downloads:{
      onCreated:{addListener(){}},search:async()=>[item],
      pause:async()=>{log.push("pause");item.paused=true;item.state="interrupted";},
      resume:async()=>log.push("resume"),cancel:async()=>log.push("cancel"),erase:async()=>log.push("erase")
    },
    runtime:{onMessage:event,getURL:()=>chrome?"chrome-extension://mock/":"moz-extension://mock/",sendNativeMessage:async (host,msg)=>{
      assert.equal(host,"draft_host");
      assert.equal(msg.Private,privateJob);
      if(privateJob) {
        assert.equal(msg.Profile,(chrome?"chrome":"firefox")+"/mock");
        assert.ok(msg.Op.startsWith("private/"));
        msg.Op=msg.Op.slice(8);
      }
      log.push(msg.Op);
      if(msg.Op==="prepare"){
        assert.equal(msg.Source.Headers.Cookie,"session=test");
        if(reject)return {OK:false};
      }
      if(failCommit && ["commit","status"].includes(msg.Op))return {OK:false};
      if(msg.Op==="commit"&&lost)throw Error("lost reply");
      return {OK:true,Settings:{ThresholdMiB:10},State:"running"};
    }}
  };
  const c=vm.createContext({browser,URL,crypto:require("node:crypto"),setTimeout,clearTimeout,setInterval(){}});
  vm.runInContext(code,c);
  // Exclude the toolbar's independent list requests from the handoff sequence.
  await new Promise(setImmediate);
  log.length=0;
  c.updateIcons=()=>{};
  if(!missing) capture({...item,method:"GET",cookieStoreId:mismatch?"other":item.cookieStoreId,
    requestHeaders:[{name:"Cookie",value:"session=test"}]});
  if(conflict) capture({...item,method:"GET",requestHeaders:[{name:"Cookie",value:"session=other"}]});
  await c.handoff(item,{id:"test",stage:"created"});
  return log;
}
test("unknown size probes before cancel",async()=>assert.deepEqual(await scenario(),["list","prepare","commit","cancel","erase"]));
test("small file stays in Firefox",async()=>assert.deepEqual(await scenario({small:true}),["list"]));
test("failed probe keeps stream alive",async()=>assert.deepEqual(await scenario({reject:true}),["list","prepare"]));
test("container mismatch never leaves browser",async()=>assert.deepEqual(await scenario({mismatch:true}),[]));
test("private handoff reconciles lost commit",async()=>assert.deepEqual(await scenario({lost:true,privateJob:true,canResume:true}),["list","prepare","pause","commit","status","cancel","erase"]));

test("Chrome split private context and lost reply",async()=>assert.deepEqual(await scenario({chrome:true,privateJob:true,lost:true}),["list","prepare","pause","commit","status","cancel","erase"]));
test("Chrome worker lost headers",async()=>assert.deepEqual(await scenario({chrome:true,missing:true}),[]));
test("Chrome rejected probe stays in browser",async()=>assert.deepEqual(await scenario({chrome:true,reject:true}),["list","prepare"]));

test("Chrome conflicting sessions stay local",async()=>assert.deepEqual(await scenario({chrome:true,conflict:true}),[]));
test("Chrome keeps flagged files",async()=>assert.deepEqual(await scenario({chrome:true,unsafe:true}),[]));
test("Chrome resumes on failed commit",async()=>assert.deepEqual(await scenario({chrome:true,failCommit:true}),
  ["list","prepare","pause","commit","status","commit","abort","resume"]));
test("Chrome registration matches unpacked public key",()=>{
  const key=fs.readFileSync(require.resolve("../chrome/public.key"),"utf8");
  const digest=require("node:crypto").createHash("sha256").update(Buffer.from(key,"base64")).digest("hex");
  const id=digest.slice(0,32).replace(/./g,n=>String.fromCharCode(97+parseInt(n,16)));
  assert.ok(fs.readFileSync(require.resolve("../installer/chrome-host.ps1"),"utf8").includes("chrome-extension://"+id+"/"));
});
