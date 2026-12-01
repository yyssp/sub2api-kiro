# sk ↔ k1 整形对齐：历史回放循环目标

2026-12-01 从 Codex 会话 `01a210ae` 接管（该会话 goal 已暂停，不再自动续跑）。

## 目标

只用历史数据在本地回放，找出 sk 与 k1（`../2ue_kiro.rs` claude-main 部署）对同一策略整形结果不一致的全部根因并修复。最终效果：同一路由、同一批原始 usage 下，sk 的费用差额和缓存创建量与 k1 大致一致；sk 可以比 k1 多，但每处多出的部分都要有源语义依据。

## 对齐基准（12-01 用户指定）

以 `../2ue_kiro.rs` 为唯一实现依据：HEAD 是 main 5b5bfaf4，与 k1 镜像 0.0.271 一致；工作区里未提交的改动只在 admin/UI，整形代码未改动。sk 凡是与源码语义不同的地方一律按源码改，不再保留「sk 有意为之」的偏差。唯一例外是照搬会造成 panic、数据损坏或安全问题的情况，这类单独列出，交用户决定。

不考虑兼容（12-01 用户指定）：sk 是新系统，线上只有测试数据。不用照顾历史 usage 数据和旧行为，修复直接全局生效，不加开关。配置仍要调整：代码语义变了，迁移策略和线上其他策略都要按 k1 源码语义更新，每个字段的改动都要列出依据。更新后的配置先用于本地回放，等全部修完后连同部署一起申请授权再上线。单测里断言旧行为的，按源码语义改，并在注释写明源码依据。

Gemini 协议也纳入范围（12-01 用户指定）。kiro.rs 没有 Gemini 实现，所以只能语义适配：把 Anthropic 侧确定的规则，在保留 Gemini 自身协议特性的前提下套用过去。这些特性是：只有隐式缓存读、没有写入桶；`cachedContent` 原样保留；promptTokenCount 已包含缓存读。Gemini 策略（id 12–18）的配置也要同步调整。

## 硬约束

- 不调用任何真实上游：不向 sk、k1、sub2api-b 发业务请求，不跑 smoke，不导流。
- 不部署：sk 继续跑现有 d863 候选，9d9759781 镜像只构建不上线。
- k1 和 17 机器只允许只读：取历史 usage 和源运行时配置。不改 k1、sub2api-b 和 17 上其他服务。
- 代码改在 `sub2api-kiro-k1-parity` worktree（分支 `fix/k1-stream-shaping-parity`），通过后 cherry-pick 到 `2ue`。按全局规则只 commit 不 push。
- 中途不停下来问用户。需要真实上游或部署时，先把能修的全部修完，再一次性申请授权。

## 数据

- `/tmp/sk-k1-replay-round16-input.private.json`：k1 原始记录 1,483 条（8 条已迁移路由 1,303 条）＋ 20 条适配策略。
- `/tmp/sk-k1-round19-adapted.private.json`：第 19 轮适配后的策略配置。
- 回放入口：`backend/internal/service/cache_k1_usage_replay_test.go`（`TestK1RecordedUsageReplay`、`TestK1RecordedConversationReplay`，环境变量 `K1_USAGE_REPLAY_INPUT` / `K1_USAGE_REPLAY_OUTPUT`）。
- 源码对照：`../2ue_kiro.rs` 的 claude-main 分支。

## 接管时的基线（第 16 轮会话回放，392 条）

| 策略 | 路由 | 条数 | k1 差额 | sk 差额 | k1 创建 | sk 创建 |
|---|---|---|---|---|---|---|
| 44 | /dfcache/cc | 39 | -17% | +44% | 1.24M | 2.43M |
| 46 | /dfcache/mine-haa | 90 | +48% | +60% | 3.43M | 4.53M |
| 56 | /dfcache/tune-r1-wa5 (Plus) | 97 | +67% | +176% | 3.81M | 9.93M |
| 61 | /dfcache/waijie-local | 58 | +72% | +76% | 5.22M | 6.66M |
| 62 | /dfcache/waijiea | 63 | +119% | +112% | 3.15M | 3.22M |
| 63 | /dfcache/waijiea2 | 44 | +83% | +85% | 3.27M | 3.87M |

差额 = 整形后官方计价 / 原始官方计价 − 1。第 18、19 轮修复（滑动窗口、稳定片段）之后尚未用这套口径重跑。

## 完成标准

1. 用当前代码重跑全部回放，按路由输出上表。
2. 每条路由满足其一：
   - 费用差额与 k1 相差不超过 10 个百分点，且缓存创建量相差不超过 15%；
   - 超出部分已拆到具体记录，并归因到回放无法复现的条件（缺原始正文导致前缀命中资格不同、请求 max_tokens 上限等），有逐条证据。
3. 回放能复现的差异全部修完，每项修复都有源码依据和回归测试；相关单测、race、lint 通过。
4. 报告 `docs/reports/sk-k1-recorded-usage-replay-20261201.md` 写清剩余差异及其原因。

达成后停止循环，向用户申请部署 9d 之后的候选并做真实流量观察（≥300 条）。

## 进度

（每轮追加一行：轮次、改动、回放结果、下一步）

- **R20（12-01 上午）** 建立真实正文的双端对照回放。
  - 关键事实：k1 实际运行的是 kiro.rs `main` 分支 5b5bfaf4（镜像 0.0.271），不是 claude-main。核心投影函数 `project_usage_value`、Plus 整形、creation control、bounded 收口在两分支间逐行一致，只有模块改名，之前基于 claude-main 的源码结论仍然成立。
  - 数据：k1 在 11-29 16:31–17:21 UTC 开过 `llm-capture`，留下 4,336 条完整客户端请求体（`/root/docker-compose/kiro-1/logs/llm-capture`）。按 id 关联 usage_records，得到 2,841 条（覆盖 cc、mine-haa、mineb、tune-r1-wa5、waijie-local、waijiea、waijiea2），其中 89 条是外部池并且应用了整形。已只读拉到本地 `/tmp/sk-loop/k1cap-bodies.private.jsonl`（600 权限）。两个 runtime 快照（921、924）的 cachePolicy 和 reportedUsage 完全相同。
  - 工具：k1 侧在一次性 worktree `2ue_kiro.rs-k1-replay`（detached 5b5bfaf4）里加了可注入时钟和 `k1_capture_replay` 测试，按记录时间线依次 prepare/commit，本地前缀缓存命中的请求也 commit 进同一状态。sk 侧新增 `cache_k1_capture_replay_test.go`，做同样的事。
  - k1 自检：k1 源码回放得到 +108.9%，k1 实际记录是 +97.1%，同方向同量级。逐条只有约一半落在 5% 以内，原因是 k1 的 `fastrand` 种子不可复现。这个噪声是回放精度的下限，验收按路由聚合比较。
  - 同输入对比（89 条外部池记录，单位：相对原始官方价的差额）：k1 源码 +108.9%；sk 用自身估算 +49.8%；sk 用 k1 记录的请求估算 +65.2%。缓存创建量 k1 10.09M，sk 6.87M / 7.94M。
  - 结论：差距拆成两块。(a) 请求输入估算不同，约 15 个点；(b) 整形逻辑差异，约 44 个点，主要在 waijie-local、waijiea、waijiea2 三条 current_high_cache 路由的读写量。
  - 下一步：逐条对比这三条路由，找 sk 读写偏少的阶段；然后核对 sk 与 k1 的 token 估算口径。
- **R21（12-01）** 分阶段埋点后定位到第一个根因，并完成修复实验（尚未提交）。
  - 根因 1：token_scale 放大的对象不同。k1 `CacheSimulation::to_target_ratio_usage` 按「放大后总输入 × 覆盖率」计算读写目标：部分命中时，读取保留未放大的匹配量，放大的差额全部记为写入；之后才进入 creation control。sk 只放大上报总量，读写仍是真实前缀量，放大部分最后落进 uncached input，又被 input sample_max 挪进 read。结果是 sk 的写入系统性偏少（10.2M 对 6.9M）。
  - 修复实验：`cache_runtime.go` 对 prefix/bounded 两种 kind，在 creation control 之前按 reported/runtime 比例放大读写桶（`amplifyCachedBuckets`），提交给 tracker 的写入集合仍用未放大值。重放结果（sk 自身估算）：差额从 +49.8% 升到 +94.6%，k1 源码回放 +110.1%，k1 记录 +97.1%；写入量 9.35M，k1 10.21M。
  - 遗留差异：(a) 前缀命中长度。k1 `lookup_every_block=true`，每个块都是查找点并写入状态；sk 只在断点处存取。例如 WMdSag：k1 全命中读 332k，sk 判为冷请求；hQuiPi/Amuqcc：k1 全命中，sk 只部分命中。(b) 请求估算：sk 估算中位数只有上游真实输入的 0.257，k1 是 0.454。(c) 输出：k1 有 17 条上报输出超过请求 max_tokens（例如 raw 8192 → 25069），sk 按请求上限截断。原本打算把它当作约束保留；12-01 用户要求完全按源码对齐，已改为纳入修复，交给 C 处理。
  - 并行分工（3 个分支 agent，各自独立 worktree）：A 前缀查找点对齐；B token 估算口径；C 修复 1 的回归和其他路由影响。
- **R22（12-01 14:10）** B 的估算口径已确认。
  - kiro.rs `src/token.rs` 的 `count_all_tokens_local` 用 Python 移植后（`/tmp/sk-loop/agentB/k1count.py`），对 153 条带 k1 估算值的记录逐条完全一致。规则：逐段计字符权重（非西文字符每个计 4，其余计 1），总和除以 4 后按区间乘 1.5、1.3、1.25、1.2 或 1.0；再按块累加（text、tool_use、tool_result、image 按尺寸 85–1600、thinking、system、tools 的 name、description 和 schema）。这和 sk 的 BPE 计数是两套完全不同的口径。
  - B 第一次运行被安全过滤中断，已用另一个模型重启，接着在 Go 里实现、接入缓存计划，并做黄金对照。新增 D 负责 Gemini 适配。
- **R23（12-01）** D（Gemini）完成，代码在 worktree `sub2api-kiro-agentD`，diff 在 `/tmp/sk-loop/agentD/agentD.diff`，相关测试全部通过。
  - 前缀查找点和 creation 记账是协议无关的共享代码，A 改完后 Gemini 自动生效。输入估算：kiro.rs 没有 Gemini 实现，没有基准，维持现状。输出截断：Gemini 路径本来就没有按 max_tokens 截断。
  - 采纳：放大且部分命中时，read 保持真实命中乘 ratio，放大的差额进 input。k1 在这种情况下把差额记为写入，Gemini 没有写入桶，这是最贴近的对应。
  - 暂不采纳：「先按 reported_input_min/max 夹取，再放大」的顺序调整。它对齐的是 sk 当前 Anthropic 路径的顺序，而 k1 的 `CacheAmplification::apply` 不经过这一步夹取，C 正在把 Anthropic 侧改成和源码一致。等 C 定下来，两个协议一起统一。
- **R24（12-01 14:55）** 中途检查。
  - B：Go 版 `K1CountAllTokens`（`anthropictokenizer/k1estimator.go`）对 153 条记录逐条一致，19 个单测通过。缓存计划的三个调用点（gateway_forward 两处、kiro_runtime 两处）已改用它，计量估算仍保持原口径。还差回放、测试和调用方清单，已发消息让它接着做完。
  - A：已实现逐块查找点（`lookupPoints`、`usesPerBlockLookupPoints`，只作用于 prefix/bounded），min_cacheable 判断和条目口径都对应到 prompt_cache.rs 的具体行号，同步改了 2 个单测文件。还在验证中。
  - C：13:33 之后 worktree 没有新进展，已发状态询问和优先级。
- **R25（12-01 15:22）** 中途回放结果（89 条外部池记录，基准为 k1 源码回放 +110.1%，写入 10.21M、读取 14.60M、输出 369k）。
  - B（k1 估算）：+133.0%，写入 11.98M，读取 10.91M。估算口径对齐后，结果与直接使用 k1 记录估算值时（+132.7%）基本一致，说明估算已完全对齐。
  - A（逐块查找点，k1 估算）：+131.7%，读取从 10.94M 升到 12.15M。
  - 现象：估算对齐后，sk 反而比 k1 多 20 个点，写入多 1.7M，读取仍少 2.4M。C 在 progress.md 里给了原因：k1 `to_target_ratio_usage` 的 input 等于原始全量，total 等于 raw + read + creation（cache.rs:2150-2160），之后才由 reported policy 的 input sample_max 把差额挪进 read；sk 把 total 夹到放大后的基数，input 取剩余部分。两边上报总量的口径不同，C 正在对齐。
  - C 的回归结论：零间隔 20 轮时，k1 的非 stable 窗口分支同样会按剩余额度几何衰减（prompt_cache_creation_control.rs:413-420），sk 的行为与源码一致，所以改测试断言，不改代码。
  - 输出 k1 369k、sk 296k，这一项归 C 的第 3 项（外部池不截断）。
- **R26（12-01）** A 完成第一阶段，worktree `sub2api-kiro-agentA`，未提交。
  - 逐块查找点，只作用于 prefix/bounded：逐个 block 都可命中，条目值等于 target × cumulative / flat_total，min_cacheable 按原始累计值判断。
  - 根因①：`update()` 在逐点缩放时又乘了一次 CoverageRatio，导致完全重复的请求仍残留写入。新增 `TestPrefixCoverageRatioAppliesOnceAcrossWriteAndRead`，确认修复前失败、修复后通过。
  - 根因②：target 低于 min_tokens 时没有整体归零（k1 target_cache_tokens，prompt_cache.rs:1757-1766）。
  - 已检查 11 条迁移 prefix 策略，没有一条会因为新的归零逻辑退化，配置不需要改。
  - 遗留：命中率抖动（effective_cache_read_ratio，±0.03，按指纹确定）A 还没做，已让它按源码补上。
- **R27（12-01）** B 完成，worktree `sub2api-kiro-agentB`，未提交。
  - 153 条记录的 request_input 与 k1 估算逐条完全一致。缓存计划已接入 k1 估算的路径：gateway_forward 两处、kiro_runtime 主路径两处、Web Search 仿真两处（gateway_websearch_emulation.go、kiro_websearch.go）。计量口径不变。还剩流式兜底重建一处，已让 B 补上。
  - 不改的调用方：OpenAI 兼容和国产直通路径（不是 Kiro，k1 没有对应实现）、零 usage 修复、账号连通测试。
  - 配置：迁移字段本来就是按 k1 口径定的，保持原值。按新口径，210 条记录里有 2 条跨过了 scale_min 20000 的门槛。
  - 流式兜底重建的两处（kiro_runtime.go 约 477/511 行）也已改用 k1 估算，计量变量没动。相关测试只剩那个已知失败（由 C 负责），B 全部完成。

- **R28（12-01，Codex 直接接续 Claude 会话）** 已恢复 A/B/C/D 未提交修改并整合候选；保持历史数据本地回放、不部署、不调用真实上游、只提交不推送。
  - B 输入估算复核完成：修复 JSON 整数/浮点身份、serde_json 数字与 Unicode 格式、null/source 分支及严格 Base64；153/153 历史估算、500/500 固定种子数字序列化对照通过。计量估算不变。
  - A 深查发现远端状态仅返回存活/TTL、丢失已存 tokens；正在补全 token/TTL 原子读取、命中续期，以及 prefix/bounded 的完整每块查找和目标门槛。进一步发现高缓存 wrapper/prelude 的计数与源码不同，正在按源码建立独立高缓存 flatten。
  - C 放大计算/上报总输入/输出截断候选已整合，等待综合测试；4950 条源码黄金作为门槛。Gemini 部分命中放大差额计入非缓存输入，保留显式 cachedContent。
  - 已找到 2026-11-30 的 55 策略历史快照，7 条 Gemini 有自定义放大参数，旧报告按默认参数判断不受影响不成立；最终按实际配置复核。
  - k1 固定源码独立重复回放两次通过，保留随机采样波动证据；不把缺正文的重构会话回放当成精确历史命中复现。
  - 当前仍在执行，尚未达到部署授权门槛；后续为整合全部修复、全量回放/逐条归因、相关单测/race/lint、更新最终报告。

- **R29（12-01，离线完成）** 输入估算、逐块profile/hash、scope、远端tokens、放大总量、响应时creation preview/原子commit、controller scope/idle expiry、Gemini适配全部落地。代码fix `3a1f2f5d4`，2ue `6e041c53a`；只提交未push。
  - 完整正文210外部记录/89投影；原usage1303及重构392均完成。cc/Plus/waijiea2在原源容差，waijie-local/waijiea超差由7条跨组相同prefix证据与同隔离源回放归因；同隔离差+3.28/−0.62个百分点、创建+1.06/−1.44%。缺正文392逐条单独标诊断，不冒充精确复现。
  - 66包全量单测通过，service286.886s；routes16.469s；race7.258s；build/vet/lint0issues；前端模板/i18n27及并行控制字段31/typecheck通过。
  - 本地可完成事项已完成，停止离线循环；下一步仅申请sk部署与新增字段配置，再做≥300真实流量观察。尚未部署、未调用真实上游、未改系统/k1/b/17配置。

- **R30（12-01，用户要求继续扩样）** 用户明确要求更多样本，并获取k1当前全部在跑路由数据回放。离线验收重新打开，暂不进入部署授权。
  - 只读发现k1数据库>256万usage；5段完整capture，其中12-01新增3段。全路由client_request去重9834条，已关联usage9833条，正在压缩拉取正文，不创建远端临时表/文件、不改变capture配置。
  - 当前runtime930，服务capture版本0.0.272；本地固定source5b5bfaf4整形核心与当前检出一致。最近6小时活跃成功路由14条，目前均local而非external，不能混用external补偿口径。
  - 分工：主代理只读取数与Go完整回放；A原生local源码harness；B全活跃路由local/external适配配置。前次89投影作为旧窗口基线，新历史distinct ID单独统计，不以重复回放凑样本。

- **R31（12-01，扩样工具与原生local接线进行中）** 全capture清点9834 distinct ID，usage9833；当前14条成功活跃endpoint均建立local/external独立配置，错误only三路径独立统计。只读取数采用内容寻址去重、0600本地私有文件；未修改远端文件/表/配置。
  - 原生Rust local入口直接调用prepare/build/canonical/record，固定fastrand4080作可重复反事实；旧2841覆盖2553local与288external（其中78无raw不算成功计量），0解析/桶/TTL问题。当前配置重算属于同输入反事实，不冒充历史版本/随机状态重现。
  - 发现并修复默认strict=false仍须官方模型最低长度的资格缺项；strict使用源flatten的实际断点前缀，顶层cache_control按非null原始探测。6组专项通过，旧1524个native no_cache请求六桶逐值一致。长尾不能替代短断点，手填大计量不能替代真实正文长度。
  - local响应基数另开修复：native simulation用max(context/request)，raw sampler仍response raw；external二者固定request。旧local除一条外response均高于request，不能沿用external路径回放。保留真实profile/断点，待响应重算候选并按source决定是否提交。
  - 取数受SSH吞吐影响，两个新增大capture已拆分并行读取；不完整文件明确partial，最终按distinct IDs合并并校验gzip尾，未完成前不宣称全部路由回放通过。

- **R32（12-02，全路由扩样与原生local修复）** 已只读取得完整24小时379871条usage（247010成功），14成功路由全部覆盖。全部capture去重9834已通过分片续传到齐，正在校验合并；公平262条全路由正文原生回放通过。
  - native local响应模拟基数与raw sampler分离；prefix/bounded、Plus/stable保存原tracker候选响应重算，频控preview只读、final提交；stream禁止提前填模拟usage及生成器抢先提交。173组Rust split黄金与专项通过，未部署。
  - 新发现：工具缺省schema需按typed空map计数（14条+1差）；本地assistant历史也是可复用前缀证据；hitShaping的read multiplier/creation ratio按响应raw总输入。根因逐条确认并修复，当前重跑。
  - 双配置harness重用解码slice造成bool指针污染，先前同时加载local/external的Go聚合全部撤销为诊断，已改独立解码；注册表Put/Get对策略所有引用字段深复制，新增变异隔离回归。
  - stable/Plus仍发现选块profile使用通用正文计数/hash而非源wrapper canonical，stable有效覆盖约0.65对源≈1，导致放大总量偏少；正按源原生split profile修复，不能用强设ratio或调倍率掩盖。


- **R32最终（12-02，离线完成）** 取回全部9834独立请求（相对旧2841新增6993），成功完整正文8946、14活跃成功路由全覆盖，另核24小时379871usage。2条源正文null、14条fable缺价单列，无补造。
  - Go和Rust原源/路由隔离/路由及链路隔离均完成8946，ID一致、负桶/最终TTL错误0。8825可比请求估算逐值相同，4671no_cache六桶相同，local输出零状态改变0。最终表与局限见[扩样报告](../../../reports/sk-k1-active-routes-replay-20261201.md)。
  - native响应基数、独立split canonical/profile、source提交资格、命中整形、stable-window及signed预算归还、全序LRU、配置深复制已修复；最终复核再补split续期、stable两门槛、远端已提交写集，local/external实际状态TTL均适配300秒、计费显示独立。
  - 完整66包unit通过；最后状态修复后service全套再次通过、race13.374s、时钟专项2.881s、build/vet/lint0issues。10分钟service和15分钟lint因资源竞争超时，保留失败日志并提高上限重跑通过。
  - 原源共享路由及同路径local/external前史已用前序hash和三组完整对照量化；同scope local费用差−0.86至+2.59pp、external−1.42至+3.69pp。小样本不宣称稳定统计效果相同，筛查线不充当约定容差。
  - 只本地commit/cherry-pick、不push、不部署、不调用真实业务上游、不改k1/b/17或系统。下一阶段真实流量观察不属于此次离线取数任务。
