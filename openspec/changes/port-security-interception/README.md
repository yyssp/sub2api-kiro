# 安全拦截完整适配移植

状态：已合入并发布；模式：status-update；基线：7849b382c；实施分支：feature/security-interception-port。

## 目标与边界

参考仓库 https://github.com/2ue/sub2api-pro 的 sync/v0.2.8 分支，固定源提交后逐项盘点拦截入口、规则、审计、持久化、管理界面与异常处理。只移植相关能力，适配本项目已有安全审计、协议入口及缓存计费，不整体覆盖网关。

缓存配置精简独立在 experiment/cache-config-simplification 验证。两个功能独立提交；首项合入 2ue 发布后，第二项合并最新 2ue，再验证组合结果并发布，最终版本必须包含两个功能。集成前不修改线上服务。

## 交付状态

缓存精简已先发布 `v0.2.26-kiro-003`。安全能力与单策略绑定保护合入 `2ue`，累计版本 `v0.2.26-kiro-004` 指向 `913f707146b42e25ae55a8eddc73eb6ce15b0738`，包含两项能力。功能分支完整 CI [46289411668](https://github.com/yyssp/sub2api-kiro/actions/runs/46289411668) 全部成功；正式版本构建 [46290349714](https://github.com/yyssp/sub2api-kiro/actions/runs/46290349714)。

本地保留两个独立 worktree 和隔离预览。004镜像构建成功后已升级17机器sk，保留全部账号/分组/策略配置及三个网络，其他容器未改变。完整证据与可复跑脚本见 [validation.md](validation.md)；相对原系统的功能对照见 [adaptation-analysis.md](adaptation-analysis.md)。

## 验证门槛

每项源能力对应目标实现和验证证据；后端规则/API/协议错误格式、管理权限、持久化迁移、前端交互均可复跑。拦截请求不得进入上游调度、计费或提交缓存；允许请求的 wire usage、计费和缓存结果必须保持一致。异常策略按配置处理，不能默认吞掉错误。

## 源与能力清单

源提交：3a02e835e6f2baab4bc0833ad3cd9d25e9732826；共同官方基线：a3eb7ef302961cba716dc78b39b93b60c467db0e。参考已拉取到 ../sub2api-pro-reference。以下能力全部纳入，分别建立验证证据：

| 模块 | 覆盖能力 | 目标适配 |
| --- | --- | --- |
| 分组安全策略 | 默认关闭；全局/分组内置与自定义词；AC 匹配；请求或会话拦截；跨协议会话标识；Redis 封禁与管理员解封 | 接入当前统一审计入口；在缓存计划、调度、计费前拒绝 |
| 复核与记录 | 命中事件、模型复核推翻、提醒邮件节流、用户封号计数排除、管理 CRUD | 复用本项目现有审核记录和权限 |
| Cyber 审计 | 完整请求证据、管理员查看/复制、历史截断标记 | 独立迁移与受管理权限保护的查询 |
| Prompt Audit | Qwen 与 Groq Safeguard 节点；固定 JSON 契约；自定义 policy/预览；角色顺序；会话预算/精确计数/去重；同 Key TPM；单轮异步任务；租约续期；节点指标/探测 | 三方合并独立模块，保留当前 worker wake、所有新增协议与出站校验 |
| 管理界面 | 分组开关、词库、解封、风险详情、审计池、策略与运行状态 | 复用 Select、BaseDialog、ConfirmDialog；外部点击收起 |

只选择安全相关文件/差异，不引入调度优先级、账号保护、工单、支付、定价和其他 Pro 定制。源实现若存在可复现缺陷，适配时修复并增加回归，不以逐字复制为验收。

## 当前进度

已完成独立 Prompt Audit、分组词库/会话处置、模型复核、邮件、Cyber 完整请求证据、关键词统计与 SLA 排除链路的三方适配。保留当前 System One、WebSocket 每轮审计、worker 唤醒/续租、受信任用户只记录、Cyber 长转录匹配等后续能力。

当前已通过：单分组单策略前后端校验、实际PostgreSQL并发旧值保护、四组真实 HTTP 调度（12 次放行请求 wire/db/cost 核对，命中/续聊拒绝不调用上游、不产生 usage）、68 项安全及 Select/i18n 前端测试、9 项真实 PostgreSQL/Redis 持久化测试、真实 Chrome 审计/Groq/词包弹层及外点收起。全量最终检查与累计合并已完成。

适配修复与证据见 [validation.md](validation.md)。
