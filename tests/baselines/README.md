# Control core 行为基线

本目录描述迁移时应保持的外部可观察行为，不连接旧系统或真实提供方。全部身份、键与载荷是合成值。`control-core-v0.1-baseline.json` 是测试向量和适配协议，不是已实现的 Go 测试运行器。

## 证据和范围

只读检查的源仓 HEAD 为 `7c7b5470ce259bf75b1616d6bc0ea56fa9487ff4`，版本 `0.2.0-candidate.1`。Audit-1 的 257/257 是其所述历史 release 的隔离运行记录，不是本次运行结果，也不能直接等同于此 HEAD 的测试数。当前 `tests/` 有 12 个 `*.test.ts` 文件；逐行匹配行首的 `test(`/`it(` 得 247 行，匹配任意位置的同类调用文本得到 250 次，可能包含非注册调用或动态注册；这两个静态数字都不是运行时测试数量。本次未运行源测试：其 `verify` 会先在源仓构建 `dist`，测试还依赖 PostgreSQL 等环境，违反只读及不触碰服务的约束。因此无法独立验证本次 HEAD 的运行时总数或 257 项通过。审计数字保留为历史报告，不能宣称本次通过。

源代码线索：`src/application/core.ts` 管理命令收据、CAS、任务、运行、预算和终结；`src/application/actions.ts` 管理动作及执行/对账；`src/application/native.ts` 管理原生回执和费用证据；`src/application/worker.ts` 驱动执行；`src/midplatform/` 管理审批、回调、卡片及审查闸门；`src/storage/` 负责数据库事务和权威锁。`tests/core.test.ts` 覆盖并发、预算、未知结果和崩溃；`tests/midplatform.test.ts` 覆盖审批、审查及恢复；其余协议、升级、个人 beta、工程和 pilot 测试覆盖周边路径。`ops/test_*.py` 是额外 Python 运维测试，不属于 package.json 的 `verify` glob。源仓现有未提交文件与本任务无关，未修改。

P0-2 是迁移目标，并非所有内容都已由旧实现证明：旧动作 prepare 和 run 预算预留并不证明动作、预算及待派发记录在同一个事务中创建。`provenance: target` 标识审计要求的中断场景；`legacy` 表示以源实现或测试为依据的归一化期望，**不代表在本次运行通过**。源引用的行号是定位提示，同文件其余相关实现和测试也需复核。对真实崩溃点、持久化和并发的覆盖不能被纯内存模型替代。

## JSON 与重放契约

顶层为 `schema_version`、`title`、`source_revision`、`semantics` 和 `cases` 数组。每个 case 必须有唯一 `case_id`，以及 `category`、`source_ref`（`legacy:` 指源仓相对路径；`ayinos:` 指本仓路径）、`provenance`、`preconditions`、`command_sequence`、`expected_state`、`expected_errors`、`expected_side_effects`。每个命令是带 `op` 的对象，其他字段为该操作参数。七种 category 分别对应派发锁、幂等、未知、验收、预算、闸门与迁移、恢复。

重放器逐例创建隔离数据库和确定性假提供方；初始条件是局部状态投影，缺省补齐合法授权、匹配的 epoch/revision/generation、所有权和合理预算。`owner` 是具备执行授权的合成主体；`verified_owner` 是同一所有者且经可信身份验证的人；`other_human` 是不同所有者。`service` 是无人工验收资格的主体。`key` 是命令的 `(scope, source, source_event_id, intent_slot)` 合成简写；相同 key 保持同一主体和来源，除非显式变更。`current` artifact 绑定当前任务和目标修订。`reserved`、`spent`、`limit` 单位是抽象整数，不承诺货币硬限额。

`command`、`start`、`stop`、`accept`、`terminal`、`prepare_parallel`、`dispatch`、`dispatch_parallel`、`reconcile` 和 `gate` 表示对应领域操作；`backend` 配置假提供方，`lost_ack` 是调用后丢失回执，`commit_lost_ack` 是已提交但回执丢失，`receipt_then_crash` 是收到回执但本地持久化前崩溃；`missing` 表示查询无证据，`receipt` 为可验证合成回执。`native_completion` 模拟原生完成通知及费用证据。`crash`、`restart`、`recover_delivery` 是故障注入和恢复操作；并行操作必须经屏障实际竞争。`execute_approved` 校验审批绑定后尝试派发。重放器须显式实现每个 op，未知 op 或无法布置前提必须失败，不能跳过。

期望对象按字段做子集精确比较；未列字段不作断言。`expected_errors` 是按顺序发生的领域错误代码；`HTTP_403` 只断言状态码，不假设错误正文。空数组表示没有被测错误，业务方法返回空回执不算错误。副作用计数从该 case 开始计数；`execute_calls`、`query_calls` 统计假提供方，`deliveries`、`local_receipts`、`acceptances` 和 `reservations` 统计持久记录，`same_receipt` / `same_action_id` 比较返回值。多个独立动作和单次 run 的预算并不等同：动作结算本身不释放 run 预算。仅当获得可验证的终结及费用证据时才结算 run；超出预留时记实际费用并冻结后续操作，而非否认已发生的成本。

## M3-1 接入

`packages/axis` 的适配层应加载此 JSON，按上述语义构造一次性存储与假提供方，映射命令至微内核公共接口，记录返回值、状态和持久副作用，再逐字段比较。错误码不同须建立明确的语义映射，不能把所有失败归为通过。并发用真实事务及同步屏障；崩溃用独立进程和可重开的持久存储，针对每个中断点先检查重启前持久状态，再验证不得重复外发。审批身份与闸门如不属于 axis，应由组合适配器提供，缺失能力报告未实现。增加 JSON Schema 和运行器、验证旧备份恢复后的出站冻结，以及补全合法/非法状态矩阵，均是后续工作；本文件不是完整 257 项逐条映射。
