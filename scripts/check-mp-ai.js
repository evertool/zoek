'use strict'
const fs=require('fs'),path=require('path'),vm=require('vm'),assert=require('assert')
const root=path.resolve(__dirname,'../miniprogram')
function load(file,globals) {
  const sandbox={module:{exports:{}},console,...globals}
  vm.runInNewContext(fs.readFileSync(path.join(root,file),'utf8'),sandbox)
  return sandbox.module.exports
}
const config=require(path.join(root,'ai/config'))
async function main() {
  const app=JSON.parse(fs.readFileSync(path.join(root,'app.json'),'utf8'))
  const decl=app.agent.skills[0], pkg=app.subPackages.find(p=>decl.path.startsWith(p.root+'/'))
  assert(pkg.independent);assert.equal(app.lazyCodeLoading,'requiredComponents')
  const mcp=JSON.parse(fs.readFileSync(path.join(root,decl.path,'mcp.json'),'utf8'))
  const registrations=[]
  load(decl.path+'/index.js',{wx:{modelContext:{createSkill:p=>{assert.equal(p,decl.path);return{registerAPI:(n,h)=>registrations.push(n)}}}},require:()=>Object.fromEntries(mcp.apis.map(a=>[a.name,()=>{}]))})
  assert.deepEqual(registrations,mcp.apis.map(a=>a.name))
  for(const api of mcp.apis) {
    assert(app.pages.includes(api._meta.ui.pagePath.replace(/^\//,'')))
    assert.equal(api.inputSchema.additionalProperties,false)
    const schemaSize=JSON.stringify({...api,outputSchema:undefined}).length
    assert(schemaSize<24000)
  }
  assert(JSON.stringify({apis:mcp.apis.map(a=>({...a,outputSchema:undefined}))}).length<=24000)
  assert(fs.statSync(path.join(root,decl.path,'SKILL.md')).size<=16000)
  assert(fs.statSync(path.join(root,app.agent.instruction)).size<=10000)
  for(const [filename,size] of [['evaluation-20.json',20],['evaluation-56.json',63]]) {
    const document=JSON.parse(fs.readFileSync(path.join(__dirname,'../docs/ai',filename),'utf8'))
    const cases=document.cases
    assert(Array.isArray(document.entities))
    assert.equal(cases.length,size)
    assert(cases.every(c=>typeof c.intent==='string'&&c.intent.trim()&&(!c.tags||c.tags.every(t=>['unregistered','public_data','private_data','negative','time','location'].includes(t)))))
    for (const c of cases) {
      const tags=c.tags || []
      assert.equal(new Set(tags).size,tags.length)
      if(tags.includes('unregistered')) {
        assert.equal(tags.length,2)
        assert.equal(tags.filter(t=>['private_data','public_data'].includes(t)).length,1)
      } else assert(tags.length<=1)
    }
    assert.equal(new Set(cases.map(c=>c.intent)).size,size)
    assert(cases.every(c=>!c.intent.includes('请用雀友伴')))
    if(filename==='evaluation-56.json') {
      assert.equal(cases.filter(c=>(c.tags||[]).includes('negative')).length,8)
      assert(cases.filter(c=>(c.tags||[]).includes('time')).length>=4)
      const positive=cases.filter(c=>!(c.tags||[]).includes('negative')).length
      assert(1/positive<0.05)
    }
  }
  console.log('PASS AI独立分包、声明/注册一致、页面入口、文档大小与评测文件结构')

  const storage={token:'old',user_id:1}, calls=[]
  let loginCalls=0, refresh=true
  const client=load(decl.path+'/client.js',{require:()=>config,wx:{getStorageSync:k=>storage[k],setStorageSync:(k,v)=>storage[k]=v,login:o=>{loginCalls++;o.success({code:'code'})},request:o=>{
    calls.push(o)
    if(o.url.endsWith('/auth/login'))return o.success({statusCode:200,data:{token:'new',user_id:1,nickname:'me',avatar_url:'/avatar'}})
    if(refresh){refresh=false;return o.success({statusCode:401,data:{code:'AUTH_EXPIRED'}})}
    o.success({statusCode:200,data:{games:[]}})
  }}})
  await client.request('GET','/games/active');assert.equal(loginCalls,1);assert.equal(storage.token,'new')
  assert.equal(calls.filter(c=>c.url.endsWith('/games/active')).length,2)
  assert(calls.every(c=>c.url.startsWith('https://')))
  console.log('PASS 共享登录凭证，401最多刷新一次，正式HTTPS地址')

  let responder, requests=[]
  const apiClient={request:async(method,p,data)=>{requests.push({method,path:p,data});return responder(method,p,data)}}
  const apis=load(decl.path+'/apis.js',{require:n=>n==='./client'?apiClient:n==='../../guide'?require(path.join(root,'config/ai-guide')):config,wx:{getStorageSync:k=>storage[k]}})
  responder=()=>{throw Error('不应请求网络')}
  assert.equal((await apis.getGuide()).isError,false)
  for (const [name,args] of [['createGame',{mode:false}],['createGame',{mode:'free',rakeTarget:10}],['prepareScore',{amount:-5}],['prepareScore',{amount:1.5}],['listHistory',{limit:11}],['getCurrentGame',{token:'private'}],['createGame',[]]]) {
    assert.equal((await apis[name](args)).isError,true)
  }
  assert.equal(requests.length,0)
  responder=()=>({games:[]})
  const empty=await apis.getCurrentGame();assert.equal(empty.isError,false);assert.deepEqual(empty.structuredContent.games,[])
  const history=await apis.listHistory();assert.equal(history.isError,false);assert(requests.at(-1).path.endsWith('result='))
  responder=(m,p)=>p==='/games/active'?{games:[{game_id:42,status:'active',name:'牌桌'}]}:{}
  requests=[];const existing=await apis.createGame();assert.equal(existing.structuredContent.created,false);assert(!requests.some(r=>r.method==='POST'))
  responder=(m,p)=>p==='/games/active'?{games:[]}:p==='/user/profile'?{nickname:'me',avatar_url:'/a',need_profile:false}:{game_id:43}
  requests=[];const created=await apis.createGame({mode:'free'});assert.equal(created.structuredContent.created,true);assert.equal(requests.filter(r=>r.method==='POST').length,1);assert.equal(requests.at(-1).data.rake_target,0)
  responder=(m,p)=>p==='/games/active'?{games:[]}:{need_profile:true}
  requests=[];const incomplete=await apis.createGame();assert.equal(incomplete.structuredContent.created,false);assert(!requests.some(r=>r.method==='POST'))
  const players=[{player_id:1,user_id:1,nickname:'me',status:'active',seat:1},{player_id:2,user_id:2,nickname:'同名',status:'active',seat:2},{player_id:3,user_id:3,nickname:'同名',status:'active',seat:3}]
  responder=(m,p)=>p==='/games/active'?{games:[{game_id:42,status:'active'}]}:{players}
  requests=[];const ambiguous=await apis.prepareScore({playerName:'同名',amount:10});assert.equal(ambiguous.structuredContent.prepared,false)
  const prepared=await apis.prepareScore({playerId:2,amount:10});assert.equal(prepared.structuredContent.prepared,true);assert(prepared.handoff().query.includes('ai_amount=10'));assert(!requests.some(r=>r.method==='POST'))
  assert(!JSON.stringify(prepared).includes('old'));assert(!JSON.stringify(prepared).includes('Authorization'))
  responder=()=>{throw {code:'FORBIDDEN'}}
  assert.equal((await apis.getCurrentGame()).isError,true)
  requests=[]
  responder=(m,p)=>p==='/user/profile'?{nickname:'me',avatar_url:'/a'}:p==='/games/join'?{game_id:42}:p==='/user/stats'?{games:3,total_score:12,win_rate:50,avg_score:4}:{game_id:42,name:'真实房间',players}
  const joined=await apis.joinGame({gameId:42});assert.equal(joined.structuredContent.joined,true);assert.equal(joined.handoff().path,'/pages/room/room')
  assert.equal(requests.find(r=>r.method==='POST').data.game_id,42)
  const detail=await apis.getGameDetails({gameId:42});assert.equal(detail.handoff().path,'/pages/game-detail/game-detail');assert.equal(detail.structuredContent.players[0].isSelf,true)
  const profile=await apis.getProfile();assert.equal(profile.structuredContent.stats.games,3);assert.equal(profile.handoff().path,'/pages/profile/profile');assert(!JSON.stringify(profile).includes('avatar_url'))
  responder=()=>{throw Error('不应请求网络')}
  for(const [query,topic] of [['有语音播报吗','voice'],['茶水费在哪里设置','fees'],['自动识别麻将番种吗','manual']]) {
    const guide=await apis.getGuide({}, {query});assert.equal(guide.structuredContent.topic,topic);assert(guide.handoff().query.includes('topic='+topic))
  }
  assert.equal((await apis.joinGame({gameId:0})).isError,true)
  assert.equal((await apis.getGameDetails({gameId:-1})).isError,true)
  for(const [query,topic] of [['邀请的座位被占了怎么办','seat'],['资料还没完善怎么办','profile']]) {
    const guide=await apis.getGuide({}, {query});assert.equal(guide.structuredContent.topic,topic);assert(guide.handoff().query.includes('topic='+topic))
    assert.equal((await apis.getGuide({topic})).structuredContent.topic,topic)
  }
  responder=(m,p)=>p==='/games/active'?{games:[{game_id:42,status:'active'}]}:{game_id:42,name:'旧桌',status:'active',mode:'free',rake_target:0,rake_per_round:0,players}
  requests=[]
  const conflict=await apis.createGame({mode:'round',rakeTarget:40,rakePerRound:2})
  assert.equal(conflict.structuredContent.created,false);assert.equal(conflict.structuredContent.game.mode,'free')
  assert.equal(conflict.handoff().path,'/pages/ai-entry/ai-entry');assert(conflict.handoff().query.includes('action=replace'));assert(conflict.handoff().query.includes('rake_target=40'))
  assert(conflict.content[0].text.includes('实际为自由记分'));assert(!requests.some(r=>r.method==='POST'))
  const kept=await apis.createGame({mode:'free'});assert.equal(kept.handoff().path,'/pages/room/room')
  const replaced=await apis.createGame({mode:'free',replaceExisting:true});assert(replaced.handoff().query.includes('action=replace'));assert(!requests.some(r=>r.method==='POST'))
  const bySeat=await apis.prepareScore({seat:2,amount:15});assert.equal(bySeat.structuredContent.prepared,true);assert.equal(bySeat.structuredContent.playerId,2);assert(bySeat.handoff().query.includes('ai_amount=15'))
  for(const args of [{seat:1,amount:15},{seat:4,amount:15},{seat:2,playerId:3,amount:15}])assert.equal((await apis.prepareScore(args)).structuredContent.prepared,false)
  assert.equal((await apis.prepareScore({seat:5,amount:15})).isError,true)
  assert.equal((await apis.createGame({replaceExisting:'true'})).isError,true)
  responder=(m,p)=>p==='/games/active'?{games:[{game_id:42,status:'active'}]}:{players:players.map(p=>p.seat===2?{...p,status:'left'}:p)}
  assert.equal((await apis.prepareScore({seat:2,amount:15})).structuredContent.prepared,false)
  responder=(m,p)=>p==='/games/active'?{games:[{game_id:42,status:'active'}]}:{}
  const unknown=await apis.createGame();assert(unknown.content[0].text.includes('未返回模式'));assert(unknown.handoff().query.includes('action=replace'))
  console.log('PASS 审计回归：专用主题、真实旧桌配置、换桌接力、明确座位直接准备、本人/空位/离座/目标冲突保护')
  responder=(m,p)=>p==='/user/profile'?{nickname:'me',avatar_url:'/a'}:{}
  requests=[];assert.equal((await apis.joinGame({gameId:42})).isError,true);assert(!requests.some(r=>r.path.includes('NaN')))
  console.log('PASS 入桌、真实玩家与详情、个人统计、语音/茶水费/手动记分说明及无效房号边界')
  console.log('PASS 参数边界、空战绩、已有房间不重建、开桌、资料引导、同名澄清、给分仅准备与权限错误')

  let mainApp
  load('app.js',{App:p=>mainApp=p,require:()=>({}),wx:{getAccountInfoSync:()=>({miniProgram:{envVersion:'develop'}}),getStorageSync:()=>''}})
  mainApp.globalData.aiHandoff={path:'pages/history/history',query:'ai_days=7',pageId:2}
  const other=mainApp.consumeAiHandoff('pages/room/room',{},{});assert.equal(other.ai_days,undefined);assert(mainApp.globalData.aiHandoff)
  const wrong=mainApp.consumeAiHandoff('pages/history/history',{getPageId:()=>1},{});assert.equal(wrong.ai_days,undefined);assert(mainApp.globalData.aiHandoff)
  const right=mainApp.consumeAiHandoff('pages/history/history',{getPageId:()=>2},{});assert.equal(right.ai_days,'7');assert.equal(mainApp.globalData.aiHandoff,null)
  console.log('PASS 接力仅由匹配路径和页面实例消费')

  let entry
  load('pages/ai-entry/ai-entry.js',{getApp:()=>({globalData:{}}),Page:p=>entry=p,require:n=>n.includes('ai-guide')?require(path.join(root,'config/ai-guide')):n.includes('brand')?require(path.join(root,'config/brand')):{},wx:{reLaunch:o=>requests.push(o)}})
  entry.data={...entry.data};entry.setData=d=>Object.assign(entry.data,d)
  entry.onLoad({action:'score',game_id:'42',player_id:'2',amount:'10'});entry.continueAction();assert(requests.at(-1).url.includes('ai_amount=10'))
  entry.applyAiQuery('action=score&game_id=42&player_id=2&amount=-10');assert.equal(entry.data.action,'guide')
  entry.applyAiQuery({action:'guide',topic:'profile'});entry.continueAction();assert.equal(requests.at(-1).url,'/pages/profile/profile?ai_edit_profile=1')

  // 按实际点击顺序验证换桌页：加载和取消不写入，仅本人确认后结束，再核查当前桌。
  let replacementPage, confirmation, oldStatus='active', currentGames=[], failEnd=false
  const pageRequests=[], routes=[], pageApp={globalData:{userID:1},ready:async()=>{},ensureLogin:async()=>{}}
  const pageApi={get:async p=>{
    pageRequests.push({method:'GET',path:p})
    return p==='/games/active'?{games:currentGames}:{game_id:42,name:'旧桌',status:oldStatus,mode:'free',rake_target:0,rake_per_round:0,creator_id:1}
  },post:async p=>{pageRequests.push({method:'POST',path:p});if(failEnd)throw {message:'结束失败'};oldStatus='ended';return{}},genRequestID:()=> 'audit-test'}
  load('pages/ai-entry/ai-entry.js',{getApp:()=>pageApp,Page:p=>replacementPage=p,require:n=>n.includes('ai-guide')?require(path.join(root,'config/ai-guide')):n.includes('brand')?require(path.join(root,'config/brand')):pageApi,wx:{showModal:o=>{confirmation=o},reLaunch:o=>routes.push(o),showToast:()=>{}}})
  replacementPage.data={...replacementPage.data};replacementPage.setData=d=>Object.assign(replacementPage.data,d)
  const settle=async()=>{for(let i=0;i<25;i++)await Promise.resolve()}
  replacementPage.applyAiQuery('action=replace&game_id=42&mode=round&rake_target=40&rake_per_round=2');await settle()
  assert(replacementPage.data.existingText.includes('自由记分'));assert(replacementPage.data.canEnd);assert(!pageRequests.some(r=>r.method==='POST'))
  await replacementPage.continueAction();assert(confirmation.content.includes('房号42'));confirmation.success({confirm:false});await settle();assert(!pageRequests.some(r=>r.method==='POST'));assert.equal(routes.length,0)
  await replacementPage.continueAction();confirmation.success({confirm:true});await settle()
  assert.equal(pageRequests.filter(r=>r.method==='POST').length,1);assert.equal(pageRequests.find(r=>r.method==='POST').path,'/games/42/end')
  assert.equal(pageRequests.at(-1).path,'/games/active');assert.equal(routes.at(-1).url,'/pages/index/index?ai_mode=round&ai_rake_target=40&ai_rake_per_round=2')
  // 用户手动结束后只查询并开首页，不再次结束、不自动创建。
  pageRequests.length=0;routes.length=0;await replacementPage.continueAction();await settle();assert(!pageRequests.some(r=>r.method==='POST'));assert.equal(routes.length,1)
  // 非房主、结束失败和仍有其他桌都不能继续开桌。
  oldStatus='active';pageApp.globalData.userID=9;pageRequests.length=0;routes.length=0;confirmation=null
  await replacementPage.continueAction();await settle();assert.equal(confirmation,null);assert(!pageRequests.some(r=>r.method==='POST'));assert.equal(routes.at(-1).url,'/pages/room/room?game_id=42')
  pageApp.globalData.userID=1;failEnd=true;routes.length=0;await replacementPage.continueAction();confirmation.success({confirm:true});await settle();assert.equal(routes.length,0);assert(replacementPage.data.description.includes('结束失败'))
  failEnd=false;currentGames=[{game_id:99,status:'active'}];await replacementPage.continueAction();confirmation.success({confirm:true});await settle();assert.equal(routes.length,0);assert(replacementPage.data.description.includes('仍有进行中的牌桌'))
  // 超时后再点击重新读取旧桌状态，不能重复结束已经结束的桌。
  currentGames=[];pageRequests.length=0;await replacementPage.continueAction();await settle();assert(!pageRequests.some(r=>r.method==='POST'));assert.equal(routes.length,1)
  oldStatus='forming';pageRequests.length=0;routes.length=0;confirmation=null;await replacementPage.continueAction();await settle();assert.equal(confirmation,null);assert(!pageRequests.some(r=>r.method==='POST'));assert(replacementPage.data.description.includes('取消牌局'))
  oldStatus='active';await replacementPage.continueAction();const staleConfirmation=confirmation
  replacementPage.applyAgentHandoff({action:'guide',topic:'profile'});pageRequests.length=0;staleConfirmation.success({confirm:true});await settle();assert(!pageRequests.some(r=>r.method==='POST'));assert.equal(replacementPage.data.opening,false)
  replacementPage.applyAiQuery('action=replace&game_id=42&mode=round&rake_target=-1&rake_per_round=2');assert.equal(replacementPage.data.action,'guide')
  console.log('PASS 换桌页面：只读加载、取消、本人确认、实际结束后预填、非房主、结束失败、旧桌已结束、当前桌复核与非法参数')

  let profilePage
  load('pages/profile/profile.js',{getApp:()=>({globalData:{token:'t',nickname:'本人',avatarURL:'/a',userID:1}}),Page:p=>profilePage=p,require:n=>n.includes('guard')?{ensureAsync:async()=>true}:n.endsWith('/util')?{navPadding:()=>0,avatarColor:()=>''}:n.includes('prefs')?{getVoice:()=>false,getVibrate:()=>false}:{}})
  profilePage.data={...profilePage.data};profilePage.setData=d=>Object.assign(profilePage.data,d)
  profilePage.loadStats=profilePage.loadBadges=profilePage.loadRank=()=>{}
  profilePage.onLoad({ai_edit_profile:'1'});profilePage.onShow();await settle();assert.equal(profilePage.data.editing,true);assert.equal(profilePage.data.tempNickname,'本人')
  profilePage.cancelEdit();assert.equal(profilePage.data.editing,false)
  console.log('PASS 资料接力打开原生编辑区域，可取消且不创建牌桌')
  let room
  load('pages/room/room.js',{getApp:()=>({globalData:{}}),Page:p=>room=p,require:n=>n.includes('score-tags')?{SCORE_TAGS:[],PRESETS:[]}:{}})
  room.data={players:players.map(p=>({...p,isSelf:p.user_id===1})),dissolved:false};room._pendingAiScore={playerId:2,amount:10};room.myPlayerID=()=>1;room.setData=d=>Object.assign(room.data,d);let modal
  room.openScoringModal=e=>modal=e.currentTarget.dataset;room.maybePrepareAiScore();assert.equal(modal.playerId,2);assert.equal(room.data.currentScore,10);assert.equal(room.data.presetArmed,0)
  console.log('PASS 页面接力参数校验与原生给分页预填，未自动提交积分')
}
main().catch(err=>{console.error(err);process.exitCode=1})
