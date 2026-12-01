# kiro.rs 能力适配契约

2026-11-30，execute-ready。仅在 `fix/k1-stream-shaping-parity` 独立 worktree 实现；禁止任意调整线上倍率，k1 与 b 不改动。

## 参考与边界

- k1 实际镜像对应 `../2ue_kiro.rs` main `5b5bfaf42c378039b27ee3683e79c9ddfacb99d9`，参考 `src/external_pool.rs` / `external_pool/usage_projection.rs` / `zero_usage_repair.rs`。
- claude-main 将外部池改为通用账号，相关实现位于 `src/account/mod.rs` / `account/usage_projection.rs` / `account/zero_usage_repair.rs`。本轮已交叉核对：额外读写倍率、条件输出倍率、保底、最终限制、TTL顺序仍一致；不能因源码改目录漏查。
- 用户允许配置收敛，不允许能力收缩；需保留平台、分组、策略、流式/非流式独立控制。
- R29已按源码对齐有效整形路径：上报计费数字不再由请求max_tokens或模型目录二次截断，策略显式limits与最终guards仍生效；跳过、禁用或raw的零usage修复保留请求上限。R32普通native prefix费用补足可超过input采样上限或之前controller放行量，最终创建量回写同一窗口事件；bounded保留硬限制。相同原始用量与配置按实际路径验证，随机抖动对比边界与路由聚合。

## 能力映射

| 源能力 | 本项目适配 | 精细控制与约束 |
| --- | --- | --- |
| 前缀、工具、稳定片段、Plus、bounded | 现有策略计算层 | 不删除各策略的资格、独立profile、频次和缓存状态 |
| 路由 reportedUsage 输入/输出/读/写 | 现有 usage / shaping | 采样、原样、保留、输入差额迁桶仍独立 |
| 外部池/账号缓存额外放大 | compensation.cache_read_multiplier / cache_creation_multiplier | 两桶独立；源+50%映射1.5，原有计量不变；Gemini无生成缓存写 |
| 额外输出补偿 | compensation.output_threshold_tokens / output_multiplier | 达到阈值时执行；0阈值关闭，1倍率不变；源+70%映射1.7 |
| 外部池/账号费用保底 | compensation.cost_floor_enabled / cost_floor_margin_percent | 同请求官方模型价格、TTL、长上下文；受可调整桶及最终上限限制 |
| 流式/非流式独立适用范围 | compensation.apply_to | all / stream / non_stream，不和Plus独立profile混为一谈 |
| 有效输出前错误恢复 | stream.pre_output_retry_enabled | 元数据预缓冲；429/403/529/5xx解析；无输出EOF/读错可重试；已出正文不拼接 |
| 首有效输出超时 | stream.first_output_timeout_seconds | 缺省120秒，k1当前实际300秒按源值迁移，0关闭；共享事件/排队字节限制，有限断连drain |
| 0 usage修复 | 已有zero_usage_repair +真实内容证据 | 正文/thinking/tool/redacted thinking；输入不能0；修复后原始值再整形，上游成本保留原值 |
| 真空回免费 | 内容估算和最终usage共同判断 | 原始输出0且真实内容估算0才免费；范围/比例兜底不能凭空造收费输出 |
| 外部池no_cache +独立补偿 | 单位倍率策略+compensation | 不把“不模拟缓存”错误映射成“所有用量控制禁用” |
| 最终TTL | 既有reported_ttl_mode/TTL分桶 | 复用现有档位选择与写入拆分，不增加另一套TTL参数 |
| 失败空回统计 | zero_output_free_requests +相同比较样本 | 保留已落账总请求；双零免费不进入策略效果对比；不删除历史 |

## 配置收敛原则

- 补偿共用最终限制，不再加一份同义的max/min。
- 写入频控限制状态推进；采样上限决定桶分配；模型/请求上限限制最终总量；费用保底是目标。这四种语义不能合并。
- Plus小请求、非流式profile及原样模式保留，不能换成单一流式开关。
- 新模块缺失保持既有行为；模块部分字段缺失的倍率按1读取，显式0保留。
- 前端平台/模式切换保留补偿和恢复配置，不丢弃隐藏字段；新表单使用系统Toggle/Select。
- 迁移脚本只生成适配结果文件，不写服务；参数来自权威运行时，缺字段报错，已有补偿拒绝覆盖。

## 验收与证据

- kiro.rs源函数直接抽取编译生成120条黄金数据：倍率0/1/10/25/50/70/100/200%，阈值1999/2000/2001，奇数向上取整，5m/1h拆分。
- 12个平台策略组合×流式/非流式×8轮：热冷、上游1 token、190k/1.1M、带缓存、输出0/大输出、最终限制。
- 真HTTP调度：首账号SSE429（有/无message_start），次账号成功；仅一套成功流，无拼接，2000输出额外1.7倍得到3400。
- 真PostgreSQL整形统计：双零免费$100样本不污染正常金额/命中率，总请求与免单单列。
- 计费回归：上游成本、估算原始值、最终费用独立；空回total/actual=0，分组折扣不改变官方对比。
- 有效内容后错误不重试；只有元数据不算内容；缺最终usage但有真实终止帧修复wire与落账；中断不制造成功帧。
- 相关-race、前端类型、交互、i18n、生产构建。

本地完整HTTP落账发现并修复Gemini价格接线：Gemini原生入口此前未将BillingService传入缓存计划，导致只有倍率生效、费用保底跳过。现由请求上下文传递同一计价服务给两类Gemini上游，不增加循环依赖或全局价格变量。

结束判断对齐源实现：非空stop_reason的message_delta亦构成终止；透传保留原始重复终止帧，不以元数据或usage字段冒充正文。无终止帧的错误不制造成功结束。

本地验收（2026-11-30）：

- 真实HTTP mock：224次请求，2平台×7策略×4场景×JSON/SSE各冷/热；0失败，0资源清理失败。核对wire、实际usage入库、费用各桶、原始费用、官方长上下文价格、账号/分组统计。报告 `k1-compensation-e2e.json`。
- 后端扩大回归：3,161测试项通过，3包通过，2跳过，0失败；相关-race通过。包括新增“关闭重试时首输出超时不得换池”回归。
- 前端：12项交互/i18n回归、类型、定向lint、生产构建通过。
- 官方统计与用户账单的价格语义分别验收：Gemini超过200k按官方长上下文价比较；分组账单继续尊重现有长上下文计费设置，不能混作同一数字。
- 线上20策略适配候选已生成并备份：缓存1.5、输出>=2000后1.7、保底+20%、首输出300秒。此时尚未应用；发布部署结果记录在计划执行状态。

## 发布与生产验收

- 最终版本 `v0.2.26-kiro-010`，发布提交 `1da7970d7e6adc137e57c5487fb143d30e497aac`。Release与GHCR发布成功，17的sk已使用该镜像。
- 镜像digest `sha256:c8fe594d37af8c1a6f24a55a5b628c3c515da33e46ff7f230605cac5081418d9`；部署前已校验OCI提交标签、备份compose和完整sk数据库。
- 20条策略经expected_revision校验更新且全部回读通过，源运行时版本921；实际300秒首输出超时、缓存1.5、输出达到2000后1.7、保底+20%均已适配。
- 其他12账号、24分组、35策略配置指纹不变；k1和b容器ID、启动时间、重启次数不变。
- 线上6次真实请求全部成功，覆盖前缀、稳定片段和不模拟缓存的独立补偿，JSON/SSE均验证。usage输入输出为正，原始与官方前后费用存在且有限；请求ID唯一，无重复落账。
- 本地完整服务单测24,674通过、12跳过；完整后端lint 0 issues。GitHub单元/集成/lint/前端通过；macOS脚本任务排队后取消已重跑，平台仍排队，相同脚本本地全部通过。
- 详见同目录 `k1-usage-parity-validation.json` 的无凭据验收摘要。
