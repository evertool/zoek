'use strict'
const fs = require('fs'), vm = require('vm'), path = require('path'), assert = require('assert')
const root = path.resolve(__dirname, '../miniprogram')
function runtime() {
  const timers = new Map(); let next = 0
  return { timers, setTimeout: (fn, ms) => {timers.set(++next, {fn,ms});return next}, clearTimeout: id => timers.delete(id), setInterval: (fn, ms) => {timers.set(++next,{fn,ms});return next}, clearInterval: id => timers.delete(id) }
}
function load(file, globals) {
  const sandbox = { console, module: {exports:{}}, ...globals }
  vm.runInNewContext(fs.readFileSync(path.join(root,file),'utf8'),sandbox)
  return sandbox.module.exports
}
const tick = () => new Promise(resolve => setImmediate(resolve))
async function main() {
  const time = runtime(), handlers = {}, sent = []
  let closes = 0
  const task = {onOpen:f=>handlers.open=f,onMessage:f=>handlers.message=f,onClose:f=>handlers.close=f,onError:f=>handlers.error=f,send:o=>sent.push(o),close:()=>closes++}
  const ws = load('utils/ws.js',{...time,wx:{connectSocket:()=>task}})
  let opens = 0, messages = 0, disconnects = 0
  const opts = {baseURL:'https://example.invalid',token:'t',gameID:1,onOpen:()=>opens++,onMessage:()=>messages++,onClose:()=>disconnects++}
  const socket = ws.createRoomSocket(opts)
  socket.close(); handlers.open(); handlers.message({data:'{"type":"game"}'}); handlers.close()
  assert.equal(opens,0); assert.equal(messages,0);assert.equal(disconnects,0);assert.equal(time.timers.size,0);assert(socket.isClosed())
  const timeout = ws.createRoomSocket(opts)
  const timer = [...time.timers.values()].find(t=>t.ms===10000)
  timer.fn();handlers.error();handlers.close();handlers.open()
  assert.equal(disconnects,1);assert(timeout.isClosed());assert.equal(opens,0);assert(closes>=2)
  console.log('PASS 已关闭 socket 忽略迟到回调；连接超时只通知一次')

  let page
  const requests=[], connections=[]
  const app={globalData:{token:'t',baseURL:'https://example.invalid',userID:1}}
  const api={get:url=>new Promise((resolve,reject)=>requests.push({url,resolve,reject}))}
  const roomTime=runtime()
  load('pages/room/room.js',{...roomTime,getApp:()=>app,wx:{getStorageSync:()=>0,setStorageSync:()=>{}},Page:p=>page=p,require:name=>name.includes('diagnostics') ? {record(){}} : ({'../../utils/api':api,'../../utils/score-tags':{SCORE_TAGS:[],PRESETS:[]},'../../utils/guard':{pass:()=>true},'../../utils/ws':{createRoomSocket:opts=>{connections.push(opts);return {close(){}}}}}[name]||{})})
  const room={...page,data:{...page.data,gameID:42,loading:false},setData(d){Object.assign(this.data,d)},_roomReady:true}
  const applied=[];room.applyGame=res=>applied.push(res.version)
  room.loadGame();room.loadGame();requests[1].resolve({version:2});await tick();requests[0].resolve({version:1});await tick();assert.deepEqual(applied,[2])
  room.loadGame();room.onHide();requests[2].resolve({version:3});await tick();assert.deepEqual(applied,[2])
  room.onShow();assert(room._resumeProps);assert.equal(connections.length,1)
  connections[0].onClose();assert([...roomTime.timers.values()].some(t=>t.ms===1000))
  room.onHide();assert.equal(roomTime.timers.size,0)
  connections[0].onOpen();connections[0].onMessage({type:'game'});assert.equal(connections.length,1)
  console.log('PASS 房间旧响应不覆盖新状态；切后台取消重连并忽略旧连接')

  room._roomHidden=false;room._lastPropId=10;room._resumeProps=true
  let animations=0;room.enqueueProp=()=>animations++
  room.loadProps();const baseline=requests.at(-1);assert(baseline.url.endsWith('latest=1'));baseline.resolve({max_id:30});await tick();assert.equal(room._lastPropId,30);assert.equal(animations,0)
  room.loadProps();assert(requests.at(-1).url.endsWith('since_id=30'));requests.at(-1).resolve({props:[{id:31,created_at:new Date().toISOString(),type:'slipper'}]});await tick();assert.equal(animations,1)
  room._lastPropId=0;room._propsBaselineReady=false
  room.loadProps();requests.at(-1).reject(new Error('offline'));await tick();room.loadProps();assert(requests.at(-1).url.endsWith('latest=1'));requests.at(-1).resolve({max_id:40});await tick()
  console.log('PASS 回台跳过历史道具，仍播放新事件；建立水位失败后不回放历史')

  room.loadProps = () => {}
  room.data.players = []
  room.data.game = {status:'forming'}
  room.data.ledger = [{id:'previous'}]
  room.loadLedger();const older=requests.at(-1)
  room.loadLedger();const newer=requests.at(-1)
  newer.resolve({adjustments:[]});await tick()
  room.data.ledger = [{id:'current'}]
  older.resolve({adjustments:[]});await tick()
  assert.equal(room.data.ledger[0].id,'current')
  room.loadLedger();const hidden=requests.at(-1);room.onHide();hidden.resolve({adjustments:[]});await tick()
  assert.equal(room.data.ledger[0].id,'current')
  console.log('PASS 流水旧响应及后台响应不覆盖当前显示')
}
main().catch(err=>{console.error(err);process.exitCode=1})
