// AI 独立运行环境的请求适配器：不依赖 getApp，不引用主包。
const config = require('../../config')
let loginPending = null
function transport(method, path, data, token) {
  return new Promise((resolve, reject) => {
    wx.request({url: config.baseURL + path, method, data: data || {}, timeout: 15000,
      header: {'Content-Type': 'application/json', ...(token ? {Authorization: 'Bearer ' + token} : {})},
      success(res) {
        if (res.statusCode >= 200 && res.statusCode < 300) resolve(res.data)
        else reject({code: res.statusCode === 401 ? 'UNAUTHORIZED' : (res.data && res.data.code) || 'REQUEST_FAILED', status: res.statusCode})
      }, fail() {reject({code: 'NETWORK'})}
    })
  })
}
function login() {
  if (loginPending) return loginPending
  loginPending = new Promise((resolve, reject) => {
    wx.login({timeout: 10000, success(res) {
      if (!res.code) return reject({code:'LOGIN_FAILED'})
      transport('POST', '/auth/login', {code:res.code}).then(data => {
        if (!data || typeof data.token !== 'string' || !data.token || !Number(data.user_id)) throw {code:'LOGIN_FAILED'}
        wx.setStorageSync('token',data.token)
        wx.setStorageSync('user_id',Number(data.user_id))
        wx.setStorageSync('nickname',data.nickname || '')
        wx.setStorageSync('avatar_url',data.avatar_url || '')
        resolve(data.token)
      }).catch(reject)
    }, fail() {reject({code:'LOGIN_FAILED'})}})
  }).then(value => {loginPending=null;return value}, err => {loginPending=null;throw err})
  return loginPending
}
async function request(method, path, data) {
  let token = wx.getStorageSync('token')
  if (!token || !Number(wx.getStorageSync('user_id'))) token=await login()
  try {return await transport(method,path,data,token)} catch (err) {
    if (err.code !== 'UNAUTHORIZED') throw err
    // 同一请求最多刷新一次；401 表示业务操作尚未执行。
    const current = wx.getStorageSync('token')
    token = current && current !== token ? current : await login()
    return transport(method,path,data,token)
  }
}
module.exports = {request}
