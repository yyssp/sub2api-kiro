# SK 缓存策略配置调整验收

2026-12-02 13:17（UTC+8），线上 SK 已调整 13 条既有策略，新增 4 条独立候选策略。库存 55 → 59。管理员 API 按 expected_revision 更新，更新后重新 GET 逐项核对。没有调用真实上游。

完整字段清单、版本前后值和验证指纹见 [机器记录](sk-strategy-config-adjustment-20261202.json)。

## 已调整

- 活跃 10 条 ID 44、46、48、49、56、57、60、61、62、63：状态寿命 300 秒，补齐明确的创建控制默认值和 R32 缺失用量修复配置。
- 46：关闭旧 cold_request_guard。56、57、60：逐桶 usage 模式 raw → preserve。
- 60：min_cacheable_tokens=0，清除额外 usage 输出放大、读写上限和 jitter 残留。
- 51、58、59：仅修复与 final-adapted 候选不符的 usage 模式、输出放大、读写最终上限和 jitter；状态寿命与其他策略参数保持。
- creation_control 的 conversation_model/3600 原先已由 API 自动补齐，本次显式固化，不能当作已确认改变运行结果的修复。

## 新建独立策略

| ID | K1 路径 | 绑定 |
| --- | --- | --- |
| 64 | /dfcache/ha | 无 |
| 65 | /dfcache/minerst | 无 |
| 66 | /dfcache/onlylocal | 无；需要本地 Kiro，禁止接外部池 |
| 67 | /ha | 无；未复用旧 c1 /ha 策略 ID 11 |

四条使用 R32 完整候选，包含输入、输出、缓存读写、补偿、TTL、非流式和零值修复配置。名称标注“R32待绑定”，描述写明来源及尚未接入。没有创建分组或绑定外部账号，不能据此宣称四条路由已经可用。

## 验证与备份

现有 stream、compensation、stable_segment 完整保持；全部非目标策略逐对象相等。分组 cache_strategy_id、账号与分组绑定及账号配置指纹均保持。新增策略 bound_group_count 全为 0。

服务器完整原件及执行后快照：`/root/docker-compose/sub2api-kiro/strategy-adjustment-20261202T051702Z`，目录 0700、文件 0600。本地私有原件位于 `.cachetest/ui-release-012/strategy-adjustment-{before,after}.private.json`，文件 0600。报告不包含认证 token、API Key 或账号凭据。

首次预检在任何写入前发现 API 会默认补两个 creation_control 字段，核对确认为默认值规范化后重新执行成功。无需回退，未重启任何服务。

## 运行限制

五个迁移外部账号仍因余额不足或上游分组停用不可调度；本轮没有更改账号状态和凭据。当前完成的是配置落地与 API/数据库一致性验证，成功业务流量效果仍待有效上游。没有修改 k1、b 或其他系统服务。
