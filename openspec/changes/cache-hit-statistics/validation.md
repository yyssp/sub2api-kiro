# 缓存命中与 Gemini 分档验证

## 已通过

- 7 档配置 × JSON/SSE × 8 组原始 usage × 冷/热，共 224 次引擎投影；包含零输入、真实零输出、正值不归零、1000/1001 阈值、110 万输入/缓存读与 10 万输出，验证平台协议、上下文及输出限制。
- [真实网关](evidence/gateway-gemini.json)：42 次 HTTP 请求，7 档各冷/热 × JSON/SSE及两种协议帧的极端 usage；真实创建隔离账号、分组、策略、key，经调度进入本地 mock 上游。wire usage = 数据库 usage = 预期费用，按账号/分组统计 API 与真实 usage 行一致，0 失败、0 清理失败。
- PostgreSQL 集成 `UsageLogRepoSuite/TestShapingCacheHitAggregatesUseSameComparablePopulation`：4 行中 3 行可比，缺 raw 的大缓存行排除；账号/分组 × 日/小时，命中 2→2、缓存读 30→80、总输入 300→600，汇总/分组/时序一致。
- SQLmock、前端聚合/页面/翻译共9项、TypeScript、ESLint通过。生产构建通过；布局收尾后生产构建再次通过。
- [真实浏览器](evidence/browser.json)：真实管理API、账号/分组切换、命中率趋势、桌面与390px视口。修复图表grid的min-content导致整页溢出，390px页面scrollWidth=390。浏览器在数据完成加载后截图复查。

## 统计口径

金额、token、命中全部使用具有完整raw token及raw cost的同一请求集合；历史缺失只计请求数，不补零。命中是缓存读token>0；请求命中率=命中请求/可比请求；输入缓存占比=缓存读/(输入+缓存读+缓存写)，不含输出。汇总使用总量，不平均分组百分比。分母0显示破折号。整形后命中是客户端上报结果，不当作真实上游物理缓存命中。

## 部署约束

配置文件 `deploy/examples/gemini-shaping-strategies.json` 仅用于17上7条策略的按ID适配，不修改系统全局defaults。输入上限128000/192000/256000，输出8192/16384/24576；请求及模型更低限制优先。Gemini生成usage不伪造缓存写。28条c1 Anthropic已与来源全部路由effective核对，表单精简未删除配置，无需机械改写。配置更新前备份，用expected_revision防覆盖并复读核验。

验证调用的是本地mock上游，未将结果描述为真实Gemini服务端缓存命中证明。

## 累计回归和线上配置适配

- [全部14种协议/策略组合](evidence/gateway-cache-cumulative.json)：56次冷/热JSON/SSE，wire/db/cost一致，0失败、0清理失败。
- [分组安全链路](evidence/gateway-keyword-cumulative.json)：Anthropic/Gemini × JSON/SSE，请求拦截、会话终止、解封、仅请求模式，12次放行wire/db一致，拒绝不调生成上游、不产生usage。
- [Groq审核链路](evidence/gateway-groq-cumulative.json)：safe/unsafe/error三态，仅safe进入生成上游。
- [17配置适配结果](evidence/deployment-config.json)：28条Anthropic保留，7条Gemini按原ID更新，35条总量不变、分组不变、按revision更新并复读确认。
