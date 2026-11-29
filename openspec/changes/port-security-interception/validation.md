# 安全能力适配与验证

参考固定源：2ue/sub2api-pro sync/v0.2.8 @ 3a02e835e6f2baab4bc0833ad3cd9d25e9732826。与当前项目通过共同官方基线三方适配，未引入 Pro 的定价、工单、账号保护和毛利模块。

| 源能力 | 当前实现 | 验证 |
| --- | --- | --- |
| 分组开关、请求/会话模式、全局和分组词库、内置词包 | security_policy*.go、group schema/DTO/auth snapshot v31、管理 API、Groups/RiskControl | service/handler/repository 测试；security-interception-e2e.py 四组真实调度 |
| 显式 session 与转录续聊、解封 | security_policy_session.go、Redis HASH、管理员 scope 解封 | 长转录、隔离、Redis 故障、模型复核只删命中 fields；HTTP 立即续聊与解封 |
| 复核推翻、提醒邮件、排除用户封号次数 | security_policy_service.go、content_moderation_repo.go、邮件模板 | benign/确认/失败/请求模式不复核、邮件冷却、无关会话不解封 |
| 完整 Cyber 请求及旧截断标记、管理查看复制 | content_moderation_cyber_audit.go、迁移259、管理接口/详情 | >64KiB 字节完整性、协议元数据、仓储/API 测试 |
| Groq Safeguard、固定模型/JSON契约、自定义 policy、源角色顺序 | securityaudit 模块与 PromptAudit 管理页 | httptest 出站完整 JSON 契约、解析失败/超时/故障切换、前端表单 |
| o200k token 预算、同请求去重、同凭据 TPM、单轮异步任务/租约 | prompt_groq_budget/rate_limit/worker | 精确预算边界、角色顺序、共享 key bucket、失败不重试、lease fencing |
| 持久队列与 payload、设置 CAS、配置凭据隔离 | prompt repository/config/payload | 独立 PostgreSQL 数据库 + Redis 的9项实际集成测试 |
| 关键词命中聚合统计 | KeywordStatsView + content_moderation_repo | API 过滤、分页、聚合；前端4项测试 |
| HTTP/SSE/WS 终止格式、安全错误 SLA 排除 | security_audit_errors、Ops 仓储与迁移260 | 终止关键词 HTTP400/no-store、compact SSE、WS status/code；SLA落库/查询测试 |

## 相对源实现的修正

- 会话封禁在返回拒绝前有界写 Redis，避免异步邮件/落库期间续聊穿过。
- 模型复核只解除本次命中 fields，保留同 scope 的其他会话封禁。
- 只记录违规完整转录；查询全部历史 prefix 并分批 HMGET，避免公共干净前缀误伤和超过256条后绕过。
- 快照刷新失败保留上次自定义词库，5秒退避；管理员修改导致失效后也保留旧快照用于故障回退。
- 负数分组ID在接口和服务拒绝，避免误写成全局；词库查询不静默截断10000条已配置规则。
- request-only 忽略旧会话封禁；全局关键词 log-only/受信任用户语义保留。
- 词库弹层未选分组时禁止新增，异步过滤结果按请求序号防覆盖。
- Select 捕获阶段处理外部点击，支持 BaseDialog 阻止冒泡时收起。

## 可复跑入口与边界

- `backend/scripts/security-interception-e2e.py --admin-file <隔离管理员文件>`：真实服务/数据库/Redis/本地 mock 上游账号，验证调度、拒绝前置、usage、费用与清理；不调用付费上游。
- `go test -tags unit ./...`；设置 PROMPT_AUDIT_TEST_POSTGRES_DSN 与 PROMPT_AUDIT_TEST_REDIS_ADDR 后运行 securityaudit 的 integration tests，Postgres 必须是专门空测试库。
- 前端 PromptAudit、KeywordStats、Select、i18n 测试及真实 Chrome。SMTP 与真实 Groq 凭据未进行外部发送；协议契约和异常路径使用本地 HTTP mock。`security-groq-e2e.py` 另经真实管理 API 配置 Groq 节点，验证安全放行/违规403/服务503、源角色顺序、审计事件落库与整形计费，检查只允许空审计池的隔离环境。
- 测试配置/账号在隔离数据库内创建并清理；不修改17机器或线上设置。

## 累计验证证据

- [四组关键词拦截与计费](evidence/gateway-keyword.json)：12次放行、12次生成上游调用，命中与续聊拒绝前置，无拒绝 usage，0清理失败。
- [Groq审计真实网关](evidence/gateway-groq.json)：安全/违规/故障三态，只有安全请求进入生成上游，0清理失败。
- [全部缓存策略真实调度](evidence/gateway-cache-cumulative.json)：14策略 × 冷/热 × JSON/SSE，56请求与费用均通过。
- [真实Chrome管理交互](evidence/browser.json)：管理API、Groq表单、词库新增删除、未选分组禁止新增、弹层外点收起、390px移动视口。
- 003 Release与CI成功；GHCR `ghcr.io/yyssp/sub2api:0.2.26-kiro-003` manifest digest `sha256:e445c2dfe35e2352884ed084c57711d3cc7ebd08a1b1c73641a489eb1ffabead`，amd64与arm64均存在。

## 单分组单策略与页面验收补充

- 策略页禁选其他策略占用的分组，分组页禁选其他策略；更换先解除绑定并保存。
- 服务绑定、替换绑定、分组更新三个真实 API 均返回409并保留原绑定；Anthropic/Gemini × JSON/SSE四组均验证。
- groupRepository 更新增加原子 WHERE 条件，过期读取不能覆盖并发新绑定；真实PostgreSQL `TestGroupRepoSuite/TestCacheStrategyCannotOverwriteConcurrentOwner`、原分组编辑和SLA详情集成测试通过。
- 真实Chrome确认绑定禁选；关键词过滤三种模式切换及文本禁用状态通过，390px视口宽度390/页面scrollWidth390。
- 分组拦截、会话终止、模型复核撤销有独立标签和筛选；RiskControl15项、i18n3项及绑定交互14项通过。
- GitHub CI 46287489387 的完整 test job（unit + integration）成功；该轮lint返回值检查已修复，最新检查另行跟踪。

## 发布落点

- 缓存配置独立发布：v0.2.26-kiro-003 @ dc67ecfc0f。
- 累计发布：v0.2.26-kiro-004 @ 913f707146b42e25ae55a8eddc73eb6ce15b0738；git祖先检查包含缓存提交9c6b3bef7、安全提交23a8071da和单策略并发保护936d196b5。
- 功能代码CI 46289411668 全成功（unit、integration、golangci-lint、frontend、shell、release helpers）；正式tag安全扫描46290349676成功。
- 本机golangci-lint最终报告0 issues但达到本地时间上限，因此发布门槛采用GitHub同版本检查的成功结果，不把本地超时声称成功。

- 正式Release 46290349714成功，五平台附件已发布；GHCR `ghcr.io/yyssp/sub2api:0.2.26-kiro-004` manifest `sha256:bd0373c195ef16259f9ac1111a7ee7d394f908f2cb64c132b2111b2b612dd479`，linux/amd64和linux/arm64齐全。
- 已拉取正式arm64镜像并运行 `--version`：0.2.26-kiro-004，commit 913f707146b42e25ae55a8eddc73eb6ce15b0738；OCI version/revision标签一致。
