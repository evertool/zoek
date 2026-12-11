# 小程序产品名称维护

产品名称统一由 `miniprogram/config/brand.js` 的 `name` 提供。当前代码使用“雀友伴”，微信后台改名申请仍待审核；代码配置不替代后台名称申请。

## 下次改名

1. 打开 `miniprogram/config/brand.js`，修改 `name` 的文字。做完应看到该项是新的完整产品名称。公司全称、版本和宣传短句也在该文件维护。
2. 在仓库根目录运行 `node scripts/sync-mp-brand.js`。做完应显示 `PASS`，并同步 `miniprogram/app.json`、`miniprogram/pages/index/index.json`、`miniprogram/project.config.json` 和 `miniprogram/sitemap.json`。微信 JSON 配置不能直接引用 JS，所以这一步必须执行。
3. 在仓库根目录运行 `node scripts/check-mp-client.js`。做完应看到 `小程序端回归：ALL PASS`。静态配置未同步、残留已知旧名称或硬编码当前名称时会报错。
4. 在微信开发者工具重新编译。打开“我的”，查看“关于”、页脚和隐私说明；做完应看到新名称和配置中的公司全称。
5. 预览分享卡片并生成战绩海报。做完应看到新名称，文字没有溢出或截断。品牌分享图片已使用“好友同桌 轻松记分”的功能文案，避免随改名反复编辑。以后若新图片包含品牌文字，需另行检查并替换。
6. 上传前确认微信后台名称申请的状态。做完应确认后台名称已通过，或明确当前仍在等待审核；不得把代码改名视为后台改名已完成。

## 开发约定

- JS 页面和工具引用 `config/brand.js`，使用 `brand.name`，不直接写产品名称。
- WXML 通过页面数据 `brandName` 展示名称；个人页同时使用 `brandCompany` 和 `brandVersion`。
- 历史文档、数据库历史牌局名称不随产品改名批量替换。
- `node scripts/sync-mp-brand.js --check` 只检查，不改文件；已接入小程序回归和 `make verify`。
