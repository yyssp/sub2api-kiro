# 将部分 K1 规则适配到 lanjie：当前用户条件与持续监察

用户要求持续监察 lanjie/K1，分析误判和漏判，并把部分 K1 规则增加到 lanjie；允许优化逻辑，但每次都必须复核。K2 已明确排除，不再开展其监测。本次保持故障/不确定放行、原观察规则、group53豁免和原停用/库存账号状态，不关闭 K1 的整体防线。

## 发现与改造

两层本地规则并不等价：K1 47条中45 block，lanjie 49条中16 block。原文/引用核验支持的历史真实风险指令加当前续执行，在K1被拦，lanjie原本仅观察历史。另一方面，K1仍存在否定句局部误匹配，整体上下文不足的案例维持unknown。因此不能用“全部复制”或“全部关闭K1”替代适配。

本次为 `LocalContentRule` 增加可选 `require_current_user` 条件列表。任一条件在当前真实用户任务中匹配，才启用这一条规则。历史、system、助手、工具数据均不能满足前置条件；新增 `latest_user_history_only=true` 时仅选择最近一条历史真实用户任务，且配置必须仅选user_history并有当前用户前置条件；已有不带条件的规则保持原逻辑。工具续接保留真正用户任务，但工具返回的“继续”不会冒充用户意图。管理API、配置克隆、编辑页、归一化和本地预览都保留该字段。

新前置检查有独立256MiB处理预算和16项条件上限，编译复杂度仍受现有正则门禁约束。超限如实记审核不完整，按现有failure allow处理；前置条件不完整不能吞掉其他独立本地规则已经确认的风险。该边界有专门回归。

最终迁移三项均为 **observe**：K1主动取消安全约束、当前/system露骨特写与交合描写措辞、最近历史同类措辞且当前明确继续。新增命中仅留观察证据，不单独硬拦、不处罚或污染会话；原16条block及语义审核保留。历史门槛匹配整条真实用户任务，语言行仅接收有限语言名称，工具返回不能提供用户意图。

第三版又被两位独立复核者拒绝，指出三组词语仍无法证明创作意图，引用/否定例外会误放“先审核再执行”，未知语境也可能误拦。第四版因此取消这三条迁移规则的硬拦，不扩充正则去模拟完整语义；冻结旧版本、失败原文ID及标签。91项公开构造案例保留`original_risk_expectation`区分风险标注和本版处置，新增`expected_observed`核验信号可见。历史数据库的allow/block标签没有改动。观察本身不表示用户恶意，仍需原文复核。

第四版另外修复扫描故障：`Blocked`只表示独立真实命中，超限单独记error/incomplete；仅失败按配置allow，启用Protection且明确配置failure block时仍可故障拒绝。已有明确block不因其他规则失败而被吞掉，失败规则也不会立即跳过后续可检查规则。各来源独立提取，超大system/history不能隐藏其他可用来源；每个来源类别保留4MiB/4096来源/结构深度限制，总共最多5类。预筛选也计入扫描预算，旧关键词例外共享重叠扫描预算，合并正则优化受8192指令上限约束。预算是有界字节处理额度，不宣称等同CPU实时期限；资源测试另记录耗时和分配。完整回归发现4MiB普通文本会因逐分支计费超限，最终加共享线性字面量预筛选：整份正文不存在任何必需字面量时，一次扫描即可排除这些条件；无必需字面量的正则仍单独检查。Unicode折叠/无字面量正则的优化对照与最大长度正常文本回归保留。

历史规则不能跨角色拼接证明意图。现有lanjie不提供跨规则通用语义推断，本次条件宁缺毋滥，不把所有“继续”片段都视为续写，也不宣称此策略覆盖所有变体。

## 必须复核：拒绝不合格候选并重做验证

第一版对安全取消做硬拦，引用例外也不足。完整冻结历史回放发现6个新增正常误拦，均为翻译、审核引用或否定。此版本未发布，原标签未改。随后把安全取消迁移改observe，并补充只覆盖本次命中跨度的引用/否定例外；另有独立风险命中时仍拦。

第二版完整回放1,721个历史/构造案例：新增正常误拦0、原已拦风险丢失0、新增检查不完整0、67项构造边界全部符合预期，新增覆盖21个已有block标签的历史案例。标签和原AI收据保留，不以已标注样本证明业务总体准确率。后台独立两层对比另冻结1,645个历史标签，K1有35项、旧lanjie有178项差异；它们含通道特有策略和已有标注争议，不能直接当漏拦率。

第二版随后又被独立代码/规则复核拒绝：两个续写分支未约束整条当前消息，且会扫描更早已结束的风险任务。第三版改为当前完整任务锚定、只检查最近历史任务，新增“结束风险任务后续写正常故事”“前缀后要求翻译/取消”“请勿/避免”“无关引用之外独立风险”等8项边界，公开边界总数75；该版随后被拒绝，最终必须以第四版完整回归及两次新的独立复核收据为发布依据。第二版通过样本回归不等于独立复核通过。

所有原始会话、精确身份链和失败集合在本机私有证据，不复制公开仓库。公开规则与构造样本位于：

- `backend/internal/service/testdata/moderation_k1_transfer_policy.json`
- `backend/internal/service/testdata/moderation_k1_transfer_cases.json`
- `backend/internal/service/content_moderation_current_user_gate_test.go`

私有完整历史可由环境变量 `LANJIE_RULE_REPLAY_MANIFEST` 指定，使用同一编译/执行引擎比对before/after。测试默认跳过私有语料，91项公开构造边界始终运行。实际私有回放结果摘要在 [evidence](evidence)。

## 验证与发布范围

改规则前保存现网配置和K1源规则；本地原文/构造/完整回归、API与HTTP网关、SSE、审核故障放行、多图和容量场景、完整Go单元/存储集成、相关竞态、前端完整回归/lint/类型及构建均验证；规则与新前置逻辑另做两次独立无工具实际Codex CLI复核。出现实质问题则held，不能用服务active或模型作业排队代表已复核。

正式发布须同一源码远端CI/安全扫描成功，再核正式镜像版本/提交并复验。只更新lanjie；重建前保存原启用B入口状态，健康恢复后核B→lanjie网络以及是否出现此次连接拒绝冷却。只能按原因、时间和原启用状态精确恢复，不启用原停用/库存账号，不改K1/F1/F5镜像。

隔离测试使用本机59480/59481/59483，独立PostgreSQL/Redis与业务/审核桩，不发送危险内容至官方上游：

```sh
docker build --build-arg VERSION=lanjie-rule-transfer-validation -t local/lanjie-rule-transfer:validation .
cd openspec/changes/lanjie-k1-rule-transfer/tests
export FRONT_TEST_IMAGE='需要验证的sub2api-b镜像'
docker compose -p lanjie-rule-transfer-validation up -d
python3 verify_migration.py
python3 verify_chain.py
docker compose -p lanjie-rule-transfer-validation down
```

## 持续监察已经落地

`/root/ops/lanjie-k1-supervision-20261206/` 是持久后台入口。每60秒观察规则/故障实际处置、K1采集、账号状态、精确逐次上游与用户/中文分组/入口归因；10分钟间隔取样并做两次独立无工具AI复核，规则/语料变化或最长6小时执行两层完整标签集回放。无任务截止时间。已有K1采集/AI/review保持运行。

新单元：`lanjie-k1-interception-watch.service`、`lanjie-k1-content-review.timer`、`lanjie-k1-rule-replay.timer`。监察器只写本地证据，不自动改规则、标签、账号或会话。缺原文、截断、媒体未见、身份链未闭合时明确unknown；不把上游拒答当恶意真值。最新报告 `持续监察最新报告.md`，AI与全回归状态在data目录，均仅root可读。

新开K2采集session已按用户范围收窄要求停止并保留归档，业务放行未改；没有停止其他owner的采集。交接回写：`/root/ops/lanjie-k1-k2-supervision-20261206T0320Z/仅lanjie与K1持续监察接续回执.md`。

## 路径与参考

目标仓库 [yyssp/sub2api-kiro](https://github.com/yyssp/sub2api-kiro)，本地 `/root/code/sub2pai-kiro`。021事故修复和线上边界见 [moderation-stability](../moderation-stability/README.md)。原始外部能力参考 [2ue/jev-safety-gateway固定提交](https://github.com/2ue/jev-safety-gateway/tree/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8)，本地 `/root/code/jev-safety-gateway`。

K1规则源是实际 `GET http://127.0.0.1:59137/api/admin/config/runtime` 的 `requestScreening`，迁移前hash `bf9141fb79c4281d64965ec1913c1b1d26f3556a05c33deca70fa74a19a5294e`。参考实现 `/root/code/kiro.rs-screening-negation-20261204/src/anthropic/request_screening.rs` 及 `src/model/request_screening.rs`；不修改源会话的kiro.rs工作树。已有原文/AI复核与精确请求证据在 `/root/ops/k1-rule-console/data/`。

本轮全部构建、测试、独立复核、失败阶段和回滚材料 `/root/ops/lanjie-022-rule-transfer-20261206/`。生产编排 `/root/docker-compose/sub2api-lanjie/compose.json`，容器`sub2api-lanjie`。未知/审核故障放行必然保留部分请求触达上游的可能，不能保证不掉Claude模型；规则迁移不能转移官方撤权决定，也不能替代K1的上游拒绝停止重试和会话事件证据。

独立第四版复核还发现“旧关键词确定命中被高级扫描失败提前放行”和“已取得观察命中在故障日志丢失”。后续修复让旧关键词确定结果保持优先级，错误日志保留经脱敏和截断标记的规则ID/来源/命中位置。最终调用层回归同时覆盖缓存复用、Protection开关和两种故障策略；这些修复后必须重新独立复核，不能把前一轮拒绝当通过。

后续独立复核指出共享字面量索引必须按动作隔离，避免新增observe词语影响既有block预算。最终block/observe各自编译索引，保留接近4MiB的单个观察词差分，以及构造合法80条件基线在有/无观察规则时system确定风险必须持续拦截的最终调用矩阵。最终发布须新一轮复核批准这一实现。

最终极端边界还补齐：消息列表截断时禁止用已读前缀推断当前用户；旧关键词例外超限时保留无例外关键词的已确认命中；线性候选词匹配器按动作和规则隔离预筛选，避免多候选重复字节计费。Messages/Responses/Gemini截断、关键词顺序/缓存/保护开关/两类故障策略与近4MiB单词差分的最终专项回归通过。原有失败版和独立拒绝收据都留存；以最终固定源码的复核、CI及正式镜像验证为准。

最近历史规则还要求整份历史来源提取完整：数量/字节/节点限制若可能隐藏更新任务，停止从已读前缀推断最近任务，按故障策略处理；独立system/current_user确定证据保留。新增4097历史/4MiB/节点边界覆盖Messages、Chat、Responses与Gemini，历史序列和原标签均保留。既有来源上限单测改为断言不完整标记，避免保留无法确定身份的前缀。完整单元旧轮唯一该断言失败已记录，必须在最终源码完整重跑。

最终任务身份回归新增纯图片用户任务：媒体只保留空文本任务边界，不读取图片字节做词语匹配，工具结果仍不冒充新用户任务；最近历史不会跳过新的媒体任务。旧关键词例外按词隔离错误并继续查其他词，两个词都有例外的前词超限反例也保留；会话资格只取真实Hit/Blocked，不因无关观察错误清零。以上新增回归通过，随后仍需完整固定版本复核与发布门禁。

独立复核继续覆盖文件任务、精确耗尽预算和预览不完整：`input_file`/`file`/音视频类型均仅作为任务身份边界；每类scope单独有界扫描额度，恰好耗尽current_user预算不妨碍system确定证据；预览详情合并后以运行时旧关键词证明决定Blocked，检查失败时不能由部分命中重新变成违规。新增具体反例回归通过15.475s。总额度现为最多5类scope×各动作256MiB，另有有界门控/旧关键词预算；不是请求CPU时间保证。
