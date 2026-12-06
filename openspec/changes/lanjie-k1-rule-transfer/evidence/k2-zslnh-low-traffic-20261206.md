# zslnh 0.12 高优先级低流量：一次性只读分析

证据窗口：2026-12-06 14:25:32–15:25:32 UTC。业务配置写入0，官方上游探测调用0，未启动K2持续监察。

## 结论及目标身份限制

已确认的一项主要原因是模型准入：三条0.12池仅允许四个模型，窗口内7913/9050（87.44%）请求不在该范围，优先级1不能让它们成为候选。对符合模型的请求，0.12三池合计最终成功460次，占这四个模型最终成功1006次的45.73%；ddpapi合计544次。配置中的优先级还叠加瞬态失败惩罚，1并非任何状态下的绝对先选。

本机未找到名为k2fu的独立容器、域名或别名。能精确确认的是K2入口转发到`kiro-2:8990`，本报告查询此服务。不能据此断言用户所称k2fu必然就是它；已向用户异步核对入口。下述结论仅适用于已读取的kiro-2和冻结窗口，不拿K1数据代替。

## 实际配置与窗口结果

| 池名称 | 池ID | 启用 | 基础优先级 | 最终成功 | 最终error |
|---|---:|---|---:|---:|---:|
| zslnh-kiro1-0.12 | 51 | 是 | 1 | 163 | 30 |
| zslnh-kiro2-0.12 | 37 | 是 | 1 | 144 | 31 |
| zslnh-kiro3-0.12 | 52 | 是 | 1 | 153 | 19 |
| ddpapi-kiro1 | 38 | 是 | 5 | 316 | 27 |
| ddpapi-kiro3 | 46 | 是 | 5 | 273 | 18 |
| zslnh-kiro4 | 45 | 是 | 10 | 221 | 1921 |
| zslnh-kiro1 | 49 | 是 | 10 | 74 | 5499 |

表中是按最终归属池统计的请求结果，不是每一次尝试。另有ddpapi的stream_error共3条及本地请求，详见私有原始聚合。ddpapi表中成功数含四个模型以外的成功，四模型内合计544次。

三条0.12的`max_concurrent_requests=300`，路由为allow_all，模型白名单均为：`claude-opus-5`、`claude-opus-5-5`、`claude-sonnet-5`、`claude-sonnet-5-5`。普通zslnh两条的模型列表为空，当前语义为允许全部；ddpapi模型范围更广。Haiku5.5、Opus4.7、Opus4.8等不会因为0.12优先级更高就进入该池。

本窗口0.12实际外部尝试595次：HTTP200共465次，429共65次，504共65次。HTTP200次数与最终success次数460不同，原因包括协议检查和后续重试，二者不可混算。普通zslnh大量429和协议错误主要落在0.12不接受的模型上，不能记为0.12的失败。

## 调度为何会选优先级5

运行配置明确关闭`externalPoolQualityAwareSchedulingEnabled`，因此使用外部池旧选择器：

`有效优先级 = max(基础优先级,0) + 瞬态失败连击数 × 20`

先比较有效优先级，再比较并发负载；同层同负载时随机。基础1的一条池发生一次仍有效的瞬态失败连击后为21，健康的基础5池可以优先。冷却、模型、路由、并发、请求内排除集合和协调器状态也在候选阶段约束调度。429是短期失败信号，不能把它一概描述为硬冷却。

实际逐次记录中存在ddpapi作为第一次外部尝试即成功的四模型请求；同时0.12有上述429/504。它们支持检查动态降级机制的必要性，但数据库未保存每个请求选号瞬间的全部候选及其状态，所以不能给每次选择补写“当时0.12一定冷却/一定有连击”的结论，也不能只凭较低优先级被选中就判定优先级失效。

15:25的状态快照里七条启用池均可调度、无在途、无有效连击/冷却。该快照只说明取样瞬间，不能回推整小时。部分历史auto_disabled字段的截止时间已过，不代表当前仍被停用。本地的`loadBalancingMode=health_balanced`也不是此处外部池旧选择器的依据。

## 后续处理建议

1. 先确认k2fu入口。若目标确为kiro-2，优先确认用户想送入0.12的模型与供应方实际支持范围；未验证支持前不要直接清空白名单，否则可能把大量正常请求送进不支持渠道。
2. 保留可用性降级，不能为让优先级1看起来绝对生效而将失败惩罚清零。若确要调整，需要按模型观察成功率、首字节时延、429与504，以及失败恢复时间。
3. 后续增加选号决策日志时记录候选池ID、模型准入、有效优先级及跳过原因，关联同一request_id；无需记录密钥或供应方地址。这样才可精确解释某一请求为何没有选择0.12。
4. 先处理普通zslnh在Haiku5.5/Opus4.7/4.8的大量429和协议错误；不能据它们的总流量占比判断0.12权重不足。本报告未修改模型映射、池开关或调度参数。

## 证据及源码路径

- 本地报告：`/root/ops/k2fu-zslnh-readonly-20261206/zslnh-0.12低流量只读分析.md`。
- 证据根目录：`/root/ops/k2fu-zslnh-readonly-20261206/`；冻结窗口`window.json`，配置`pools.private.json`、`runtime-routing.private.json`，状态`runtime-pool-status.private.json`，聚合`usage-inbound-model-1h.private.json`、`usage-eligible-pool-1h.private.json`、`usage-all-pool-1h.private.json`、`usage-attempts-1h.private.json`，逐次证据`traces-eligible-1h.private.json`。入口绑定另存`caddy-http-servers.private.json`。私有证据包含内部资料，不提交仓库。
- 参考仓库：[2ue/kiro.rs](https://github.com/2ue/kiro.rs)。本次按实际main307版本`34e064a8f9965ecd5b8d007b1d968acb5bd9932a`分析，没有套用尚未发布的全局作用域代码。
- 固定版本候选过滤：[src/external_pool.rs:8922](https://github.com/2ue/kiro.rs/blob/34e064a8f9965ecd5b8d007b1d968acb5bd9932a/src/external_pool.rs#L8922)；实际选择器及失败惩罚：[同文件:12346](https://github.com/2ue/kiro.rs/blob/34e064a8f9965ecd5b8d007b1d968acb5bd9932a/src/external_pool.rs#L12346)；模型过滤：[同文件:13678](https://github.com/2ue/kiro.rs/blob/34e064a8f9965ecd5b8d007b1d968acb5bd9932a/src/external_pool.rs#L13678)。
- 本地源码检出：`/root/code/kiro.rs-global-pool-screening-20261206`，读取上述固定commit，不依赖工作树未提交内容。
- 交付仓库：`git@github.com:yyssp/sub2api-kiro.git`，分支`2ue`；文档`openspec/changes/lanjie-k1-rule-transfer/evidence/k2-zslnh-low-traffic-20261206.md`。
