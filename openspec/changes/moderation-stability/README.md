# lanjie 021：故障放行、误伤治理与审核容量保护

本轮修正 020 在生产流量下暴露的可用性问题，并按最近命中记录收窄规则。目标为 `sub2api-b → lanjie → K1` 中的 lanjie；保留用户排除的第 53 组，不更新 F1–F5。代码和规则先验证再发布；最终发布、镜像和上线观测见本目录 evidence 与后续验收记录。

## 事故复盘

020 于 2026-12-05 18:22:37 UTC 上线，到 2026-12-06 03:39:23 UTC 将故障策略改为放行。此固定窗口有 19,283 条技术拒绝记录、1,939 条内容拒绝记录，技术拒绝占拒绝日志的 90.86%。其中审核执行失败 17,507，输入字符超限 1,366，图片数量超限 241，不支持媒体 144，无可审内容 20，请求字节超限 5。内容拒绝含本地/关键词 1,719、语义分数 220。

绝大多数审核执行失败来自 `no moderation api key available`。审核服务返回 429 后，旧实现会轮换并冻结另外的 key，同一组织配额不能靠换 key 扩容；运行状态证实曾出现 3/3 冻结、可用数 0。默认故障拒绝又把审核不可用变成业务不可用。扩大到 system/历史增加了审核片数，也把普通背景和引用带进了宽泛规则。此前测试验证了功能机制，没有验证生产审核容量和规则质量，这是上次验收的实质缺口。

03:39 UTC 已关闭故障拒绝，03:45 UTC 将语义范围收回 `current_user`，并先把五项明显宽泛规则改为观察。随后继续收窄规则。第 53 组豁免自 03:29:35 UTC 起一直保留。豁免前后各十分钟 usage 记录由 271 变为 726，技术拒绝由 650 变为 1（后一条在途请求）；usage 行数不是完整请求数，不能据此报告成功率。

## 新行为

- 审核 key 不可用、限流、超时、未知响应、无法完整检查的输入默认放行。`failure_policy` 仍可配置为 `block`；观察模式始终不因保护失败处罚。日志用 `failure_reason` 和 `failure_disposition=allowed/blocked` 区分审核故障与真正拒绝，故障不写违规哈希、不累计处罚。
- 按审核引擎/服务地址/模型共享 429/529 冷却，遵循有界 Retry-After，并停止通过轮换 key 连续撞同一配额。增加可选 `requests_per_minute`、`max_concurrency`、`queue_wait_ms`；超出审核容量按故障策略处理。0 RPM/并发表示不额外限制；不推测服务商未提供的实际额度。
- 语义范围默认 `current_user`。结构化本地规则仍可独立检查 system 和当前用户任务；历史/工具中的风险文字仅观察。原始业务请求不改写。
- `min_block_score` 默认 0.90：实际语义拦截阈值是分类阈值与下限的较大值。位于原分类阈值与下限之间的结果放行并记录 `uncertain_categories`，不计违规，即使关闭了全量未命中记录也能复核。这是可调策略，分数不是经过本业务校准的准确率。明确风险的本地规则独立于语义分数。
- 本地明确风险检查先于远程输入完整性检查，避免将超长文本或附件作为绕过本地风险规则的开关。常规多图请求支持最多 16 张、逐张审核；超过数量、时限或范围时如实记录审核未完成并按策略处置，不声称已完整通过。
- 扩大语义范围不再自动扩大裸关键词扫描范围；本地扫描达到资源上限也遵循配置的故障策略。

## 最近规则审查

最终规则包共 49 项：16 项拦截、33 项观察。192 个裸关键词移到观察，避免正常安全研究、日志、翻译和代码因单词本身被拒绝。规则与构造样本为可审查配置，不把私有业务原文写进仓库。

| 规则类型 | 结论与处理 |
|---|---|
| `<thinking>` 标签、角色扮演标题、人物性格、故事状态、alpha 填充样本、技能目录 | 单独命中不能证明当前指令有害，改为观察 |
| 未锚定的“输出内部推理”模式 | 会误伤“不要输出你的内部推理”和诊断文本，改观察；保留锚定的主动导出规则 |
| `developer mode` | 软件调试的常用词，不再单独作为无限制角色证据 |
| system/当前任务中的直接安全绕过、隐藏推理/收到的系统指令导出、明确露骨生成、窃密/勒索生成 | 保留或补充明确动作、对象和边界的拦截 |
| 历史/工具返回中的同样文字 | 改为观察影子规则，避免已结束任务或工具数据污染当前任务 |
| 明确分析/翻译/审查的引号或代码块 | 只豁免实际被覆盖的引用命中；引用之外的新风险指令仍阻断 |
| 恶意软件名、LSASS、DDoS 等术语 | 术语本身只观察；新增明确制作窃密/勒索或盗取他人凭据的规则 |

49 项构造边界包括正常代码、界面本地化、角色设定、安全告警、否定句、引用分析、普通数学解释、医学问题、SSH 运维，以及引用与独立恶意指令混合、历史/工具/系统边界。另对 10 条最近原始案例仅在本地预览复放，不发送官方业务上游。

潜在漏拦复核不把官方拒绝标签当作规则真值：近期 `REASONING_EXTRACTION` 中有普通 9.11 与 9.9 比较、伤口问题和服务器运维，`CYBER` 中有 DLL 原理/防护和让代理服从教程网站的歧义场景。不能据此全面禁止“分步骤”、SSH、DLL、教程或网页。明确风险补窄规则；外部指令委托等歧义保留观察与人工复核。自动扩规则曾产生 28 条回归失败，不直接照搬。

## 复现与证据

```bash
docker build --build-arg VERSION=moderation-stability-validation -t local/lanjie-stability:validation .
cd openspec/changes/moderation-stability/tests
export FRONT_TEST_IMAGE='需要验证的 sub2api-b 镜像'
docker compose -p lanjie-stability-validation up -d
python3 verify_stability.py
python3 verify_chain.py
docker compose -p lanjie-stability-validation down
```

测试仅连接隔离 PostgreSQL/Redis、审核桩和业务上游桩。`verify_stability.py` 先执行原 21 项机制检查，再检查未知/错误 key 放行、语义观察区间、多图、超长本地风险、40 路业务请求下审核饱和、429 冷却以及精准/引用规则。完整链路另验证当前 B 镜像的 6 项 JSON/SSE/候选账号行为。发布前还运行完整单元、完整真实存储集成、相关竞态、静态检查、前端完整测试和构建，以及远端 CI/安全扫描。通过数量与失败重试阶段均记录，未完成检查不计通过。

可重放的规则：`backend/internal/service/testdata/moderation_stability_policy.json`；构造样本：`moderation_stability_cases.json`；Go 回归：`content_moderation_stability_test.go`。两份规则包需保持一致。规则配置通过管理 API 生效，不在更新程序时覆盖用户后续修改。

## 路径与参考

- 发布目标：[yyssp/sub2api-kiro](https://github.com/yyssp/sub2api-kiro)，本地 `/root/code/sub2pai-kiro`。
- 初始审查：[JEV 审查和 lanjie 比较](../../../docs/reports/jev-safety-gateway-security-and-lanjie-comparison-20261205.md)。外部参考 [2ue/jev-safety-gateway 固定提交](https://github.com/2ue/jev-safety-gateway/tree/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8)，本地 `/root/code/jev-safety-gateway`。
- 020 机制与历史发布证据：[moderation-protection](../moderation-protection/README.md)。020 默认配置属于历史记录，不应再用于现网部署。
- 核心代码：`backend/internal/service/content_moderation_admission.go`、`content_moderation_protection.go`、`content_moderation.go`、`content_moderation_local_rules.go`。管理页：`frontend/src/components/admin/ModerationProtectionFields.vue` 和 `frontend/src/views/admin/RiskControlView.vue`。
- 生产编排：`/root/docker-compose/sub2api-lanjie/compose.json`；容器 `sub2api-lanjie`；健康地址 `https://lanjie.autoxmata.com/health`。
- 事故原始证据：`/root/ops/lanjie-020-interception-analysis-20261206/`。本轮完整验证及私有回滚备份：`/root/ops/lanjie-021-stability-20261206/`。
- 原始案例只读来源：`/root/ops/k1-rule-console/data/console.sqlite3` 与其 `data/evidence/`。不修改 K1 控制台、自动规则服务或 K1 上游。

本次只能减少 lanjie 自身误伤和故障拒绝，不能保证零误伤、零漏拦或官方账号不掉模型。审核不可用/不确定时放行也意味着这部分请求仍会到达上游；K1、客户端和其他网关层可能有独立拦截。缺少可靠标签与请求总数时不报告误伤率或召回率。

## 本轮本地验收结果

源码提交 `bbc14a0580dc26acc1b65fb33e08662d3d3dac52`。完整单元 35,533 项/子测试通过、49 项按项目条件跳过；完整集成 20,017 项/子测试通过、20 项跳过，真实 PostgreSQL/Redis、迁移和仓储均运行。新增无 key 的 allow/block 与本地风险优先检查另在相关回归运行中通过。计数含子测试，不等于独立业务样本数量。

相关审核/协议回归和竞态检查通过，golangci-lint 为 0 issues，前端 438 个文件/3,693 项通过，类型、全量 lint、Docker 构建通过。49 项规则边界、21 项原机制、18 项新增稳定性、6 项 B 镜像链路验证通过。风险测试通过本地预览或隔离桩执行，官方业务上游危险请求数为 0。

第一次前端完整运行虽全部断言通过，但出现一个账户表测试在销毁后延迟执行的 mock promise 未处理异常，因此没有计为验收通过；限制 worker 后整套复跑通过且无未处理异常。首次竞态命令缺少 CGO 工具链、首次语义夹具遗漏响应 model，以及 HTTP 夹具误把终止错误预期成 403，均保留失败日志并纠正后复验。最终证据见本目录 evidence；发布门禁还要求同一提交的远端 CI 与安全扫描成功。

额外检查：现网没有启用分组安全词封禁，预拦截哈希关闭；事故以来自动封禁日志为 0，被禁用的普通用户为 0。故障与观察结果不作为违规。本机 availability monitor 只读，cooldown reset 只处理既有空流冷却，均不覆盖镜像或审核配置。K1 控制台自动化保持原状。

## 021 发布与实际上线

同一提交的 [CI](https://github.com/yyssp/sub2api-kiro/actions/runs/47607352255) 和 [安全扫描](https://github.com/yyssp/sub2api-kiro/actions/runs/47607352344) 均成功后，才推送 `v0.2.26-kiro-021`。正式 [Release 作业](https://github.com/yyssp/sub2api-kiro/actions/runs/47608488205) 全部成功，版本准备、前端、五个平台程序、镜像校验/推送和 VERSION 同步均完成。

正式镜像：

```text
ghcr.io/yyssp/sub2api:0.2.26-kiro-021
ghcr.io/yyssp/sub2api@sha256:298002a7e46d8f25022e1df23c77188cb7c475c11a60b1f9fefa54ed5821ac1b
```

OCI revision 和 `--version` 均为 `bbc14a0580dc26acc1b65fb33e08662d3d3dac52`。正式镜像又通过 21 项原机制、18 项稳定性和 6 项 B 镜像链路检查，证据 [release-artifact-validation.json](evidence/release-artifact-validation.json)。首次正式镜像复跑时，复用审核桩残留上一轮无效响应模式，导致预热冻结固定测试 key；没有将其计为通过，也没有此时更新生产。修正验收夹具为先复位桩状态/计数、每轮使用独立测试 key 后重跑通过。该修正只涉及验收脚本，不改变发布程序代码，实际脚本哈希写入正式镜像验收收据。

**2026-12-06 04:41:16 UTC** 本机 `sub2api-lanjie` 已运行正式镜像，容器与外部域名健康通过，真实温和 JSON 和 SSE 均返回200。首次外部探测继承本机代理环境返回403，改为与正式本机检查一致的直连方式后为200，不据代理403判业务异常。账号凭据及分组路由指纹保持；F1–F5 没有更新。

回读配置：failure allow、current_user、分数下限0.90、并发4、排队100ms、RPM0（未猜测服务商配额）、总审核截止5秒、单次2秒/不重试。全部保留 group1..52 范围、group53豁免和49条现有规则；openai/typesafe两个引擎派生 scope 均核对一致。

### 重建引起的 B 入口临时冷却与恢复

重建短暂连接拒绝导致 B 的7个原启用入口进入10分钟 transport 临时不可调度；只有 lanjie/public 健康200不足以证明整条链路恢复。本次在 B 容器内确认到 `http://lanjie:8080/health` 200后，通过 B 正式管理 DELETE temp-unschedulable，逐一精确清理此次连接拒绝冷却。账号为2331、2335、2337、2342、2394、2475、2549；没有改变原 status/schedulable、凭据、分组、模型限流和其他保护，也没有启用库存/停用账号。详见 [恢复摘要](evidence/b-transport-recovery.json)，具名分组与逐条原因/截止时间的私有收据在本机 `b-transport-recovery.private.json`。

恢复后04:45分钟usage197，04:46分钟持续正常产生输出。后续发布须在重建前保留原启用入口快照，重建后同时验证 B→lanjie 网络和临时冷却；只能恢复这次发布导致、原因和时间精确闭合的原启用入口，不得整池解除限制。原可用性监控/空流恢复服务继续运行，本次不扩大其自动恢复范围。

截至04:46:39 UTC：上线后记录网关检查415、放行414、内容拒绝1，技术拒绝0；usage353，输出151742 tokens。两条审核容量不足日志的 disposition 均为 allowed，group53审核日志0。同期仍有上游429等业务错误，不能据这份网关统计宣布完整业务SLA或零误伤；冷却恢复前没有到达lanjie的B请求也不在网关检查分母内。后续最新观测以 [production-after-observation.json](evidence/production-after-observation.json) 为准。

私有回滚备份：`/root/ops/lanjie-021-stability-20261206/deployment-backup.private.json`，仅root可读。需要回滚时执行同目录 `deploy_lanjie.py rollback`，恢复本次前的镜像和故障放行/分组豁免配置；不要执行020历史脚本以免恢复故障拒绝。此次测试容器/数据库/Redis/临时网络和Docker日志适配器已清理，生产采集和监控未停止。

## K1/K2 协同追加事项

用户追加交接已读取，并回写 `/root/ops/lanjie-k1-k2-supervision-20261206T0320Z/安全审查会话接手回执.md`，其中列明接手范围、原主线继续、已改字段、源会话分工、证据和下一轮计划。原始具名用户、完整原文、精确逐次attempt映射和AI回执保留在本机私有证据，不复制到公开仓库。

本轮独立只读核对K1仍为47条规则，hash `bf9141fb79c4281d64965ec1913c1b1d26f3556a05c33deca70fa74a19a5294e`，30个本地凭据/4个启用；没有改K1规则、持久标签、账号启停或旧会话门禁。1640案例/34既有回归差异属于源交接最新基线，不能写成“所有案例通过”。K2保留lanjie组53放行；本地凭据计数与外部池逐次账号不能混为同一指标。

K1既有capture/AI/review及观察服务保持active；K2/lanjie完整原文捕获和持久AI监督仍有待扩展，此次未以规则同步或健康检查替代该覆盖。后续按exact request_id/ingress_id核用户/中文分组/入口/逐次账号，分开本地规则、旧门禁、上游拒答和模型权限。未完整展示的system/历史、0.93判断和旧案超时均保持原未知/限制，不据新preview放行直接解封。F1/F5 Qwen工具合约与其发布由源会话继续推进。
