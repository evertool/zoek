const client = require('./client')
const config = require('../../config')
const ENTRY = '/pages/ai-entry/ai-entry'
function result(text, data, action, query) {
  const structuredContent = data || {}
  if (action) {structuredContent.pagePath = ENTRY + '?action=' + action + (query ? '&' + query : '');structuredContent.pageTitle = text}
  return {isError:false, content:[{type:'text',text}], structuredContent,
    ...(action ? {handoff:() => ({query:'action=' + action + (query ? '&' + query : '')})} : {})}
}
function failure(err) {
  const code = err && err.code || 'UNKNOWN'
  const messages = {UNAUTHORIZED:'登录已过期，请进入小程序重新登录后重试。',LOGIN_FAILED:'微信登录未成功，请检查网络后重试。',NETWORK:'网络请求未成功，请稍后重试。',FORBIDDEN:'无权查看这张牌桌。',ALREADY_IN_GAME:'你已有进行中的牌桌，请先回原房间。',INVALID_INPUT:'参数不正确，请明确模式、牌友和分数后重试。',NOT_FOUND:'没有找到对应的牌桌。'}
  return {isError:true,content:[{type:'text',text:messages[code] || '当前操作未成功，请进入小程序核对状态后重试。'}]}
}
function checked(handler) {return async args => {try {return await handler(args || {})} catch(err) {return failure(err)}}}
function integer(value, min, max) {return Number.isInteger(value) && value >= min && value <= max}
function gameSummary(g) {return {gameId:Number(g.game_id || g.id),name:g.name || '',status:g.status || '',playerCount:Number(g.player_count) || (g.players || []).filter(p=>p.status !== 'left').length}}
async function active() {
  const res = await client.request('GET','/games/active')
  return (res.games || []).filter(g=>['forming','active'].includes(g.status))
}
const getCurrentGame = checked(async () => {
  const games = await active()
  if (!games.length) return result('你目前没有进行中的牌桌，可以进入首页开桌。',{games:[]},'home')
  const g=gameSummary(games[0])
  return result('已找到你的当前牌桌，点击卡片打开房间。',{game:g},'room','game_id='+g.gameId)
})
const createGame = checked(async args => {
  const mode=args.mode === undefined ? 'round' : args.mode
  const rakeTarget=args.rakeTarget === undefined ? 0 : args.rakeTarget
  const rakePerRound=args.rakePerRound === undefined ? 2 : args.rakePerRound
  if (!['round','free'].includes(mode) || !integer(rakeTarget,0,100000) || !integer(rakePerRound,1,10000) || (mode==='free' && rakeTarget>0)) throw {code:'INVALID_INPUT'}
  const games=await active()
  if (games.length) {const g=gameSummary(games[0]);return result('你已有进行中的牌桌，没有重复开桌，点击返回原房间。',{game:g,created:false},'room','game_id='+g.gameId)}
  // 资料完善仍由原生小程序中可关闭的弹窗完成，不向模型暴露凭证。
  const profile=await client.request('GET','/user/profile')
  if (profile.need_profile || !profile.nickname || !profile.avatar_url) return result('开桌前请进入小程序完善头像昵称，再点击开桌；目前尚未创建房间。',{created:false,mode},'create','mode='+mode+'&rake_target='+rakeTarget+'&rake_per_round='+rakePerRound)
  const res=await client.request('POST','/games',{name:'',mode,rake_target:mode==='round'?rakeTarget:0,rake_per_round:mode==='round'&&rakeTarget>0?rakePerRound:0,request_id:'ai_'+Date.now()+'_'+Math.random().toString(36).slice(2,10)})
  if (!integer(Number(res.game_id),1,Number.MAX_SAFE_INTEGER)) throw {code:'REQUEST_FAILED'}
  return result('牌桌已创建，点击进入房间后分享邀请或房码给好友。',{gameId:Number(res.game_id),created:true,mode},'room','game_id='+Number(res.game_id))
})
const prepareScore = checked(async args => {
  if (!integer(args.amount,1,1000000) || (args.playerId !== undefined && !integer(args.playerId,1,Number.MAX_SAFE_INTEGER)) || (args.playerName !== undefined && (typeof args.playerName !== 'string' || !args.playerName.trim() || args.playerName.length>40))) throw {code:'INVALID_INPUT'}
  const games=await active()
  if (!games.length) return result('你目前没有进行中的牌桌，尚未记分。请先开桌或通过朋友邀请入桌。',{prepared:false},'home')
  const gid=gameSummary(games[0]).gameId
  const game=await client.request('GET','/games/'+gid)
  const uid=Number(wx.getStorageSync('user_id'))
  const players=(game.players || []).filter(p=>(!p.status || p.status==='active') && Number(p.user_id)!==uid)
  const choices=players.map(p=>({playerId:Number(p.player_id),name:p.nickname || '',seat:Number(p.seat)}))
  let selected=players.filter(p=>(args.playerId === undefined || Number(p.player_id)===args.playerId) && (args.playerName === undefined || p.nickname===args.playerName))
  if ((args.playerId === undefined && args.playerName === undefined) || selected.length!==1) return result('请从当前牌友中明确一位接收人；同名时请说明座位。目前未修改积分。',{prepared:false,players:choices},'room','game_id='+gid)
  const target=selected[0]
  return result('已准备给'+(target.nickname || '牌友')+'记'+args.amount+'分；请点击卡片，在小程序给分页确认。当前尚未修改积分。',{prepared:true,amount:args.amount,playerId:Number(target.player_id),playerName:target.nickname || '',gameId:gid},'score','game_id='+gid+'&player_id='+Number(target.player_id)+'&amount='+args.amount)
})
const listHistory = checked(async args => {
  const days=args.days === undefined?0:args.days, limit=args.limit===undefined?5:args.limit, filter=args.result===undefined?'all':args.result
  if (![0,7,30].includes(days) || !integer(limit,1,10) || !['all','win','lose'].includes(filter)) throw {code:'INVALID_INPUT'}
  const res=await client.request('GET','/games/history?page=1&page_size='+limit+'&days='+days+'&result='+(filter==='all'?'':filter))
  const games=(res.games || []).slice(0,limit).map(g=>({...gameSummary(g),myScore:Number(g.my_score)||0,endedAt:g.ended_at || '',pagePath:'/pages/game-detail/game-detail?game_id='+Number(g.game_id || g.id),pageTitle:g.name || '对局记录'}))
  return result(games.length?'已查询到'+games.length+'场战绩，更多记录可进入战绩页查看。':'当前筛选下暂无历史战绩。',{games,total:Number(res.total)||games.length,hasMore:!!res.has_more},'history','days='+days+'&result='+filter)
})
const getGuide = checked(async () => result(config.name+'用于好友麻将积分记录：开桌、分享邀请或房码、由牌友确认给分，可查看历史战绩。每桌最多4人，支持自由记分和拍钟锁局，不自动计算麻将番种，也不提供现金结算、支付或兑换。',{steps:['选择模式开桌','分享邀请或房码','在牌友座位下点击给分并确认','查看历史战绩']},'guide'))
const handlers={getCurrentGame,createGame,prepareScore,listHistory,getGuide}
const allowed={getCurrentGame:[],createGame:['mode','rakeTarget','rakePerRound'],prepareScore:['playerId','playerName','amount'],listHistory:['days','limit','result'],getGuide:[]}
module.exports=Object.fromEntries(Object.keys(handlers).map(name=>[name,async args=>{
  args=args===undefined?{}:args
  if(!args || typeof args!=='object' || Array.isArray(args) || Object.keys(args).some(key=>!allowed[name].includes(key))) return failure({code:'INVALID_INPUT'})
  return handlers[name](args)
}]))
