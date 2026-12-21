// 本机诊断：固定字段白名单，最多 100 条，不保存凭证、请求正文和个人资料。
var KEY = 'zoek_diagnostics_v1'
var LIMIT = 100
var cache = null
var EVENTS = ['login_start', 'login_ok', 'login_fail', 'api_fail', 'ws_connect', 'ws_open', 'ws_close', 'ws_retry', 'room_resume', 'join_fail']
var CODES = ['UNKNOWN', 'NETWORK', 'TIMEOUT', 'WX_LOGIN_FAILED', 'NO_CODE', 'UNAUTHORIZED', 'AUTH_EXPIRED', 'AUTH_FAILED', 'FORBIDDEN', 'NOT_FOUND', 'GAME_DISSOLVED', 'GAME_FULL', 'MEMBERS_LOCKED', 'INVITE_INVALID', 'GAME_NOT_FORMING', 'GAME_NOT_ACTIVE', 'GAME_ENDED', 'ROUND_NOT_OPEN', 'ROUND_NOT_REVIEW', 'ROUND_NOT_READY', 'ZERO_SUM_FAILED', 'ROUND_LOCKED', 'GAME_NOT_ENDED', 'SEAT_OCCUPIED', 'GAME_HAS_SCORES', 'ALREADY_IN_GAME', 'SWAP_EXPIRED', 'SWAP_RESOLVED', 'SWAP_PENDING', 'SEAT_EMPTY', 'INVALID_INPUT', 'INTERNAL', 'NO_ROUND_SCORES', 'NOT_IN_GAME', 'OWNER_ONLY', 'TARGET_NOT_SEATED', 'BINARY_FAILED']
var ENDPOINTS = ['/auth/login', '/games/:id', '/games/:id/props', '/games/:id/adjustments', '/games/:id/swap', '/games/join', '/games', '/user/*', '/other']
var PAGES = ['index', 'join', 'room', 'profile', 'rank', 'history', 'leaderboard', 'game-detail', 'score', 'settlement', 'adjustment']
function pageName() {
  try {
    var pages = getCurrentPages()
    var route = pages.length ? pages[pages.length - 1].route : ''
    var name = route.split('/')[1]
    return PAGES.indexOf(name) >= 0 ? name : 'unknown'
  } catch (e) { return 'unknown' }
}
function endpoint(path) {
  var clean = typeof path === 'string' ? path.split('?')[0] : ''
  if (clean === '/auth/login') return '/auth/login'
  var game = clean.match(/^\/games\/\d+(?:\/(props|adjustments|swap))?$/)
  if (game) return '/games/:id' + (game[1] ? '/' + game[1] : '')
  if (/^\/games\/\d+(?:\/|$)/.test(clean)) return '/games/:id'
  if (clean === '/games/join') return '/games/join'
  if (clean === '/games') return '/games'
  if (/^\/user\//.test(clean)) return '/user/*'
  return '/other'
}
function sanitize(row) {
  if (!row || EVENTS.indexOf(row.event) < 0) return null
  var time = row.time
  if (typeof time !== 'string' || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$/.test(time)) return null
  var out = {time: time, event: row.event, page: PAGES.indexOf(row.page) >= 0 ? row.page : 'unknown'}
  if (row.code !== undefined) out.code = CODES.indexOf(row.code) >= 0 ? row.code : 'UNKNOWN'
  if (['GET', 'POST', 'PUT', 'DELETE', 'PATCH'].indexOf(row.method) >= 0) out.method = row.method
  if (ENDPOINTS.indexOf(row.endpoint) >= 0) out.endpoint = row.endpoint
  ;['status', 'duration', 'attempt', 'delay'].forEach(function(key) {
    if (typeof row[key] === 'number' && isFinite(row[key]) && row[key] >= 0) out[key] = Math.min(3600000, Math.floor(row[key]))
  })
  return out
}
function read() {
  if (!cache) {
    try { var rows = xhs.getStorageSync(KEY); cache = Array.isArray(rows) ? rows.slice(-LIMIT).map(sanitize).filter(Boolean) : [] }
    catch (e) { cache = [] }
  }
  return cache.map(function(row) { return Object.assign({}, row) })
}
function record(event, fields) {
  try {
    var row = sanitize(Object.assign({}, fields || {}, {event: event, time: new Date().toISOString(), page: pageName()}))
    if (!row) return
    cache = read().concat([row]).slice(-LIMIT)
    xhs.setStorageSync(KEY, cache)
  } catch (e) {} // 诊断存储失败不能影响登录、入桌和计分。
}
function errorCode(err) {
  if (err && CODES.indexOf(err.code) >= 0) return err.code
  if (err && typeof err.errMsg === 'string' && /timeout/i.test(err.errMsg)) return 'TIMEOUT'
  return err && err.errMsg ? 'NETWORK' : 'UNKNOWN'
}
function report() {
  var env = {platform: 'unknown', SDKVersion: 'unknown', envVersion: 'unknown', version: 'unknown'}
  try {
    var system = xhs.getSystemInfoSync()
    if (['ios', 'android', 'devtools', 'harmony'].indexOf(system.platform) >= 0) env.platform = system.platform
    if (/^\d+\.\d+\.\d+$/.test(system.SDKVersion || '')) env.SDKVersion = system.SDKVersion
  } catch (e) {}
  try {
    var mp = xhs.getAccountInfoSync().miniProgram
    if (['develop', 'trial', 'release'].indexOf(mp.envVersion) >= 0) env.envVersion = mp.envVersion
    if (/^\d+\.\d+\.\d+$/.test(mp.version || '')) env.version = mp.version
  } catch (e) {}
  return JSON.stringify({format: 'zoek-diagnostics-v1', generatedAt: new Date().toISOString(), environment: env, records: read()}, null, 2)
}
module.exports = {record: record, read: read, report: report, endpoint: endpoint, errorCode: errorCode}
