#!/usr/bin/env node
'use strict'
// 微信 JSON 配置不支持运行时引用，由品牌配置生成并在统一验证中检查。
const fs = require('fs'), path = require('path')
const root = path.resolve(__dirname, '../miniprogram')
const brand = require(path.join(root, 'config/brand'))
const check = process.argv.includes('--check')
if (typeof brand.name !== 'string' || !brand.name.trim() || brand.name !== brand.name.trim()) throw Error('brand.name 必须是非空产品名称')
const targets = {
  'app.json': obj => {obj.window.navigationBarTitleText = brand.name},
  'pages/index/index.json': obj => {obj.navigationBarTitleText = brand.name},
  'project.config.json': obj => {obj.description = brand.name + ' - ' + brand.tagline},
  'sitemap.json': obj => {obj.desc = brand.name + '小程序站点地图'}
}
let failures = []
for (const [file, update] of Object.entries(targets)) {
  const full = path.join(root, file), original = fs.readFileSync(full, 'utf8'), obj = JSON.parse(original)
  update(obj)
  const expected = JSON.stringify(obj, null, 2) + '\n'
  if (JSON.stringify(JSON.parse(original)) !== JSON.stringify(obj)) {
    if (check) failures.push(file + ' 未同步品牌配置')
    else fs.writeFileSync(full, expected)
  }
}
const ignored = new Set(['node_modules', 'miniprogram_npm', '.git'])
const oldNames = ['双发计分', '打牌计分-双發', '打牌计分-双发', '得闲开台', '雀有伴', '雀友伴']
function scan(dir) {
  for (const item of fs.readdirSync(dir, {withFileTypes: true})) {
    if (ignored.has(item.name)) continue
    const full = path.join(dir, item.name)
    if (item.isDirectory()) {scan(full);continue}
    if (!item.isFile() || !/\.(js|json|wxml|wxss)$/.test(item.name)) continue
    const relative = path.relative(root, full).split(path.sep).join('/')
    if (relative === 'config/brand.js') continue
    const source = fs.readFileSync(full, 'utf8')
    if (oldNames.some(name => name !== brand.name && source.includes(name))) failures.push(relative + ' 残留旧产品名称')
    if (!Object.prototype.hasOwnProperty.call(targets, relative) && source.includes(brand.name)) failures.push(relative + ' 硬编码名称，应引用 brand.name 或页面 brandName')
  }
}
scan(root)
if (failures.length) {
  failures.forEach(message => console.error('FAIL ' + message))
  console.error('请运行 node scripts/sync-mp-brand.js，并检查名称引用。')
  process.exitCode = 1
} else console.log('PASS 产品名称配置、静态文件同步与旧名称/硬编码检查')
