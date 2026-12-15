const brand = require('../../config/brand')
// pages/game-detail/game-detail.js — 牌局结算明细页（全场收支总览 + 转分实时流水）
const app = getApp()
const api = require('../../utils/api')
const util = require('../../utils/util')
const guard = require('../../utils/guard')
const scoreTags = require('../../utils/score-tags')

const FLOW_PAGE_SIZE = 5 // 流水默认展示条数，其余折叠

// 风位文字 → SVG 图标名（assets/icons/seat-wind-*.svg），与首页同套资源
const WIND_CLASS_MAP = { '東': 'east', '东': 'east', '南': 'south', '西': 'west', '北': 'north' }
const SEAT_WINDS = ['東', '南', '西', '北'] // seat 1-4 对应风位，wind 文字缺失时兜底

Page({
  data: {
    capsuleTop: 0,
    capsuleHeight: 32,
    gameID: 0,
    detail: null,
    posterPayload: null,
    showPoster: false,
    flow: [],
    flowShown: FLOW_PAGE_SIZE,
    flowPageSize: FLOW_PAGE_SIZE,
    loading: true,
    loadError: false,
    loadErrorMsg: '',
    navPadding: 0
  },

  onLoad(options) {
    if(app.consumeAiHandoff) options=app.consumeAiHandoff('pages/game-detail/game-detail',this,options)
    var cap = util.capsuleBox()
    this.setData({ navPadding: util.navPadding(), capsuleTop: cap.top, capsuleHeight: cap.height })
    this.setData({ gameID: Number(options.game_id) || 0 })
    if (!this.data.gameID) {
      wx.showToast({ title: '无效牌局', icon: 'none' })
      return
    }
    // 先把给分标签配置就绪（24h 缓存 / 后端拉取 / 失败用内置默认）再渲染流水，
    // 新加标签的文案才不会落后一拍
    app.ready().then(()=>{if(guard.ensure(true))return scoreTags.ensureConfig().then(() => this.loadDetail())})
  },

  applyAgentHandoff(options) {
    const id=Number(options.game_id)
    if(!Number.isSafeInteger(id) || id<1)return
    this.setData({gameID:id})
    app.ready().then(()=>{if(guard.ensure(true))return scoreTags.ensureConfig().then(()=>this.loadDetail())})
  },

  loadDetail() {
    this.setData({ loading: true, loadError: false, loadErrorMsg: '' })
    api.get(`/games/${this.data.gameID}/history`).then(res => {
      var myID = Number(app.globalData.userID)
      var myNick = app.globalData.nickname || '我'
      var myPlayerID = 0

      var sum = 0
      var players = (res.players || []).map(p => {
        var score = Number(p.total_score) || 0
        sum += score
        var isMe = Number(p.user_id) === myID
        if (isMe) myPlayerID = Number(p.player_id)
        var windText = p.wind || SEAT_WINDS[(Number(p.seat) || 1) - 1] || ''
        return {
          ...p,
          nickname: p.nickname || '牌友',
          avatar_url: util.resolveAvatarURL(p.avatar_url || ''),
          avatarColor: util.avatarColor(p.nickname),
          wind: windText,
          windClass: WIND_CLASS_MAP[windText] || '',
          isMe: isMe,
          isChampion: p.rank === 1,
          isNegative: score < 0,
          score: score,
          scoreText: (score > 0 ? '+' : '') + score,
          scoreClass: score > 0 ? 'text-positive' : (score < 0 ? 'text-negative' : 'text-secondary')
        }
      })

      var infoByPlayer = {}
      players.forEach(function(p) { infoByPlayer[Number(p.player_id)] = p })

      // 转分流水（新→旧）
      var isRoundMode = res.mode === 'round'
      var list = (res.adjustments || []).filter(function(a) { return a.status === 'accepted' })
      list.sort(function(a, b) {
        var ta = new Date(a.created_at || 0).getTime()
        var tb = new Date(b.created_at || 0).getTime()
        return tb - ta
      })
      var flow = list.map(function(a) {
        var isRake = a.adjustment_type === 'rake'
        var fromId = Number(a.from_player_id)
        var toId = Number(a.to_player_id)
        var from = infoByPlayer[fromId] || { nickname: '牌友', avatarColor: '' }
        var to = infoByPlayer[toId] || { nickname: '牌友' }
        var outgoing = fromId === myPlayerID // 我出分
        var incoming = !isRake && (toId === myPlayerID) // 我得分的
        var mine = outgoing || incoming
        var amount = Number(a.amount) || 0
        var delta = mine ? (outgoing ? -amount : amount) : amount
        // 流水账单不显示 reason，语义交给右边的标签（茶水费/自摸/明杠/…）
        var time = this.formatHM(a.created_at)
        var roundNum = Number(a.round_number) || 0
        var baseTags = scoreTags.labelsOf(a.tags)
        if (isRake) {
          baseTags = ['茶水费'].concat(baseTags)
        }
        return {
          id: a.id,
          fromLabel: outgoing ? ('我 (' + myNick + ')') : from.nickname,
          toLabel: isRake ? '茶水费' : (incoming ? ('我 (' + myNick + ')') : to.nickname),
          fromIsMe: outgoing,
          toIsMe: incoming,
          dirClass: incoming ? 'in' : (outgoing ? 'out' : 'neutral'),
          fromInitial: (from.nickname || '雀')[0],
          roundText: (isRoundMode && roundNum > 0) ? ('第' + roundNum + '局') : '',
          timeText: time,
          subText: time,
          // 给分标签（抽水/自摸/明杠/暗杠/杠爆/抢杠）：code → 中文，空数组就不渲染
          tags: baseTags,
          score: delta,
          scoreText: mine ? ((delta > 0 ? '+' : '') + delta) : String(amount),
          scoreClass: mine
            ? (delta > 0 ? 'text-positive' : (delta < 0 ? 'text-negative' : 'text-secondary'))
            : 'text-secondary'
        }
      }, this)

      var totalRake = list.reduce(function(s, a) {
        return s + (a.adjustment_type === 'rake' ? (Number(a.amount) || 0) : 0)
      }, 0)

      var endedAt = util.toDate(res.ended_at)
      var shown = this.data.flowShown || FLOW_PAGE_SIZE
      if (shown > flow.length) shown = flow.length

      var detailObj = {
        gameName: res.game_name,
        status: res.status,
        statusText: util.statusText(res.status) || '已结束',
        endedText: endedAt
          ? ((endedAt.getMonth() + 1) + '月' + endedAt.getDate() + '日 ' + this.formatHM(res.ended_at) + ' 完结')
          : '',
        isBalanced: players.length > 0 && (sum + totalRake) === 0,
        sumText: isRoundMode ? ('茶水费 ' + totalRake + ' 分') : ('总和 Σ = ' + (sum > 0 ? '+' : '') + sum + ' 分'),
        flowCount: flow.length,
        players: players
      }

      this.setData({
        detail: detailObj,
        posterPayload: {
          gameID: this.data.gameID,
          gameName: detailObj.gameName,
          endedText: detailObj.endedText,
          isBalanced: detailObj.isBalanced,
          isRoundMode: isRoundMode,
          totalRake: totalRake,
          sumText: detailObj.sumText,
          flowCount: detailObj.flowCount,
          players: players,
          adjustments: list
        },
        flow: flow,
        flowShown: shown,
        loading: false
      })
    }).catch(err => {
      // 非本台成员 / 已被清理 / 网络失败：给出兜底，避免白屏
      this.setData({
        loading: false,
        loadError: true,
        loadErrorMsg: (err && err.message) || '牌局记录加载失败'
      })
    })
  },

  goHome() {
    wx.reLaunch({ url: '/pages/index/index' })
  },

  loadMoreFlow() {
    var shown = (this.data.flowShown || FLOW_PAGE_SIZE) + FLOW_PAGE_SIZE
    if (shown > this.data.flow.length) shown = this.data.flow.length
    this.setData({ flowShown: shown })
  },

  collapseFlow() {
    this.setData({ flowShown: FLOW_PAGE_SIZE })
  },

  formatHM(ts) {
    var d = util.toDate(ts)
    if (!d) return ''
    return (d.getHours() < 10 ? '0' : '') + d.getHours() + ':' + (d.getMinutes() < 10 ? '0' : '') + d.getMinutes()
  },

  /** 积分走势曲线：跳转图表分析页 */
  goChart() {
    wx.navigateTo({ url: '/pages/game-chart/game-chart?game_id=' + this.data.gameID })
  },

  /** 打开战绩海报预览弹窗 */
  openPoster() {
    if (!this.data.posterPayload) return
    this.setData({ showPoster: true })
  },

  closePoster() {
    this.setData({ showPoster: false })
  },

  goBack() {
    var pages = getCurrentPages()
    if (pages.length > 1) wx.navigateBack()
    else wx.reLaunch({ url: '/pages/history/history' })
  },

  onShareAppMessage() {
    return {
      title: '「' + (this.data.detail ? this.data.detail.gameName : brand.name) + '」对局明细',
      path: '/pages/history/history',
      imageUrl: '/assets/share/share-brand.jpg'
    }
  }
})
