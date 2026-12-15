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
