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


## 账号/分组独立命中率与token单位

状态：In Progress；模式：execute-ready。按账号、分组拆出独立整形前命中率/整形后命中率/百分点变化列，新增独立汇总卡及命中率排行/排序；命中请求保留计数。所有页面token展示用K/M/B十进制缩写，卡片/表格/趋势/排行tooltip一致；导出保留精确原数值供计算。比例仍来自同一可比请求集合，空分母不补0，按总量计算汇总。验证后累计发布升级17，保留词包一键控制。

最新收敛：仅官方标准金额、总token、缓存命中率做对比，保留差额和百分比；请求数单总量，覆盖率仅说明完整性。去掉独立缓存读取量/命中计数前后对比。官方金额不能复用可被渠道/分组覆盖的total_cost，新增独立请求时目录价前后快照与官方金额样本数；旧无快照保留用量比较，金额显示未记录。父菜单“缓存策略”，子项“策略管理”“统计汇总”。
