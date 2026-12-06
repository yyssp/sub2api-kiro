# K1作用域发布与指纹任务分别交付

K1本地/外部池全局筛查已独立发布0.0.308，源码54bc46adaf33e992f494036ba4e9bfa1939b7f35。实际K1镜像ghcr.io/2ue/kiro-rs@sha256:3185dbd8ad34453e69ef615e01a5b4817c9cbf0eabe97500983a3d93d1f557b3，正式不可变镜像21项真实隔离验收通过后部署。全局检查开、仅本地检查、外部免检、风险fallback开；47条旧规则、Observe/Off、session/guard与费用保留。3858条credential启停身份、49条外部池、路由与库存状态核对，真实良性JSON/SSE均200。重启11条原启用入口传输冷却精确清理；没有启用库存/停用账号。

生产回执：/root/ops/kiro-308-k1-deploy-20261206/K1-308部署回执.md。正式21项验收：/root/ops/kiro-308-image-acceptance/runs/kiro308accept675d780248/summary.json。工作树/root/code/kiro.rs-global-pool-screening-20261206；仓库https://github.com/2ue/kiro.rs；CI47680642376、镜像发布47682892293。

Opus5-5指纹不符是独立任务。接受用户已确认真实Opus5-5的前提，参考https://github.com/Ikaleio/dubias，本地/root/code/dubias固定aa45af3b51486be84e43c47a9c1dda806a1caf36；重点shared/challenge-browser.js、shared/detect-run.ts、shared/completion-request.ts及data/unified_reference.jsonl。发现kiro.rs旧整数列表识别会隐式追加system格式约束；改为integerOutputConstraint显式注入项，默认关闭，继承路由/池作用域，严格模式关闭，重试快照固定。未改模型映射、effort、原数字输出或计费，不添加检测器专属分支。

指纹源码已推送main a91f719e874ca28a610b2101850bae9fcd282590，v0.0.309；两套Rust各3547+31通过、21原ignore不变、UI121、Clippy736/849、增量实际跨池HTTP和真实旧308配置解析/PG清理均通过，独立源/增量/metadata复核批准。同SHA远端Quality Gate47689312704成功，正式镜像发布47690655957成功；正式digest ghcr.io/2ue/kiro-rs@sha256:a72c987282b835d703118936d0b696780e03bf66cb4478d6cd7c8874315d6d89已通过38项隔离验收。首次生产升级被核对脚本的动态计数比较触发回滚，实际业务持久化配置完全相同；恢复308并精确清理连接冷却后，修订脚本只排除三个只读指标、强化持久化全行比较并完成独立复核。第二次于19:49:20UTC成功升级309；3858credential/49外部池/路由库存/47规则和全部持久化配置保持，真实sonnet-5-5 JSON/SSE均200且request-id/usage闭环。此次8条入口重启冷却精确清理，未启用停用/库存账号。最终回执/root/ops/kiro-309-k1-deploy-20261206/retry-1/K1-309指纹兼容部署回执.md。候选38项也已通过，包括原数字精确等式、JSON/SSE作用域、真实Local502后External承接及实际internal网络核验，不能用候选冒充正式镜像。

指纹证据：/root/ops/kiro-dubias-fingerprint-analysis-20261206/；源码/root/code/kiro.rs-integer-output-opt-in-20261206；正式镜像验收/root/ops/kiro-309-image-acceptance/。旧308不能解析新enum，回滚前仅删除新defaults/pathOverride项，保留当前其他配置；专用PY/SQL及真实验证均在源码feature/issues/integer-output-opt-in-20261206/和ops。当前证据不包含真实模型分类准确率实验，不能保证某次分类偏移唯一原因或识别率。

截图model_access_restricted也是单独的K1错误分析：/root/ops/k1-model-access-incident-20261206/K1权限拒答最小归因报告.md。307证据来自本地OAuth官方权限拒答与fee-only过早终止，不是lanjie词法误拦证据；308显式模式分离手续费与终止，仍保留session=false。不因截图分析额外打开封会话/停账号或调整费用，也不拿截图解释指纹。

持续范围仅lanjie/K1；未恢复K2或F1-F5持续监控。原采集、AI与规则回放继续，新版上线另有k1-308-postdeploy-monitor-20261206.service每60秒读就绪、作用域、实际attempt及错误分类。私有原文、凭据与逐账号快照仅保存在ops，不提交仓库。
