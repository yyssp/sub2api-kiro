# 执行状态

- Current Phase：R32扩样011、独立UI改版012和严格上游usage条件比例013均已发布；17机器SK运行013且健康。
- Authority：[历史回放循环目标](replay-loop-goal.md)；固定kiro.rs main `5b5bfaf4`，当前runtime930同输入反事实。
- Work Mode：status-update；用户明确要求发布后，2ue与v0.2.26-kiro-011已推送，Release及双架构镜像成功；仅SK部署已授权并完成，策略参数已按R32完成13条更新及4条未绑定策略创建，既有绑定保持。
- Last Landed：R32代码fix `0152af43a` / 2ue `f948c0efe`，两分支backend/frontend一致。发布源53e390b70，tag v0.2.26-kiro-011。R32完整取数9834distinct、相对旧2841新增6993；8946完整成功正文、14成功路由全覆盖；24小时usage379871。
- Next Target：独立UI发布部署已完成；参数与013部署已完成；成功业务观察待有效上游，五个迁移账号受余额/源分组状态阻塞。
- Active TODO：待有效上游恢复后继续真实成功流量观察；不强制恢复账号状态，不修改k1/b。013云端发布、分支/标签全部CI及部署均成功。
- Blocked By：本地离线工作无阻塞。2条成功源正文null、14条fable缺价单列；小样本不宣称稳定统计分布。
- Last Verified：Go8946 PASS417.21s；源原namespace1127.81s、全路由隔离2275.25s、路由及链路隔离2135.80s；四组ID一致、负桶/最终TTL错误0。8825可比估算全等，4671no_cache六桶全等，local输出零状态改变0。
- Regression：66包unit全套PASS（service313.632s/routes42.129s）；最终external Plus修复后service全套PASS311.277s；native/cache race13.374s、external split race3.358s；3组时钟回归2.881s；build/vet通过，新增代码lint0issues。资源竞争引起的10分钟单测/15分钟lint超时已重跑通过。
- Result：路由及链路隔离后14local费用差−0.86至+2.59pp，external−1.42至+3.69pp；三组状态对照并列，10pp/15%仅诊断线。旧endpoint仅local隔离的泛称已纠正。
- Candidate：local/external状态TTL均适配300秒，其他字段不变；未调用真实上游，k1/b未改；17仅SK镜像环境变量按发布部署更新，业务策略与绑定未改。
- Evidence：[最终扩样报告](../../../reports/sk-k1-active-routes-replay-20261201.md)、[逐路由机器结果](../../../reports/sk-k1-active-routes-results-20261201.json)、[R29报告](../../../reports/sk-k1-recorded-usage-replay-20261201.md)。正文/原配置只留本地0600私有文件。

- Release：[v0.2.26-kiro-011](https://github.com/yyssp/sub2api-kiro/releases/tag/v0.2.26-kiro-011)、[产物校验记录](../../../reports/sk-k1-release-v0.2.26-kiro-011.json)。Release工作流全部成功，5平台二进制+checksums，GHCR双架构及latest一致。单测/集成/前端/完整lint/发布工具/安全扫描成功。

- UI phase：[整体编辑页改版验收](../../../reports/sk-cache-editor-ui-20261202.md)；提交11cb9f9b3，012发布部署通过；[产物部署证据](../../../reports/sk-cache-editor-release-v0.2.26-kiro-012.json)。

- Config landing：2026-12-02 更新13条策略、新增ID64–67四条未绑定策略，备份与逐字段核对通过；见[参数落地报告](../../../reports/sk-strategy-config-adjustment-20261202.md)。五个外部账号目前余额不足/源分组停用，成功业务观察受阻，不强制恢复账号状态。

- Usage scale phase：提交8b5a73241，v0.2.26-kiro-013发布部署成功；140次HTTP mock、完整service/routes、95前端测试及构建/lint通过；[验收](../../../reports/sk-usage-scale-20261202.md)、[发布部署证据](../../../reports/sk-usage-scale-release-v0.2.26-kiro-013.json)。
