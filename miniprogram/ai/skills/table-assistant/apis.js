const client = require('./client')
const config = require('../../config')
const guides = require('../../guide')
const ENTRY = '/pages/ai-entry/ai-entry'
function queryParams(query) {
  const values={}
  String(query || '').split('&').forEach(pair=>{const i=pair.indexOf('=');if(i>=0) {try {values[decodeURIComponent(pair.slice(0,i))]=decodeURIComponent(pair.slice(i+1))} catch(e) {}}})
  return {set:(key,value)=>{values[key]=String(value)},get:key=>values[key],has:key=>Object.prototype.hasOwnProperty.call(values,key),delete:key=>{delete values[key]},toString:()=>Object.keys(values).map(key=>encodeURIComponent(key)+'='+encodeURIComponent(values[key])).join('&')}
}
function result(text, data, action, query) {
  const structuredContent = data || {}
  const params=queryParams(query)
  let path=ENTRY
  if(action==='home'||action==='create')path='/pages/index/index'
  if(action==='room'||action==='score')path='/pages/room/room'
  if(action==='history')path='/pages/history/history'
  if(action==='join')path='/pages/join/join'
  if(action==='detail')path='/pages/game-detail/game-detail'
  if(action==='profile')path='/pages/profile/profile'
  if(action==='guide')params.set('action','guide')
  if(action==='replace')params.set('action','replace')
  if(action==='create') {
    params.set('ai_mode',params.get('mode') || 'round')
    if(params.has('rake_target'))params.set('ai_rake_target',params.get('rake_target'))
    if(params.has('rake_per_round'))params.set('ai_rake_per_round',params.get('rake_per_round'))
    params.delete('mode');params.delete('rake_target');params.delete('rake_per_round')
  }
  if(action==='score') {
    params.set('ai_player_id',params.get('player_id'));params.set('ai_amount',params.get('amount'))
    params.delete('player_id');params.delete('amount')
  }
  if(action==='history') {
    params.set('ai_days',params.get('days') || '0');params.set('ai_result',params.get('result') || 'all')
    if(params.has('limit'))params.set('ai_limit',params.get('limit'))
    params.delete('days');params.delete('result');params.delete('limit')
  }
  const finalQuery=params.toString()
  if(action){structuredContent.pagePath=path+(finalQuery?'?'+finalQuery:'');structuredContent.pageTitle=text}
  return {isError:false,content:[{type:'text',text}],structuredContent,
    ...(action?{handoff:()=>({path,query:finalQuery})}:{})}
}
function failure(err) {
  const code = err && err.code || 'UNKNOWN'
  const messages = {UNAUTHORIZED:'登录已过期，请进入小程序重新登录后重试。',LOGIN_FAILED:'微信登录未成功，请检查网络后重试。',NETWORK:'网络请求未成功，请稍后重试。',FORBIDDEN:'无权查看这张牌桌。',ALREADY_IN_GAME:'你已有进行中的牌桌，请先回原房间。',INVALID_INPUT:'参数不正确，请明确模式、牌友和分数后重试。',NOT_FOUND:'没有找到对应的牌桌。',GAME_FULL:'这张桌已满员，请联系牌友腾出位置后再加入。',INVITE_INVALID:'邀请已失效，请联系牌友重新分享。',GAME_DISSOLVED:'这张桌已经散了，请联系牌友重新开桌。',MEMBERS_LOCKED:'这张桌已锁定成员，暂不能加入。'}
  return {isError:true,content:[{type:'text',text:messages[code] || '当前操作未成功，请进入小程序核对状态后重试。'}]}
}
function checked(handler) {return async (args,context) => {try {return await handler(args || {},context || {})} catch(err) {return failure(err)}}}
function integer(value, min, max) {return Number.isInteger(value) && value >= min && value <= max}
function gameSummary(g) {
  return {gameId:Number(g.game_id || g.id),name:g.name || '',status:g.status || '',playerCount:Number(g.player_count) || (g.players || []).filter(p=>!p.status||p.status==='active').length,
    ...(g.mode?{mode:g.mode}:{}),...(typeof g.rake_target==='number'?{rakeTarget:g.rake_target}:{}),...(typeof g.rake_per_round==='number'?{rakePerRound:g.rake_per_round}:{})}
}
function playerSummaries(players) {
  const uid=Number(wx.getStorageSync('user_id'))
  return (players || []).map(p=>({playerId:Number(p.player_id),name:p.nickname || '',seat:Number(p.seat)||0,isSelf:p.is_me===true||Number(p.user_id)===uid,score:Number(p.total_score)||0,status:p.status || '',...(Number.isInteger(p.rank)?{rank:p.rank}:{})}))
}
async function active() {
  const res = await client.request('GET','/games/active')
  return (res.games || []).filter(g=>['forming','active'].includes(g.status))
}
const getCurrentGame = checked(async args => {
  if(args.gameId!==undefined && !integer(args.gameId,1,Number.MAX_SAFE_INTEGER))throw {code:'INVALID_INPUT'}
  if(args.gameId!==undefined) {const raw=await client.request('GET','/games/'+args.gameId);const g=gameSummary(raw);return result('已查询这张牌桌的状态、玩家、座位与积分，点击直接进入房间。',{game:g,players:playerSummaries(raw.players)},'room','game_id='+args.gameId)}
  const games = await active()
  if (!games.length) return result('你目前没有进行中的牌桌，可以进入首页开桌。',{games:[]},'home')
  const g=gameSummary(games[0])
  return result('你的当前牌桌是「'+g.name+'」，已有'+g.playerCount+'人；进入房间可查看积分和分享邀请。',{game:g,players:playerSummaries(games[0].players)},'room','game_id='+g.gameId)
})
const createGame = checked(async args => {
  const mode=args.mode === undefined ? 'round' : args.mode
  const rakeTarget=args.rakeTarget === undefined ? 0 : args.rakeTarget
  const rakePerRound=args.rakePerRound === undefined ? 2 : args.rakePerRound
  if (!['round','free'].includes(mode) || !integer(rakeTarget,0,100000) || !integer(rakePerRound,1,10000) || (mode==='free' && rakeTarget>0) || (args.replaceExisting!==undefined && typeof args.replaceExisting!=='boolean')) throw {code:'INVALID_INPUT'}
  const games=await active()
  if (games.length) {
    const detail=await client.request('GET','/games/'+gameSummary(games[0]).gameId)
    const g=gameSummary({...games[0],...detail})
    const conflict=args.replaceExisting===true || g.mode!==mode || g.rakeTarget!==rakeTarget || (rakeTarget>0 && g.rakePerRound!==rakePerRound)
    const actualMode=g.mode==='round'?'拍钟锁局':g.mode==='free'?'自由记分':'未返回模式'
    const actualFees=g.rakeTarget===undefined?'茶水费配置未返回':g.rakeTarget===0?'茶水费未启用':'茶水费总积分'+g.rakeTarget+'、每局'+(g.rakePerRound===undefined?'未返回':g.rakePerRound)+'分'
    return result('你已有牌桌「'+g.name+'」（房号'+g.gameId+'），实际为'+actualMode+'，'+actualFees+'。没有创建新桌，也未修改原桌。'+(conflict?(args.replaceExisting===true?'你要求结束旧桌再开桌。':'原桌配置与本次要求不同或尚未核实。')+'打开卡片核对原桌，房主本人确认结束后，返回首页按本次配置开桌。':'点击返回原桌继续记分。'),{game:g,players:playerSummaries(detail.players || games[0].players),created:false},conflict?'replace':'room','game_id='+g.gameId+'&mode='+mode+'&rake_target='+rakeTarget+'&rake_per_round='+rakePerRound+'&ai_existing=1')
  }
  // 资料完善仍由原生小程序中可关闭的弹窗完成，不向模型暴露凭证。
  const profile=await client.request('GET','/user/profile')
  if (profile.need_profile || !profile.nickname || !profile.avatar_url) return result('开桌前请进入小程序完善头像昵称，再点击开桌；目前尚未创建房间。',{created:false,mode},'create','mode='+mode+'&rake_target='+rakeTarget+'&rake_per_round='+rakePerRound)
  const res=await client.request('POST','/games',{name:'',mode,rake_target:mode==='round'?rakeTarget:0,rake_per_round:mode==='round'&&rakeTarget>0?rakePerRound:0,request_id:'ai_'+Date.now()+'_'+Math.random().toString(36).slice(2,10)})
  if (!integer(Number(res.game_id),1,Number.MAX_SAFE_INTEGER)) throw {code:'REQUEST_FAILED'}
  return result('牌桌已创建，点击进入房间后分享邀请或房码给好友。',{gameId:Number(res.game_id),created:true,mode},'room','game_id='+Number(res.game_id))
})
const prepareScore = checked(async args => {
  if (!integer(args.amount,1,1000000) || (args.seat !== undefined && !integer(args.seat,1,4)) || (args.playerId !== undefined && !integer(args.playerId,1,Number.MAX_SAFE_INTEGER)) || (args.playerName !== undefined && (typeof args.playerName !== 'string' || !args.playerName.trim() || args.playerName.length>40))) throw {code:'INVALID_INPUT'}
  const games=await active()
  if (!games.length) return result('你目前没有进行中的牌桌，尚未记分。请先开桌或通过朋友邀请入桌。',{prepared:false},'home')
  const gid=gameSummary(games[0]).gameId
  const game=await client.request('GET','/games/'+gid)
  const uid=Number(wx.getStorageSync('user_id'))
  const players=(game.players || []).filter(p=>(!p.status || p.status==='active') && !p.is_me && Number(p.user_id)!==uid)
  const choices=players.map(p=>({playerId:Number(p.player_id),name:p.nickname || '',seat:Number(p.seat)}))
  if(!players.length) return result('这张桌目前没有其他在座牌友，尚未准备或修改积分。请进入房间分享邀请，等牌友入桌后再给分。',{prepared:false,players:[],gameId:gid},'room','game_id='+gid)
  let selected=players.filter(p=>(args.seat === undefined || Number(p.seat)===args.seat) && (args.playerId === undefined || Number(p.player_id)===args.playerId) && (args.playerName === undefined || p.nickname===args.playerName))
  if ((args.playerId === undefined && args.playerName === undefined && args.seat === undefined) || selected.length!==1) return result(args.seat!==undefined?'该座位无人、已离座、是本人，或与指定牌友不一致；请从在座牌友中重选。目前未修改积分。':'请从当前牌友中明确一位接收人；同名时请说明座位。目前未修改积分。',{prepared:false,players:choices},'room','game_id='+gid)
  const target=selected[0]
  return result('已准备给'+(target.nickname || '牌友')+'记'+args.amount+'分；请点击卡片，在小程序给分页确认。当前尚未修改积分。',{prepared:true,amount:args.amount,playerId:Number(target.player_id),playerName:target.nickname || '',gameId:gid},'score','game_id='+gid+'&player_id='+Number(target.player_id)+'&amount='+args.amount)
})
const listHistory = checked(async args => {
  const days=args.days === undefined?0:args.days, limit=args.limit===undefined?5:args.limit, filter=args.result===undefined?'all':args.result
  if (![0,7,30].includes(days) || !integer(limit,1,10) || !['all','win','lose'].includes(filter)) throw {code:'INVALID_INPUT'}
  const res=await client.request('GET','/games/history?page=1&page_size='+limit+'&days='+days+'&result='+(filter==='all'?'':filter))
  const games=(res.games || []).slice(0,limit).map(g=>({...gameSummary(g),myScore:Number(g.my_score)||0,endedAt:g.ended_at || '',pagePath:'/pages/game-detail/game-detail?game_id='+Number(g.game_id || g.id),pageTitle:g.name || '对局记录'}))
  return result(games.length?'已查询到'+games.length+'场战绩，更多记录可进入战绩页查看。':'当前筛选下暂无历史战绩。',{games,total:Number(res.total)||games.length,hasMore:!!res.has_more},'history','days='+days+'&result='+filter+'&limit='+limit)
})
const joinGame = checked(async args => {
  if(!integer(args.gameId,1,Number.MAX_SAFE_INTEGER))throw {code:'INVALID_INPUT'}
  const profile=await client.request('GET','/user/profile')
  if(profile.need_profile || !profile.nickname || !profile.avatar_url)return result('入桌前请在小程序完善资料，再确认加入此房号；目前尚未加入。',{joined:false,gameId:args.gameId},'join','invite_token='+args.gameId)
  const joined=await client.request('POST','/games/join',{game_id:args.gameId,request_id:'ai_join_'+Date.now()+'_'+Math.random().toString(36).slice(2,10)})
  if(!integer(Number(joined.game_id),1,Number.MAX_SAFE_INTEGER))throw {code:'REQUEST_FAILED'}
  const raw=await client.request('GET','/games/'+Number(joined.game_id))
  return result('已加入房号对应的牌桌，进入房间查看玩家和积分；给分仍需你确认。',{joined:true,game:gameSummary(raw),players:playerSummaries(raw.players)},'room','game_id='+Number(joined.game_id))
})
const getGameDetails = checked(async args => {
  if(!integer(args.gameId,1,Number.MAX_SAFE_INTEGER))throw {code:'INVALID_INPUT'}
  const raw=await client.request('GET','/games/'+args.gameId+'/history')
  return result('已查询这场对局的详情、玩家积分和排名；进行中的积分仅为当前记录，已结束时为对局结果。',{game:{...gameSummary(raw),gameId:args.gameId},players:playerSummaries(raw.players)},'detail','game_id='+args.gameId)
})
const getProfile = checked(async () => {
  const [profile,stats]=await Promise.all([client.request('GET','/user/profile'),client.request('GET','/user/stats')])
  return result('已查询你的个人战绩概览，可在我的页面查看详情。',{profile:{name:profile.nickname || '',rank:profile.rank && profile.rank.tier_short || ''},stats:{games:Number(stats.games)||0,totalScore:Number(stats.total_score)||0,winRate:Number(stats.win_rate)||0,averageScore:Number(stats.avg_score)||0}},'profile')
})
function guideTopic(args,context) {
  if(args.topic!==undefined) {if(!Object.prototype.hasOwnProperty.call(guides,args.topic))throw {code:'INVALID_INPUT'};return args.topic}
  const text=typeof context.query==='string'?context.query:''
  if(/资料|头像|昵称/.test(text)&&/完善|未|没|设置|修改/.test(text))return 'profile'
  if(/座位|位置/.test(text)&&/被占|占用|占了|有人/.test(text))return 'seat'
  const matches=[/开桌|开局|建房/.test(text),/邀请|入桌|入座|房码/.test(text),/给分|记分|转分/.test(text),/战绩|历史/.test(text)]
  if(/语音|播报|音色/.test(text))return 'voice'
  if(/茶水费/.test(text)&&/哪里|在哪|设置/.test(text)&&!(/区别|怎么选/.test(text)))return 'fees'
  if(/识别|算番|番种|现场规则/.test(text))return 'manual'
  if(matches.filter(Boolean).length>=3)return 'overview'
  if(/区别|怎么选/.test(text)&&/自由|拍钟|锁局/.test(text))return 'modes'
  if(/给分|转分|怎么记分/.test(text))return 'score'
  if(/邀请|入桌|入座|房码/.test(text))return 'join'
  if(/战绩|历史/.test(text))return 'history'
  if(/开桌|开局|建房/.test(text))return 'create'
  return 'overview'
}
const getGuide = checked(async (args,context) => {
  const topic=guideTopic(args,context),guide=guides[topic]
  return result(config.name+'：'+guide.title+'。'+guide.description+' '+guide.steps.join(' '),{topic,steps:guide.steps},'guide','topic='+topic)
})
const handlers={getCurrentGame,createGame,prepareScore,listHistory,getGuide,joinGame,getGameDetails,getProfile}
const allowed={getCurrentGame:['gameId'],createGame:['mode','rakeTarget','rakePerRound','replaceExisting'],prepareScore:['playerId','playerName','seat','amount'],listHistory:['days','limit','result'],getGuide:['topic'],joinGame:['gameId'],getGameDetails:['gameId'],getProfile:[]}
module.exports=Object.fromEntries(Object.keys(handlers).map(name=>[name,async (args,context)=>{
  args=args===undefined?{}:args
  if(!args || typeof args!=='object' || Array.isArray(args) || Object.keys(args).some(key=>!allowed[name].includes(key))) return failure({code:'INVALID_INPUT'})
  return handlers[name](args,context)
}]))
