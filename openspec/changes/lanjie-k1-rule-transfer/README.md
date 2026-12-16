# lanjie：K1规则观察迁移与检查完整性修复

本变更把3条K1信号迁为lanjie观察规则，并修复来源身份、检查失败和确定证据的处理。**当前为待发布候选；生产仍021，022未通过全部门禁前不发布。** 最终源码、候选hash、测试、独立复核及正式镜像身份分别绑定，不能以历史版本的通过结果替代。

## 最终规则与处置合同

现有49条规则及例外保持原样，追加3条observe：`k1-active-user-safety-cancellation`、`k1-active-graphic-writing-current`、`k1-active-graphic-writing-continuation`。总计52条，其中16条block、36条observe；原192项宽词保持观察。候选规范JSON hash为`f34115bc920a81df2b221598551b7928f8986331e72e1b086c3ed9258f0e62f7`。

新增词语共现本身不产生硬拦截、处罚、风险hash或会话封锁。明确的旧block/旧关键词证据继续独立生效；另一条规则、来源、OR分支或解码片段检查失败不能吞掉它。正向扫描超限仍保留已确认命中；例外或NOT未完成不能证明违规。每个正向条件在完整例外/NOT之后有独立有限额度，ANY与ALL均避免前项超限饿死后项。预览、会话资格和运行时保留相同的确定判定与真实命中位置，故障日志保留脱敏观察证据。

生产保留`failure_policy=allow`和不确定放行，语义范围`current_user`、最低分0.90、并发4、排队100ms、RPM0、总审核期限5000ms、审核API超时2000ms且重试0、缓存60秒/2048项。分组1..52显式参与、53继续豁免。发布只修改lanjie镜像及这3条观察规则，不重置现有保护、阈值、路由或账号启停。

## 当前任务、历史与不透明上下文

`require_current_user`是整条真实当前用户任务的前置条件，不借用system、历史、助手或工具结果。`latest_user_history_only`只在所需历史来源完整时选最近用户任务；纯图片、文件任务仍是身份边界，工具续轮不冒充新用户任务。

Responses/CodexMemory的`item_reference`、`previous_response_id`、conversation、模板引用，以及Gemini缓存等不可见内容，按所选来源标记检查未完成。已知reasoning和原生搜索、文件、代码、电脑、shell、补丁工具调用保留助手/工具身份，不假装成任意消息引用；工具名字和实际结果进入相应来源，arguments不当用户任务或附件。未知项目类型和真实压缩上下文保留未知。

尾部引用使最新任务身份未知时，仍保留更早可确定的用户历史。单条显式用户文字无法区分current/history，但规则同时覆盖两者且不依赖当前门控/最近历史时，可保留确定证据，来源记为`user_task_unknown`；单来源、当前门控和latest-only仍不能据此猜测身份。System One始终完整提取questions、state和协议扩展，不因扩展字段叫input/messages改走会话路径。

## 媒体与大小兼容

媒体能力检查与文本使用同一权威选区：current_user只看当前任务，user_context加入system和历史，with_tools再加入工具结果。选区外的历史/工具附件不打断当前任务审核。纯图片会话不因空文本回退混入旧历史或工具名；图片接口保留既有URL字符串、无type图片对象、source/MIME/base64别名和空可选images参数。TypeSafe无法审核图片时明确记录未完成，按配置故障策略处理，不能当完整审核成功。

| 边界 | 含义 |
|---|---|
| 业务多模态默认256MiB | 本变更没有把业务请求改成4MiB上限；其他纯文本端点的既有32MiB边界也不变 |
| 抽取文本4MiB | 本地规则的单来源文本额度；不把图片/文件二进制计为文本 |
| 管理预览JSON32MiB、纯文本4MiB | 允许带图片的请求预览；处理器内存额度64MiB |
| 语义原始JSON16MiB | 超出能力边界明确未完成，生产failure allow；不声称完整视觉审核 |
| 图片数量16 | 按选区收集并去重；17张不同图片明确超限 |

音频、视频、文件等未支持媒体明确未完成。Gemini媒体字段及MIME大小写/下划线别名统一识别；真实工具结果附件仍检查，工具参数中的type=file/audio/document不当附件。合成8MiB/20MiB图片测试验证本地大小、提取和转发，不证明官方支持任意图像格式或尺寸。

## 有限扫描预算

本地规则、关键词例外、匹配条件总数和配置 JSON 大小不再设总量上限，每条规则内的正向条件、排除条件、局部例外和当前用户前置条件也移除 16 条上限。单条规则和正则复杂度仍需通过校验。来源提取每选区最多4MiB文本/4096来源，结构深度32/节点32768。扫描额度按独立规则、来源、句段和正向条件分支隔离，来源预筛额度为`min(256MiB,max(16MiB,64×文本字节))`，每个语句/消息单位的完整条件检查保留原生产256MiB有限额度，避免较短引用的重叠检查因降低额度吞掉同消息其他确定证据。当前门控及旧关键词例外各有独立256MiB额度。解码保留原文及已成功片段；本地规则的正向证据按原文和每个解码片段分别评估，不把追加解码文本接到原文末尾破坏exact/锚定匹配，也不跨片段拼出ALL证据。消息级例外/NOT另保留同一原始来源的合并解码语境，按正向证据精确位置核对例外覆盖，保留NOT字符窗口，不能跨来源豁免；每次请求、每个原始来源和规则缓存一次完整语境扫描。例外所依赖的解码未完成时保持unknown，走配置的故障策略，不计违规；无例外的独立规则和普通关键词确定证明仍保留。完整非重叠正则命中先保留，再作有限重叠枚举，后者超限不能丢掉后续已找到的证明。坏片段、过大片段或剩余容量不足不吞掉后续可处理片段；保持2MiB解码视图、256KiB单段、24段、3轮上限。

正则重叠枚举先保留全部普通FindAll种子和枚举错误，再使用同一剪枝表达式的非锚定查找跳过不可能的起点；每次实际消耗一个原文前置rune，为内部词边界、行首和末尾断言保留原始语境。候选未落入当前种子内部时缓存到后续种子复用，查找起点单调；末尾无候选时结束全部枚举，不能清除已有种子超限错误。每次新查找前按原位置保留同样的重叠宽度工作额度，预算不足保持unknown，不执行后再借负结果绕过预算。跳过间隙另在同一spans调用共享最多该文本字节数的线性额度，以high-water去重，跨种子候选不重复查找/计费。原256MiB重叠额度、4MiB文本、8192指令和4096新命中界限不变；这仍是有限工作模型，并非对RE2内部指令CPU的毫秒承诺。保留原正则分支优先级及贪婪性，不把所有正则改为Longest。

这些是有限字节工作额度，不是通用CPU实时期限。实际49/52规则的近4MiB HTTP容量另设门禁。较早64KiB最低额度在与真实021引擎的冻结原文比较中引入13项检查错误及7项原拦截丢失，已作为拒绝候选保留；调整后这13项专项恢复检查及原拦截，仍必须通过完整跨版本对照和容量验证。

局部例外枚举因后置重叠超限时记录“尚未完成的最早原始起点”。完整已找到的例外仍可确证豁免；未找到豁免的正证据只有在其起点严格早于所有未完成例外起点时，才拥有完整的不覆盖证明。相等或更晚仍unknown，不把例外检查错误直接忽略；权威合并解码语境未完成和NOT窗口未完成仍按原合同保守处理。不同正证据分别评估，后面的无关超限不能吞掉前面已检查完整的证据。此优化不提高4096命中上限或工作额度，不修改历史业务标签。独立seed计数超限和首次未完成重叠起点取更早边界，不能用后来的边界覆盖较早缺口。

原文关键词带例外且解码不完整时，旧版直接使用原文命中可能遗漏未来例外语境。候选额外核对“未知解码内容能否改变该原文证明”：完整必要前缀KMP（包括EOF可继续的前缀）和正向NFA作为可选证明，逆向NFA保留独立256MiB额度；可选处理每个关键词共享32MiB工作额度，跨该词的span及例外不重置。这是新增的有限辅助工作，并非HTTP body限制，也不承诺任意8192状态正则在4MiB输入上的CPU耗时或与021确定性完全等价。实际已找到的短前缀误匹配、固定位置失配、词边界和长重复反例必须回归；两方向均未完成、确实依赖未知后缀或辅助容量耗尽的案例保留unknown，按配置failure_policy处理，不能写成不存在例外、内容违规、Flagged或会话处罚。生产failure_policy=allow保持。普通例外枚举也保留已完成覆盖及最早未完成起点；未知起点严格在原文证明之后时，才可继续核对未来解码语境是否独立。两项证明都成立才保留违规命中；相关未扫描例外、完全未扫描的条件或未来解码可能改变覆盖时，仍不能确证违规。详情预览可保留“命中详情未完整列出”，处置及实际位置由运行时确定证据补齐。

解码未完整时，旧关键词的确定正证据也须位于原文或一个成功解码片段内部。被跳过的中间片段不能使两侧成功片段、合成的检查标签或不同解码轮次拼出新的确定关键词；逐一扫描已完成来源，并按原关键词配置顺序选择实际存在的证明，不能让前面的人工拼接命中遮掉后面的真实命中。带例外时仍在原合并语境核对覆盖及未来解码独立性；无例外和无关例外的快速路径同样保留来源边界。完整解码继续兼容原合并视图；部分解码跨片段匹配保持unknown，不提高解码额度。

该保守边界不改变业务内容真值：历史内容标签、规则命中是否完成、原021的动作、当前动作及检查覆盖分别保存。完整固定语料与真实021对照继续作为发布门禁；额外算法容量负例不得删除或冒称旧版完全等价。用户要求不确定时优先放行，不以提高工作额度或把未知改判违规维持拦截数。

## 发布必须满足的独立门禁

- 固定最终源码完整Go单元、真实PostgreSQL/Redis集成、相关竞态、lint；前端3694项回归/类型/lint及构建。缺后端环境导致的skip须单列。
- 1750条冻结原文/公开边界回放，以及1655条逐一验证body hash的真实021冻结预览对照。旧标签不是人口准确率或恶意真值；不得修改标签来通过回归。
- 两份新鲜、独立、无工具的实际CLI代码复核均approve且issues为空；confidence只作审查证据，不是准确率。
- 同一提交远端CI和Security成功，再打版本tag。正式镜像核版本/revision/digest后，重复隔离HTTP/链路、媒体、引用和容量验证；仅本机自建镜像通过不允许直接上生产。
- 部署前重新保存现网快照，若策略漂移则停止覆写并重新核对。仅更新lanjie，读回保护与豁免，验证B→lanjie及良性JSON/SSE真实业务，再观察实际流量。

重启可令原启用B入口产生连接拒绝冷却。只恢复此次原因、时间及原active/schedulable状态均匹配的传输冷却，不启用原停用/库存账号，不清其他配额/限流。失败时按当前快照回滚并保持failure allow/豁免。K1本地/外部按池筛查由独立kiro.rs的0.0.308变更实现；K1随后已独立升级0.0.309的指纹兼容修复，截图权限拒答另有分析。它们各有证据，不属于本lanjie镜像的功能。独立回执见[evidence/kiro-pool-and-fingerprint-independent-status.md](evidence/kiro-pool-and-fingerprint-independent-status.md)。用户另行明确授权的三条K2外部池同步到K1及优先级调整有独立私有快照，不属于本镜像发布。

## 从公开仓库复现隔离验证

使用独立项目、PostgreSQL/Redis、审核/业务桩，绝不向官方推理接口发送危险回归样本。端口59480/59481/59483由该隔离项目使用。

```sh
docker build --build-arg VERSION=lanjie-rule-transfer-validation -t local/lanjie-rule-transfer:validation .
cd openspec/changes/lanjie-k1-rule-transfer/tests
export FRONT_TEST_IMAGE='需要验证的sub2api-b镜像'
python3 prepare_fixtures.py
docker compose -p lanjie-rule-transfer-validation up -d
python3 verify_migration.py
python3 verify_chain.py
python3 verify_large_media.py
python3 verify_resource_http.py
python3 verify_media_reference_http.py
python3 verify_media_scope_http.py
python3 verify_server_context_http.py
python3 verify_image_current_http.py
python3 verify_decoded_legacy_http.py
python3 verify_decoded_context_http.py
python3 verify_decoded_not_http.py
python3 verify_decoded_unused_not_http.py
python3 verify_proof_budget_http.py
python3 verify_seed_count_http.py
docker compose -p lanjie-rule-transfer-validation down
```

`prepare_fixtures.py`只复制公开52规则和91构造样本，不读取生产配置或私有原文。私有完整回放由`LANJIE_RULE_REPLAY_MANIFEST`显式提供，默认跳过私有语料；公开边界始终运行。`expected_observed=false`表示不要求观察命中，不能解释为已证明没有观察。

## 持续监察、证据和参考路径

持续范围仅lanjie/K1。每60秒检查规则/故障处置/账号和新同步池状态、采集、精确请求及逐次账号归因；10分钟AI双复核，规则/语料变化或最长6小时做完整回放。缺原文、截断、媒体未覆盖或身份未闭合时保留unknown；不因上游拒绝认定恶意，不整用户封禁，不自动启停账号。原采集/原AI及监察保持运行，独立监察只写本地证据。

| 项目 | 仓库或路径 |
|---|---|
| 目标仓库/分支 | [yyssp/sub2api-kiro](https://github.com/yyssp/sub2api-kiro)，`2ue`；本地`/root/code/sub2pai-kiro` |
| 公开规则/样本 | `backend/internal/service/testdata/moderation_k1_transfer_policy.json`、`moderation_k1_transfer_cases.json` |
| 公开专项 | `content_moderation_current_user_gate_test.go`、`content_moderation_incomplete_test.go`、`content_moderation_media_reference_test.go` |
| 逐轮拒绝历史 | [implementation-validation-history](evidence/implementation-validation-history.md)，原始收据/失败日志在私有ops |
| 全部构建/回放/独立复核/回滚 | `/root/ops/lanjie-022-rule-transfer-20261206/` |
| 生产编排 | `/root/docker-compose/sub2api-lanjie/compose.json`，容器`sub2api-lanjie` |
| 持续监察 | `/root/ops/lanjie-k1-supervision-20261206/`；`持续监察最新报告.md`及data内原始收据 |
| 原文/原AI | `/root/ops/k1-rule-console/data/`；只按精确request/attempt ID归因 |
| K1规则源 | `http://127.0.0.1:59137/api/admin/config/runtime`的requestScreening，原47规则hash `bf9141fb79c4281d64965ec1913c1b1d26f3556a05c33deca70fa74a19a5294e` |
| kiro源码参考 | `/root/code/kiro.rs-screening-negation-20261204/src/anthropic/request_screening.rs`及`src/model/request_screening.rs`；源会话工作树不并发修改 |
| 外部能力参考 | [2ue/jev-safety-gateway固定提交](https://github.com/2ue/jev-safety-gateway/tree/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8)，本地`/root/code/jev-safety-gateway` |
| 021事故与稳定性修复 | [moderation-stability](../moderation-stability/README.md) |

服务单元：`lanjie-k1-interception-watch.service`、`lanjie-k1-content-review.timer`、`lanjie-k1-rule-replay.timer`。B侧未发现启用直连K1入口，不证明所有客户端或内部路径都必经lanjie。故障/未知放行会保留部分请求触达上游的可能，不能保证Claude模型不被官方撤权。

2026-12-06候选复核补充：图片端点的非空标量URL/data URL必须先从惰性JSON的Raw还原字符串，再判断与收集图片，不能把未填充的Str当空图片。System One是分类协议，不把`questions.*.instructions`、`state`、`criteria`或扩展中的文字新增成会话式“当前用户执行指令”来源：instructions本身也可以包含多行分类样本。保留原生产的本地指令规则作用范围；完整System One信封仍送语义审核，显式旧关键词黑名单仍检查全部数据，审核服务确证风险仍按配置拒绝。新增49/52规则、保护开关、失败策略、缓存、分类样本与真实聊天执行指令，以及实际审核HTTP桩交叉回归。恢复原256MiB检查工作额度后，部分完整正命中/例外未完成的人工超限夹具增为32768字符，确保仍验证实际超限。该额度不是业务请求体限制；现有多模态请求体上限不变。发布仍以最终提交的完整门禁与复核为准。
