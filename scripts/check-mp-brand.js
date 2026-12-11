'use strict'
const fs = require('fs'), path = require('path'), vm = require('vm'), assert = require('assert')
const root = path.resolve(__dirname, '../miniprogram')
const configured = require(path.join(root, 'config/brand'))
function page(file, brand) {
  let result
  vm.runInNewContext(fs.readFileSync(path.join(root, file), 'utf8'), {
    getApp: () => ({}), Page: p => {result = p}, console,
    require: name => name.endsWith('config/brand') ? brand : {}
  })
  return result
}
async function main() {
  const os = require('os'), cp = require('child_process')
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'zoek-brand-check-'))
  try {
    fs.mkdirSync(path.join(temp, 'scripts'), {recursive: true})
    fs.copyFileSync(path.join(__dirname, 'sync-mp-brand.js'), path.join(temp, 'scripts/sync-mp-brand.js'))
    for (const file of ['config/brand.js', 'app.json', 'pages/index/index.json', 'project.config.json', 'sitemap.json']) {
      const destination = path.join(temp, 'miniprogram', file)
      fs.mkdirSync(path.dirname(destination), {recursive: true})
      fs.copyFileSync(path.join(root, file), destination)
    }
    fs.writeFileSync(path.join(temp, 'miniprogram/config/brand.js'), 'module.exports = ' + JSON.stringify({...configured, name: '测试品牌'}))
    const run = args => cp.spawnSync(process.execPath, [path.join(temp, 'scripts/sync-mp-brand.js'), ...args], {encoding: 'utf8'})
    assert.notEqual(run(['--check']).status, 0)
    assert.equal(run([]).status, 0)
    assert.equal(run(['--check']).status, 0)
    fs.writeFileSync(path.join(temp, 'miniprogram/hardcoded.js'), "module.exports = '测试品牌'")
    assert.notEqual(run(['--check']).status, 0)
    fs.writeFileSync(path.join(temp, 'miniprogram/hardcoded.js'), "module.exports = '双发计分'")
    assert.notEqual(run(['--check']).status, 0)
    console.log('PASS 改名后静态配置未同步、硬编码与残留旧名称均会被检查拦截')
  } finally { fs.rmSync(temp, {recursive: true, force: true}) }
  // 替换配置输入，确认界面和分享确实读取配置，而不是恰好显示当前名称。
  for (const brand of [configured, {...configured, name: '测试品牌', version: '9.9.9'}]) {
    const index = page('pages/index/index.js', brand)
    assert(index.onShareAppMessage().title.startsWith(brand.name))
    const chart = page('pages/game-chart/game-chart.js', brand)
    assert(chart.onShareAppMessage().title.startsWith(brand.name))
    assert(chart.onShareTimeline().title.startsWith(brand.name))
    const detail = page('pages/game-detail/game-detail.js', brand)
    assert(detail.onShareAppMessage().title.includes(brand.name))
    const leaderboard = page('pages/leaderboard/leaderboard.js', brand)
    assert((await leaderboard.onShareAppMessage()).title.startsWith(brand.name))
    const profile = page('pages/profile/profile.js', brand)
    assert.equal(profile.data.brandName, brand.name)
    assert.equal(profile.data.brandCompany, brand.company)
    assert.equal(profile.data.brandVersion, brand.version)
    let about
    profile.showToast = text => {about = text}
    profile.showAbout()
    assert(about.includes(brand.name) && about.includes(brand.version))
    assert(profile.data.safetySections[0].items[0].includes(brand.name))
    let poster
    const source = fs.readFileSync(path.join(root, 'utils/poster.js'), 'utf8') + '\nmodule.exports.testQr = drawQrOrFallback;'
    const sandbox = {module: {exports: {}}, require: () => brand}
    vm.runInNewContext(source, sandbox)
    poster = sandbox.module.exports
    const texts = []
    const ctx = new Proxy({fillText: text => texts.push(text)}, {get: (obj, key) => key in obj ? obj[key] : () => {}})
    poster.testQr(ctx, null, 0, 0, 136)
    assert(texts.includes(brand.name))
  }
  console.log('PASS 品牌配置驱动页面、分享、关于、隐私说明与海报文字')
}
main().catch(err => {console.error(err);process.exitCode = 1})
