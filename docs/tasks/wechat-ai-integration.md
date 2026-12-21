# 微信AI开发模式接入

目标：让微信AI通过正式的 SKILL 处理开桌、当前牌桌、准备给分、历史战绩与使用说明，并通过页面接力继续用户操作。

范围：小程序 AI 独立分包、原生接力页、既有页面预填、登录共享、评测候选文件和操作手册。不修改后端协议，不代执行微信后台授权、评测或发布。

负责人：当前助手直接实施；配置、协议、页面与验证存在顺序依赖，不并行修改同一文件。

接口约定：复用 GET /games/active、GET /user/profile、POST /games、GET /games/:id、GET /games/history。给分仅预填，由用户在原生页面确认，不增加自动转分接口。模型不接收 token、OpenID、头像URL或请求头。

交付物：miniprogram/ai/、pages/ai-entry/、scripts/check-mp-ai.js、docs/ai/evaluation-20.json、docs/ai/evaluation-56.json、docs/wechat-ai-setup.md。

验收：小程序回归、独立分包边界、声明注册一致、登录刷新、接口输入输出、创建与已有房间、同名澄清、给分不自动提交、页面接力通过；随后用户普通编译、AI编译、真机、自测及微信评测通过。只有平台评测达标且同版发布后，才能确认线上生效。

状态：本地代码已交成果，平台验收待执行，任务保持未关闭。用户端尚未验证 Nightly 编译、隐私授权、AI调用、页面接力与真实数据；评测用例仅为候选，未通过平台语义检测。

本地证据：`node scripts/check-mp-client.js`（包含 check-mp-ai.js）通过；已检查登录共享/401上限、独立分包注册与声明、输入边界、空结果、重复开桌防护、给分仅准备、原生页面预填、评测文件结构。JS语法、JSON格式、分包引用边界与 `git diff --check` 通过。没有对线上执行测试写入。

2026-12-15：用户工具格式预检未通过。按官方可下载模板修正两份文件的 `public_service` 为 `product_service` 并补齐 `entities: []`；强化标签组合校验。等待平台预检详情及重新上传结果，不把本地通过记为平台验收。

2026-12-15：按实际报告统一 public_data，移除评测JSON重复品牌前缀，给已支持的7/30天请求补time。完整自测改用56条；八类时间覆盖仍待解决，平台验收未完成。

2026-12-15：实际HTML评分报告综合59/服务交付70/场景覆盖48/交互100/性能100/SKILL62。修正直接原生接力、主题说明、玩家和实际配置；增加joinGame/getGameDetails/getProfile，更新候选用例。接口新增POST /games/join、GET /games/:id/history、GET /user/stats。不改变后端与给分确认。八个接口本地模拟回归通过，需新上传版本重新生成轨迹；Nightly编译、真机、平台时间语义和覆盖仍待验收，任务未关闭。

本次核验证据：node scripts/check-mp-client.js 全部通过；随后新增页面实例接力校验，node scripts/check-mp-ai.js 全部通过；所有变更JS执行node --check、变更JSON解析、git diff --check均通过。检查采用模拟响应，未对线上写入。

2026-12-21：用户决定保存并暂停小红书适配，继续微信优化。核验当前版本时发现 evaluation-56.json 实际已扩充至 63 条，但 check-mp-ai.js 仍要求 56 条，导致回归失败。本次同步数量断言为 63，并按文件名识别完整评测集，保留负例数量与时间标签检查。修复后 node scripts/check-mp-client.js 全部通过（含 AI 专项）；node --check scripts/check-mp-ai.js 和 git diff --check 通过。平台新评分、开发者工具编译预览和 iOS/Android 真机验收仍待执行，任务保持未关闭。
