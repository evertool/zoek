const brand = require('../../config/brand')
const guides = require('../../config/ai-guide')
const api = require('../../utils/api')
const app = getApp()
function parse(query) {
  const out={}
  String(query || '').split('&').forEach(pair=>{const index=pair.indexOf('=');if(index<0)return;try {out[decodeURIComponent(pair.slice(0,index))]=decodeURIComponent(pair.slice(index+1))}catch(e){}})
  return out
}
Page({
  data:{brandName:brand.name,action:'guide',title:'使用说明',description:'开桌后分享邀请或房码，牌友入桌后在座位下点击给分，积分由本人确认。',mode:'round',rakeTarget:0,rakePerRound:2,gameId:0,playerId:0,amount:0,days:0,result:'all',topic:'overview',steps:[],cta:'进入牌局首页',opening:false,existingText:'',existingStatus:'',canEnd:false,checkedExisting:false},
  onLoad(options) {
    if(app.consumeAiHandoff) options=app.consumeAiHandoff('pages/ai-entry/ai-entry',this,options)
    this.applyAiQuery(options)
  },
  applyAiQuery(options) {
    this._queryVersion=(this._queryVersion || 0)+1
    if (typeof options === 'string') options=parse(options)
    options=options || {}
    const topic=Object.prototype.hasOwnProperty.call(guides,options.topic)?options.topic:'overview'
    const guide=guides[topic]
    const action=['home','guide','create','room','score','history','replace'].includes(options.action)?options.action:'guide'
    const gameId=Number(options.game_id)||0,playerId=Number(options.player_id)||0,amount=Number(options.amount)||0
    const titles={home:'打开牌局首页',guide:'三步开始记分',create:'进入开桌页面',room:'打开当前牌桌',score:'确认给分准备',history:'查看历史战绩',replace:'核对旧桌并重新开桌'}
    const descriptions={home:'查看当前牌桌，或选择模式开一张新桌。',guide:'选择模式开桌，分享邀请或房码，牌友入桌后在座位下点击给分。',create:'进入首页后核对模式并点击开桌；当前页面不会自动创建房间。',room:'进入房间后可分享邀请、查看成员与积分。',score:'已准备 '+amount+' 分，进入房间核对接收人后，由你点击确认给分。当前尚未修改积分。',history:'进入战绩页查看自己的对局记录和筛选结果。'}
    descriptions.replace='当前尚未创建新桌。先核对下方原桌信息，房主本人确认结束后，返回首页核对配置并点击开桌。'
    const invalid=['room','score','replace'].includes(action)&&(!Number.isSafeInteger(gameId)||gameId<1) || action==='score'&&(!Number.isSafeInteger(playerId)||playerId<1||!Number.isInteger(amount)||amount<1||amount>1000000) || action==='replace'&&(!['round','free'].includes(options.mode)||!Number.isInteger(Number(options.rake_target))||Number(options.rake_target)<0||Number(options.rake_target)>100000||!Number.isInteger(Number(options.rake_per_round))||Number(options.rake_per_round)<1||Number(options.rake_per_round)>10000||(options.mode==='free'&&Number(options.rake_target)>0))
    this.setData({action:invalid?'guide':action,topic,steps:action==='guide'?guide.steps:[],cta:action==='guide'?guide.cta:'进入牌局首页',title:invalid?'参数不完整':action==='guide'?guide.title:titles[action],description:invalid?'请从牌局首页进入房间并选择牌友，当前没有执行操作。':action==='guide'?guide.description:descriptions[action],mode:options.mode==='free'?'free':'round',rakeTarget:Number.isInteger(Number(options.rake_target))&&Number(options.rake_target)>=0&&Number(options.rake_target)<=100000?Number(options.rake_target):0,rakePerRound:Number.isInteger(Number(options.rake_per_round))&&Number(options.rake_per_round)>0&&Number(options.rake_per_round)<=10000?Number(options.rake_per_round):2,gameId,playerId,amount,days:[0,7,30].includes(Number(options.days))?Number(options.days):0,result:['all','win','lose'].includes(options.result)?options.result:'all',existingText:'',existingStatus:'',opening:false,canEnd:false,checkedExisting:false})
    if(!invalid && action==='replace')this.loadExisting()
  },
  applyAgentHandoff(options) { this.applyAiQuery(options) },
  loadExisting() {
    const gameId=this.data.gameId
    const version=this._queryVersion
    this.setData({opening:true,checkedExisting:false,canEnd:false})
    return app.ready().then(()=>app.ensureLogin()).then(()=>api.get('/games/'+gameId,{}, {silent:true})).then(game=>{
      if(version!==this._queryVersion)return
      const mode=game.mode==='round'?'拍钟锁局':game.mode==='free'?'自由记分':'模式未返回'
      const fees=typeof game.rake_target!=='number'?'茶水费未返回':game.rake_target===0?'茶水费未启用':'茶水费总积分'+game.rake_target+'、每局'+(typeof game.rake_per_round==='number'?game.rake_per_round:'未返回')+'分'
      const owner=Number(game.creator_id)===Number(app.globalData.userID)
      const description=!['active','forming'].includes(game.status)?'原桌已结束。点击下方按钮核查当前牌桌后返回首页开桌。':!owner?'你不是这张桌的房主，请联系房主结束旧桌，再重试开桌。':game.status==='forming'?'原桌尚未开始，请返回原桌点击“取消牌局”，确认取消后重新打开此卡片。':'请核对原桌信息。确认结束后回首页按下方配置开桌；没有记分记录的旧桌会被解散。'
      this.setData({opening:false,checkedExisting:true,existingStatus:game.status,existingText:'房号'+gameId+' · '+(game.name || '')+' · '+mode+' · '+fees,canEnd:owner&&game.status==='active',description})
    }).catch(err=>{if(version!==this._queryVersion)return;this.setData({opening:false,checkedExisting:err.code==='NOT_FOUND',existingStatus:err.code==='NOT_FOUND'?'ended':'',existingText:err.code==='NOT_FOUND'?'原桌已不存在':'原桌信息未能核实',description:err.code==='NOT_FOUND'?'点击下方按钮核查当前牌桌后返回首页开桌。':'原桌查询失败，请重试；尚未结束旧桌或创建新桌。'})})
  },
  returnExisting() {wx.reLaunch({url:'/pages/room/room?game_id='+this.data.gameId})},
  openCreateHome() {
    const version=this._queryVersion
    return api.get('/games/active',{}, {silent:true}).then(res=>{
      if(version!==this._queryVersion)return
      if((res.games || []).some(g=>['active','forming'].includes(g.status))) {
        this.setData({description:'仍有进行中的牌桌，尚未创建新桌。请返回原桌核对状态，再重试。'})
        return
      }
      wx.reLaunch({url:'/pages/index/index?ai_mode='+this.data.mode+'&ai_rake_target='+this.data.rakeTarget+'&ai_rake_per_round='+this.data.rakePerRound})
    })
  },
  async replaceExisting() {
    if(this.data.opening)return
    const version=this._queryVersion,gameId=this.data.gameId
    await this.loadExisting()
    if(version!==this._queryVersion || !this.data.checkedExisting)return
    if(!['active','forming'].includes(this.data.existingStatus)) {
      this.setData({opening:true})
      return this.openCreateHome().catch(()=>{if(version===this._queryVersion)this.setData({description:'当前牌桌核查失败，请重试；尚未创建新桌。'})}).finally(()=>{if(version===this._queryVersion)this.setData({opening:false})})
    }
    if(!this.data.canEnd)return this.returnExisting()
    this.setData({opening:true})
    wx.showModal({title:'确认结束旧桌',content:this.data.existingText+'。结束会结算已有记录，没有记分记录的旧桌会被解散。确认后回首页按所选配置开桌。',confirmText:'确认结束',success:res=>{
      if(version!==this._queryVersion)return
      if(!res.confirm){this.setData({opening:false});return}
      api.post('/games/'+gameId+'/end',{request_id:api.genRequestID()},{silent:true}).then(()=>{
        if(version!==this._queryVersion)return
        this.setData({existingStatus:'ended',canEnd:false,description:'旧桌已结束，新桌尚未创建。'})
        return this.openCreateHome()
      }).catch(err=>{if(version===this._queryVersion)this.setData({description:(err.message || '操作未成功，请核对旧桌状态后重试。')+' 新桌尚未创建。'})}).finally(()=>{if(version===this._queryVersion)this.setData({opening:false})})
    },fail:()=>{if(version===this._queryVersion)this.setData({opening:false})}})
  },
  openCurrentRoom() {
    if(this.data.opening) return
    this.setData({opening:true})
    app.ready().then(()=>app.ensureLogin()).then(()=>api.get('/games/active',{}, {silent:true})).then(res=>{
      const game=(res.games || []).find(g=>['forming','active'].includes(g.status))
      this.setData({opening:false})
      if(game)wx.reLaunch({url:'/pages/room/room?game_id='+Number(game.game_id)})
      else this.setData({description:'当前没有进行中的牌桌。请先开桌，或打开朋友发来的邀请卡片入桌，再按下方步骤给分。'})
    }).catch(()=>{this.setData({opening:false,description:'未能打开当前牌桌，请检查登录和网络后重试。下方给分步骤仍可查看。'})})
  },
  continueAction() {
    const d=this.data
    if(d.action==='replace')return this.replaceExisting()
    if(d.action==='guide' && ['score','manual','seat'].includes(d.topic)) return this.openCurrentRoom()
    let url='/pages/index/index'
    if(d.action==='guide' && d.topic==='history')url='/pages/history/history'
    if(d.action==='guide' && d.topic==='voice')url='/pages/profile/profile'
    if(d.action==='guide' && d.topic==='profile')url='/pages/profile/profile?ai_edit_profile=1'
    if(d.action==='guide' && ['fees','create'].includes(d.topic))url+='?ai_mode=round'
    if(d.action==='create')url+='?ai_mode='+d.mode+'&ai_rake_target='+d.rakeTarget+'&ai_rake_per_round='+d.rakePerRound
    if(d.action==='room')url='/pages/room/room?game_id='+d.gameId
    if(d.action==='score')url='/pages/room/room?game_id='+d.gameId+'&ai_player_id='+d.playerId+'&ai_amount='+d.amount
    if(d.action==='history')url='/pages/history/history?ai_days='+d.days+'&ai_result='+d.result
    wx.reLaunch({url,fail:()=>wx.showToast({title:'页面未打开，请重试',icon:'none'})})
  }
})
