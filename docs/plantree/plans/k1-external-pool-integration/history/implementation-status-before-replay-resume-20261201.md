# 执行状态

- Current Phase：候选已部署sk，真实试验因上游账号失效停止；最新原始usage回放执行中；goal active。
- Authority：[需求、方法与最终验收](../../../usage-shaping-k1-alignment.md)。目标是同策略可比效果一致/大致一致，或sk差额更高且合理；不能以测试通过替代效果验收。
- Last Landed：修复已合并并push 2ue（3791b4f62）；sk本地候选镜像d863784d3已部署，13条配置适配并回读；尚未正式tag发布。
- Next Target：修复新确认的滑动创建窗口及Plus稳定总额度/部分写1024规则；参数/race/HTTP回放通过后更新sk。上游恢复后真实smoke、归档清usage及300条观察。
- Active TODO：创建滑动窗口/Plus稳定额度修复；频控参数/race/回放；sk部署；上游恢复后300条真实观察；正式发布。
- Blocked By：真实观察受外部可用性限制：5个Anthropic外部池全是余额不足或分组停用，早于本轮部署。k1同路由近30分钟大量error。不得重置失效账号、改k1/b或把mock计为真实请求；其他离线验证继续。
- Last Verified：1,303条匹配k1原始记录离线回放；358条HTTP/DB/费用核对；1,536采样与2,880完整字段管线Rust黄金对照；8,120次受影响参数HTTP、896次补偿字段HTTP均0失败。20迁移配置经管理API保存并清理成功。最新模板routes及37项前端回归通过。新输出证据168次HTTP/DB/费用与168条账号成本全部通过；最新CI单测、集成、lint、前端成功；macOS shell排队后取消，已请求重跑，本地同脚本全部通过。
- Evidence：候选worktree `docs/reports/sk-k1-recorded-usage-replay-20261201.{md,json}`；历史[分布分析](history/usage-distribution-analysis.md)。HTTP回放会话重构不能作为历史效果一致证明。
- Candidate：`/Users/yuanfeijie/Desktop/procode/sub2api-kiro-k1-parity`，`fix/k1-stream-shaping-parity`。线上已部署`sk-parity:d863784d3`，binary sha256 b117863179a5536e9db621f89f065d5bddf51a04581c2f20f84885c08cbd9af3；完整数据库/compose/策略快照在17 last-parity-round.path 指向目录。
- Boundary：只更新sk；17构建限制2CPU/3GB；b不改不重启不导流；k1只必要读取和低并发对照；其他服务不受影响。每轮先归档再清sk usage，账号/分组/策略及财务去重事实保留。
- Observation：部署后2次sk真实smoke在调度阶段503（无可用账号），脚本立即停止，旧usage未清。尚无合格上线观察样本。第16轮304条原始usage HTTP、392条会话/间隔诊断已完成；第17轮Plus1,152组原语源黄金通过，源码确认频控窗口新差异待修。真实业务、主动真实sk验证和HTTP mock分别计数，mock不计入300条真实门槛。

- Round18：fix worktree已完成滑动窗口实现，新增windowEvents/windowSeconds、Plus stableWindow模式及1024部分写门槛，已提交954255619/5d0e7c619并cherry-pick主2ue da6c404e6/31383dcdb；增量尚未部署。远端测试容器`sk-parity-window-round18`受限2CPU/6GB，日志`/tmp/sk-parity-round18-window.log`，exec session91044。最新副本已同步并通过round18b定向回归；增加并发测试后round18-concurrent验证中。当前每scope128事件保守合并会延后预算释放，尚需审查是否满足精确控制及高QPS，不能直接发布。相关race及392次频控参数HTTP、30次到期HTTP已通过；新增creationWindowState在同一锁内读取/剪枝/保存，避免旧快照覆盖recordSuccess。
- Active source outage：只读k1最近30分钟9,528条error、无success。已异步询问恢复原上游或提供仅sk可用上游；没有暂停goal，其余验证继续。

- Current sessions：local API48788已替换为`/tmp/sub2api-k1-parity-round18`（pid见`/tmp/sk-k1-local-server.pid`）。创建参数HTTP session43717，`/tmp/sk-parity-round18-creation-parameters.{log,json}`；remote concurrent session27553，`/tmp/sk-parity-round18-concurrent.log`；race session60466，`/tmp/sk-parity-round18b-race.log`（隔离Alpine安装gcc/musl后跑race，旧round18因无gcc失败不算）。不要重复跑/抢本地服务。

- Latest：round18-context重放392条，仅5条计算结果改变，source write85,373样本由103,925变86,711；无效果通过宣告。镜像`sk-parity:5d0e7c619`已构建，生产源码2,075文件manifest全一致；binary SHA256 b971c12918a703888410787f98a134db7249d7d1c8f6d5b96e7d00563b3d6ac5。主分支CI46543578735，fix CI46543452221待结果；shell/frontend/release-helpers已过。远端增量部署脚本`/root/docker-compose/sub2api-kiro/sk-parity-deploy-window.py`已准备，未执行；只替换sk、不改配置、不清usage、不恢复试验。
- CI pending：exec78465（main status）、exec83325（fix旧status已读）；镜像build exec37372/image69352已终态。不要重跑镜像。

- Round19：真实迁移配置专项确认stable51/58/59/60四桶raw会清缓存，且58等顶层CacheSystem=false提前盖掉独立auto_system。适配器改preserve/通用入口开放、独立stable控制，清源未执行普通倍率/频控/上限；最终20策略80HTTP全过。commit9d9759781/main37a1bd723已push。旧CI lint仅setControlState生产unused，已移到test，新CI待结果。sk线上仍d863，5d候选未部署。9d受限构建session85190、preparation在同session顺序执行；根目录last-parity-round.path将改指向新round，全部旧备份仍保留。

- Current source review：k1921→923，仅activeRouteScenario/local/external pool准入变化，cachePolicy/reportedUsage/补偿参数未变；新的external allow_list仅/cc,/dfcache/dfv1,/ha,/na,/v1，迁移dfcache路由后续k1可能走本地池，不可混用旧外部池样本作当前线上对照。只读快照source-current-923.private.json，应用guard已固定923且核对完整快照。round19准备完成仅4 stable配置待变；新round `20261201T004231Z`，root last-parity-round.path已更新；旧round备份完整保留。
- Ready candidate：sk-parity:9d9759781，commit9d9759781400e4228ec9a09b5ba59b9ea9fca12c，binarySHA7ad99467b1620b3a8ac66172fc0b43b47f049d5aacb00fca7c28d11e1ec5ad88。源码2,075manifest待session44455结果；主code CI46546494937：lint/frontend/shell/release helpers已PASS，test待结果。通过后可仅sk运行SK_PARITY_REVISION=9d... python3 /root/docker-compose/sub2api-kiro/sk-parity-deploy-round19.py（完整DB/compose/config校验/回退），无usage清理。部署脚本已在17；不要误用固定921的旧脚本。
