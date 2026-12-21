// utils/fxsound.js — 桌面动画音效合成器
// 1:1 移植 docs/design/donghuashengyin 的 Web Audio 合成方案：振荡器 + 噪声缓冲 + 滤波包络，
// 不依赖任何音频素材文件。小程序没有浏览器 AudioContext，用 xhs.createWebAudioContext()
// （基础库 2.19.0+，项目 libVersion 3.5.3 满足）；不支持时静默，绝不影响动画本身。
//
// 发射/命中拆成独立函数（slipper/tomato 设计稿是合成一体的 setTimeout 编排），
// 是因为房间页各动画的飞行时长与设计稿 demo 不同，命中音由 room.js 按自己的节奏触发。

var ctx = null
var enabled = true

function getCtx() {
  if (!enabled) return null
  if (!ctx) {
    try {
      if (xhs.createWebAudioContext) ctx = xhs.createWebAudioContext()
    } catch (e) {
      ctx = null
    }
  }
  if (ctx && ctx.state === 'suspended' && typeof ctx.resume === 'function') {
    try {
      ctx.resume()
    } catch (e) {}
  }
  return ctx
}

// 预热：首次在用户点击链路里调用，规避 iOS 对非手势触发的音频限制
function warmup() {
  getCtx()
}

function setEnabled(on) {
  enabled = !!on
}

function isEnabled() {
  return enabled
}

function noiseBuffer(c, seconds) {
  var len = Math.max(1, Math.floor(c.sampleRate * seconds))
  var buf = c.createBuffer(1, len, c.sampleRate)
  var d = buf.getChannelData(0)
  for (var i = 0; i < len; i++) d[i] = Math.random() * 2 - 1
  return buf
}

// 1. 金币飞掠叮当：每枚筹码发射一枚，音高随序号递增（987/1318/2637/3136 Hz × pitch）
function coinClink(index) {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var pitch = 1 + (index || 0) * 0.08
    var freqs = [987 * pitch, 1318 * pitch, 2637 * pitch, 3136 * pitch]
    for (var i = 0; i < freqs.length; i++) {
      var osc = c.createOscillator()
      var gain = c.createGain()
      osc.type = i === 2 ? 'triangle' : 'sine'
      osc.frequency.setValueAtTime(freqs[i], now)
      osc.frequency.exponentialRampToValueAtTime(freqs[i] * 0.985, now + 0.16)
      var base = i === 0 ? 0.28 : (i === 1 ? 0.22 : 0.14)
      gain.gain.setValueAtTime(base, now)
      gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.28)
      osc.connect(gain)
      gain.connect(c.destination)
      osc.start(now)
      osc.stop(now + 0.3)
    }
  } catch (e) {}
}

// 2. 金币到账共鸣和弦：C 大调琶音（1046.5/1318.5/1568/2093 Hz），逐个延迟 20ms
function coinArrival() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var chord = [1046.5, 1318.5, 1568.0, 2093.0]
    for (var i = 0; i < chord.length; i++) {
      var osc = c.createOscillator()
      var gain = c.createGain()
      osc.type = 'sine'
      osc.frequency.setValueAtTime(chord[i], now + i * 0.02)
      gain.gain.setValueAtTime(0.24, now + i * 0.02)
      gain.gain.exponentialRampToValueAtTime(0.0001, now + 0.65)
      osc.connect(gain)
      gain.connect(c.destination)
      osc.start(now + i * 0.02)
      osc.stop(now + 0.7)
    }
  } catch (e) {}
}

// 3. 台下猛踢：低频主冲击（150→45Hz 三角波）+ 木桌受击低通白噪
function kick() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var osc = c.createOscillator()
    var oscGain = c.createGain()
    osc.type = 'triangle'
    osc.frequency.setValueAtTime(150, now)
    osc.frequency.exponentialRampToValueAtTime(45, now + 0.35)
    oscGain.gain.setValueAtTime(0.9, now)
    oscGain.gain.exponentialRampToValueAtTime(0.001, now + 0.38)
    osc.connect(oscGain)
    oscGain.connect(c.destination)
    osc.start(now)
    osc.stop(now + 0.4)

    var buf = noiseBuffer(c, 0.25)
    var noise = c.createBufferSource()
    noise.buffer = buf
    var filter = c.createBiquadFilter()
    filter.type = 'lowpass'
    filter.frequency.setValueAtTime(220, now)
    var noiseGain = c.createGain()
    noiseGain.gain.setValueAtTime(0.45, now)
    noiseGain.gain.exponentialRampToValueAtTime(0.001, now + 0.25)
    noise.connect(filter)
    filter.connect(noiseGain)
    noiseGain.connect(c.destination)
    noise.start(now)
    noise.stop(now + 0.26)
  } catch (e) {}
}

// 4a. 飞拖鞋出手：带通白噪呼啸（800→1400Hz）
function slipperWhoosh() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var whoosh = c.createBufferSource()
    whoosh.buffer = noiseBuffer(c, 0.15)
    var wFilter = c.createBiquadFilter()
    wFilter.type = 'bandpass'
    wFilter.frequency.setValueAtTime(800, now)
    wFilter.frequency.linearRampToValueAtTime(1400, now + 0.12)
    var wGain = c.createGain()
    wGain.gain.setValueAtTime(0.18, now)
    wGain.gain.exponentialRampToValueAtTime(0.001, now + 0.15)
    whoosh.connect(wFilter)
    wFilter.connect(wGain)
    wGain.connect(c.destination)
    whoosh.start(now)
  } catch (e) {}
}

// 4b. 飞拖鞋命中：脆响瞬态（950→260Hz）+ 高通白噪拍击爆裂
function slipperHit() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var hitOsc = c.createOscillator()
    var hitGain = c.createGain()
    hitOsc.type = 'sine'
    hitOsc.frequency.setValueAtTime(950, now)
    hitOsc.frequency.exponentialRampToValueAtTime(260, now + 0.12)
    hitGain.gain.setValueAtTime(0.85, now)
    hitGain.gain.exponentialRampToValueAtTime(0.001, now + 0.14)
    hitOsc.connect(hitGain)
    hitGain.connect(c.destination)
    hitOsc.start(now)
    hitOsc.stop(now + 0.15)

    var len = Math.floor(c.sampleRate * 0.18)
    var buf = c.createBuffer(1, len, c.sampleRate)
    var d = buf.getChannelData(0)
    for (var i = 0; i < len; i++) d[i] = (Math.random() * 2 - 1) * Math.exp(-i / (c.sampleRate * 0.03))
    var slap = c.createBufferSource()
    slap.buffer = buf
    var slapFilter = c.createBiquadFilter()
    slapFilter.type = 'highpass'
    slapFilter.frequency.setValueAtTime(1200, now)
    var slapGain = c.createGain()
    slapGain.gain.setValueAtTime(0.7, now)
    slapGain.gain.exponentialRampToValueAtTime(0.001, now + 0.16)
    slap.connect(slapFilter)
    slapFilter.connect(slapGain)
    slapGain.connect(c.destination)
    slap.start(now)
  } catch (e) {}
}

// 5a. 扔番茄出手：破空上扬（320→680Hz 正弦）
function tomatoWhoosh() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var whooshOsc = c.createOscillator()
    var whooshGain = c.createGain()
    whooshOsc.type = 'sine'
    whooshOsc.frequency.setValueAtTime(320, now)
    whooshOsc.frequency.linearRampToValueAtTime(680, now + 0.3)
    whooshGain.gain.setValueAtTime(0.16, now)
    whooshGain.gain.exponentialRampToValueAtTime(0.001, now + 0.32)
    whooshOsc.connect(whooshGain)
    whooshGain.connect(c.destination)
    whooshOsc.start(now)
    whooshOsc.stop(now + 0.33)
  } catch (e) {}
}

// 5b. 扔番茄爆汁：低音爆破（240→70Hz）+ 带通湿润爆溅白噪
function tomatoSplat() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var popOsc = c.createOscillator()
    var popGain = c.createGain()
    popOsc.type = 'triangle'
    popOsc.frequency.setValueAtTime(240, now)
    popOsc.frequency.exponentialRampToValueAtTime(70, now + 0.22)
    popGain.gain.setValueAtTime(0.65, now)
    popGain.gain.exponentialRampToValueAtTime(0.001, now + 0.24)
    popOsc.connect(popGain)
    popGain.connect(c.destination)
    popOsc.start(now)
    popOsc.stop(now + 0.25)

    var splatLen = Math.floor(c.sampleRate * 0.35)
    var splatBuf = c.createBuffer(1, splatLen, c.sampleRate)
    var data = splatBuf.getChannelData(0)
    for (var i = 0; i < splatLen; i++) {
      data[i] = (Math.random() * 2 - 1) * Math.exp(-i / (c.sampleRate * 0.08))
    }
    var noise = c.createBufferSource()
    noise.buffer = splatBuf
    var filter = c.createBiquadFilter()
    filter.type = 'bandpass'
    filter.frequency.setValueAtTime(900, now)
    filter.Q.setValueAtTime(2.5, now)
    var sGain = c.createGain()
    sGain.gain.setValueAtTime(0.75, now)
    sGain.gain.exponentialRampToValueAtTime(0.001, now + 0.34)
    noise.connect(filter)
    filter.connect(sGain)
    sGain.connect(c.destination)
    noise.start(now)
  } catch (e) {}
}

// 6. 斟靓茶：14 颗上升水泡（400→860Hz）+ 带通潺潺流水白噪（1.4s）
function teaPour() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var duration = 1.4
    var bubbleCount = 14
    for (var b = 0; b < bubbleCount; b++) {
      var bubbleTime = now + (b * (duration / bubbleCount)) + (Math.random() * 0.04)
      var osc = c.createOscillator()
      var gain = c.createGain()
      var baseFreq = 400 + (b * 32) + (Math.random() * 60)
      osc.type = 'sine'
      osc.frequency.setValueAtTime(baseFreq, bubbleTime)
      osc.frequency.exponentialRampToValueAtTime(baseFreq * 1.35, bubbleTime + 0.07)
      gain.gain.setValueAtTime(0.18, bubbleTime)
      gain.gain.exponentialRampToValueAtTime(0.001, bubbleTime + 0.08)
      osc.connect(gain)
      gain.connect(c.destination)
      osc.start(bubbleTime)
      osc.stop(bubbleTime + 0.09)
    }

    var flowLen = Math.floor(c.sampleRate * duration)
    var flowBuf = c.createBuffer(1, flowLen, c.sampleRate)
    var fd = flowBuf.getChannelData(0)
    for (var j = 0; j < flowLen; j++) fd[j] = Math.random() * 2 - 1
    var flowSource = c.createBufferSource()
    flowSource.buffer = flowBuf
    var flowFilter = c.createBiquadFilter()
    flowFilter.type = 'bandpass'
    flowFilter.frequency.setValueAtTime(1400, now)
    flowFilter.frequency.linearRampToValueAtTime(2100, now + duration)
    flowFilter.Q.setValueAtTime(3.5, now)
    var flowGain = c.createGain()
    flowGain.gain.setValueAtTime(0.05, now)
    flowGain.gain.linearRampToValueAtTime(0.2, now + 0.25)
    flowGain.gain.linearRampToValueAtTime(0.15, now + duration - 0.3)
    flowGain.gain.exponentialRampToValueAtTime(0.001, now + duration)
    flowSource.connect(flowFilter)
    flowFilter.connect(flowGain)
    flowGain.connect(c.destination)
    flowSource.start(now)
    flowSource.stop(now + duration + 0.1)
  } catch (e) {}
}

// 7. 拍钟锁局叮声：复用全局单例 WebAudioContext，避免 Android 每次新建 AudioContext 耗尽底层 AudioTrack 导致后续静音
function dingBell() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    // 基频 1760Hz (A6) + 金属泛频 3520Hz (A7)
    var tones = [
      { freq: 1760, gain: 0.62, dur: 1.1 },
      { freq: 3520, gain: 0.28, dur: 0.48 }
    ]
    for (var i = 0; i < tones.length; i++) {
      (function(t) {
        var osc = c.createOscillator()
        var g = c.createGain()
        osc.type = 'sine'
        osc.frequency.setValueAtTime(t.freq, now)
        g.gain.setValueAtTime(t.gain, now)
        g.gain.exponentialRampToValueAtTime(0.0001, now + t.dur)
        osc.connect(g)
        g.connect(c.destination)
        osc.start(now)
        osc.stop(now + t.dur + 0.02)
        setTimeout(function() {
          try { osc.disconnect() } catch (e) {}
          try { g.disconnect() } catch (e) {}
        }, Math.ceil((t.dur + 0.08) * 1000))
      })(tones[i])
    }
  } catch (e) {}
}

// 8. 吸口欧气：升调竖琴琶音 + 闪耀高频尾音
function luckAbsorb() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var notes = [523.25, 659.25, 783.99, 1046.5, 1318.5, 1567.98]
    for (var i = 0; i < notes.length; i++) {
      var t = now + i * 0.08
      var osc = c.createOscillator()
      var g = c.createGain()
      osc.type = i >= 4 ? 'triangle' : 'sine'
      osc.frequency.setValueAtTime(notes[i], t)
      osc.frequency.exponentialRampToValueAtTime(notes[i] * 1.03, t + 0.35)
      g.gain.setValueAtTime(0.22, t)
      g.gain.exponentialRampToValueAtTime(0.0001, t + 0.42)
      osc.connect(g)
      g.connect(c.destination)
      osc.start(t)
      osc.stop(t + 0.44)
    }
  } catch (e) {}
}

// 9. 放礼花：短促升空呼啸 → 烟花爆开 → 不规则噼啪与空气余响。
function fireworkPop() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    // 各层统一接到总音量，避免爆裂叠加时过响。
    var master = c.createGain()
    master.gain.setValueAtTime(0.65, now)
    master.connect(c.destination)
    function burst(t, duration, frequency, volume, type) {
      var source = c.createBufferSource()
      source.buffer = noiseBuffer(c, duration)
      var filter = c.createBiquadFilter()
      filter.type = type || 'bandpass'
      filter.frequency.setValueAtTime(frequency, t)
      filter.Q.setValueAtTime(0.7, t)
      var gain = c.createGain()
      gain.gain.setValueAtTime(0.0001, t)
      gain.gain.linearRampToValueAtTime(volume, t + 0.004)
      gain.gain.exponentialRampToValueAtTime(0.0001, t + duration)
      source.connect(filter)
      filter.connect(gain)
      gain.connect(master)
      source.start(t)
      source.stop(t + duration + 0.01)
    }
    var rise = c.createOscillator()
    var riseGain = c.createGain()
    rise.type = 'sine'
    rise.frequency.setValueAtTime(650, now)
    rise.frequency.exponentialRampToValueAtTime(1800, now + 0.16)
    riseGain.gain.setValueAtTime(0.0001, now)
    riseGain.gain.linearRampToValueAtTime(0.1, now + 0.04)
    riseGain.gain.exponentialRampToValueAtTime(0.0001, now + 0.18)
    rise.connect(riseGain)
    riseGain.connect(master)
    rise.start(now)
    rise.stop(now + 0.19)
    // 爆开保留低频冲击和宽频炸响，不再使用欢快和弦。
    burst(now + 0.16, 0.28, 180, 0.75, 'lowpass')
    burst(now + 0.16, 0.36, 2400, 0.5)
    burst(now + 0.24, 0.55, 3400, 0.1, 'highpass')
    var crackles = [0.29, 0.34, 0.43, 0.51, 0.63, 0.74]
    for (var i = 0; i < crackles.length; i++) {
      burst(now + crackles[i], 0.035 + (i % 3) * 0.018,
        1800 + (i % 4) * 700, 0.2 * Math.pow(0.72, i), 'highpass')
    }
  } catch (e) {}
}

// 10. 扔烟雾弹：软弹「噗」一声 + 持续低通嘶嘶弥散云雾声
function smokePoof() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var thud = c.createOscillator()
    var thudG = c.createGain()
    thud.type = 'sine'
    thud.frequency.setValueAtTime(180, now)
    thud.frequency.exponentialRampToValueAtTime(55, now + 0.16)
    thudG.gain.setValueAtTime(0.45, now)
    thudG.gain.exponentialRampToValueAtTime(0.001, now + 0.18)
    thud.connect(thudG)
    thudG.connect(c.destination)
    thud.start(now)
    thud.stop(now + 0.2)

    var dur = 0.78
    var src = c.createBufferSource()
    src.buffer = noiseBuffer(c, dur)
    var lp = c.createBiquadFilter()
    lp.type = 'lowpass'
    lp.frequency.setValueAtTime(1400, now)
    lp.frequency.exponentialRampToValueAtTime(280, now + dur)
    var ng = c.createGain()
    ng.gain.setValueAtTime(0.02, now)
    ng.gain.linearRampToValueAtTime(0.38, now + 0.08)
    ng.gain.exponentialRampToValueAtTime(0.001, now + dur)
    src.connect(lp)
    lp.connect(ng)
    ng.connect(c.destination)
    src.start(now)
    src.stop(now + dur + 0.05)
  } catch (e) {}
}

// 11. 请喝冰可乐：清脆开瓶「咔哒」+ 碳酸气泡高频「嘶——」+ 上升气泡咕嘟声
function colaPour() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var click = c.createOscillator()
    var clickG = c.createGain()
    click.type = 'square'
    click.frequency.setValueAtTime(1600, now)
    click.frequency.exponentialRampToValueAtTime(420, now + 0.04)
    clickG.gain.setValueAtTime(0.32, now)
    clickG.gain.exponentialRampToValueAtTime(0.001, now + 0.05)
    click.connect(clickG)
    clickG.connect(c.destination)
    click.start(now)
    click.stop(now + 0.06)

    var dur = 1.45
    var fizzSrc = c.createBufferSource()
    fizzSrc.buffer = noiseBuffer(c, dur)
    var hp = c.createBiquadFilter()
    hp.type = 'highpass'
    hp.frequency.setValueAtTime(2800, now + 0.05)
    hp.frequency.linearRampToValueAtTime(4200, now + dur)
    var fizzG = c.createGain()
    fizzG.gain.setValueAtTime(0.01, now + 0.05)
    fizzG.gain.linearRampToValueAtTime(0.24, now + 0.2)
    fizzG.gain.exponentialRampToValueAtTime(0.001, now + dur)
    fizzSrc.connect(hp)
    hp.connect(fizzG)
    fizzG.connect(c.destination)
    fizzSrc.start(now + 0.05)
    fizzSrc.stop(now + dur + 0.05)

    for (var b = 0; b < 16; b++) {
      var bt = now + 0.12 + b * 0.075 + Math.random() * 0.03
      var osc = c.createOscillator()
      var g = c.createGain()
      var f0 = 560 + b * 45 + Math.random() * 80
      osc.type = 'sine'
      osc.frequency.setValueAtTime(f0, bt)
      osc.frequency.exponentialRampToValueAtTime(f0 * 1.45, bt + 0.055)
      g.gain.setValueAtTime(0.14, bt)
      g.gain.exponentialRampToValueAtTime(0.001, bt + 0.065)
      osc.connect(g)
      g.connect(c.destination)
      osc.start(bt)
      osc.stop(bt + 0.07)
    }
  } catch (e) {}
}

// 12. 泼桶冷水：「哗啦——」大片泼水冲击 + 水花飞溅声
function waterSplash() {
  var c = getCtx()
  if (!c) return
  try {
    var now = c.currentTime
    var thump = c.createOscillator()
    var thumpG = c.createGain()
    thump.type = 'triangle'
    thump.frequency.setValueAtTime(190, now)
    thump.frequency.exponentialRampToValueAtTime(60, now + 0.22)
    thumpG.gain.setValueAtTime(0.45, now)
    thumpG.gain.exponentialRampToValueAtTime(0.001, now + 0.24)
    thump.connect(thumpG)
    thumpG.connect(c.destination)
    thump.start(now)
    thump.stop(now + 0.25)

    var dur = 0.85
    var src = c.createBufferSource()
    src.buffer = noiseBuffer(c, dur)
    var bp = c.createBiquadFilter()
    bp.type = 'bandpass'
    bp.frequency.setValueAtTime(1600, now)
    bp.frequency.exponentialRampToValueAtTime(480, now + dur)
    bp.Q.setValueAtTime(0.9, now)
    var ng = c.createGain()
    ng.gain.setValueAtTime(0.02, now)
    ng.gain.linearRampToValueAtTime(0.62, now + 0.07)
    ng.gain.exponentialRampToValueAtTime(0.001, now + dur)
    src.connect(bp)
    bp.connect(ng)
    ng.connect(c.destination)
    src.start(now)
    src.stop(now + dur + 0.05)

    for (var i = 0; i < 8; i++) {
      var dt = now + 0.14 + i * 0.065 + Math.random() * 0.04
      var osc = c.createOscillator()
      var g = c.createGain()
      var f = 700 + Math.random() * 600
      osc.type = 'sine'
      osc.frequency.setValueAtTime(f, dt)
      osc.frequency.exponentialRampToValueAtTime(f * 1.5, dt + 0.05)
      g.gain.setValueAtTime(0.12, dt)
      g.gain.exponentialRampToValueAtTime(0.001, dt + 0.06)
      osc.connect(g)
      g.connect(c.destination)
      osc.start(dt)
      osc.stop(dt + 0.065)
    }
  } catch (e) {}
}

module.exports = {
  warmup: warmup,
  setEnabled: setEnabled,
  isEnabled: isEnabled,
  coinClink: coinClink,
  coinArrival: coinArrival,
  kick: kick,
  slipperWhoosh: slipperWhoosh,
  slipperHit: slipperHit,
  tomatoWhoosh: tomatoWhoosh,
  tomatoSplat: tomatoSplat,
  teaPour: teaPour,
  dingBell: dingBell,
  luckAbsorb: luckAbsorb,
  fireworkPop: fireworkPop,
  smokePoof: smokePoof,
  colaPour: colaPour,
  waterSplash: waterSplash
}
