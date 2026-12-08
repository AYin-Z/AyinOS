# Axis 控制账本

每个账本使用独立的 SQLite WAL 文件。动作预留和运行预留分别计账。提供方回执结算动作，取得运行终结与费用证据后才结算运行。成功交付等待任务所有者验收，超额支出冻结新的预留。

协调方加载版本化策略后调用 `ApplyPolicy`。L0 可自动批准，L1 要求主体与意图摘要命中授权，L2 要求可信身份层核验策略所有者。旧接口 `Approve` 供已完成策略校验的 L0/L1 调用方使用。验收与 L2 决策使用可信会话身份，网页内容发起的动作按 L2 处理。派发按业务键竞争一次写权，独占启动时调用 `RecoverUncertain`，再通过原业务键查询提供方。

会话交接持久记录盘点、收权和接管。调用方负责验证收权与接管凭证。独立的 `CheckWriter` 检查与外部系统写入之间需要宿主侧写权隔离。

运行 `python3 ops/scripts/run_go_tests.py --module packages/axis` 执行 vet 和竞态检测。基线使用临时数据库、合成提供方和独立进程中断，无需连接现役服务。

要求五道门禁的任务由可信协调方调用 `StartGatedRun`。候选摘要使用 `ArtifactDigest` 对最终传入 `CompleteRun` 的交付内容计算 SHA-256。启动事务固定摘要、运行代次和已认证的执行者身份。协调方将返回的 `GateTarget` 交给各阶段，按 review、test、build、publish、verify 顺序用已认证身份调用 `PassRunGate`。成功结算与交付记录共用事务，结算前核查五条证据。已验证停止使用独立的结算路径。原有 `StartRun` 和 `PassGate` 继续服务现有调用方，历史任务级记录仅供观察。

新调用方使用 `DispatchWithResult` 和 `ReconcileWithResult`。结果状态为 `not_claimed`、`awaiting_receipt`、`confirmed` 或 `rejected`，同时返回数据库和传输错误。`confirmed` 携带已持久化的回执。派发凭据不匹配返回 `ErrDispatchCredentials`，预留仍归原动作。可信协调方可用 `Get` 读出的动作 revision 调用 `RevokePending`，以事务撤销仍处于 pending 的同一版本并释放预留。

交接以业务键核对会话的 pending、dispatched 和 unknown 动作。进程按引用、文件按路径核对，来源记录为执行方观测。三类清单按键排序并拒绝重复项。动作在接管前结算时，可以重新调用 `InventoryHandoff` 刷新动作清单，进程和文件证据仍须匹配原盘点。

引用动作使用 `PrepareWithReference`，传入 `ReferenceBinding{QueryActionID, Digest}`。摘要须与动作的 `Hash` 一致，查询动作须是同一运行内已确认的 L1 本地查询。引用、动作和预算一起提交，可按准备后的动作 ID 调用 `GetReferenceBinding` 读回。需要展示引用的调用方仍负责在读取数据时复核可见性。

### v0.2 单写者内核

Linux 装配层用 `OpenKernel(KernelOptions{Profile: ..., DataDir: ...})` 打开目录下的 `axis.db`，退出时调用 `Close`。同一目录只允许一个 Kernel 持有派发权。旧版 `Open(path)` 与新版入口共用事务化迁移。历史 Run 在 `v2_runs` 沿用原 ID，投影至隔离空间 `system:legacy`，污点为 3，无授权。旧运行、预算与未决回执仍通过原账本接口对账。

Eval、Demo 和 PrivateBench 要求启动器提供私有空目录。部署自定义生产路径时，将其列入 `ProductionRoots`。装配层按 `Profile().Capabilities()` 配置适配器并落实网络、凭据及挂载隔离。PrivateBench 内核库仅驻内存。

`EvaluateSpaceACL` 返回指定角色、空间、等级的当前授权和全局 epoch。交付方在共用围栏内复验授权与目的地清关，先调用 `RecordRunInput` 持久化实际来源，再交付字节。`WriteBlackboard` 按已登记来源、显式版本引用和 Run 污点裁决。人工降密由可信传输层验证绑定本次输出与来源版本的 L2 回执，再调用 `PublishDeclassified`。

装配层将 Vessel 选定的租约根传入 `KernelOptions.CgroupRoot`。`ReserveLease` 在该根下持久记录独占 cgroup 路径与 attempt，`ActivateLease` 接收宿主已验证的启动回调。新 S1 预留在同一事务登记 pre-cgroup 标记。挂载准入事务消费该标记，宿主才可创建 cgroup。相同 boot 下只有仍有标记、处于 reserved 且目录确实不存在的租约可直接释放；其余 S1 需要物理清空证明。

`ScanStaleLeases` 只读返回待对账清单，含启动回调丢失的预留记录。宿主按 `PreviousBoot` 区分已重启的机器与同一 boot 内的遗留进程，确认退出和清理后调用 `ReleaseLease`。S1 宿主通过 `RevocationFence` 在 IAM 提交前同步完成相关 cgroup 和挂载清理。

### Sprint 2 编排与接管

`StartOrchestratedRun` 接受 `RunInput` 和 `RunPlan`。内置策略为 `single_agent` 和 `supervisor_dag`。扩展策略通过 `RegisterStrategy` 注册，重启后由装配层重新注册。回调只使用快照时钟、已授权的输入摘要和持久化状态进行计算。返回状态对象的可选 `outcome` 字段取 `succeeded` 或 `failed`。同一事务记录检查点、命令序号、子 Run、等待条件和启动前租约。根 Run 未指定预算时预留 Matter 当前可用余额，子 Run 从父预留中显式领取费用与 Token 子限额。

可信协调方用 `StrategyCommands` 读取已提交命令，以 Run、检查点和序号对账。`DispatchStep` 附带预留租约，宿主确认启动、退出后分别调用 `ActivateLease`、`ReleaseLease`，再以 Step ID 提交 `ApplyStrategyEvent`。子 Run 终结会自动唤醒父策略。门禁决定绑定请求 ID，消息实际投递前由目标表面复核授权和清关。`CancelRunCascade` 返回取消的 Run ID 和仍需清理的租约。宿主据此撤销令牌，核验进程身份并清理，再释放租约。

`DefaultContextPackAssembler.Assemble` 使用受信派发上下文的空间上限、实际 IAM 和 rune 预算，记录包摘要与已交付的黑板版本。Tier 1 放不下时返回 `ErrContextBudget`。Tier 4 按需调用 `ReadContextRef` 复核读取授权并取得不可变句柄，收编的工作树清单支持按 rune 分页。宿主在交付期间仍须遵守原有授权围栏。

`AttachHuman` 使用认证人类身份、当前租约与预期写代次。通过 `Ledger.Prepare` 设置 `Action.Run` 即可在动作预留时绑定 v2 Run，未对账的 unknown 动作会阻止接管。`AdoptWorktree` 接收宿主采集的仓库绝对路径、HEAD、相对文件名与 SHA-256 清单，同时提交 Matter、策略首个检查点和人工黑板版本。
