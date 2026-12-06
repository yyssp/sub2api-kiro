# lanjie/K1 案例记忆独立交付回执

交付时间 UTC：2026-12-06T15:29:40.512440+00:00。状态：已独立启用并验证，未等待复杂规则发布门禁。

最新定时采集：2026-12-06T15:27:02.211051+00:00，complete_with_gaps；案例 6757，去重正文 6678，判断/历史版本 41007。100条缺正文和缺正文版本依据继续保留unknown，不提升业务标签。

首次定时采集 15:26:12–15:27:02 成功，CPU37.214秒、峰值184.9MiB；完整性到期检查15:27:02–15:27:03成功。此前完整hash检查于2026-12-06T15:15:14.920429+00:00完成，检查13424份正文及源bytes，差异0。

Sun 2026-12-06 15:37:02 UTC     7min Sun 2026-12-06 15:26:12 UTC 3min 27s ago lanjie-k1-case-memory.timer           lanjie-k1-case-memory.service
Sun 2026-12-06 15:37:03 UTC     7min Sun 2026-12-06 15:26:12 UTC 3min 27s ago lanjie-k1-case-memory-integrity.timer lanjie-k1-case-memory-integrity.service

两份独立实际CLI均通过：model_61e175380c144926, model_1b4e998663b94a10。同版本源码、输入、输出、完成事件及执行文件hash已核验，详情`memory-review-v13/execution-verified.private.json`。

原capture、watch、内容AI复核、规则回放、管理web均active；SQL源连接mode=ro/query_only，业务配置/账号/源标签写入0。两个记忆timer均enabled/active：采集每10分钟；完整性每10分钟检查到期，完整成功后24小时内免重扫，锁忙短期重试。

完整精确hash与服务收据：`案例记忆独立交付回执.private.json`。私有正文在`data/case-memory/`，不提交公开仓库。复杂governance发布门禁仍为候选，未重载控制台，不把此专项批准当作发布门禁批准。

## 精确文件 SHA256

- `/root/ops/lanjie-k1-supervision-20261206/case_memory.py`：`fedbd22c9e228210c931a89b2969aef8bee17db3eaf2e42fabbfc79c85797d8f`
- `/root/ops/lanjie-k1-supervision-20261206/case_memory_integrity.py`：`eceeb33e1b6e5fc2d0a96c8d63cc4ca2a0a90dd885b33000a9dfb0f3442bbb47`
- `/root/ops/lanjie-k1-supervision-20261206/common.py`：`d963eb0e79908978be46c9e336b25d5d6eb8edca193e3bff0544107c6d5b2ba4`
- `/root/ops/lanjie-k1-supervision-20261206/case-memory-source-scope.json`：`9dfdf768f936b3968ac402ecf03f0e7ee55fa2e5c096d41556e91dc21d42b335`
- `/root/ops/lanjie-k1-supervision-20261206/governance-20261206/test_case_memory.py`：`1bbb893023cd21767f10239cf5ec29b59a4d12bc9dae28affa97a4397318b23d`
- `/etc/systemd/system/lanjie-k1-case-memory.service`：`71d17c3bfdf0b251b39b050220d6ec405d97dbdbd5c68faf16b3356cbc59bd0e`
- `/etc/systemd/system/lanjie-k1-case-memory.timer`：`8aa7007ce9d7047cd8cb31a2df6bddb7d753811d6d5707db8707223242db3b00`
- `/etc/systemd/system/lanjie-k1-case-memory-integrity.service`：`5b4ccc17234bf095769b65b8ce0520ff138d3f34995fdb18bd181a2ca3df23c4`
- `/etc/systemd/system/lanjie-k1-case-memory-integrity.timer`：`5f827340624ad58fbe5201261dd80bbe2892d16ae02be776407d394037e5c7dd`

参考仓库：`git@github.com:yyssp/sub2api-kiro.git`，分支`2ue`。规则治理候选位于`openspec/changes/lanjie-k1-rule-transfer/governance/`；案例采集已独立启用，不能据此认为候选规则发布门禁已启用。
