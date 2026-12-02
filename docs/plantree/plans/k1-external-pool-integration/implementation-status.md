# 执行状态

- Current Phase：R32扩样修复已发布v0.2.26-kiro-011；产物验证完成，尚未部署。
- Authority：[历史回放循环目标](replay-loop-goal.md)；固定kiro.rs main `5b5bfaf4`，当前runtime930同输入反事实。
- Work Mode：status-update；用户明确要求发布后，2ue与v0.2.26-kiro-011已推送，Release及双架构镜像成功；部署独立。
- Last Landed：R32代码fix `0152af43a` / 2ue `f948c0efe`，两分支backend/frontend一致。发布源53e390b70，tag v0.2.26-kiro-011。R32完整取数9834distinct、相对旧2841新增6993；8946完整成功正文、14成功路由全覆盖；24小时usage379871。
- Next Target：本轮离线与发版均完成；后续部署和真实流量观察属于下一阶段。
- Active TODO：macOS shell云端任务被平台取消后已重跑排队，本地同脚本通过；产物发布不受影响。部署/导流未执行。
- Blocked By：本地离线工作无阻塞。2条成功源正文null、14条fable缺价单列；小样本不宣称稳定统计分布。
- Last Verified：Go8946 PASS417.21s；源原namespace1127.81s、全路由隔离2275.25s、路由及链路隔离2135.80s；四组ID一致、负桶/最终TTL错误0。8825可比估算全等，4671no_cache六桶全等，local输出零状态改变0。
- Regression：66包unit全套PASS（service313.632s/routes42.129s）；最终external Plus修复后service全套PASS311.277s；native/cache race13.374s、external split race3.358s；3组时钟回归2.881s；build/vet通过，新增代码lint0issues。资源竞争引起的10分钟单测/15分钟lint超时已重跑通过。
- Result：路由及链路隔离后14local费用差−0.86至+2.59pp，external−1.42至+3.69pp；三组状态对照并列，10pp/15%仅诊断线。旧endpoint仅local隔离的泛称已纠正。
- Candidate：local/external状态TTL均适配300秒，其他字段不变；未调用真实上游，未改k1/b/17配置或系统。
- Evidence：[最终扩样报告](../../../reports/sk-k1-active-routes-replay-20261201.md)、[逐路由机器结果](../../../reports/sk-k1-active-routes-results-20261201.json)、[R29报告](../../../reports/sk-k1-recorded-usage-replay-20261201.md)。正文/原配置只留本地0600私有文件。

- Release：[v0.2.26-kiro-011](https://github.com/yyssp/sub2api-kiro/releases/tag/v0.2.26-kiro-011)、[产物校验记录](../../../reports/sk-k1-release-v0.2.26-kiro-011.json)。Release工作流全部成功，5平台二进制+checksums，GHCR双架构及latest一致。单测/集成/前端/完整lint/发布工具/安全扫描成功。
