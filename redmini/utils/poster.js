const brand = require('../config/brand')
// utils/poster.js — 对局战绩海报 Canvas 2D 绘制引擎（750×1180 竖版）
// 复用 game-detail 已拉取的 history 数据与 game-chart 同款累计走势算法，零后端改造即可绘制高清战绩图。

const POSTER_W = 750
const POSTER_H = 1180
const LINE_COLORS = ['#1b6b4a', '#0284c7', '#d97706', '#b91c1c', '#7c3aed', '#0f766e']
const DEFAULT_QR_PATH = '/assets/share/mp-qrcode.jpg'

/**
 * 计算每位玩家的逐笔累计积分曲线（与 pages/game-chart/game-chart.js 保持一致）
 * @param {Array} players 玩家列表
 * @param {Array} adjustments 原始或已过滤的流水列表
 * @returns {{ series: Object, stepCount: number, roundCount: number }}
 */
function buildCumulativeSeries(players, adjustments) {
  var list = (players || []).slice()
  var cum = {}
  var byPlayerID = {}
  list.forEach(function(p) {
    var pid = Number(p.player_id)
    cum[pid] = [0]
    byPlayerID[pid] = p
  })

  var accepted = (adjustments || []).filter(function(a) {
    return !a.status || a.status === 'accepted'
  })
  accepted.sort(function(a, b) {
    var ta = new Date(a.created_at || 0).getTime() || (a.id || 0)
    var tb = new Date(b.created_at || 0).getTime() || (b.id || 0)
    return ta - tb
  })

  var roundSet = {}
  accepted.forEach(function(a) {
    var isRake = a.adjustment_type === 'rake'
    var fromID = Number(a.from_player_id)
    var toID = isRake ? 0 : Number(a.to_player_id)
    var amount = Number(a.amount) || 0
    var rNum = Number(a.round_number) || 0
    if (rNum > 0) roundSet[rNum] = true

    Object.keys(cum).forEach(function(pidKey) {
      var pid = Number(pidKey)
      var arr = cum[pid]
      var v = arr[arr.length - 1]
      if (fromID && pid === fromID) v -= amount
      if (!isRake && toID && pid === toID) v += amount
      arr.push(v)
    })
  })

  return {
    series: cum,
    stepCount: accepted.length,
    roundCount: Object.keys(roundSet).length
  }
}

/**
 * 组装战局摘要文案（纯积分合规口径）
 */
function buildSummaryItems(payload, trendMeta) {
  var items = []
  var flowCount = Number(payload.flowCount) || trendMeta.stepCount || 0
  if (payload.isRoundMode) {
    if (trendMeta.roundCount > 0) items.push('共 ' + trendMeta.roundCount + ' 局')
    items.push(flowCount + ' 笔过数')
    items.push('茶水费 ' + (Number(payload.totalRake) || 0) + ' 分')
  } else {
    items.push('共 ' + flowCount + ' 笔过数')
    items.push(payload.isBalanced ? '零和已平账' : (payload.sumText || '积分已结算'))
  }
  return items
}

/**
 * 兼容低版本基础库的圆角矩形路径
 */
function roundRectPath(ctx, x, y, w, h, r) {
  var radius = Math.min(r, w / 2, h / 2)
  ctx.beginPath()
  ctx.moveTo(x + radius, y)
  ctx.arcTo(x + w, y, x + w, y + h, radius)
  ctx.arcTo(x + w, y + h, x, y + h, radius)
  ctx.arcTo(x, y + h, x, y, radius)
  ctx.arcTo(x, y, x + w, y, radius)
  ctx.closePath()
}

/**
 * 单行文字按最大像素宽度截断并追加省略号
 */
function truncateText(ctx, text, maxWidth) {
  var str = String(text || '')
  if (!str || ctx.measureText(str).width <= maxWidth) return str
  var ellipsis = '…'
  var lo = 0
  var hi = str.length
  while (lo < hi) {
    var mid = Math.ceil((lo + hi) / 2)
    if (ctx.measureText(str.slice(0, mid) + ellipsis).width <= maxWidth) lo = mid
    else hi = mid - 1
  }
  return str.slice(0, Math.max(1, lo)) + ellipsis
}

/**
 * 将本地路径或网络图片加载为 Canvas 2D Image 对象，失败返回 null（不阻塞整图绘制）
 */
function loadCanvasImage(canvas, src, timeoutMs) {
  return new Promise(function(resolve) {
    if (!src || !canvas || !canvas.createImage) {
      resolve(null)
      return
    }
    var settled = false
    var timer = setTimeout(function() {
      if (!settled) { settled = true; resolve(null) }
    }, timeoutMs || 4000)

    var finish = function(img) {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve(img || null)
    }

    var bindImg = function(localSrc) {
      try {
        var img = canvas.createImage()
        img.onload = function() { finish(img) }
        img.onerror = function() { finish(null) }
        img.src = localSrc
      } catch (_) {
        finish(null)
      }
    }

    if (/^https?:\/\//i.test(src)) {
      xhs.downloadFile({
        url: src,
        success: function(res) {
          if (res && res.statusCode === 200 && res.tempFilePath) {
            bindImg(res.tempFilePath)
          } else {
            finish(null)
          }
        },
        fail: function() { finish(null) }
      })
    } else {
      bindImg(src)
    }
  })
}

/**
 * 圆形头像绘制（有图画图，无图/下载失败降级为纯色圆底 + 首字）
 */
function drawAvatar(ctx, cx, cy, r, img, bgColor, initial, windText) {
  ctx.save()
  ctx.beginPath()
  ctx.arc(cx, cy, r, 0, Math.PI * 2)
  ctx.closePath()
  ctx.fillStyle = bgColor || '#1b6b4a'
  ctx.fill()

  if (img) {
    ctx.clip()
    ctx.drawImage(img, cx - r, cy - r, r * 2, r * 2)
  } else {
    ctx.fillStyle = '#ffffff'
    ctx.font = 'bold ' + Math.round(r * 0.92) + 'px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.fillText(initial || '牌', cx, cy + 1)
  }
  ctx.restore()

  // 右下角风位小标
  if (windText) {
    var wr = 13
    var wxPos = cx + r - 3
    var wyPos = cy + r - 3
    ctx.save()
    ctx.beginPath()
    ctx.arc(wxPos, wyPos, wr, 0, Math.PI * 2)
    ctx.fillStyle = '#ffffff'
    ctx.fill()
    ctx.lineWidth = 1.5
    ctx.strokeStyle = '#d5e4dc'
    ctx.stroke()
    ctx.fillStyle = '#005235'
    ctx.font = 'bold 14px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.fillText(windText, wxPos, wyPos + 0.5)
    ctx.restore()
  }
}

/**
 * 绘制迷你累计积分走势图
 */
function drawMiniTrendChart(ctx, box, players, seriesMap) {
  var x0 = box.x
  var y0 = box.y
  var w = box.w
  var h = box.h

  // 卡片白底
  ctx.save()
  roundRectPath(ctx, x0, y0, w, h, 24)
  ctx.fillStyle = '#ffffff'
  ctx.fill()
  ctx.lineWidth = 1.5
  ctx.strokeStyle = 'rgba(0, 82, 53, 0.08)'
  ctx.stroke()
  ctx.restore()

  // 区块标题
  roundRectPath(ctx, x0 + 26, y0 + 24, 6, 24, 3)
  ctx.fillStyle = '#005235'
  ctx.fill()
  ctx.fillStyle = '#0b1c30'
  ctx.font = 'bold 24px -apple-system, BlinkMacSystemFont, sans-serif'
  ctx.textAlign = 'left'
  ctx.textBaseline = 'middle'
  ctx.fillText('积分走势曲线', x0 + 42, y0 + 36)

  var list = (players || []).slice(0, 6)
  // 顶部图例（靠右横排，最多展示前 4 位以防拥挤）
  var legendPlayers = list.slice(0, 4)
  var legendRight = x0 + w - 24
  ctx.font = '18px -apple-system, BlinkMacSystemFont, sans-serif'
  ctx.textBaseline = 'middle'
  for (var li = legendPlayers.length - 1; li >= 0; li--) {
    var lp = legendPlayers[li]
    var lName = truncateText(ctx, lp.nickname || '牌友', 76)
    var textW = ctx.measureText(lName).width
    ctx.fillStyle = '#3f4943'
    ctx.textAlign = 'right'
    ctx.fillText(lName, legendRight, y0 + 36)
    var dotX = legendRight - textW - 10
    ctx.beginPath()
    ctx.arc(dotX, y0 + 36, 5, 0, Math.PI * 2)
    ctx.fillStyle = LINE_COLORS[li % LINE_COLORS.length]
    ctx.fill()
    legendRight = dotX - 18
  }

  // 检查是否有折线步进数据
  var maxLen = 0
  list.forEach(function(p) {
    var arr = seriesMap[Number(p.player_id)] || [0]
    if (arr.length > maxLen) maxLen = arr.length
  })

  var plotL = x0 + 54
  var plotR = x0 + w - 62
  var plotT = y0 + 76
  var plotB = y0 + h - 26
  var plotW = plotR - plotL
  var plotH = plotB - plotT

  if (!list.length || maxLen <= 1) {
    ctx.fillStyle = '#6f7a72'
    ctx.font = '22px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.fillText('本场暂无转分流水曲线', x0 + w / 2, (plotT + plotB) / 2)
    return
  }

  var allVals = [0]
  list.forEach(function(p) {
    var arr = seriesMap[Number(p.player_id)] || [0]
    allVals = allVals.concat(arr)
  })
  var maxV = Math.max.apply(null, allVals)
  var minV = Math.min.apply(null, allVals)
  if (maxV === minV) { maxV += 10; minV -= 10 }
  var span = maxV - minV
  maxV += span * 0.12
  minV -= span * 0.12

  var xAt = function(i) { return plotL + (i / (maxLen - 1)) * plotW }
  var yAt = function(v) { return plotT + (1 - (v - minV) / (maxV - minV)) * plotH }

  // 淡灰背景网格框 + 0 基准虚线
  ctx.save()
  ctx.strokeStyle = '#e5ece7'
  ctx.lineWidth = 1
  ctx.beginPath()
  ctx.moveTo(plotL, plotT)
  ctx.lineTo(plotR, plotT)
  ctx.moveTo(plotL, plotB)
  ctx.lineTo(plotR, plotB)
  ctx.stroke()

  var yZero = yAt(0)
  ctx.strokeStyle = '#9db2a5'
  ctx.lineWidth = 1.5
  ctx.setLineDash([6, 6])
  ctx.beginPath()
  ctx.moveTo(plotL, yZero)
  ctx.lineTo(plotR, yZero)
  ctx.stroke()
  ctx.setLineDash([])

  ctx.fillStyle = '#6f7a72'
  ctx.font = '18px -apple-system, BlinkMacSystemFont, sans-serif'
  ctx.textAlign = 'right'
  ctx.textBaseline = 'middle'
  ctx.fillText('0', plotL - 10, yZero)
  ctx.restore()

  // 绘制折线，并收集终点标签做防重叠微调
  var endLabels = []
  list.forEach(function(p, idx) {
    var arr = seriesMap[Number(p.player_id)] || [0]
    var color = LINE_COLORS[idx % LINE_COLORS.length]
    ctx.save()
    ctx.strokeStyle = color
    ctx.lineWidth = 3.5
    ctx.lineJoin = 'round'
    ctx.lineCap = 'round'
    ctx.beginPath()
    arr.forEach(function(v, i) {
      if (i === 0) ctx.moveTo(xAt(i), yAt(v))
      else ctx.lineTo(xAt(i), yAt(v))
    })
    ctx.stroke()

    var lastVal = arr[arr.length - 1]
    var lx = xAt(arr.length - 1)
    var ly = yAt(lastVal)
    ctx.beginPath()
    ctx.arc(lx, ly, 5, 0, Math.PI * 2)
    ctx.fillStyle = color
    ctx.fill()
    ctx.lineWidth = 2
    ctx.strokeStyle = '#ffffff'
    ctx.stroke()
    ctx.restore()

    endLabels.push({
      y: ly,
      color: color,
      text: (lastVal > 0 ? '+' : '') + lastVal
    })
  })

  // 终点数值防重叠：按 y 升序拉最小间距 20px
  endLabels.sort(function(a, b) { return a.y - b.y })
  for (var i = 1; i < endLabels.length; i++) {
    if (endLabels[i].y - endLabels[i - 1].y < 20) {
      endLabels[i].y = endLabels[i - 1].y + 20
    }
  }
  ctx.font = 'bold 18px -apple-system, BlinkMacSystemFont, sans-serif'
  ctx.textAlign = 'left'
  ctx.textBaseline = 'middle'
  endLabels.forEach(function(lb) {
    var clampedY = Math.max(plotT + 8, Math.min(plotB - 8, lb.y))
    ctx.fillStyle = lb.color
    ctx.fillText(lb.text, plotR + 10, clampedY)
  })
}

/**
 * 绘制底部小程序码或降级产品品牌标
 */
function drawQrOrFallback(ctx, qrImg, x, y, size) {
  ctx.save()
  if (qrImg) {
    roundRectPath(ctx, x, y, size, size, 16)
    ctx.fillStyle = '#ffffff'
    ctx.fill()
    ctx.clip()
    ctx.drawImage(qrImg, x + 4, y + 4, size - 8, size - 8)
    ctx.restore()
    return
  }

  // 尚未放入 mp-qrcode.png 时的体面兜底标
  roundRectPath(ctx, x, y, size, size, 18)
  ctx.fillStyle = '#f0faf4'
  ctx.fill()
  ctx.lineWidth = 2
  ctx.strokeStyle = '#8ad6ae'
  ctx.stroke()

  ctx.fillStyle = '#005235'
  ctx.font = 'bold ' + Math.min(26, Math.floor((size - 16) / brand.name.length)) + 'px -apple-system, BlinkMacSystemFont, sans-serif'
  ctx.textAlign = 'center'
  ctx.textBaseline = 'middle'
  ctx.fillText(brand.name, x + size / 2, y + size / 2 - 14)

  ctx.fillStyle = '#3f4943'
  ctx.font = '16px -apple-system, BlinkMacSystemFont, sans-serif'
  ctx.fillText('微信搜一搜', x + size / 2, y + size / 2 + 24)
  ctx.restore()
}

/**
 * 主入口：在 Canvas 2D 节点上绘制完整的 750×1180 战绩海报
 * @param {Object} canvasNode xhs.createSelectorQuery 返回的 canvas node
 * @param {Object} payload 海报数据
 * @returns {Promise<{ width: number, height: number, dpr: number }>}
 */
function renderMatchPoster(canvasNode, payload) {
  var players = (payload.players || []).slice()
  var isTwoOrLess = players.length > 0 && players.length <= 2
  var rankH = isTwoOrLess ? 230 : 382
  var posterH = isTwoOrLess ? (POSTER_H - 152) : POSTER_H
  var dpr = 2
  canvasNode.width = POSTER_W * dpr
  canvasNode.height = posterH * dpr
  var ctx = canvasNode.getContext('2d')
  ctx.scale(dpr, dpr)

  var trendMeta = buildCumulativeSeries(players, payload.adjustments || [])
  var qrPath = payload.qrCodePath || DEFAULT_QR_PATH

  // 并行预加载头像与小程序码（任何单张失败都优雅降级，不阻塞绘制）
  var avatarTasks = players.slice(0, 6).map(function(p) {
    return loadCanvasImage(canvasNode, p.avatar_url || '', 3500)
  })
  var qrTask = loadCanvasImage(canvasNode, qrPath, 2000)

  return Promise.all([Promise.all(avatarTasks), qrTask]).then(function(results) {
    var avatarImgs = results[0]
    var qrImg = results[1]

    // 0. 整图浅灰绿底色
    ctx.fillStyle = '#f4f7f4'
    ctx.fillRect(0, 0, POSTER_W, posterH)

    // 1. 顶部翡翠绿渐变头图（y: 0 ~ 214）
    var headerGrad = ctx.createLinearGradient(0, 0, POSTER_W, 214)
    headerGrad.addColorStop(0, '#00472e')
    headerGrad.addColorStop(0.6, '#005235')
    headerGrad.addColorStop(1, '#1b6b4a')
    ctx.fillStyle = headerGrad
    ctx.fillRect(0, 0, POSTER_W, 214)

    // 右上角柔和装饰光环
    ctx.save()
    ctx.beginPath()
    ctx.arc(POSTER_W - 40, 26, 130, 0, Math.PI * 2)
    ctx.fillStyle = 'rgba(166, 243, 201, 0.08)'
    ctx.fill()
    ctx.beginPath()
    ctx.arc(POSTER_W - 110, 140, 72, 0, Math.PI * 2)
    ctx.fillStyle = 'rgba(255, 255, 255, 0.05)'
    ctx.fill()
    ctx.restore()

    // 品牌胶囊（按实际文字宽度自适应留白，避免不同机型字体撑满边框）
    var brandText = brand.name + ' · 战绩单'
    ctx.font = 'bold 20px -apple-system, BlinkMacSystemFont, sans-serif'
    var brandPillW = Math.ceil(ctx.measureText(brandText).width) + 44
    roundRectPath(ctx, 36, 32, brandPillW, 40, 20)
    ctx.fillStyle = 'rgba(255, 255, 255, 0.14)'
    ctx.fill()
    ctx.strokeStyle = 'rgba(166, 243, 201, 0.35)'
    ctx.lineWidth = 1.5
    ctx.stroke()
    ctx.fillStyle = '#d4fce6'
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.fillText(brandText, 36 + brandPillW / 2, 52)

    // 零和已平账徽章（右上，与左上品牌胶囊同高自适应）
    if (payload.isBalanced) {
      var balText = '✓ 零和已平账'
      ctx.font = 'bold 20px -apple-system, BlinkMacSystemFont, sans-serif'
      var balPillW = Math.ceil(ctx.measureText(balText).width) + 40
      var balX = POSTER_W - 36 - balPillW
      roundRectPath(ctx, balX, 32, balPillW, 40, 20)
      ctx.fillStyle = 'rgba(166, 243, 201, 0.22)'
      ctx.fill()
      ctx.strokeStyle = 'rgba(166, 243, 201, 0.65)'
      ctx.lineWidth = 1.5
      ctx.stroke()
      ctx.fillStyle = '#d4fce6'
      ctx.textAlign = 'center'
      ctx.textBaseline = 'middle'
      ctx.fillText(balText, balX + balPillW / 2, 52)
    }

    // 牌局名称 + 完结时间
    ctx.fillStyle = '#ffffff'
    ctx.font = 'bold 36px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.textAlign = 'left'
    ctx.textBaseline = 'middle'
    ctx.fillText(truncateText(ctx, payload.gameName || '牌局结算战绩', 678), 36, 110)

    ctx.fillStyle = 'rgba(230, 250, 238, 0.86)'
    ctx.font = '22px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.fillText(payload.endedText || '本场对局已结束', 36, 152)

    // 2. 全场收支总览卡片（1~2人单行紧凑 230px，3~4人双行 382px）
    var rankX = 36
    var rankY = 184
    var rankW = POSTER_W - 72
    ctx.save()
    roundRectPath(ctx, rankX, rankY, rankW, rankH, 24)
    ctx.fillStyle = '#ffffff'
    ctx.fill()
    ctx.lineWidth = 1.5
    ctx.strokeStyle = 'rgba(0, 82, 53, 0.08)'
    ctx.stroke()
    ctx.restore()

    // 卡片头部
    roundRectPath(ctx, rankX + 26, rankY + 24, 6, 24, 3)
    ctx.fillStyle = '#005235'
    ctx.fill()
    ctx.fillStyle = '#0b1c30'
    ctx.font = 'bold 24px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.textAlign = 'left'
    ctx.textBaseline = 'middle'
    ctx.fillText('全场收支总览', rankX + 42, rankY + 36)

    ctx.fillStyle = '#6f7a72'
    ctx.font = '20px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.textAlign = 'right'
    ctx.fillText('共 ' + players.length + ' 位牌友', rankX + rankW - 24, rankY + 36)

    if (players.length <= 4) {
      // 2×2 宫格（还原明细页视觉）
      var gap = 16
      var cellW = (rankW - 48 - gap) / 2
      var cellH = 136
      players.forEach(function(p, i) {
        var col = i % 2
        var row = Math.floor(i / 2)
        var cx = rankX + 24 + col * (cellW + gap)
        var cy = rankY + 72 + row * (cellH + gap)
        var isChamp = !!p.isChampion && Number(p.score) > 0
        var isNeg = Number(p.score) < 0

        ctx.save()
        roundRectPath(ctx, cx, cy, cellW, cellH, 18)
        if (isChamp) {
          var cg = ctx.createLinearGradient(cx, cy, cx, cy + cellH)
          cg.addColorStop(0, '#ecfdf5')
          cg.addColorStop(1, '#ffffff')
          ctx.fillStyle = cg
        } else {
          ctx.fillStyle = '#fafcfa'
        }
        ctx.fill()
        ctx.lineWidth = 1.5
        ctx.strokeStyle = isChamp
          ? 'rgba(138, 214, 174, 0.95)'
          : (isNeg ? 'rgba(176, 45, 41, 0.22)' : 'rgba(11, 28, 48, 0.06)')
        ctx.stroke()
        ctx.restore()

        // 头像 + 昵称
        drawAvatar(ctx, cx + 42, cy + 44, 24, avatarImgs[i], p.avatarColor, (p.nickname || '牌')[0], p.wind)
        ctx.fillStyle = '#0b1c30'
        ctx.font = 'bold 22px -apple-system, BlinkMacSystemFont, sans-serif'
        ctx.textAlign = 'left'
        ctx.textBaseline = 'middle'
        var nickStr = (p.nickname || '牌友') + (p.isMe ? ' (我)' : '')
        ctx.fillText(truncateText(ctx, nickStr, cellW - 92), cx + 78, cy + 44)

        // 底行：大赢家徽章/排名 + 大号净胜分
        if (isChamp) {
          var champText = '👑 全场大赢家'
          ctx.font = 'bold 17px -apple-system, BlinkMacSystemFont, sans-serif'
          var champW = Math.ceil(ctx.measureText(champText).width) + 28
          roundRectPath(ctx, cx + 18, cy + 87, champW, 32, 16)
          ctx.fillStyle = '#fbbf24'
          ctx.fill()
          ctx.fillStyle = '#451a03'
          ctx.textAlign = 'center'
          ctx.textBaseline = 'middle'
          ctx.fillText(champText, cx + 18 + champW / 2, cy + 103)
        } else {
          ctx.fillStyle = '#6f7a72'
          ctx.font = '20px -apple-system, BlinkMacSystemFont, sans-serif'
          ctx.textAlign = 'left'
          ctx.textBaseline = 'middle'
          ctx.fillText(p.rank ? ('第 ' + p.rank + ' 名') : '参与者', cx + 18, cy + 103)
        }

        ctx.fillStyle = Number(p.score) > 0 ? '#005235' : (isNeg ? '#8e1215' : '#6f7a72')
        ctx.font = 'bold 36px -apple-system, BlinkMacSystemFont, sans-serif'
        ctx.textAlign = 'right'
        ctx.textBaseline = 'middle'
        ctx.fillText(p.scoreText || '0', cx + cellW - 18, cy + 101)
      })
    } else {
      // 多人局（>4人）：紧凑排行列表（最多 6 行）
      var showList = players.slice(0, 6)
      var rowH = 46
      showList.forEach(function(p, i) {
        var ry = rankY + 72 + i * rowH
        var isNeg = Number(p.score) < 0
        if (i > 0) {
          ctx.strokeStyle = 'rgba(0, 0, 0, 0.05)'
          ctx.lineWidth = 1
          ctx.beginPath()
          ctx.moveTo(rankX + 24, ry)
          ctx.lineTo(rankX + rankW - 24, ry)
          ctx.stroke()
        }
        ctx.fillStyle = p.isChampion ? '#b45309' : '#6f7a72'
        ctx.font = 'bold 20px -apple-system, BlinkMacSystemFont, sans-serif'
        ctx.textAlign = 'left'
        ctx.textBaseline = 'middle'
        ctx.fillText(p.isChampion ? '👑' : ('#' + (p.rank || (i + 1))), rankX + 26, ry + rowH / 2)

        drawAvatar(ctx, rankX + 86, ry + rowH / 2, 16, avatarImgs[i], p.avatarColor, (p.nickname || '牌')[0], '')
        ctx.fillStyle = '#0b1c30'
        ctx.font = 'bold 22px -apple-system, BlinkMacSystemFont, sans-serif'
        ctx.fillText(truncateText(ctx, (p.nickname || '牌友') + (p.isMe ? ' (我)' : ''), 340), rankX + 114, ry + rowH / 2)

        ctx.fillStyle = Number(p.score) > 0 ? '#005235' : (isNeg ? '#8e1215' : '#6f7a72')
        ctx.font = 'bold 28px -apple-system, BlinkMacSystemFont, sans-serif'
        ctx.textAlign = 'right'
        ctx.fillText(p.scoreText || '0', rankX + rankW - 26, ry + rowH / 2)
      })
    }

    // 3. 迷你积分走势图
    var chartY = rankY + rankH + 20
    drawMiniTrendChart(ctx, { x: 36, y: chartY, w: POSTER_W - 72, h: 282 }, players, trendMeta.series)

    // 4. 战局摘要条
    var sumY = chartY + 282 + 20
    var sumH = 62
    roundRectPath(ctx, 36, sumY, POSTER_W - 72, sumH, 18)
    ctx.fillStyle = '#eaf2ec'
    ctx.fill()
    var sumItems = buildSummaryItems(payload, trendMeta)
    ctx.fillStyle = '#1b4332'
    ctx.font = 'bold 22px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.textAlign = 'center'
    ctx.textBaseline = 'middle'
    ctx.fillText(sumItems.join('   ·   '), POSTER_W / 2, sumY + sumH / 2)

    // 5. 底部拉新尾栏
    var footY = sumY + sumH + 20
    var footH = 176
    roundRectPath(ctx, 36, footY, POSTER_W - 72, footH, 24)
    ctx.fillStyle = '#ffffff'
    ctx.fill()
    ctx.lineWidth = 1.5
    ctx.strokeStyle = 'rgba(0, 82, 53, 0.08)'
    ctx.stroke()

    ctx.textAlign = 'left'
    ctx.textBaseline = 'middle'
    ctx.fillStyle = '#0b1c30'
    ctx.font = 'bold 30px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.fillText(brand.name, 64, footY + 52)

    ctx.fillStyle = '#3f4943'
    ctx.font = '22px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.fillText('免费无广告 · 牌友聚会记分神器', 64, footY + 94)

    ctx.fillStyle = '#005235'
    ctx.font = 'bold 20px -apple-system, BlinkMacSystemFont, sans-serif'
    ctx.fillText('长按识别小程序码，一键开台计分', 64, footY + 132)

    drawQrOrFallback(ctx, qrImg, POSTER_W - 36 - 24 - 136, footY + 20, 136)

    return { width: POSTER_W, height: posterH, dpr: dpr }
  })
}

module.exports = {
  POSTER_W: POSTER_W,
  POSTER_H: POSTER_H,
  buildCumulativeSeries: buildCumulativeSeries,
  buildSummaryItems: buildSummaryItems,
  renderMatchPoster: renderMatchPoster
}
