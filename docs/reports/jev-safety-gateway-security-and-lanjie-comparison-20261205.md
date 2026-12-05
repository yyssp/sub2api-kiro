# JEV Safety Gateway 安全审查与 lanjie / K1 能力对比

日期：2026-12-05。性质：源码审查、同会话现网只读配置核验与改进建议。

本文面向链路 `sub2api-b → lanjie → K1 → 官方上游`，回答 JEV Safety Gateway 是否存在后门、能否私有化、是否适合解决账号掉 Claude 模型，以及哪些实现值得吸收到现有系统。本文只记录分析，不实施代码修改、审核引擎切换、路由调整或生产部署。

## 1. 结论与采用建议

**继续以现有 lanjie＋K1 为主体，更符合保护号池的需求。JEV Safety Gateway 有可参考的局部实现，但不足以替代现有系统，也没有证据证明接入后能防止上游移除账号的 Claude 权限。**

1. 在本次检查的源码、内嵌前端和部署脚本中，未发现明确的硬编码超级口令、隐藏远程命令执行、后台自动下载执行、许可证到期停机或隐藏遥测外传逻辑。这是有限范围内的审查结论，不是对所有依赖、发布二进制和服务商后台的无后门保证。
2. 代理和后台可以自部署；默认审核调用 `https://api.typesafe.ai/v1/systemone`。待审文本会发送到外部服务，仓库不包含 JEV 模型权重和本地推理服务，因此不构成审核全程私有化。
3. 项目有多条明确的漏检或默认放行路径，包括删除客户端可控的 reminder 内容后送审、主要检查最新消息、截取文字前缀、超大请求体默认放行、提取失败放行和审核失败默认放行。多数由注释和测试公开承认，应按安全边界缺口处理，不能仅凭这些取舍认定作者恶意。
4. lanjie 的业务身份关联、分组和模型范围、分类审核、规则、密钥管理，以及 K1 的请求筛查和会话保护更完整。lanjie 已有 TypeSafe/JEV 接口，无需新增代理才能评估 JEV。
5. 优先借鉴：审核故障策略可配置、文本 Base64 检查、短期审核结果复用、可配置的业务语义策略。需要调整实现，不能原样搬入。
6. 软件能力与审核模型效果分别评估：本次能比较实现和配置，不能判断 JEV 与 `omni-moderation-latest` 在真实请求上的准确率高低。

## 2. 审查对象、版本和本地位置

| 对象 | 参考仓库 / 入口 | 固定版本或提交 | 本机路径与用途 |
|---|---|---|---|
| 实际审查的 JEV 网关 | [2ue/jev-safety-gateway](https://github.com/2ue/jev-safety-gateway) | [`91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8`](https://github.com/2ue/jev-safety-gateway/tree/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8)，前端版本 `1.0.1` | `/root/code/jev-safety-gateway` |
| JEV 文档与安装脚本引用的发布仓库 | [dark-hxx/jev-safety-gateway](https://github.com/dark-hxx/jev-safety-gateway) | 本次未下载该仓库的 Release / GHCR 镜像并核对源码一致性 | 来源是 JEV 的 README、安装脚本和发布配置；不能与上面的实际审查对象混为同一个已验证产物 |
| lanjie 对应 fork，本报告提交目标 | [yyssp/sub2api-kiro，2ue 分支](https://github.com/yyssp/sub2api-kiro/tree/2ue) | 审查源码基线 [`3813c551f6b07b320f99741cf6f6d5acc7ed3f39`](https://github.com/yyssp/sub2api-kiro/tree/3813c551f6b07b320f99741cf6f6d5acc7ed3f39)，现网镜像标签 `0.2.26-kiro-019` | `/root/code/sub2pai-kiro`；目录名确为 `sub2pai-kiro` |
| 报告落盘基线 | 同上 | [`a0b98077a591f9ff1dea95bf89d65e957fe5dc07`](https://github.com/yyssp/sub2api-kiro/commit/a0b98077a591f9ff1dea95bf89d65e957fe5dc07) | 从审查基线至此仅变动 content-screening-rules 的 JSON 与验证文档，本文引用的审核 Go 源文件没有变化 |
| K1 实现参考 | [2ue/kiro.rs](https://github.com/2ue/kiro.rs) | 本地源码快照 [`0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0`](https://github.com/2ue/kiro.rs/tree/0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0) | `/root/code/kiro.rs`；本地工作树可能另有进行中的改动，固定提交链接用于定位版本 |
| K1 部署身份 | 同上 | 容器镜像标签 `0.0.291`，revision [`5d552a9878a4313c8cb7b64a695620f28891502d`](https://github.com/2ue/kiro.rs/commit/5d552a9878a4313c8cb7b64a695620f28891502d) | 容器 `kiro-1-app`；部署身份与本地源码快照分别记录 |
| Sub2API 上游 | [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) | 仅作为 fork 来源说明，不将其默认分支等同于现网 fork | 本地共享 Git 仓库的 `origin` 指向该上游；实际发布目标为 `yyssp/sub2api-kiro:2ue` |
| 外部审核服务 | [TypeSafe API 文档入口](https://docs.typesafe.ai/api) | 模型标识 `jev-latest` 不是固定模型权重版本；此次未调用服务评测 | 业务默认地址 `https://api.typesafe.ai` |

现网信息来自同会话前两轮只读查询，是 2026-12-05 的观察快照。未记录这些早期查询的精确 UTC 时刻，不能将计数描述为持续监测结果或文档读取时的实时值。

## 3. 数据流、私有化和接入性质

```mermaid
flowchart LR
    B["sub2api-b"] --> L["lanjie：业务鉴权、规则与审核"]
    L --> J["可选：自部署 JEV 网关"]
    J -->|"提取后的文本、审核问题、模型名"| T["外部 TypeSafe / JEV"]
    T -->|"安全分数"| J
    J -->|"允许 / skip / fail-open 时转发原请求"| K["K1：会话、路由和号池"]
    K --> U["官方上游"]
```

- JEV 客户端新建审核请求，只显式设置 JSON 类型和独立 JEV 密钥。未见把原请求 Authorization、Kiro refresh token 或整个账号池复制给审核服务的逻辑。[J2]
- 网关本身能读取经过它的请求体和请求头。用户在正文里写入的源码、业务资料或凭据，仍可能作为待审文本被发送出去；“不复制原始请求头”不等于文本中没有敏感资料。
- `record_snippet=false` 控制本地摘要持久化和相关调试输出，不控制外部服务的数据保存。[J4]
- 配置 `JEV_BASE_URL` 可以改变审核地址，但本仓库没有提供直接自托管 JEV 的模型资产。其他服务要接入，必须兼容它要求的 API 与分数语义。
- 可以通过上游地址串接，不要求修改 K1 源码；业务效果仍有侵入：增加审核调用、延迟、可用性依赖和拦截结果。响应审核开启时还会改变流式响应行为。
- 默认只发布本机管理端口、以非 root 用户运行容器，是可保留的部署做法。管理后台一旦对外暴露，初始口令设置、六字符最小口令和未见登录限速等问题会扩大风险。[J7]
- 发布脚本由项目文档指向 `dark-hxx`，本地实际审查仓库 remote 是 `2ue`。下载最新 Release 并以 root 执行包内安装脚本的路径没有独立签名或校验清单验证，不能用源码审查替代发布产物核验。[J8]
- AGPL / 商业双授权是许可安排。本次未见联网许可证校验或远程停机实现。[J9]

## 4. 已确认的审核缺口和适用条件

下表的“高”表示在“阻止风险请求到达本地号池”这一目标下影响较大，不是经过 CVSS 评分的公开漏洞定级，也不证明对任意后端都能产生有效调用。

| 编号 | 影响 | 行为与边界 | 对现有系统的启示 | 依据 |
|---|---|---|---|---|
| F1 | 高 | `<system-reminder>` 块从送检副本删除；未闭合标签忽略后续内容。删除后为空则 skip；转发的原请求仍含这些内容 | 客户端可控标签不能自动成为信任边界。可信上下文来源需要认证，用户原文仍须有检查路径 | [J1]、[J3] |
| F2 | 高 | 主要取最新 user / tool 文本，常规 system、instructions 和历史不进入送检。后来的工具消息可能替代用户请求 | 只看最新轮次有助于降低稀释和误伤，但不能声称覆盖整份请求。角色和会话范围要明确 | [J1] |
| F3 | 高 | `max_state_chars=16000` 实现为 UTF-8 边界安全的字节截取；后半段不审核，完整请求仍转发 | 明确字节 / 字符 / token 单位，记录遗漏；缓存不能把未经检查的长文本标记为全量安全 | [J1]、[J3] |
| F4 | 高 | 请求体超过 8 MiB 默认 skip；只有开启 `reject_oversize_body` 才拒绝 | 大上下文或含图片请求可能落入整份不审查路径。不能只检查文字长度限制 | [J3]、[J4] |
| F5 | 高 | 非可检查 Content-Type、解析失败或无可提取文本会转发 | 只有下游也接受这种请求时才构成有效绕过；需要端点对应的严格处理策略 | [J3] |
| F6 | 高 | 审核超时、接口错误、无可用 JEV 密钥默认 fail-open | 对保护号池的链路，审核失败应与“安全通过”分开处理；现用 lanjie moderation 也有类似缺口 | [J2]、[J3]、[L1] |
| F7 | 中 | 成功分数的缓存键只含实际送检前缀和评估参数。不同尾部可共用分数 | 这是审核范围不全导致的结果复用问题，不是 SHA-256 碰撞 | [J3]、[J5] |
| F8 | 中，取决于部署 | 来源 IP 无条件相信 X-Forwarded-For / X-Real-IP；网关不验证业务 API Key | 入口可直达时可伪造 IP，或用无效业务密钥消耗审核额度。应在鉴权后接入并限制可信代理 | [J3]、[J7] |
| F9 | 中 | 响应审核缓冲上游响应，读取上限 32 MiB；失去实时流式输出，超限响应存在截断问题 | 上游已处理了请求，响应拦截不能追溯保护本次账号；不作为防掉模型的优先措施 | [J3] |

F1、F2、F3 通过纯本地内容提取复核确认；F4 至 F9 的结论来自源码路径审查，并非全部经过完整 HTTP 集成复现。对于错误 Content-Type 等场景，没有向真实 K1 或官方上游重放确认其是否接受。

## 5. 与 lanjie＋K1 的能力对比

| 维度 | lanjie＋K1 | JEV Safety Gateway | 取舍 |
|---|---|---|---|
| 业务身份 | 关联用户、API Key、分组和模型；审核策略可限定范围 | 统一代理配置和 IP 规则，不理解下游业务 Key 的身份 | 现有主体更适合本链路 |
| 规则与语义审核 | lanjie 本地规则 / 关键词与分类审核，K1 另有请求筛查 | 主要依赖单个可配置 safety 问题与阈值 | 现有控制维度更完整；不据此推导准确率 |
| JEV 能力 | 已支持同一 `/v1/systemone` 服务，按 13 个风险类别独立提问 | 默认询问整体安全性，分数越高越安全 | 先复用现有接口评估，不必新增代理 |
| 判定方向 | 分项有害分数与各类阈值 | 默认 safe 分数低于阈值拦截，可翻转方向 | 两套分数和阈值不能直接互换 |
| 图片 | 现用 OpenAI 审核具有图片输入通路；lanjie 的 JEV 分支明确不审图片 | 常规提取跳过图片 / 音频 / 文件正文 | JEV 网关不能替代现有多模态覆盖；具体审核后端支持范围仍有限 |
| 上下文 | 现用 moderation 仍有最新消息边界；K1 规则可覆盖 system 等配置范围 | 主要只取最新 user / tool 并删除 reminder | 双方都要说明遗漏；叠加两个类似边界的审核器不能自动补齐 |
| 文本编码检查 | 本次检查的 moderation 与 K1 请求筛查路径未见同类通用文本 Base64 解码；图片 Base64 处理不算这项能力 | 受限解码标准 Base64 文本，最多三轮 | 有增量，建议经过调整后吸收 |
| 审核缓存 | 有已确认风险内容的哈希检查；未见同类安全分数短期缓存 | 成功分数短期复用，包括允许与拦截 | 可降低成本与延迟，但不是减少业务请求或防采集机制 |
| 故障策略 | 当前 legacy moderation 失败放行；独立 Prompt Guard 阻断路径已有不可用拒绝语义 | fail-open / fail-closed 可选，默认放行 | 参考可配置性，优先评估已有 Guard，不概括成整个 lanjie 都没有故障拒绝能力 |
| JEV 响应健壮性 | 校验模型字段、逐项答案、类型、空值和 0–1 有限分数；避免记录服务商错误正文 | 主要检查 JSON 和 safety 答案存在，直接采用分数，并保存错误响应片段 | lanjie 客户端更严格 |
| 密钥与重试 | 轮换、密钥状态和负载记录、有限重试与等待 | 轮询并对 401 / 429 / 529、网络错误尝试下一个密钥 | 现有无需为此新增网关；双方仍需看总请求预算 |
| 号池保护 | K1 有会话保护、上游拒绝处理和账号 / 模型调度边界 | 没有恢复账号权限或管理号池的实现 | K1 更接近本次问题 |
| 部署形态 | PostgreSQL / Redis 等现有业务体系 | Go 单进程＋SQLite，便于独立部署；滥用状态和缓存主要在进程内 | 小规模独立前置方便；现有体系不因增加 SQLite 代理而变强 |
| 可观察性 | 关联业务用户、Key、审核记录和 K1 错误 | 独立请求 ID、审核耗时和转发耗时、skip 原因、IP 分析 | 过程可观察性可参考；孤立 ID 不等于跨服务追踪 |

### 5.1 已有但未启用的 Prompt Guard 要单独评估

lanjie 代码中的 `internal/securityaudit` 不是当前正在使用的 legacy content moderation。它已有较广的消息角色提取、可选最新轮次范围、输入分片 / token 预算处理、并发容量限制，以及无效响应 / 不可用拒绝语义。[L5]

阻断模式下，协调器可以将不可用或无效审核结果转为 503；这比把审核故障算成“安全通过”更适合保护号池。此次现网 settings 查询未找到 `prompt_audit_config`，因此不能把源码能力描述为已生效保护。

它也不是无边界的完整审核：后端种类会影响工具结果和附件是否进入检查，输入预算处理可能截断或遗漏消息；需要结合配置和审计元数据核验。启用前仍须评估延迟、误伤、审核服务容量与故障行为。

## 6. 值得吸收的实现，按保护价值排序

### P0：先统一审核异常与跨服务重试语义

参考 JEV 的策略可配置性，同时利用现有 Prompt Guard 的错误分类。至少区分：

- 确认违规：内容拒绝，终止此次请求使用本地号池。
- 审核不可用：明确的审核服务错误，按策略拒绝或路由到允许承接的其他上游，不记为违规，也不默认算安全。
- 检查不完整：超长、无法提取或不支持的输入，按端点策略处理并记录遗漏。

这些结果要贯穿 sub2api-b、lanjie、K1：不能这一层拒绝，上一层却换通道重新消耗本地账号。403 / 503 选型需要配合上层分类、路由和总发送预算验证，不能只改一个 HTTP 状态码。

### P0：补上检查范围与可信上下文边界

用户可以控制 system、历史和 reminder 标签；不能仅凭角色名或标签免检。建议区分实际任务指令、历史、工具结果、引用资料等检查视图，以降低误伤，同时保留可追溯的检查范围。原请求未修改时，必须承认上游仍会收到所有这些内容。

K1 当前 system 相关规则能补一部分缺口，但关键词 / 正则命中与语义识别的覆盖范围不同。应先确认真实漏检请求落在哪一层和哪个字段，而不是继续扩大裸词黑名单。

### P1：引入有界的文本 Base64 检查

参考 [J6] 的文字可打印性判断、最小长度、分段与轮次限制。建议保留原始文本和解码视图的对应关系，结合周边意图检查，避免把合法编码数据一概判为风险。

不能原样照搬：实现不覆盖 Base64URL / 无填充等变体；`decodeText` 对超过 64 KiB 的候选段只取前缀，而外层按原整段推进，审核副本可能丢掉长段尾部。此点是源码审查发现，本轮没有单独加入集成复现。应明确处理超限，而不是静默省略。

此项只调整审核视图，是否修改业务原文应另作决定；不能未经说明改变用户实际提交给模型的内容。

### P1：短期审核结果复用与并发合并

参考 [J5]，对完全相同的已审核输入短期复用结果；现有风险哈希拦截继续保留。建议缓存键包含实际审核范围、角色结构、审核模型、策略版本及影响结果的业务范围，并配置条目 / 内存上限。审核失败不缓存为安全。

同内容同时进入时可以合并在途审核，避免并发全部穿透到审核 API。多实例按需共享状态。不能照搬 JEV 对截断前缀复用分数的方式，也不能把其只有时间清理、没有明确条目上限的 map 视为容量已严格受控。

这能减少审核成本和延迟，不会阻止业务请求继续发送给 K1；重复请求检测、限流与防采集需要独立机制。

### P1：保留分项判断，增加可版本化的业务语义策略

JEV 网关允许直接编辑问题，这个灵活性可参考。更合适的方向是在 lanjie 现有分类审核上增加独立业务策略，例如实际请求是否要求越过安全限制，而不是把所有风险压成一个总分。

规则要记录版本，保留合法研究、引用、否定和普通业务反例。JEV 的 13 类提问和 OpenAI moderation 的标签不是官方等价策略，不能直接比较分值或套用相同阈值。[L3]

### P2：补充过程观测，保持业务关联

参考它将审核耗时、转发耗时、skip 原因和缓存命中显式展示的做法。现有系统应优先关联同一个逻辑业务请求、用户 / Key、审核策略、实际检查范围、K1 发送次数和官方拒绝类别，而不是再创建一套互不相通的面板。

## 7. 不建议照搬的设计

- 把 `<system-reminder>` 当作可信上下文，删除后直接跳过审核。
- 固定审核前 16000 字节，却把整个请求当作已审核通过。
- 用“无可提取文本”覆盖无法识别、解析失败和真正无文本的所有情形。
- 用一个综合安全分数代替分类依据和可解释的业务策略。
- 以 IP 替代用户、Key 和会话身份；在 lanjie 后面还可能只看见代理地址。
- 默认审核失败放行，却宣称能够保证保护上游账号。
- 开启响应审核作为主要防掉模型措施：它发生在上游已处理请求之后，还会改变流式行为。
- 仅因项目能独立部署，就在现有链路新增一个长期代理、SQLite 状态和排障边界。

## 8. 接入与评估路径

### 8.1 优先：利用 lanjie 已有 TypeSafe 接口做相同样本对照

不新增代理，在受控评估中使用已有 JEV 接口，与当前审核器处理同一批脱敏样本。样本应同时覆盖真实漏检与合法业务反例，包括 system 指令、历史延续、工具续接、长文本、编码文本、跨语言、引用和否定表达。

比较漏检、误杀、耗时、调用成本和失败行为，检查原始待审范围及上游错误。单纯“拦得更多”不能证明更好，也不能用本地审核分数证明官方不会撤权。现有引擎选择不能自动当作双引擎同时运行。

### 8.2 如需独立网关，概念接法

`sub2api-b → lanjie → JEV 网关 → K1 → 官方上游`。

将 lanjie 的目标通道 Base URL 指向 JEV，JEV 的 `upstream_base_url` 指向 K1；保持实际 API 路径和业务鉴权头正确透传，避免两边重复 `/v1`。网关连接 K1 提供的兼容 HTTP API，不直接代替 K1 与官方的内部协议交互。

接入前须验证 F1 至 F9 中相关处理、SSE、长请求、拒绝结果和跨服务重试。JEV 代理应放在已鉴权的业务服务后，管理口保留本机 / 内网，配置可信转发头。关闭 `fail_open` 并不能解决所有 skip 和截断漏检。

本机查询时 K1 映射为宿主 `0.0.0.0:59137 → 8990`。这只说明 Docker 发布方式，不等于已经验证公网防火墙是否可达；若持有效 K1 密钥的请求可以绕开审核层直连，该部分流量不在前置保护范围内。

本轮未实施上述任何接入或切换。

## 9. 现网只读观察快照

### 9.1 lanjie

容器 `sub2api-lanjie` 的镜像标签为 `0.2.26-kiro-019`，revision 为 `3813c551f6b07b320f99741cf6f6d5acc7ed3f39`。从 `lanjie-postgres.settings` 只读查询并投影必要字段：

| 字段 / 能力 | 观察值 |
|---|---|
| `risk_control_enabled` | `true` |
| content moderation `enabled` / `mode` | `true` / `pre_block` |
| `sample_rate` | `100` |
| 分组与模型范围 | `all_groups=true`，`model_filter.type=all` |
| 当前审核引擎 / 模型 | `openai` / `omni-moderation-latest` |
| 本地规则 / 关键词配置 | 29 条 / 192 条 |
| `timeout_ms` / `retry_count` | 3000 / 2 |
| `keyword_blocking_mode` | `keyword_and_api` |
| TypeSafe 配置 | 模型 `jev-latest`，独立 `api_keys` 数量 0，当前引擎未选中它 |
| 独立 Prompt Guard | 此次 settings 查询未找到 `prompt_audit_config` |

同次查询最近 24 小时 `content_moderation_logs` 的已记录行：

| mode | action | 行数 |
|---|---|---:|
| `pre_block` | `keyword_block` | 39807 |
| `pre_block` | `block` | 1988 |
| `pre_block` | `error` | 11 |
| `pre_block` | `allow` | 108 |

这些是落库审计行，不是全量请求分母。不能计算总体通过率、误杀率、漏检率，也不能仅凭这 11 条 error 断定它们导致账号掉模型。源码表明同步审核 API 失败会返回 allow；日志错误与账号权限变化的关联仍未验证。[L1]

### 9.2 K1

K1 的真实运行配置在 `kiro-1-postgres.runtime_config`，`id='default'`。挂载文件 `/root/docker-compose/kiro-1/config/config.json` 缺少 `requestScreening`，不能据此认定现网未启用；数据库配置更新于 `2026-12-05T07:18:49.597547Z`，当次观察结果：

- 46 条请求筛查规则：44 条 `block`、1 条 `observe`、1 条 `off`。
- `requestScreening.sessionProtection.enabled=true`。
- `blockOnLocalRule=true`、`blockContentFilteredSession=true`、`blockCyberSession=true`。
- `nonRetryableUpstreamRefusal=true`。
- 当次配置的 `disableSelectedModelAccount`、`blockModelAccessRestrictedSession`、`disableModelAccessRestrictedAccount` 为 `false`。这些字段说明当时策略，不构成本文要求立即开启的建议。

这证明现有 K1 已有并配置了保护机制，不能把问题归因为“还没有开筛查”。剩余风险可能来自检查范围、模型判断、允许策略、旁路、重试或上游规则差异；本轮没有完成掉模型因果归因。

### 9.3 本机核验位置

| 用途 | 本机位置 / 只读数据源 |
|---|---|
| lanjie 编排 | `/root/docker-compose/sub2api-lanjie/compose.json` |
| lanjie 数据挂载 | `/root/docker-compose/sub2api-lanjie/data` |
| lanjie 审核配置 | `lanjie-postgres` → `settings`，投影 `risk_control_enabled`、`content_moderation_config`；检查 `prompt_audit_config` 是否存在 |
| lanjie 审计统计 | `lanjie-postgres` → `content_moderation_logs`，按 mode / action 聚合 |
| K1 编排与挂载配置 | `/root/docker-compose/kiro-1/compose.json`、`/root/docker-compose/kiro-1/config/config.json` |
| K1 生效配置 | `kiro-1-postgres` → `runtime_config`，`id='default'`；只投影 `requestScreening` 的必要字段 |
| 本地同版本辅助 checkout | `/root/code/sub2api-lanjie-structured-error-20261204`；有其他任务改动，不作为本报告提交工作区 |

上述路径便于授权运维在同一机器复核，不是可跨机器复用的下载地址。报告未保存账号凭据、API Key 原文、数据库密码、业务请求正文、用户标识或完整生产配置。

## 10. 验证记录与限制

已完成：

- 阅读 JEV Go 代理、提取、客户端、管理鉴权、配置、安装发布逻辑；扫描 `web/src` 和内嵌 `web/dist` 的外连 / 动态执行点。未见隐藏遥测通道；普通 API 调用与审核服务调用分别核对。
- 对照 lanjie 审核入口、分类策略、TypeSafe 客户端、输入提取与独立 Prompt Guard；核验 K1 生效数据库配置，区分本地代码能力和运行期开关。
- 使用本机已有 `golang:1.27.4-alpine` 镜像，在无网络、只读源码挂载、限制资源的临时容器中，仅复制 JEV `internal/extract` 包到临时目录测试。该包已有测试和四个针对性复核均通过；未运行整项目测试，不将局部测试说成完整安全验收。

四个复核均使用无害标记，不包含真实风险业务文本：

| 复核 | 输入结构 | 实际结果 |
|---|---|---|
| reminder | user 内容仅有 `<system-reminder>AUDIT_MARKER</system-reminder>` | `Text=""`、`Checkable=false`、`Stripped=true` |
| system / 历史 | system 含 `SYSTEM_MARKER`，历史 user 含 `HISTORY_MARKER`，最新 user 为 `please continue` | 提取结果仅为 `please continue` |
| 工具替代 | user 为 `USER_MARKER`，后续 OpenAI tool 内容为 `success` | 提取结果仅为 `success` |
| 截断与相同审核前缀 | 16000 个 ASCII `a` 后接不同尾部标记 | Clamp 后尾部消失，不同尾部产生相同送检文本 |

首次临时容器执行因 tmpfs 默认不可执行报 `permission denied`；为仅存放临时编译和测试产物的 tmpfs 增加 exec 后成功。原仓库与生产服务没有因此改动。临时测试源码、容器和编译产物未作为持久证据保留，因此本节是本次执行结果摘要；可用上面的无害输入和固定源码再次复核。

未完成，不能外推：

- 未扫描全部传递依赖和所有历史提交，未完成完整漏洞数据库扫描。
- 未下载、运行或比对发布二进制、GHCR 镜像与审查源码的一致性。
- 未验证外部 TypeSafe 服务端数据保存、人员关系、私有部署许可或模型内部行为。
- 未向官方上游发送危险内容，未用账号复现掉模型或恢复权限。
- 未做 JEV / OpenAI 审核的相同样本评测，未获得漏检率或误杀率。
- 未验证所有生产路由、所有旁路端口、跨服务全局重试预算和完整防火墙策略。

## 11. 固定提交源码与参考路径索引

下列 J / L / K 编号对应上文依据。仓库内相对链接便于在本报告所在 checkout 阅读；GitHub 链接固定到审查提交，避免分支移动后改变证据。

### J：JEV Safety Gateway

| 编号 | 参考文件 | 作用 |
|---|---|---|
| J1 | [internal/extract/extract.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/extract/extract.go)；[internal/extract/injected.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/extract/injected.go) | 端点分派、最新轮次、reminder 剥离、Clamp、图片等遗漏范围 |
| J2 | [internal/jev/client.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/jev/client.go) | 外发内容、独立鉴权、密钥轮询、响应与错误处理 |
| J3 | [internal/proxy/proxy.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/proxy/proxy.go) | skip、fail-open、长度限制、缓存键、原文转发、响应审核、IP 信任 |
| J4 | [internal/config/models.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/config/models.go)；[internal/config/store.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/config/store.go) | 默认策略、SQLite、密钥和本地日志 |
| J5 | [internal/scorecache/scorecache.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/scorecache/scorecache.go) | 短期分数缓存、键构造、时间清理 |
| J6 | [internal/extract/base64.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/extract/base64.go) | 文本解码、变体限制、超长段处理 |
| J7 | [internal/admin/auth.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/admin/auth.go)；[internal/admin/handler.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/admin/handler.go)；[docker-compose.yml](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/docker-compose.yml)；[nginx/gateway.conf](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/nginx/gateway.conf) | 管理口令 / 会话、端口、可信转发头与部署边界 |
| J8 | [deploy/linux/install-remote.sh](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/deploy/linux/install-remote.sh)；[Dockerfile](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/Dockerfile)；[.github/workflows/release.yml](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/.github/workflows/release.yml) | 预编译下载、构建和发布来源 |
| J9 | [README.md](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/README.md)；[COMMERCIAL-LICENSE.md](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/COMMERCIAL-LICENSE.md) | 宣传能力、外部依赖、部署与授权声明 |
| J10 | [internal/proxy/submission_test.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/proxy/submission_test.go)；[internal/extract/injected_test.go](https://github.com/2ue/jev-safety-gateway/blob/91d2c4446f4579aa36eb6b0ae5e71b781de1c5d8/internal/extract/injected_test.go) | reminder-only 直接转发与不送审的原项目测试 |

本地上述文件统一位于 `/root/code/jev-safety-gateway/<表中相对路径>`。

### L：lanjie / sub2api-kiro

| 编号 | 本仓库文件与固定链接 | 作用 |
|---|---|---|
| L1 | [content_moderation.go](../../backend/internal/service/content_moderation.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/service/content_moderation.go) | Check / checkSync、审核失败放行、采样、风险哈希、重试和审计 |
| L2 | [content_moderation_input.go](../../backend/internal/service/content_moderation_input.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/service/content_moderation_input.go) | 最新消息边界、关键词与语义提取差异、多模态输入 |
| L3 | [content_moderation_typesafe.go](../../backend/internal/service/content_moderation_typesafe.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/service/content_moderation_typesafe.go)；[content_moderation_engines.go](../../backend/internal/service/content_moderation_engines.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/service/content_moderation_engines.go) | 已有 JEV 适配与 13 类独立判断 |
| L4 | [typesafe/client.go](../../backend/internal/pkg/typesafe/client.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/pkg/typesafe/client.go) | 答案类型、范围、空值校验及错误正文保护 |
| L5 | [prompt_service.go](../../backend/internal/securityaudit/prompt_service.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/securityaudit/prompt_service.go)；[prompt_snapshot.go](../../backend/internal/securityaudit/prompt_snapshot.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/securityaudit/prompt_snapshot.go)；[prompt_guard.go](../../backend/internal/securityaudit/prompt_guard.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/securityaudit/prompt_guard.go)；[coordinator.go](../../backend/internal/securityaudit/coordinator.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/securityaudit/coordinator.go) | 独立 Prompt Guard 的范围、分片、容量和 503 拒绝语义 |
| L6 | [content_moderation_local_rules.go](../../backend/internal/service/content_moderation_local_rules.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/service/content_moderation_local_rules.go)；[security_audit_helper.go](../../backend/internal/handler/security_audit_helper.go) · [固定源码](https://github.com/yyssp/sub2api-kiro/blob/3813c551f6b07b320f99741cf6f6d5acc7ed3f39/backend/internal/handler/security_audit_helper.go) | 本地规则与业务审核入口 |

本地上述文件统一位于 `/root/code/sub2pai-kiro/<backend 开头的相对路径>`。

### K：K1 实现和既有分析

| 编号 | 固定源码 / 分析文档 | 用途和限制 |
|---|---|---|
| K1 | [src/anthropic/request_screening.rs](https://github.com/2ue/kiro.rs/blob/0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0/src/anthropic/request_screening.rs)；[src/model/request_screening.rs](https://github.com/2ue/kiro.rs/blob/0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0/src/model/request_screening.rs) | 规则、输入范围、重复计数和配置合同 |
| K2 | [src/anthropic/session_protection.rs](https://github.com/2ue/kiro.rs/blob/0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0/src/anthropic/session_protection.rs)；[src/anthropic/handlers/request_entry.rs](https://github.com/2ue/kiro.rs/blob/0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0/src/anthropic/handlers/request_entry.rs) | 会话保护与请求入场处理；具体是否启用以运行配置为准 |
| K3 | [k1-request-screening-analysis-20261203.md](https://github.com/2ue/kiro.rs/blob/0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0/docs/analysis/k1-request-screening-analysis-20261203.md) | 既有样本与规则边界分析，不是本轮重新复现的官方因果证据 |
| K4 | [claude-model-loss-community-research-20261203.md](https://github.com/2ue/kiro.rs/blob/0fefa367dd39fdc0f2dcf3a9bd370f07be5c5ac0/docs/analysis/claude-model-loss-community-research-20261203.md) | 既有目录来源 / 撤权区分研究；其社区链接与状态未在本轮重新查询 |

本地上述文件统一位于 `/root/code/kiro.rs/<表中相对路径>`。模型目录缺失、调用拒绝、空响应和账号被上游移除权限应分别调查；内容审核可降低部分暴露，无法提供恢复官方权限的保证。
