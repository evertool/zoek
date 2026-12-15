// pages/join/join.js — 扫码入台页
// 审核合规：进入即静默登录并直接尝试入台；资料未完善时弹出「可关闭」的完善弹窗，
// 拒绝后停留在本页给出说明与重开入口，不强制跳转、不重复弹窗。
const diagnostics = require('../../utils/diagnostics')
const app = getApp()
const api = require('../../utils/api')

Page({
  data: {
    inviteToken: '',
    gameID: 0,
    seat: 0,
    loading: true,
    joining: false,
    error: '',
    profileBlocked: false,
    profileSheet: false,
    inGameId: 0,
    endedGameId: 0,
    canRetry: true,
    game: null
  },

  applyAgentHandoff(options) {
    if(options.invite_token)wx.reLaunch({url:'/pages/join/join?invite_token='+encodeURIComponent(options.invite_token)})
  },

  onLoad(options) {
    if(app.consumeAiHandoff)options=app.consumeAiHandoff('pages/join/join',this,options)
    // 座位邀请：分享链接带的 seat = 发起邀请的空位，join 成功后透传给房间页自动落座
    this.setData({ seat: Number(options.seat) || 0 })

    // 小程序码扫码进入
    if (options.scene) {
      const gameID = Number(decodeURIComponent(options.scene))
      if (gameID) {
        this.setData({ gameID })
        this.bootstrap()
        return
      }
    }

    // 分享链接进入
    let token = options.invite_token || options.q

    if (options.q) {
      try {
        const decoded = decodeURIComponent(options.q)
        const url = new URL(decoded)
        token = url.searchParams.get('invite_token') || token
      } catch (e) {}
    }

    if (!token) {
      this.setData({ loading: false, error: '邀请已失效，请联系牌友重新分享', canRetry: false })
      return
    }

    this.setData({ inviteToken: token })
    this.bootstrap()
  },

  /** 等待静默登录完成 → 资料未完善则弹完善窗，否则直接入台 */
  bootstrap() {
    if (this._bootstrapping || this.data.joining || this._unloaded) return
    this._bootstrapping = true
    var that = this
    app.ready().then(function() {
      if (that._unloaded) return
      return app.ensureLogin()
    }).then(function() {
      if (that._unloaded) return
      if (app.checkProfileNeeded()) {
        that.setData({ loading: false, profileSheet: true })
        return
      }
      that.proceedJoin()
    }).catch(function() {
      if (!that._unloaded) that.setData({ loading: false, joining: false, canRetry: true, error: '登录未成功，请检查网络后重试，邀请信息已保留' })
    }).then(function() { that._bootstrapping = false })
  },

  proceedJoin() {
    if (this._unloaded || this.data.joining) return
    if (this.data.gameID) {
      this.joinByGameID(this.data.gameID)
    } else if (this.data.inviteToken) {
      this.tryJoin()
    } else {
      this.setData({ loading: false, error: '邀请已失效，请联系牌友重新分享', canRetry: false })
    }
  },

  joinByGameID(gameID) {
    this.setData({ joining: true, loading: false })
    api.post('/games/join', {
      game_id: gameID,
      request_id: api.genRequestID()
    }, { silent: true, timeout: 15000 }).then(res => this.openJoinedRoom(res)).catch(err => this.handleJoinError(err))
  },

  openJoinedRoom(res) {
    if (this._unloaded) return
    wx.redirectTo({
      url: `/pages/room/room?game_id=${res.game_id}${this.data.seat ? '&seat=' + this.data.seat : ''}`,
      fail: () => this.handleJoinError({ message: '已加入房间，但页面未打开，请重试' })
    })
  },

  handleJoinError(err) {
    if (this._unloaded) return
    diagnostics.record('join_fail', {code: diagnostics.errorCode(err)})
    const code = err && err.code
    const messages = {
      UNAUTHORIZED: '登录已过期，请重试登录并继续入桌，邀请信息已保留',
      GAME_FULL: '这张桌已满员，请联系牌友腾出位置后重试',
      MEMBERS_LOCKED: '这张桌已锁定成员，暂时不能加入，请联系牌友',
      INVITE_INVALID: '邀请已失效，请联系牌友重新分享',
      GAME_DISSOLVED: '这张桌已经散了，请联系牌友重新开桌并分享邀请',
      GAME_ENDED: '这张桌已结束，可以查看对局记录',
      ALREADY_IN_GAME: '你已在另一张桌，请先回原房间；离桌后可回来重试',
      SEAT_OCCUPIED: '邀请的座位已被占用，请联系牌友或重试入桌'
    }
    this.setData({
      loading: false, joining: false,
      inGameId: code === 'ALREADY_IN_GAME' ? Number(err.game_id) || 0 : 0,
      endedGameId: code === 'GAME_ENDED' ? Number(err.game_id) || 0 : 0,
      canRetry: ['INVITE_INVALID', 'GAME_DISSOLVED', 'GAME_ENDED', 'MEMBERS_LOCKED'].indexOf(code) < 0,
      error: messages[code] || (err && err.message) || '网络连接未成功，请检查网络后重试'
    })
  },

  goEndedGame() {
    if (this.data.endedGameId) wx.redirectTo({ url: '/pages/game-detail/game-detail?game_id=' + this.data.endedGameId })
  },

  onUnload() {
    this._unloaded = true
  },

  goMyRoom() {
    if (this.data.inGameId) {
      wx.redirectTo({ url: '/pages/room/room?game_id=' + this.data.inGameId })
    }
  },

  // 翻去首页（牌局 tab 页）
  goHome() {
    wx.reLaunch({ url: '/pages/index/index' })
  },

  tryJoin() {
    this.setData({ joining: true, loading: false })
    api.post('/games/join', {
      invite_token: this.data.inviteToken,
      request_id: api.genRequestID()
    }, { silent: true, timeout: 15000 }).then(res => this.openJoinedRoom(res)).catch(err => this.handleJoinError(err))
  },

  // ===== 完善资料弹窗（可关闭，仅入台场景触发） =====
  onProfileSaved() {
    this.setData({ profileSheet: false, profileBlocked: false })
    this.proceedJoin()
  },

  onProfileClose() {
    // 用户拒绝完善：停在当前页给说明 + 重开入口，不骚扰
    this.setData({ profileSheet: false, profileBlocked: true, error: '加入房间前请先完善头像昵称，方便牌友认识你' })
  },

  /** 失败态里重新打开完善弹窗 */
  goCompleteProfile() {
    this.setData({ error: '', profileBlocked: false, profileSheet: true })
  },

  retryJoin() {
    if (this._bootstrapping || this.data.joining) return
    this.setData({ loading: true, error: '', joining: false, profileBlocked: false, inGameId: 0, endedGameId: 0 })
    this.bootstrap()
  }
})
