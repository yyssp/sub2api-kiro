# lanjie 审核保护改造与验收

> **2026-12-06 事故修正：** 020 的故障拒绝/宽上下文默认配置已在现网撤回。当前要求是故障与不确定放行，详见 [021 稳定性修复](../moderation-stability/README.md)。本文下方 020 上线值与回滚命令为历史证据，勿直接用于现网恢复。

目标是降低 `sub2api-b → lanjie → K1` 链路中，未完成审核或检查范围不足的请求接触业务上游的机会。更新对象是 lanjie。F1–F5 不属于本次更新范围。

依据：[JEV 安全审查与 lanjie 能力比较](../../../docs/reports/jev-safety-gateway-security-and-lanjie-comparison-20261205.md)。参考项目为 [2ue/jev-safety-gateway](https://github.com/2ue/jev-safety-gateway/tree/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8)，本机审查源码位于 `/root/code/jev-safety-gateway`。本次在现有 lanjie 中吸收有用能力，不增加该项目的代理服务或 SQLite 数据库。

## 行为与配置

`/api/v1/admin/risk-control/config` 增加 `protection` 配置，管理页提供同名设置。已有安装默认关闭，需要明确开启。管理 API 保存、重新读取、校验失败保留旧值均有回归验证。

- `enabled`：启用改造。`failure_policy=block` 在 `pre_block` 模式下拒绝审核不可用或检查不完整的请求；`allow` 明确保留故障放行选项。观察模式、总开关、分组、模型、采样与可信用户名单仍遵循现有管理配置，开启保护不自动覆盖它们。
- `non_retryable=true`：保护拒绝返回 HTTP 400，分别使用 `content_policy_violation`、`moderation_unavailable`、`moderation_input_incomplete`。故障不写为确认违规，不添加风险哈希，不发违规邮件或增加自动封禁计数。Anthropic、OpenAI Chat、Responses、Gemini 错误适配均有协议回归；Gemini 通过 `ErrorInfo.reason` 保留独立代码。
- `input_scope=user_context`：文本审核包括 system 和用户历史，保留 reminder 标签与内容。`current_user` 明确缩小范围；`with_tools` 进一步包含工具结果。助手历史不在这些文本范围内。工具续接不会替代此前用户任务而使其漏审。
- `decode_base64=true`：保留原始文字，并添加标准 Base64 / Base64URL、有填充和无填充的可打印文字解码视图。最多三轮、24 段，并限制单段和累计大小。它不是通用混淆解码器，不解码图片二进制，也不修改业务请求正文。
- `max_input_runes` 限制累计文本；`chunk_runes` 将长文本分片并保留重叠。最多 64 片，总调用受 `deadline_ms` 限制。达到范围或时限上限时按检查失败处理，不能把只审过前缀的请求当作整段通过。音频、视频、文件和文档等不支持的内容会明确失败；既有图片提取通路仍有协议与最新轮次边界，不承诺所有历史附件都获得完整检查。
- `cache_enabled`、`cache_ttl_sec`、`cache_max_entries`：进程内短期分数缓存和在途审核合并。键包含原始请求摘要、审核视图摘要、用户、Key、分组、协议、端点、模型与配置版本。失败不进入成功缓存，配置变化不复用旧允许结果，业务请求仍逐次转发。缓存不保存请求原文或密钥。
- `semantic_rules`：仅 JEV / TypeSafe 引擎使用的附加独立问题和阈值，最多 16 项；保持现有分类判断，不改成单个综合分数。现网没有 TypeSafe Key，本次不自动切换引擎，也不启用未完成样本评测的新语义规则。

审核日志新增实际范围、字符数、已审/总片数、解码段数、配置版本和缓存命中。管理页展示相应字段。对 OpenAI moderation 响应增加完整分类与有效分数检查，并避免记录服务商错误响应正文。

## 代码路径

| 路径 | 用途 |
|---|---|
| [content_moderation_protection.go](../../../backend/internal/service/content_moderation_protection.go) | 保护配置、范围、解码、分片、故障策略、缓存和合并 |
| [content_moderation.go](../../../backend/internal/service/content_moderation.go) | 现有审核链路与配置持久化接入 |
| [content_moderation_typesafe.go](../../../backend/internal/service/content_moderation_typesafe.go) | 附加 JEV 语义问题 |
| [content_moderation_handler.go](../../../backend/internal/handler/admin/content_moderation_handler.go) | 管理 API 入参与透传 |
| [security_audit_errors.go](../../../backend/internal/handler/security_audit_errors.go) | 协议错误返回 |
| [ModerationProtectionFields.vue](../../../frontend/src/components/admin/ModerationProtectionFields.vue) | 管理页设置 |
| [content_moderation_protection_test.go](../../../backend/internal/service/content_moderation_protection_test.go) | 范围、失败、缓存、并发、截止时间和语义策略回归 |
| [tests](tests) | 隔离容器与完整链路复现实验 |

完整本机源码目录为 `/root/code/sub2pai-kiro`，提交目标仓库为 [yyssp/sub2api-kiro](https://github.com/yyssp/sub2api-kiro)。原审查文档还提供了固定版本的 JEV、lanjie、K1 参考文件路径。

## 隔离验收复现

端口为本机回环地址的 59480–59482。测试使用独立 PostgreSQL、Redis、审核桩和业务上游桩；业务上游不接官方账号。执行前确认 `10.253.245.0/28` 与本机已有网络不重叠。`FRONT_TEST_IMAGE` 应设置为要验证的 sub2api-b 镜像，生产核验使用了本机当时实际运行的镜像 ID。

```bash
docker build --build-arg VERSION=moderation-protection-validation -t local/lanjie-protection:validation .
cd openspec/changes/moderation-protection/tests
docker compose -p lanjie-protection-validation -f compose.json up -d
python3 verify.py
python3 verify_chain.py
docker compose -p lanjie-protection-validation -f compose.json down
```

`verify.py` 校验 21 项：正常 JSON/SSE、system/历史/reminder、工具续接、24,000 字符后风险标记、编码、Content-Type、审核故障与无效响应、不支持附件、总截止时间、显式故障放行、超限拒绝、串行缓存、8 路并发合并、范围变化使缓存失效和关闭保护兼容性。风险标记只是无害的 `AUDIT_RISK_CANARY`；审核判断由确定性桩模拟。

`verify_chain.py` 校验当前 sub2api-b 镜像连接新版 lanjie 后的 6 项 JSON/SSE 和拒绝场景，配置两个候选账号，断言每次仅审核一次、拒绝后业务上游调用为零、候选账号仍可调度。该实验验证当时镜像的默认拒绝行为，不替代对生产自定义错误策略或客户端主动重试的独立调查。

测试脚本会生成仅用于本地隔离环境的 `sandbox-access.private.json`。此文件不得提交。结果摘要见 [evidence](evidence)。本机完整构建和测试日志位于 `/root/ops/lanjie-jev-adoption-20261205/`。

## 发布边界

发布前需要通过后端单元/存储集成、保护代码竞态检查、协议回归、前端完整测试和构建、静态检查、镜像构建与上述隔离验收。完整验证结果与发布/部署记录另行保存，失败阶段不作为通过证据。

改造不提供“账号不再掉 Claude 模型”的保证。确定性桩证明检查与阻断机制；没有证明语义模型的误杀率、漏检率或官方撤权规则，也没有恢复已被移除的官方权限。原链路继续使用现有审核后端；开启更宽范围会增加审核量和长上下文延迟，故障拒绝会在审核服务不可用时降低业务可用性。

本机生产编排为 `/root/docker-compose/sub2api-lanjie/compose.json`，应用为 `sub2api-lanjie`，数据库为 `lanjie-postgres`。更新前备份旧镜像摘要、编排和审核配置，只重建应用；回退保留原数据库，恢复旧镜像与保护配置即可。

## 2026-12-05 发布与生产验收

已发布 [v0.2.26-kiro-020](https://github.com/yyssp/sub2api-kiro/releases/tag/v0.2.26-kiro-020)，代码提交为 `463c04bb250dcf265095dd988a49dc14639d2fe1`。代码实现提交为 `dafdbeec8`，随后提交修正测试类型检查。发布流水线 [47552366246](https://github.com/yyssp/sub2api-kiro/actions/runs/47552366246) 全部成功。发布前 [CI](https://github.com/yyssp/sub2api-kiro/actions/runs/47550853591) 和 [依赖安全扫描](https://github.com/yyssp/sub2api-kiro/actions/runs/47550853604) 均已完成并成功，之后才推送发布标签。

| 检查 | 结果 |
|---|---|
| 后端完整单元测试 | 35,469 个测试/子测试通过，49 项按项目条件跳过，67 个测试包通过 |
| 后端完整集成测试 | 20,003 个测试/子测试通过，20 项按项目条件跳过，61 个测试包通过；真实 PostgreSQL/Redis、迁移、仓储、中间件和路由均运行 |
| `TestModerationProtection` 完整竞态检查 | 通过，包括配置更新、缓存并发、取消和失败路径 |
| 前端完整测试 | 438 个文件、3,693 项通过 |
| 类型、lint、构建与发布辅助 | 前端类型/lint、后端 golangci-lint、完整 Docker 构建、部署脚本检查和 10 项发布矩阵测试通过；macOS 脚本由远端 macOS 作业验证 |
| 隔离 lanjie / 完整链路 | 21 项 / 6 项通过；正式发布镜像上再次全部通过 |
| 当前审核服务预检 | 3 个现有审核 Key 逐一用温和文本验证，返回完整 13 类有效分数 |

计数包含子测试，不能作为独立业务场景数量。跳过项没有计为通过。完整检查汇总见 [validation-summary.json](evidence/validation-summary.json)，正式镜像复验见 [release-artifact-validation.json](evidence/release-artifact-validation.json)。保留失败阶段日志：首次集成环境缺少 Docker CLI，后续遇到本机自动网段耗尽和 journald 丢弃启动日志；最终以独立测试网段和仅对本次标记测试容器使用 json-file 日志的适配器完成整套集成检查，没有修改 Docker 全局日志或网络设置。测试夹具的 map 并发读写、配置 API 漏传、空规则返回 null 和 Gemini 错误码丢失均已修正并重新验证。

正式镜像为：

```text
ghcr.io/yyssp/sub2api:0.2.26-kiro-020
ghcr.io/yyssp/sub2api@sha256:05f19e70bb83a26431bb1633e0ba6859798be3da9cc342bcbf0fd652becbe841
```

镜像 OCI revision 和 `--version` 均核对到上述源码提交。2026-12-05 **18:22:37 UTC** 更新本机 `sub2api-lanjie` 并回读配置，容器健康检查及 `https://lanjie.autoxmata.com/health` 通过。更新前后账号凭据与分组绑定路由指纹一致。

实际生效值：`enabled=true`、`failure_policy=block`、`non_retryable=true`、`input_scope=user_context`、`decode_base64=true`；文本上限 128,000 字符、分片 12,000 字符、总截止 10 秒；缓存开启，TTL 60 秒、最多 2,048 项。现有审核引擎继续为 OpenAI moderation；附加 JEV 业务规则为空。

生产验证使用既有启用入口和温和文本：正常 JSON、SSE 都返回 200；超限文本和不支持文档返回 400 / `moderation_input_incomplete`。落库记录分别为 `input_inspection_limit`、`unsupported_media_input`，`flagged=false`，未把检查失败记为违规。见 [production-verification.json](evidence/production-verification.json) 和 [production-rejection-evidence.json](evidence/production-rejection-evidence.json)。这些检查没有向官方业务上游提交危险测试内容。

本机 `lanjie-availability-monitor.service` 与 `lanjie-cooldown-reset.service` 继续运行。前者只读观察，后者仅处理既有空流冷却，不覆盖本次镜像或审核保护配置。本次没有更新 F1–F5 或其恢复调度服务。

立即更新前的私有备份为 `/root/ops/lanjie-jev-adoption-20261205/deployment-backup.private.json`，仅 root 可读，不提交到仓库。回退命令：

```bash
python3 /root/ops/lanjie-jev-adoption-20261205/deploy_lanjie.py rollback
```

回退恢复切换前的审核配置与编排后，只重建 lanjie 应用。完整本机日志与脚本位于 `/root/ops/lanjie-jev-adoption-20261205/`，公开证据的哈希索引见 [test-evidence-manifest.json](evidence/test-evidence-manifest.json)。
