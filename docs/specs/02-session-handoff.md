# 02 会话交接 v1.0

依据 [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)；[JSON Schema](02-session-handoff.schema.json) 定义交接记录。`session_id` 不变，执行器和单调递增写权代次变更；记录中数组为空表示已盘点且无项，不表示省略盘点。

1. `quiescing`：停止向旧执行器分配新活，已有动作保留原动作身份。
2. `inventoried`：记录在途动作及状态、子进程及状态、脏文件路径与内容哈希；对未知外部结果保留 `unknown`，按[动作账本](01-auth-and-action-ledger.md)对账。哈希描述交接快照，不代表自动覆盖工作文件。
3. `revoked`：权威协调方收回旧代次写权并记录 `revocation_receipt`；未确认收回不得进入下一步。所有写入须校验当前代次，旧执行器恢复也不能继续写。
4. `taken_over`：新执行器核对清单和文件哈希，以更高 `new_epoch` 获取唯一写权，记录 `takeover_receipt`；不一致或收权状态不明时暂停人工处置。

阶段前进须持久化且按上述顺序；崩溃恢复从已确认阶段续行，不因交接重派 unknown 动作。Schema 不证明收权、代次单调性或文件一致性，这些是运行时约束。
