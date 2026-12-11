'use strict'
const fs = require('fs'), vm = require('vm'), path = require('path'), assert = require('assert')
const root = path.resolve(__dirname, '../miniprogram')
const KEY = 'zoek_diagnostics_v1'
function load(file, globals) {
  const sandbox = {console, module:{exports:{}}, ...globals}
  vm.runInNewContext(fs.readFileSync(path.join(root,file),'utf8'),sandbox)
  return sandbox.module.exports
}
async function main() {
  const storage = {}, secret = 'private-placeholder', copies = [], requests = []
  const wx = {
    getStorageSync:key=>storage[key], setStorageSync:(key,value)=>storage[key]=value,
    getSystemInfoSync:()=>({platform:'ios',SDKVersion:'3.5.3',model:secret}),
    getAccountInfoSync:()=>({miniProgram:{envVersion:'trial',version:'1.3.1',appId:secret}}),
    showToast(){}, request:request=>requests.push(request),
    setClipboardData:opts=>{copies.push(opts.data);opts.success()},
    showModal:opts=>opts.success({confirm:true})
  }
  const diagnostics=load('utils/diagnostics.js',{wx,getCurrentPages:()=>[{route:'pages/room/room',options:{invite_token:secret}}]})
  for(let i=0;i<110;i++) diagnostics.record('api_fail',{code:'TIMEOUT',attempt:i,method:'POST',endpoint:diagnostics.endpoint('/games/42/props?invite_token='+secret),token:secret,body:{nickname:secret},message:secret})
  assert.equal(diagnostics.read().length,100)
  assert.equal(diagnostics.read()[0].attempt,10)
  assert.equal(storage[KEY].length,100)
  assert(!JSON.stringify(storage[KEY]).includes(secret))
  diagnostics.record('api_fail',{code:secret,endpoint:secret,method:secret,duration:NaN})
  const newest=diagnostics.read().at(-1)
  assert.equal(newest.code,'UNKNOWN');assert(!('endpoint' in newest));assert(!('duration' in newest))
  const report=diagnostics.report();assert(!report.includes(secret));assert.equal(JSON.parse(report).records.length,100)
  const reload=load('utils/diagnostics.js',{wx})
  assert.equal(reload.read().length,100)
  const list=reload.read();list[0].code=secret;assert(!reload.report().includes(secret))
  console.log('PASS 最近100条覆盖、跨启动读取、字段白名单及导出不含敏感信息')

  storage[KEY]=[{event:'api_fail',time:new Date().toISOString(),page:'room',token:secret,code:secret,endpoint:secret}, {event:secret,time:new Date().toISOString()}]
  const contaminated=load('utils/diagnostics.js',{wx})
  assert.equal(contaminated.read().length,1);assert(!contaminated.report().includes(secret))
  const broken=load('utils/diagnostics.js',{wx:{getStorageSync(){throw Error('unavailable')},setStorageSync(){throw Error('unavailable')}}})
  assert.doesNotThrow(()=>broken.record('login_fail',{code:'TIMEOUT'}))
  assert.equal(broken.read().length,1)
  assert.doesNotThrow(()=>broken.report())
  console.log('PASS 缓存异常/损坏仍可使用，存储失败不影响业务')

  const app={globalData:{token:secret,baseURL:'https://example.invalid'},logout(){}}
  const api=load('utils/api.js',{wx,getApp:()=>app,require:()=>diagnostics})
  const pending=api.post('/games/join',{invite_token:secret},{silent:true}).catch(e=>e)
  requests.shift().fail({errMsg:'request:fail timeout '+secret})
  await pending
  assert.equal(diagnostics.read().at(-1).code,'TIMEOUT')
  assert.equal(diagnostics.read().at(-1).endpoint,'/games/join')
  assert(!diagnostics.report().includes(secret))
  console.log('PASS 真实API失败接入诊断，过滤请求正文与原始错误消息')

  let profile
  load('pages/profile/profile.js',{wx,getApp:()=>app,Page:p=>profile=p,require:name=>name.includes('diagnostics')?diagnostics:{}})
  profile.data = {...profile.data}
  profile.setData = d => Object.assign(profile.data, d)
  profile.openDiagnostics()
  assert.equal(copies.length,0)
  assert(profile.data.showDiagnosticsPanel)
  profile.copyDiagnostics()
  assert.equal(copies.length,1)
  assert.equal(JSON.parse(copies[0]).format,'zoek-diagnostics-v1')
  assert(!copies[0].includes(secret))
  const wxml=fs.readFileSync(path.join(root,'pages/profile/profile.wxml'),'utf8')
  assert.equal((wxml.match(/bindtap="openDiagnostics"/g)||[]).length,2)
  wx.setClipboardData = opts => opts.fail({errMsg:'setClipboardData:fail permission denied'})
  profile.copyDiagnostics()
  assert.equal(profile.data.diagnosticsCopying,false)
  assert(profile.data.diagnosticsCopyError.includes('permission denied'))
  assert(profile.data.diagnosticsCopyError.includes('长按'))
  assert(profile.data.diagnosticsText.length > 0)
  wx.setClipboardData = opts => opts.fail({errMsg:'setClipboardData:fail api scope is not declared in the privacy agreement'})
  profile.copyDiagnostics()
  assert(profile.data.diagnosticsCopyError.includes('微信后台'))
  assert(profile.data.diagnosticsCopyError.includes('隐私保护指引'))
  assert(!profile.data.diagnosticsCopyError.includes('系统限制'))
  wx.setClipboardData = () => {throw Error('unavailable')}
  assert.doesNotThrow(() => profile.copyDiagnostics())
  assert.equal(profile.data.diagnosticsCopying,false)
  assert(profile.data.diagnosticsCopyError.includes('不可用'))
  assert(wxml.includes('selectable="{{true}}"'))
  assert(wxml.includes('bindtap="copyDiagnostics"'))
  assert(profile.data.safetySections.some(section => section.items.some(item => item.includes('剪贴板（写入）'))))
  profile.closeDiagnostics()
  assert.equal(profile.data.showDiagnosticsPanel,false)
  console.log('PASS 登录前后均可直接点击复制；失败显示原因，保留可长按的文本')
}
main().catch(err=>{console.error(err);process.exitCode=1})
