# 已完成事项交付回执

截至2026-12-06 14:58 UTC。仅记已落地和有实际证据的事项，不把代码已写或测试执行中当成上线。

| 已完成事项 | 实际结果 | 本地证据 |
| --- | --- | --- |
| K1库存全量额度探测与分类 | 985条全部闭环：357迁移、262耗尽Free、299非Free保留、53重复源清理、14持续失效源清理 | `/root/ops/k1-inventory-quota-distribute-20261206/completed-public-summary.json` |
| 有余额Free均分F1–F5库存 | F1/F2各72，F3/F4/F5各71；全部未分组stored，未推入调度；目标实时查额与唯一真实持有者验证357/357 | `/root/ops/k1-inventory-quota-distribute-20261206/K1库存额度探测与分配执行报告.md` |
| 失效账号多验后清理 | 13条持续鉴权401、1条持续额度权限403，3次间隔复验最短30秒；技术故障不作删除依据 | 同上报告与985条处理台账 |
| lanjie故障放行与scope | failure_policy=allow，group1–52保留，53豁免；当前49规则16block/33observe | `/root/ops/lanjie-k1-supervision-20261206/data/latest.private.json` |
| K1误封止血 | 44external_only/2observe/1off；sessionProtection及reasoning guard硬拒关闭；独立处理费原配置保留 | `/root/ops/k1-screening-external-only-20261206T1121Z/K1误封止血与外部转移回执.md` |
| 明确误封精确解除 | 4条确证旧hold精确解除，其他未明hold保留；宽波斯角色规则经46预览与双审转observe，实际良性JSON/SSE均200 | `/root/ops/k1-roleplay-rule-review-20261206T1254Z/` |
| 外部池同步及优先级 | K2来源3条0.12已同步K1；相应1/5/10优先级已读回，非0.12 zslnh保留上限依原回执 | `/root/ops/lanjie-k1-supervision-20261206/data/latest.private.json` |
| lanjie/K1持续监察 | 60秒检查、独立原文AI/规则回放与capture持续运行；不监控F1–F5/K2 | `/root/ops/lanjie-k1-supervision-20261206/持续监察最新报告.md` |
| 全局范围UI验证 | 120前端测试、类型/构建、真实隔离浏览器8项5次保存通过；代码尚未随backend发版 | `/root/ops/kiro-pool-screening-research-20261206/ui-global-policy-browser.json` |

357条迁移交付清单9项SHA256校验全部通过。未重启/发布F1–F5，库存迁移任务没有执行调度池启停。并发发生的额度耗尽自动停用及较早F5清理已按原始审计归因，未自行恢复。

262条耗尽Free暂存K1库存分组12。原K1–K5实际目标集合未明确，问题已发出，其他工作继续。

尚未完成上线：lanjie新版兼容修复；kiro全局按池作用域与通用单侧fallback；规则治理门禁；错误分类。案例记忆定时器单独验证，达到门禁先启用，不等待整个发布。k2fu低流量专项仍未形成结论。K2接入K1已明确取消，未执行。

源码参考：lanjie `/root/code/sub2pai-kiro/`，仓库 `git@github.com:yyssp/sub2api-kiro.git`；kiro改造 `/root/code/kiro.rs-global-pool-screening-20261206/`，仓库 `https://github.com/2ue/kiro.rs.git`。原文及凭据在受限ops中，不进公开仓库。
