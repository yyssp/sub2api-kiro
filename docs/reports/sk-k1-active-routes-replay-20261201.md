# k1 全活跃路由扩样回放

已只读取得9834个独立捕获请求，并将其中8946条完整成功正文按当前配置完成Go/Rust离线回放，覆盖当前14条成功活跃路由。相对上轮2841个ID新增6993个独立请求，重复轮次不算新增样本。

## 数据范围与完整性

- 捕获窗口：2026-11-29 16:31:08.629768 UTC至2026-12-01 10:32:03.886408 UTC，5段capture。
- 9833条关联usage；状态为success8948、error873、client_dropped11、stream_error1、missing_usage1。2条success的raw/effective正文均null，已只读确认，单列缺失。
- 8946条成功完整正文对应6407个独立body hash。53579个内容值逐值SHA256校验通过，53424个引用全部可解。完整解码输入约2.75GB。
- 原始正文、认证配置和完整用量原件仅保存在本地0600私有材料；仓库仅保存数字、请求ID、hash及脱敏聚合。[取数完整性](sk-k1-active-routes-capture-integrity-20261201.json)、[路由覆盖](sk-k1-active-routes-coverage-20261201.json)。
- `/dfcache/cc`与`/cc`不合并；只有错误的`/messages`、`/minerst/v1/messages`、`/waijiea2/v1/messages`独立统计，不映射为成功入口。[入口映射](sk-k1-active-routes-mapping-20261201.json)。

| endpoint | 独立捕获请求 | 完整成功正文 | 新增ID |
|---|---:|---:|---:|
| `/dfcache/cc/v1/messages` | 27 | 27 | 15 |
| `/dfcache/ha/v1/messages` | 7 | 7 | 7 |
| `/dfcache/mine-haa/v1/messages` | 25 | 25 | 5 |
| `/dfcache/minea/v1/messages` | 19 | 19 | 19 |
| `/dfcache/mineb/v1/messages` | 20 | 20 | 6 |
| `/dfcache/minerst/v1/messages` | 4052 | 3986 | 4052 |
| `/dfcache/onlylocal/v1/messages` | 1913 | 1170 | 1913 |
| `/dfcache/tune-r1-wa5-5m/v1/messages` | 16 | 16 | 16 |
| `/dfcache/tune-r1-wa5/v1/messages` | 181 | 181 | 42 |
| `/dfcache/tune-ss7-75/v1/messages` | 41 | 41 | 41 |
| `/dfcache/waijie-local/v1/messages` | 845 | 814 | 5 |
| `/dfcache/waijiea/v1/messages` | 1864 | 1839 | 764 |
| `/dfcache/waijiea2/v1/messages` | 717 | 694 | 1 |
| `/ha/v1/messages` | 107 | 107 | 107 |

## 比较口径

固定kiro.rs main `5b5bfaf42c378039b27ee3683e79c9ddfacb99d9`，10个核心文件逐字节一致；当前runtime930、当前价格表、同一份真实输入。捕获镜像版本含0.0.271/0.0.272，版本号本身不能证明远端二进制与固定源完全相同。本轮是当前配置的同输入反事实，不是历史版本与随机状态逐值重现。

全局按请求开始/完成事件prepare/commit，保留并发事件顺序。Go按历史间隔减实际执行间隔平移时间戳，消除累计CPU时间进入TTL/预算；事件内部延迟差仍可影响恰贴边判断，因此不称严格虚拟时钟。3项无sleep确定性回归覆盖正负平移、累计耗时抵消及局部延迟残差。

Rust固定fastrand=4080；Go保留现有确定性采样。费用按同一官方价目表计算，不混入账号折扣。费用差额为`sum(reported cost)/sum(raw cost)−1`；表中的费用差为两个差额相减，单位百分点，不是平均逐条百分比。

8946条均完成计量回放；其中14条fable缺当前价格，仅不进入费用分母，费用样本8932。local与external独立配置/分层，不把两条来源合并成策略效果。

三种Rust状态对照并列：

1. 原源：保留当前源namespace和共享状态。
2. 路由隔离：全部430个既有override只改routeNamespace=true；同一路由local/external仍可共享。
3. 路由及链路类型隔离：在第2组基础上，local用完整endpoint namespace，external保留resolved路由前缀，使两条链路分开，匹配Go此次独立策略组。

[隔离配置逐字段核验](sk-k1-active-routes-isolation-config-20261201.json)。旧`endpoint`环境变量对照只改local，不能称全路由或全链路隔离；旧轮不用于最终同scope结论。全局跨scope同时间淘汰tie用sk稳定key，不声称等于源scope字典序。

## local逐路由结果

下表“原源/路由隔离/路由及类型隔离”列均为`Go费用差额−该Rust对照费用差额`，单位百分点；写入差以最后一种对照为基准。local回放8736条，费用样本如下。

| endpoint | 回放/计价 | 对原源费用差pp | 对路由隔离差pp | 对路由及类型隔离差pp | 同scope写入差 |
|---|---:|---:|---:|---:|---:|
| `/dfcache/cc/v1/messages` | 23/23 | +14.48 | +14.29 | +2.59 | +4.66% |
| `/dfcache/ha/v1/messages` | 7/7 | -0.51 | -0.12 | -0.86 | -1.46% |
| `/dfcache/mine-haa/v1/messages` | 24/24 | +0.00 | +0.00 | +0.00 | 0 |
| `/dfcache/minea/v1/messages` | 19/19 | -0.48 | -0.54 | -0.48 | -2.64% |
| `/dfcache/mineb/v1/messages` | 20/20 | +0.00 | +0.00 | +0.00 | 0 |
| `/dfcache/minerst/v1/messages` | 3986/3986 | -0.06 | -0.04 | -0.01 | +0.08% |
| `/dfcache/onlylocal/v1/messages` | 1170/1170 | -0.05 | -0.06 | -0.03 | -0.46% |
| `/dfcache/tune-r1-wa5-5m/v1/messages` | 16/16 | -0.09 | -0.09 | -0.09 | +0.19% |
| `/dfcache/tune-r1-wa5/v1/messages` | 173/173 | -0.73 | -0.73 | -0.63 | -1.48% |
| `/dfcache/tune-ss7-75/v1/messages` | 41/41 | +1.35 | +1.35 | +1.35 | +1.91% |
| `/dfcache/waijie-local/v1/messages` | 755/755 | +2.58 | +2.09 | -0.80 | -1.61% |
| `/dfcache/waijiea/v1/messages` | 1752/1752 | +0.49 | +0.45 | +0.20 | -0.34% |
| `/dfcache/waijiea2/v1/messages` | 643/643 | +0.25 | +0.27 | +0.11 | -0.37% |
| `/ha/v1/messages` | 107/107 | -0.04 | +0.11 | +0.04 | -0.69% |

## external逐路由结果

共210条，89条实际进入源整形，其余121条保留上游metadata路径。计价条数与是否实际投影分别统计，原样记录也保留在完整路由费用分母。

| endpoint | 回放/计价 | 对原源费用差pp | 对路由隔离差pp | 对路由及类型隔离差pp | 同scope写入差 |
|---|---:|---:|---:|---:|---:|
| `/dfcache/cc/v1/messages` | 4/4 | +23.77 | +3.17 | +3.17 | +1.59% |
| `/dfcache/mine-haa/v1/messages` | 1/1 | +0.00 | +0.00 | +0.00 | +0.00% |
| `/dfcache/tune-r1-wa5/v1/messages` | 8/8 | +476.85 | +476.85 | +3.69 | +0.83% |
| `/dfcache/waijie-local/v1/messages` | 59/53 | +79.72 | +66.14 | -1.19 | -0.19% |
| `/dfcache/waijiea/v1/messages` | 87/80 | +48.37 | +36.12 | -0.80 | -0.35% |
| `/dfcache/waijiea2/v1/messages` | 51/50 | +51.90 | +45.49 | -1.42 | +0.33% |

完整金额、输入/输出/读/写与5m/1h桶、三个对照差值见[脱敏机器结果](sk-k1-active-routes-results-20261201.json)。10pp费用/15%写入只作差异筛查线，不是事先承诺的验收容差，也不代表统计置信区间。

## 差异归因与限制

local同scope费用差范围为−0.86至+2.59个百分点，写入差为−2.64%至+4.66%；两路写入均为0。`minerst`3986条费用差−0.0121pp、写入+0.078%；`waijiea`1752条费用差+0.2047pp、写入−0.343%。这是当前样本的描述性结果，不作为未来流量误差保证。

- `cc` local在原源差+14.48pp、路由隔离仍+14.29pp，到路由及类型隔离为+2.59pp。目标`req_015Bd15axdyayGGyFfLhJ9m3`之前同会话、同endpoint的external请求有111/114个完全相同前缀块，最后一条完成后约1秒发起local目标，证实同路径跨链路前史可提供命中。
- Plus external8条中仅2条投影。原源和仅路由隔离差+476.85pp，分开local/external后为+3.69pp、写入+0.83%。主请求`req_01gwX8aPQZvM3pUNRjVzwuyU`由热读变冷写，金额差从+$2.7565736缩至+$0.0233700；最终创建561771/566445均在最终600k减jitter的合法区间545679–576544。
- `waijiea`旧“隔离”仍保留external跨路由共享，曾多出11.02pp，现撤销该解释。正确对照中`req_01tCb8E9Basd491EaNWMdSag`首次模拟与Go均read0/write332196，原共享前史的冷暖差已消除。该路由最后费用差−0.80pp、写入−0.35%。
- external `cc`只有4条、2条实际投影。其源/Go采样点均在合法档位内，当前费用差+3.17pp、写入+1.59%；样本不足以推断稳定统计分布。其余小样本路由同样只证明当前输入和源码边界覆盖，不宣称已具备大样本置信度。

[跨路由/跨链路前缀证据](sk-k1-active-routes-shared-prefix-evidence-20261201.json)。改变namespace会改变分支和fastrand调用序列，即使种子相同也不能把全部最终金额变化解释为纯namespace贡献；冷暖因果使用首次simulation与前序hash证据确认，最终三组金额完整列出。

最后两轮完整Go之间13条local最终桶变化（waijie-local12、minerst1），其中涉及prepare命中候选及后续controller额度；补偿事件时钟仍有单事件边界差，且本轮external前缀状态也改变。当前以最后完整产物为准，不宣称各轮逐桶稳定复现。

1条历史context来源在当前配置变为local_prompt_cache，已保留转换记录，未强制覆盖成历史source；4671个当前no_cache记录六桶与源全部逐值一致。8825条有源估算的请求估算全部一致，native local最终output正→零和零→正均0。

本轮完成离线数据、源码对齐与回归。完整请求窗口并非随机抽样，部分路由仅7/16/19条，external `mine-haa`仅1条且未投影；它们不能支持所有策略稳定统计效果已经相同的结论。本窗口无成功external stable记录，该路径尚不能由本批数据声明对齐；后续真实流量效果仍需另阶段观察。

## 扩样修复与验证

- Anthropic非strict路径也检查官方模型最短可缓存长度；strict按实际breakpoint前缀，顶层cache_control按非null原始探测。缺省/null工具schema归一为空map，14条估算+1差消除。
- native local按max(response context input, request estimate)模拟，raw sampler仍使用response raw input；metadata/无simulation来源不提交tracker或controller。真实stream由外层最终成功统一提交。
- Plus/stable按固定源wrapper canonical、SHA256累积framing、TTL/active、首marked system及history/current稳定前缀建profile，33个真实profile逐block/lookup/total/seed一致，另有无正文边界黄金。
- native hit按固定源求解顺序执行有效jitter caps、blocked overflow、lossless二分、read-aware费用保底与最小创建，384组函数黄金一致；173组split函数黄金一致。普通prefix最终补足与bounded硬限制分开。external Plus也接入同一源canonical profile与splitter，修复先归一再round造成的1 token确定差，[公式证据](sk-k1-active-routes-plus-rounding-20261201.json)。
- native high含hit时使用stable窗口；final−controlled有符号差额调整同一成功窗口事件，减少时归还预算。scope内LRU按lastUsed/expiry/fingerprint全序，消除map随机淘汰。
- 注册表深复制全部引用配置，local/external配置独立解码。native split补齐本地/远端命中续期、stable总量与coverage后片段门槛、远端保存量按已提交写集裁剪，5组状态边界回归通过。
- local/external全部28条策略state_ttl_seconds适配为300，依据两条源入口均with_write_ttl(FiveMinutes)；其他字段逐值不变。真实状态寿命与1h计费显示分开，所有其他字段不变，见[适配证据](sk-k1-active-routes-state-ttl-20261201.json)。

原源8946回放1127.81s；全路由隔离2275.25s；路由及类型隔离2135.80s；最终Go8946回放417.21s。三组源及Go ID集合完全相等，无解析错误、负桶或最终TTL分桶错误。[原源校验](sk-k1-active-routes-native-validation-20261201.json)、[路由隔离校验](sk-k1-active-routes-route-validation-20261201.json)、[路由及类型隔离校验](sk-k1-active-routes-kind-validation-20261201.json)、[Go校验](sk-k1-active-routes-go-validation-20261201.json)。

- 完整后端 `go test -p 2 -tags unit ./...` 66个有测试包通过，service313.632s、routes42.129s。最终external Plus补齐后又执行service全套通过（311.277s）；该次因资源竞争触发默认10分钟超时，按同一已编译候选提高上限重跑成功，无断言失败。
- 最终native/cache/远端/注册表相关race通过（13.374s），3项时钟回归通过（2.881s）；173 split、384 hit、33真实profile及边界黄金通过。
- 最终 `go build ./...`、受影响service/routes `go vet -tags unit`通过；golangci-lint对本次新增/修改代码最终0 issues、正常exit0；首次15分钟总超时后提高上限重跑通过。
- 不运行需要外部数据库容器的integration全套；HTTP路由测试使用本地mock。[最终验证机器记录](sk-k1-active-routes-verification-20261201.json)。

## 最近24小时实际用量背景

2026-11-30 12:33:44.965586 UTC至2026-12-01 12:33:43.854442 UTC，共379871个独立usage ID，成功247010条。local总278560/成功209415，占成功84.78%；external总101235/成功37595。unknown76条全错误。

local成功原始output=0共47725条（22.79%），raw与reported零状态改变0条，不能将此批空输出归为整形吞输出。当前价目表下local reported/raw费用变化−16.79%，external+107.87%；450个缺价pair排除费用分母。[usage总体](sk-k1-active-routes-usage-20261201.json)、[按链路/来源/路由/模型分层](sk-k1-active-routes-usage-by-kind-20261201.json)。该usage库存没有逐条正文，不能冒充379871次完整请求回放。

本轮只在本地回放和提交，未push、未部署、未导流、未调用真实业务上游、未改k1/b/17配置或系统。

本地落地：fix代码 `0152af43a`，已cherry-pick至主分支2ue `f948c0efe`；backend/frontend内容一致。未push。
