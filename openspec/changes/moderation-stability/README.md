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
