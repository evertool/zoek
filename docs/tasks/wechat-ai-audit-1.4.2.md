# 微信 AI 1.4.2 自测报告修复

来源：`agent-audit-report-aud_wx0ea5f9ff2362fae9_84zoalv6.html`，评测时间 2026-12-16 11:08:34。综合 94，服务交付 93，交互体验 100，性能质量 100，场景覆盖 97。逐条轨迹中 Case 10、15、16、18、19、41 共 10 项问题；概览统计与轨迹数量不一致，按轨迹逐条复测。

负责人：当前助手直接实施和核验。接口声明、工具行为、页面接力有顺序依赖，不拆成并行任务。

范围：只修改小程序 AI 调用规则、公开说明、原生页面接力与回归脚本；不修改后端，不执行发布或线上测试写入。

接口约定：`prepareScore` 增加可选 `seat`（东1、南2、西3、北4）。`createGame` 增加可选 `replaceExisting`，仅生成本人确认的换桌页，不在工具调用中结束旧桌。换桌页复用原有 `GET /games/:id`、`POST /games/:id/end`、`GET /games/active`；原桌已结束或不存在时只查当前桌，再回首页预填新配置。原桌未开始时返回房间，由房主操作原有“取消牌局”。

| 用例 | 修复行为 | 本地核验 | 平台验收 |
| --- | --- | --- | --- |
| 10 | 专用座位被占说明，查询当前桌入口 | 通过 | 待复测 |
| 15 | 回复明确旧桌真实模式和茶水费，缺失字段不推测 | 通过 | 待复测 |
| 16、18 | 配置冲突或明确要求结束旧桌时进入换桌核对页；本人确认结束后回首页预填 | 通过 | 待复测 |
| 19 | 资料说明卡片进入“我的”原生头像昵称编辑区域，可取消 | 通过 | 待复测 |
| 41 | 明确座位和分数后直接准备确认页；本人、空位、离座或目标冲突时重选 | 通过 | 待复测 |

改动文件：

- `miniprogram/ai/instruction.md`
- `miniprogram/ai/skills/table-assistant/SKILL.md`
- `miniprogram/ai/skills/table-assistant/apis.js`
- `miniprogram/ai/skills/table-assistant/mcp.json`
- `miniprogram/config/ai-guide.js`
- `miniprogram/ai/guide.js`（由同步脚本生成）
- `miniprogram/pages/ai-entry/ai-entry.js`
- `miniprogram/pages/ai-entry/ai-entry.wxml`
- `miniprogram/pages/profile/profile.js`
- `scripts/check-mp-ai.js`
- `docs/wechat-ai-setup.md`
- 本任务文件

本地证据：`node scripts/check-mp-client.js` 全部通过（包含 AI 专项检查）；`node scripts/check-mp-ai.js` 通过。覆盖主题、真实配置、只读加载、取消确认、非房主、结束失败、旧桌已结束、仍有其他当前桌、非法参数、旧确认回调隔离、原生资料编辑与取消、按座位准备及不自动改分。变更 JS 的 `node --check`、MCP JSON 解析、`git diff --check` 通过。

状态：本地已交成果并核验；微信开发者工具编译和预览、iOS/Android 真机、平台新轨迹和评分待验收，任务保持未关闭。复测步骤见 `docs/wechat-ai-setup.md` 的“2026-12-16：1.4.2 审计修复复测”。旧版报告不能作为本次改动的通过证据。
