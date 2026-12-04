# 内容拦截规则

风控中心支持RE2、短语/完整词/精确匹配、AND/OR/NOT、消息来源与字符窗口，以及只影响指定命中位置的局部例外。支持本地草稿预览、日志证据和建议规则载入。

配置字段 `local_rules`、`keyword_exceptions` 位于顶层，API引擎切换不影响本地规则。新增规则默认仅记录；建议包29条（28拦截、1记录）由管理员载入草稿并保存后生效。未知规则字段及把全局规则嵌入引擎profile会返回错误。

- [验证](validation.md)：514原请求、边界、并发、性能和局限。
- [17机器015规则精修](lanjie-015-refinements.json)：6条环境定制规则，仅按ID合并，不作为整包替换；包含否定摘要、明确开发/引用审查、防注入对象和角色字段的边界修正。
- 建议包：`backend/internal/service/content_moderation_recommended_rules.json`。
- 管理接口：`GET /admin/risk-control/rules/recommended`、`POST /admin/risk-control/rules/preview`。

白名单仅豁免正常表达覆盖的具体命中，其余位置、其他规则及后续API继续检查。处理预算超限返回503，不计违规或新增会话封禁。规则关闭/修改使版本化会话判定失效。
