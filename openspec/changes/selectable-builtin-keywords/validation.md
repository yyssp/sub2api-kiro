# 内置关键词选择验证

## 行为与兼容

内置词共126条，默认全部启用。管理端返回每条词文、分类和enabled状态；逐条/批量更新只覆盖提交的词，用现有settings单SQL原子upsert。无schema迁移。保存后当前节点快照失效，其他节点60秒内重建。重建读与保存串行协调，避免旧快照覆盖本次失效。

内置选择是全局词包，对所有开启分组安全策略的分组生效；自定义全局和分组词独立。停用内置不解除既有会话封禁。词匹配仍是子串匹配，其他启用规则仍可能命中相同文本。

## 验证

- `go test -tags unit ./internal/service -run TestSecurityPolicy`：内置质量、原有安全策略测试与新增4项选择测试通过；覆盖126条默认、Anthropic/Gemini/OpenAI Chat/Responses启停、重新构建服务后持久、全部关闭、同名自定义词分组隔离、非法批量请求不部分写、读写故障与坏配置保留旧快照。
- 前端22项：新词包面板4项、RiskControl15项、i18n3项，全部通过；类型检查、ESLint和生产构建通过。
- [真实HTTP](evidence/gateway.json)：Anthropic/Gemini × JSON/SSE四组，启用拦截/停用放行/全部停用/同名自定义独立/重新启用；12次放行经真实调度和mock上游，wire=db=cost。拒绝无上游调用且不产生usage。管理API拒绝空更新、缺boolean、未知词、重复词及混合非法请求，普通用户无写权限。0失败、0清理失败，结束恢复测试前设置。
- [真实Chrome](evidence/browser.json)：完整126条、保存启停、搜索、类别筛选、弹层下拉外点收起、390px页面无水平溢出，0页面错误。测试只操作隔离服务。

## 审核分组范围核对

`ContentModerationConfig.includesGroup`和独立PromptAudit支持全部或指定group IDs，未限制group.platform为openai。Anthropic Messages、Gemini generate/cache内容、OpenAI Chat/Responses及WS接入统一安全审核。配置页面OpenAI/TypeSafe指审核提供方，不是目标分组平台。分组安全开关独立，关闭后不做内置/自定义词拦截。

累计回归：原分组会话/解封/请求模式四组HTTP通过（12放行请求，拒绝无usage）；Groq safe/unsafe/error三态通过，仅safe进入生成上游。
全部14种平台/缓存策略组合 × 冷/热 × JSON/SSE，共56次请求wire/db/cost一致，0失败、0清理失败。

## 发布与升级

- 累计版本 `v0.2.26-kiro-006` @ `10062d6851aa4f011eaab9e725edd6e0413d97b2`，代码与独立功能提交一致，包含005全部能力。[Release及镜像](evidence/release.json)成功；amd64/arm64清单及本地正式arm64镜像版本核对通过。
- 功能代码CI [46340322520](https://github.com/yyssp/sub2api-kiro/actions/runs/46340322520)单测、集成、lint、前端、部署脚本全部成功；正式tag安全扫描成功。
- [17升级](evidence/upgrade-0.2.26-kiro-006-verification.json)仅kiro-app，healthy；配置含自定义词库和默认归一化后的内置启停前后一致，其他容器和网络保持。[线上API核对](evidence/post-upgrade-006-verification.json)：126条内置词enabled字段齐全、全部保持启用；35条缓存策略与Gemini适配参数保留。
- [正式域名浏览器](evidence/production-browser.json)：126条、现有选择、搜索、类别、外点收起、390px无溢出、0页面错误，配置写入0。

## 全量一键启停补充

独立“全部开启/全部关闭”始终传全部内置词集合，搜索/分类只影响可见列表；筛选批量按钮仅在存在筛选时单独展示。已有搜索保留。

新增隐藏词/零搜索结果两项回归，面板6项+i18n3项共9项通过，ESLint通过。[真实Chrome与管理API](evidence/all-controls-browser.json)验证搜索单词后全部关闭126条、刷新持久化、无搜索结果时全部开启126条、搜索/分类及390px布局，测试结束恢复隔离环境原始选择。
全量按钮提交完整126条，而非仅提交页面中看起来变化的条目；真实浏览器断言更新接口updated=126，搜索单词及无结果两种情况下均通过。最终生产构建通过。后端、部署和workflow相对006没有代码差异。

007 Release 46343387158成功，manifest sha256:ad732a9633c840264e74d143facb743cceb0f00fca0c57efbc56c50208c037af；功能代码CI 46343130595全成功。17升级及官方域名只读页面证据见evidence/*007*和all-controls-production-browser.json。
