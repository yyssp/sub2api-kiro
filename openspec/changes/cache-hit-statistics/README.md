# 缓存命中对比与 Gemini 策略分档

状态：Done；模式：status-update；功能分支：feature/cache-hit-statistics；已累计合入2ue。

## 交付

发布 `v0.2.26-kiro-005`，源码 `34a2e4c12fa0a6a39c0cbb2cb4e6cf2e68ec5af9`，包含003缓存表单和004安全拦截/单策略绑定全部能力。GitHub Release、镜像、代码完整CI、安全扫描通过。

17的sk已使用正式镜像升级，healthy；三个Docker网络保留，其他容器未改变。35策略：28条c1路由的Anthropic保留原名及适配参数，7条Gemini按原ID重设有效倍率与128k/192k/256k输入边界，分组保持。升级前后配置一致。

统计页按账号/分组展示原始与最终命中请求数、请求命中率、缓存读取token和输入缓存占比，卡片、趋势、聚合表、筛选、CSV同口径。历史缺raw不补零，零分母显示破折号；整形后命中属于客户端上报usage。

## 证据

[验证说明](validation.md)；[正式镜像](evidence/release-image.json)；[17升级](evidence/upgrade-0.2.26-kiro-005-verification.json)；[线上配置和统计API](evidence/post-upgrade-005-verification.json)。

[关键词拦截相对当前系统的调整分析](../port-security-interception/adaptation-analysis.md)。

无后续阻塞；本轮目标已落地。
