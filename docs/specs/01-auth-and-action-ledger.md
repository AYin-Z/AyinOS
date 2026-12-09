# 01 授权、审批与动作账本 v1.0

依据 [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) 与 [动作审计](../audits/astra-design-review-v0.1.md)。结构见 [JSON Schema](01-auth-and-action-ledger.schema.json)，根对象为一条动作；字段均为合成标识或摘要，不存凭据原文。

`principal` 标识发起主体，`actor_type` 区分 human、agent、service，`source_class` 标识来源；身份由服务端确定，输入文本不得自行声明为人。主任务风险等级：L0 静默放行，L1 对已授权的可逆常规动作自动执行，L2 高影响动作须本人确认。具体白名单和范围由版本化策略决定；维护权限级别是独立字段和策略，不继承主任务等级。

`approval` 保存等级、策略版本和决定；L2 的 approved 必须有经核验的 human `decider`。预留可选 `auth_proof`，将来按 purpose（authorize / accept / release）、目标、清单摘要、nonce、凭据标识和证明绑定；字段存在不代表已验证，更不意味着实钥已接入。验收须由 human 明确完成，不由 agent 代签；`acceptance` 与执行授权、提供方完成回执分别记录，验收绑定结果版本与证据摘要。

`axis` 为动作唯一权威写者：派发前在**同一持久事务**写入稳定 `action_id`、业务幂等键、参数摘要、主体、授权版本、任务代次、预算冻结和 pending 派发记录。相同业务键不同参数摘要必须冲突；相同键相同参数复用原动作，不产生第二笔冻结。批准前不得派发。已派发结果不明转 `unknown`，保留原预算冻结，只按原业务键或提供方回执对账；无法可靠查询则挂起，不盲重试。确认成功或失败后按策略结算或释放预算。Schema 只检查结构，事务原子性、授权、幂等及状态迁移须由实现和一致性测试保证。


## M4-1 离线执行边界

协调方从可信会话构造 `axis.Identity`，传给 `ApplyPolicy` 和 `Accept`。服务身份即使与任务所有者同名也无法通过。旧 `Approve` 仅用于已校验的 L0/L1。协调方将网页内容衍生动作标为 `web-content`，账本将其升为 L2，按动作绑定意图、策略与确认人。缺少可信网页来源标签的调用方需在接入前补齐来源传播。来自 `external-group` 的动作在主账本拒绝，离线外派入口只开放绑定项目的检索与回包。


## v0.2 L2 门登记与决策回执

本地生产方调用 `POST /api/v1/runs/{id}/approval-intents` 时，通过 `step_id` 和 `expected_writer_epoch` 指向准备摘要时的等待门。缺字段返回 400，当前门或代次不匹配返回 409。Axis 在同一事务内匹配门、推进策略并将决定、摘要、主体及应用时间保存在 `l2_approvals`。展示或应用该决定必须复核 Run 的所有输入空间。仅当所有输入与 Matter 同空间时，才向事项黑板追加 `gate_receipt`。

显式代码任务在第一次子进程派发前登记 L2。摘要是字符串数组 `["codex", canonical_repo, task, step_id, decimal_writer_epoch]` 经 Go JSON 编码后的 SHA-256。Axis 在登记时核对计划、展示目标与摘要，在决定事务中验证当前门和来源授权。批准后才预留子进程租约。驳回将运行置为 canceled。中断的已批准尝试按物理退出证据结算。
