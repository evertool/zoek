# redmini · 雀友伴小红书小程序版

## 当前状态

按用户决定暂停小红书版推进，保留适配草稿。小程序已创建，后台开放类目没有匹配计分工具的选项；桌游馆类目要求的场所资质当前不具备。专业号费用为用户反馈的 600 元，开通后是否支持工具类目尚未得到平台确认。恢复条件为平台明确适用类目及所需资质。

以下同步与兼容性说明属于适配记录，不代表平台验收结果。尚未在小红书开发者工具编译、预览或真机验证，登录后端适配也未核验。

## 概述

本目录是「雀友伴」微信小程序的小红书小程序适配版本，与 `miniprogram/`（微信版）平级。
已从微信版完整同步全部页面逻辑，仅做平台 API 适配。

## 同步状态

✅ 已从微信版完整同步以下内容：
- `app.js` / `app.json` / `app.wxss`
- `config/brand.js`
- `utils/` 全部 11 个工具文件
- `components/` 全部 2 个组件（poster-modal, profile-sheet）
- `pages/` 全部 11 个页面（index, room, history, detail, game-detail, game-ledger, game-chart, rank, profile, join, leaderboard）
- `assets/` 全部图标、TabBar、动画、分享素材

## 平台适配清单

| 适配项 | 说明 |
|--------|------|
| API 命名空间 | `wx.*` → `xhs.*`（208 处替换，零残留） |
| WechatSI 插件 | 已移除（`app.json` 中 `plugins` 字段已删除） |
| TTS 语音播报 | `requirePlugin('WechatSI')` 已移除，仅保留云端 TTS 通道 |
| envVersion | `xhs.getAccountInfoSync()` 可能不存在，`app.js` 中固定为空串 |
| 登录接口 | `/auth/login` 请求增加 `platform: 'xhs'` 字段，后端据此区分 |
| project.config.json | 小红书专属配置，`appid` 暂空（待注册后填入） |
| sitemap.json | 小红书不需要，`app.json` 中已移除 `sitemapLocation` |
| lottie-miniprogram | `room.js` 中 require 有 try/catch 保护，兼容 |
| WebAudioContext | `xhs.createWebAudioContext()` 兼容性需真机验证 |
| WebSocket | `xhs.connectSocket()` 兼容性需真机验证 |

## 前期未认证状态限制

| 功能 | 未认证状态 | 认证后 |
|------|-----------|--------|
| `xhs.login` 获取 code | ✅ 可用（临时 code） | ✅ 可用 |
| 用户昵称/头像授权 | ❌ 无法获取 | ✅ 可授权 |
| 域名白名单配置 | ⚠️ 需在小红书后台配置 | ✅ |
| 模板消息/订阅消息 | ❌ 不可用 | ✅ 可用 |
| 上架发布 | ❌ 不可上架 | ✅ 可上架 |

## 目录结构

```
redmini/
├── app.js              # 入口（xhs.* API）
├── app.json            # 页面路由 & tabBar（无 WechatSI 插件）
├── app.wxss            # 全局样式（与微信版一致）
├── project.config.json # 小红书开发者工具配置
├── package.json
├── config/brand.js     # 品牌配置
├── assets/             # 图标、TabBar、动画、分享素材
├── components/         # poster-modal, profile-sheet
├── pages/              # 11 个页面
└── utils/              # api, guard, util, diagnostics, ws, prefs, score-tags, poster, tts, fxsound, lottie-chart
```

## 开发工具

- 下载「小红书开发者工具」
- 打开本目录即可预览
- `project.config.json` 中 `appid` 待小红书小程序审核通过后填入
