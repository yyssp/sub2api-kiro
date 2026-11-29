# 缓存策略配置精简建议

状态：设计建议（2026-11-29），未改变线上策略计算。当前执行任务仍是 claude-main 参数适配及 c1 全量路由迁移。

## 结论

建议保留三层语义，但每层只暴露一个配置入口：内容与缓存状态、用量变换、最终边界。普通编辑只显示策略名称、平台、算法、四桶变换和最终边界；高级配置按需展开。

## 当前重复与实际区别

| 当前配置 | 实际含义 | 建议 |
| --- | --- | --- |
| limits.max_input_tokens、reported_input_max_tokens、max_simulated_input_tokens | 最终输入总量、上报总量、模拟候选总量 | 最终输入总量只留一处；模拟候选上限放算法高级配置，界面明确“不是最终上限” |
| usage.final_cache_*、usage 各桶 max_tokens、tool_plus.*.max_tokens | 最终上限、采样上限、独立 profile 上限 | 采样参数只产生候选值；四桶最终 min/max 统一由一个边界对象执行，避免多次截断 |
| max_new_creation_tokens_per_request、creation_control.max_creation_tokens_per_event、最终缓存写上限 | 状态增量、放行预算、对外上报边界 | 保留预算与最终上限两种概念；状态写入与频控重复上限合为一个“本次可写额度” |
| state_ttl_seconds、entry_ttl_seconds、default_ttl_seconds、hour_ttl_seconds、reported_ttl_mode、forced_ttl_tier、trust_upstream_ttl_tier | 本地状态寿命、状态寿命硬上限、断点时长、对外计费档位和来源优先级 | UI 只显示“缓存状态寿命”和“上报写入时长策略”；旧字段作为导入兼容输入，不能长期并列编辑 |
| usage.skip_non_stream_usage_projection 与 tool_plus.non_stream.mode | 全局非流式透传与 Plus 非流式 profile | 统一为一个非流式入口：继承、透传、独立覆盖；不再出现两套开关 |
| tool_plus.small_request.mode、disable_cache 及 profile | 小请求例外、禁用本地缓存与用量覆盖 | 小请求条件只配置一次；缓存开关与用量方式分开，默认继承 |
| input/output sample、uncached_input 范围、stable_segment.reported_input 范围 | 采样候选、未缓存输入桶修复、稳定片段特例 | 统一显示最终四桶约束；算法特例用于生成候选，不能暗中覆盖最终 min/max |
| 输出 uplift 与 Plus shaping.output.multiplier | 输出倍率，触发条件及抖动能力不同 | 合为一个输出变换：阈值 + 倍率 + 可选抖动；空回规则不可覆盖 |
| preserve_upstream_cache_usage 顶层与 usage 同名字段 | 当前 normalize 强制后者跟随前者 | 只保留顶层权威值，API 不应要求填写两份 |

## 建议运行顺序

1. 保存上游原始 usage 及成本依据。
2. 根据真实请求、真实输出修复缺失 token；真正空回免费。
3. 选择一次例外配置：小请求优先于非流式覆盖，均默认继承主配置；组合优先级在页面明确展示。
4. 算法只计算缓存资格、候选读写额度；频控只决定可写额度与被拦写入去向。
5. 四桶阈值/倍率/采样变换执行一次。
6. 最终边界执行一次，优先级：真实输出存在性、模型/请求硬约束、管理员四桶边界、目标命中率/最低费用目标。无法同时满足的软目标展示原因，不突破硬上限。
7. 根据唯一 TTL 策略分配 5m/1h 桶；本地状态寿命单独控制。
8. 记录原始与最终 token/费用以及生效配置 revision。

## 简单配置示例

- 名称、平台、算法。
- 输入：大于 N 时 × A；输出：大于 M 时 × B；缓存读：× C；缓存写：× D（Gemini 隐藏）。
- 最终边界：总输入上限、输出上限，以及可选的各桶 min/max。
- 写入预算：最小间隔、每次与窗口额度；默认不额外节流。
- 高级：非流式与小请求例外、采样抖动、资格、作用域、状态寿命。
- 保存前提供固定输入的“生效参数预览”：原始值、各步骤值、最终值、命中的约束。

## 兼容与验收

- 先将旧配置解析为唯一内部模型，再让新旧 UI 使用同一解析结果；禁止只是隐藏字段，运行时仍多次截断。
- 迁移前后，对 c1 的 28 条 effective 路由配置运行相同的冷热、流式/非流式、小请求、大上下文矩阵；旧行为差异必须列出。
- 对无法表达的互相冲突上下限，保存时返回明确冲突，不静默 normalize 成另一套数值。
- 例外只存覆盖字段，不复制完整主 profile，避免主策略修改后例外持有过期副本。
- 不把历史路由名称里的收益率或命中率当成新服务的效果保证。

## 当前不直接实施的部分

全面合并参数会改变部分存量策略的优先级和结果，需要先用上述矩阵形成基线。此次兼容发布只补齐缺失能力，完整精简作为下一项独立工作。

参考实现：[用量边界](../../../backend/internal/service/cache_usage_limits.go)、[Plus 与命中率整形](../../../backend/internal/service/cache_shaping.go)、[配置归一化](../../../backend/internal/service/cache_strategy.go)。
