const apis = require('./apis')
// 普通编译环境下不注册；AI 运行环境按声明加载本入口。
if (wx.modelContext && wx.modelContext.createSkill) {
  const skill = wx.modelContext.createSkill('ai/skills/table-assistant')
  Object.keys(apis).forEach(name => skill.registerAPI(name,apis[name]))
}
module.exports = apis
