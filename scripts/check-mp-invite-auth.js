'use strict'
const fs = require('fs')
const vm = require('vm')
const assert = require('assert')
const path = require('path')
const root = path.resolve(__dirname, '../miniprogram')
function load(file, app, wx, deps = {}) {
  let page
  const sandbox = { getApp: () => app, wx, console, Page: p => { page = p }, module: { exports: {} }, require: name => deps[name] || {}, setTimeout, clearTimeout, setInterval, clearInterval }
  vm.runInNewContext(fs.readFileSync(path.join(root, file), 'utf8'), sandbox)
  return page || sandbox.module.exports
}
async function main() {
  const invite = '/pages/room/room?game_id=42&invite_token=invitation&seat=3'
  const app = { globalData: { token: '', pendingRoute: invite }, ready: () => Promise.resolve() }
  const jumps = []
  const home = load('pages/index/index.js', app, { reLaunch: o => jumps.push(o.url) })
  let retries = 0
  home.autoRelogin = () => { retries++ }
  home.onShow()
  await Promise.resolve()
  assert.equal(jumps.length, 0)
  assert.equal(retries, 1)
  assert.equal(app.globalData.pendingRoute, invite)
  assert.equal(home.goPendingRoute(), false)
  app.globalData.token = 'fresh'
  assert.equal(home.goPendingRoute(), true)
  assert.equal(jumps[0], invite)
  assert.equal(app.globalData.pendingRoute, '')
  console.log('PASS 登录失败不跳回邀请页，成功后保留完整邀请参数回跳')

  const requests = []
  let logouts = 0
  app.globalData.token = 'expired'
  app.globalData.baseURL = 'https://example.invalid'
  app.logout = () => { logouts++; app.globalData.token = '' }
  const api = load('utils/api.js', app, {request: req => requests.push(req)})
  const old = api.get('/user/profile').catch(e => e)
  app.globalData.token = 'fresh'
  requests.shift().success({statusCode: 401, data: {}})
  await old
  assert.equal(logouts, 0)
  assert.equal(app.globalData.token, 'fresh')
  const fresh = api.get('/user/profile').catch(e => e)
  requests.shift().success({statusCode: 401, data: {}})
  await fresh
  assert.equal(logouts, 1)
  console.log('PASS 迟到的旧 401 不清除新登录；当前 token 的 401 正常登出')

  let ready
  app.ready = () => new Promise(resolve => { ready = resolve })
  const room = load('pages/room/room.js', app, {}, { '../../utils/score-tags': {SCORE_TAGS: [], PRESETS: []}, '../../utils/util': {capsuleBox: () => ({}), navPadding: () => 0} })
  room.setData = () => {}
  let initialized = 0
  room.initRoom = options => { assert.equal(options.invite_token, 'invitation'); initialized++ }
  room.onLoad({game_id: '42', invite_token: 'invitation'})
  assert.equal(initialized, 0)
  ready()
  await Promise.resolve()
  assert.equal(initialized, 1)
  room.onLoad({invite_token: 'invitation'})
  room._roomUnloaded = true
  ready()
  await Promise.resolve()
  assert.equal(initialized, 1)
  console.log('PASS 邀请房间等待登录校验，卸载后不继续初始化')
}
main().catch(err => { console.error(err); process.exitCode = 1 })
