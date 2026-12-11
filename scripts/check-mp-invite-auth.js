'use strict'
const fs = require('fs')
const vm = require('vm')
const assert = require('assert')
const path = require('path')
const root = path.resolve(__dirname, '../miniprogram')
function load(file, app, wx, deps = {}) {
  let page
  const sandbox = { getApp: () => app, wx, console, Page: p => { page = p }, module: { exports: {} }, require: name => name.includes('diagnostics') ? {record(){}, endpoint: () => '/other', errorCode: () => 'UNKNOWN'} : deps[name] || {}, setTimeout, clearTimeout, setInterval, clearInterval }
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
  room.initRoom = options => { assert.equal(options.game_id, '42'); initialized++ }
  room.onLoad({game_id: '42'})
  assert.equal(initialized, 0)
  ready()
  await Promise.resolve()
  assert.equal(initialized, 1)
  room.onLoad({game_id: '42'})
  room._roomUnloaded = true
  ready()
  await Promise.resolve()
  assert.equal(initialized, 1)
  console.log('PASS 房间等待登录校验，卸载后不继续初始化')

  const redirects = []
  const legacy = load('pages/room/room.js', app, { redirectTo: o => redirects.push(o.url) }, { '../../utils/score-tags': {SCORE_TAGS: [], PRESETS: []}, '../../utils/util': {capsuleBox: () => ({}), navPadding: () => 0} })
  legacy.setData = () => {}
  legacy.onLoad({game_id: '42', invite_token: 'a&b', seat: '3'})
  assert.equal(redirects[0], '/pages/join/join?invite_token=a%26b&seat=3')
  console.log('PASS 旧分享入口统一到入桌页并保留邀请、座位参数')

  let logins = 0, joins = 0
  app.ready = () => Promise.resolve()
  app.ensureLogin = () => { logins++; return Promise.resolve('fresh') }
  app.checkProfileNeeded = () => false
  const join = load('pages/join/join.js', app, {redirectTo: o => redirects.push(o.url)}, {'../../utils/api': {genRequestID: () => 'id', post: (url, body) => { joins++; assert.equal(body.invite_token, 'invitation'); return Promise.reject({code:'UNAUTHORIZED'}) }}})
  join.data = {...join.data, inviteToken:'invitation', seat:3, loading:false}
  join.setData = d => Object.assign(join.data, d)
  join.handleJoinError({code:'UNAUTHORIZED'})
  assert(join.data.canRetry)
  join.retryJoin()
  join.retryJoin()
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(logins, 1)
  assert.equal(joins, 1)
  assert.equal(join.data.seat, 3)
  assert.equal(join.data.inviteToken, 'invitation')
  assert(join.data.error.includes('登录已过期'))
  assert.equal(join.data.joining, false)
  join.handleJoinError({code:'ALREADY_IN_GAME', game_id:99})
  assert.equal(join.data.inGameId, 99)
  join.goMyRoom()
  assert.equal(redirects.at(-1), '/pages/room/room?game_id=99')
  for (const code of ['INVITE_INVALID','GAME_DISSOLVED','MEMBERS_LOCKED','GAME_ENDED']) { join.handleJoinError({code, game_id:42}); assert.equal(join.data.canRetry, false) }
  assert.equal(join.data.endedGameId, 42)
  join.goEndedGame()
  assert.equal(redirects.at(-1), '/pages/game-detail/game-detail?game_id=42')
  join.handleJoinError({code:'GAME_FULL',action:'BACK_TO_ROOM',game_id:42})
  assert.equal(join.data.inGameId, 0)
  assert(join.data.canRetry)
  assert(join.data.error.includes('满员'))
  join.handleJoinError({errMsg:'request:fail timeout'})
  assert(join.data.error.includes('网络'))
  join.openJoinedRoom({game_id:42})
  assert.equal(redirects.at(-1), '/pages/room/room?game_id=42&seat=3')
  console.log('PASS 登录重试防重复、邀请保留、满员/失效/结束/另一桌提示与对应入口')
}
main().catch(err => { console.error(err); process.exitCode = 1 })
