# 缓存策略与整形统计

状态：Done；模式：status-update；累计合入2ue并发布v0.2.26-kiro-008。

菜单：缓存策略→策略管理/统计汇总，复用现有可折叠菜单，子页激活自动展开且支持手动收起。

账号/分组统计只比较三项：请求时官方目录金额（整形前/后/差额/%）、总token（前/后/差额/%）、缓存命中率（前/后/百分点/相对%）。请求数单一总量，样本数/覆盖率仅说明完整性。移除独立缓存读取量和命中请求数前后对比。token统一K/M/B，CSV保留精确原值。

官方金额单独保存同一请求时目录价格快照的前后计算结果，排除分组/渠道覆盖、折扣与采购倍率，不影响实际收费和原始上游成本。历史无快照显示破折号，用量及命中仍可对比，不补造过去价格。

Gemini七档适配及28条c1路由Anthropic保留，35策略与原绑定不变。008累计包含缓存表单、安全拦截、单策略绑定、可选内置词及一键控制全部能力。

[完整验证](validation.md)；[008镜像与CI](evidence/release-008.json)；[17升级](evidence/upgrade-0.2.26-kiro-008-verification.json)；[线上API](evidence/post-upgrade-008-verification.json)；[正式域名浏览器](evidence/production-refined-stats-browser.json)。

17已升级healthy，账号/分组/词库/35策略/网络保持，其他容器未变。无后续阻塞。
