# AyinOS Checkpoint v0.1 独立源码审计

审计基线为 `b1b6209c3a86a758c2881edc876df9625cdf6ecf`。开始和结束时 Git 工作树均干净。本次只读取仓库，没有运行会创建数据库、缓存、临时工作树或构建产物的测试，没有查询或操作现役服务。下文的失效场景来自源码控制流分析。历史测试结果沿用仓库记录，并与本次静态判断分开标注。

## 第一部分　Checkpoint v0.1 代码质量

**总体评级：离线垂直闭环 B，作为可复用控制内核 C，生产放行暂缓。** 收件幂等、动作预算冻结、未知结果对账、归档纠错和出口隐私复核都有实质实现。最影响评级的是两个跨模块断点：验证门禁没有约束成功交付，状态页依赖本应可以降级的遥测库。两个断点都能与现有绿测同时成立。此前交接明确把结论限定在隔离检查点，也明确保留了真实租户、物理故障域和生产验收边界。[历史验收记录](https://github.com/AYin-Z/AyinOS/blob/a7a4776bb6c5f18f5384f6d9a6eba2c35ea09f3b/docs/project/status.md#L12) · [原设计验收目标](astra-design-review-v0.1.md#L115)

### 已有证据能支持什么

| 检查面 | 可以计入健康度的证据 | 证据边界 |
|---|---|---|
| 控制账本 | `Prepare` 将业务键、参数冲突检查、预算预留和动作插入放在同一事务。`ClaimDispatch` 在外呼前持久认领并重查已绑定的会话和运行代次。`Resolve` 将终态与预算结算一起提交。 | 对账路径只查询原业务键。调用方仍须区分“本次 API 没报错”和“动作已取得确认回执”。见 `packages/axis/ledger.go:83,179,194,241`、`packages/axis/dispatch.go:Dispatch,Reconcile`。 |
| 收件与交付 | 飞书投递身份、消息身份、正文和月度预留一起提交。跨库建任务使用稳定命令键。模拟提供方持久保存每个动作的唯一回执。人工验收检查身份种类、任务所有者和最新运行的交付物。 | `AuthenticatedIdentity` 的可信输入来自协调方。指南明确说明真实接收器待联调，三张 Wave 0 单也确实保留了独立签署位。见 `adapters/feishu/inbox.go:Receive,Book`、`packages/vessel/local.go:Execute`、`packages/axis/completion.go:Accept`、`packages/axis/identity.go:AuthenticatedIdentity`、`docs/guide/feishu-setup-guide.md:3`、`docs/guide/wave0-confirmations.md:3`。 |
| 记忆与披露 | 同版本异内容报冲突，纠错必须能找到目标。投影查询检查同来源谱系的历史隐私级别。项目回包从持久绑定取得空间，混合可见与不可见引用时整包失败。 | 已有反例覆盖“旧私有内容改标公开”和“公开记录后来出现私有纠错”。这是值得保留的出口级测试。见 `packages/strata/strata.go:Put`、`packages/strata/projection.go:visible`、`packages/vessel/projection.go:payload`、`packages/web/project.go:ProjectReply`、`packages/web/security_test.go:TestProjectAndCloudDisclosure`、`packages/web/offline_test.go`。 |
| 灾备与抑制风暴 | 有真实子进程强杀、SQLite 满页错误、CAS 发布中断、损坏原件校验、空目录恢复，以及同一故障并发准入与重开测试。历史记录给出了恢复子进程峰值 RSS。 | 测试限定了页数、夹具和故障注入点。`docs/project/status.md:21` 对全盘耗尽、断电和独立介质的保留是准确的。见 `tests/resilience/process_test.go:TestHotHandoff`、`pressure_test.go:21,98`、`recovery_test.go:45`、`tests/resilience/README.md:21`、`packages/lens/faults_test.go:TestFaultStorm`。 |

### 分级问题清单

P0 阻断对应能力的放行。P1 会在正常重试、并发、恢复或组件故障下造成错误行为。P2 主要影响验证可信度、可维护性或交付表述。

| 编号 | 位置 | 真实问题 | 失效场景 | 可执行修复与验收 |
|---|---|---|---|---|
| **P0-01** | `packages/axis/gate.go:PassGate`、`ledger.go:42`、`completion.go:CompleteRun`、`baseline_test.go:333,383`、`packages/web/offline_test.go` | 五道门禁只按 `task` 计数。门禁表没有任务外键，独立审查只比较调用方给出的两个字符串。成功结算和生成交付物均不读取门禁。 | 对一条无未结动作的运行，调用方可跳过五道门禁，直接提交非空产物及实际用量，任务进入待人工验收。现有垂直测试主动按顺序调用，单独的门禁测试也会通过。 | 为**要求这套门禁的运行**固定门禁策略、运行代次和候选产物摘要。由可信执行身份记录结果，在成功交付事务内核对同一候选的完整证据。覆盖缺一步、错产物、旧运行、自审四个拒绝用例。保留停止结算独立路径。 |
| **P1-01** | `packages/axis/dispatch.go:Dispatch,rejectPending`、`ledger.go:ClaimDispatch` | 错误 epoch 或 grant 会撤销仍有效的 pending 动作并释放预留。`rejectPending` 只按业务键和状态更新。 | 延迟到达的旧派发调用先于合法调用执行，新调用看到 rejected，原本批准的工作永久丢失。 | 请求不匹配时返回明确的拒绝结果。将撤销独立为需要权威当前状态和预期 revision 的操作。测试两个调用的两种到达顺序及最终余额。 |
| **P1-02** | `packages/axis/dispatch.go:Dispatch,Reconcile`、`packages/vessel/local.go:Query` | 提供方返回空回执且无错误时，`Dispatch` 可以将动作记为 unknown 并向调用方返回 `nil`。对账查无回执也返回 `nil`。未获批准时同样可能返回 `nil`。 | 协调方仅依据返回值推进流程，无法区分未执行、等待对账和已确认。库内状态仍保守，但 API 抹去了调用方需要的差别。 | 返回结构化结果，如 `not_claimed / awaiting_receipt / confirmed`，保留数据库或传输错误。测试三条路径的返回值、状态、冻结额和外呼次数。 |
| **P1-03** | `packages/strata/strata.go:Open` | 首次绑定数据库域采用无唯一约束的 `metadata` 表，先查、后插，跨连接没有原子性。 | 两个进程同时首次打开同一空库，分别要求 user 和 system。二者都可能读到空表并分别成功插入。各自句柄随后按自己的域写同一个库。 | 使用固定主键单例行，在写事务内插入或读取并比较域。迁移发现历史多行异域时停止打开。用两个独立连接竞争首次打开，断言恰有一个域成功。 |
| **P1-04** | `packages/strata/strata.go:VerifyReplica,Status`、`packages/strata/strata_test.go:TestRecordsAndReceipts`、`docs/specs/03-sensory-envelope-and-memory.md` 第 3 条 | 独立故障域由调用方传入的两个字符串决定。检查不同文件与字节摘要可以证明有第二份内容，但同盘两个文件即可获最高回执。测试恰好用同一个临时目录里的文件证明成功。副本列表还采用事务外读、整列覆盖写。 | 同盘失效会同时失去两份数据。另有两个并发验真都读到旧列表，后写者抹掉先写的证明。 | 从已登记存储目标解析故障域，未核实的目标最多记录“第二位置已验字节”。副本按对象和存储目标建唯一行，事务内追加。分别验收同域拒升档、异域升档、双连接并发保留两条证明。 |
| **P1-05** | `packages/web/status.go:PrepareReference,Status.ServeHTTP`、`packages/lens/lens.go:Put,Get`、`packages/web/offline_test.go` | `PrepareReference` 先提交 Axis 动作，再写 Lens 引用关系。状态页必须读到该 trace 才能解析引用。Lens 名义上是遥测库，却成为交付状态的必需索引。 | Lens 满盘时函数报错，但 Axis 已有 pending 动作和冻结额。Lens 丢失时，权威动作、回执、公开原件均完好，状态页仍返回 503。相同请求重试有补写路径，但没有独立恢复入口。 | 在 Axis 准备动作的事务里绑定前序查询动作 ID 和引用摘要。状态页从权威绑定取引用，并保留最后一跳的隐私复核。Lens 写入可重放。注入 Lens 不可写和丢库，分别验证无孤立预留、状态可读、私有纠错仍拒绝展示。 |
| **P1-06** | `tests/resilience/recovery_test.go:183` 的 `restoreFiles`、`docs/specs/04-storage-and-recovery-manifest.md` | 演练先验摘要再直接写最终目录，之后才在目标库应用撤销、重建搜索并清理空闲页。固定 generation、水位和已删对象来自测试常量。 | 若复制成功后、撤销完成前中断，目标目录已非空，下次恢复被拒；目录中可能仍有待撤销内容。现有“坏摘要时目录仍空”的断言覆盖不到这个窗口。问题限于恢复器的复用与交付承诺，当前实现位于测试代码。 | 用私有 staging 目录组装并应用撤销，完整校验、持久化后一次发布。通过传参生成第二份清单和不同撤销项。在复制后、撤销前、发布前三处中断并重入，最终可见目录只允许旧完整版本或新完整版本。 |
| **P2-01** | `packages/axis/handoff.go:validInventory,InventoryHandoff,TakeOver`、`docs/specs/02-session-handoff.md` 第 2–4 步 | 清单检查要求非空字段，接管检查两次序列化结果相等。遗漏真实在途动作的两份相同清单也满足条件。反过来，相同集合只改变顺序就会被拒绝。 | 协调方遗漏一个 unknown 动作仍能完成交接；两个执行器以不同遍历顺序盘点则会误报不一致。 | 从权威会话动作表生成或核对动作集合，以稳定键排序并拒绝重复项。进程和文件证据显式标记其核验来源。测漏项、重复项、纯换序和内容变化。 |
| **P2-02** | `packages/lens/lens.go:Put`、`packages/lens/lens_test.go:TestTracePersists`、`packages/lens/faults.go:AdmitFault`、`docs/audits/astra-design-review-v0.1.md:117` | 故障准入表有次数和窗口上限，普通 trace 的 `Detail` 则为无长度和结构限制的字符串，测试还要求原样重开读回。元数据约束只存在于部分生产者。 | 新生产者将长错误正文写进 Lens，接口接受并保留，既扩大数据暴露面，也破坏容量预期。 | 给新写入限定域、字段和字节上限，为现有旧引用格式保留只读兼容。测试超限拒绝和既有记录可读。在移走 P1-05 的权威依赖后再实施留存清理。 |
| **P2-03** | `tests/conformance/main.go:classify`、`tests/conformance/runner.py:classify`、`ops/scripts/check_repo.py:check_schema,check_conformance`、`ops/scripts/run_go_tests.py:discover_go_modules` | 跨语言门禁比较两份夹具分类器，Go 分类器不调用业务包。另一个模块门禁只要求至少找到一个模块，多个 `--module` 参数中有拼错的路径可被静默忽略。 | 修改 Strata 真实回执语义而保留分类器，跨语言项依旧绿。指定一个正确和一个不存在的模块，也可报告所发现模块全部通过。 | 保留参考分类器，增加生产 API 对同一批样例的适配测试。模块发现后检查“请求集合减发现集合”为空。把 `check_repo.py` 的关键 `assert` 换成显式失败，避免 Python 优化模式移除检查。 |
| **P2-04** | `docs/guide/README.md:26`、`docs/project/status.md:18,20,21`、`ops/ayin-forge/worker.py:149` | 人类导览用现在时描述“工蜂在操作系统层碰不到内核和发布钥匙”。现有可写工蜂获准写工作树并额外访问共享 Git 目录，本仓证据无法支持这一隔离承诺。 | 只读导览的人可能把目标架构当作已有控制，并据此同意启用自主维护。飞书手册和 Wave 0 单对待验证状态的表述反而更准确。 | 在该行区分已验证的故障限流、尚待实现的受保护路径与发布隔离，链接到对应验收证据。保留三张独立确认单及真实租户待联调状态。 |

**两个容易误判的边界。** 旧 `Approve` 确实允许受信调用方在库外完成 L0/L1 策略校验，这是冻结规范明示的兼容入口；不能仅凭函数导出就判定已存在外部越权。另一方面，`PassGate` 和成功交付之间没有消费关系，是代码可以直接证实的控制缺口。类似地，预算超支后冻结新预留是明确实现的保守行为；本次没有把它直接定性为记账错误。见 `docs/specs/01-auth-and-action-ledger.md` 的“M4-1 离线执行边界”、`packages/axis/ledger.go:108,163`、`packages/axis/run.go:startRun`、`packages/axis/completion.go:CompleteRun`。

### 可派发的业务修复包

以下四包的**文件写域互斥**。涉及 P0 的补丁可在隔离工作树制作，保护策略和独立复审通过后再决定合入。共享 `status.md`、`CHANGELOG.md` 由集成人在验收后一次更新，避免每个工蜂争写同一文件。

| 意图 | 唯一写域 | 交付验收 |
|---|---|---|
| **A．控制账本门禁、派发结果与权威引用绑定** | `packages/axis/**` | P0-01、P1-01、P1-02，以及 P1-05 所需的原子准备与查询接口。缺门禁不能交付，错误调用不能撤销合法动作，空回执不会被返回为已确认。基线测试走公开入口。 |
| **B．归档域绑定与副本证明** | `packages/strata/**` | P1-03、P1-04。使用独立数据库连接验竞争，第二位置与独立故障域具有不同验收结果，并发不丢证明。 |
| **C．状态读取与遥测降级** | `packages/web/**`、`packages/lens/**` | 依赖 A 的接口。完成 P1-05、P2-02，加入 Lens 丢库、旧记录兼容、私有纠错三组测试。 |
| **D．恢复发布与门禁真实性** | `tests/resilience/**`、`tests/conformance/**`、`ops/scripts/**` | 完成 P1-06、P2-03。演练中断后可安全重入，生产实现与参考样例对照，未知模块必失败。 |

## 第二部分　ayin-forge 架构与 v0.4 最小闭环

**总体评级：人工监督下的离线编排原型 C；自主修改并合入 AyinOS 或 Forge 自身，F0 阻断。** 当前最优先修复的是 `verified` 的含义。它可以来自真实候选合入，也可以来自无关合入后一次宽泛测试，或者直接来自状态修改接口。图谱再精确，也只能展示这三个入口写下的同一个词。见 `ops/ayin-forge/autopilot.py:189,309`、`store.py:868`、`server.py:135,312`、`cli.py:92`。

以下 Forge 路径均相对于 `ops/ayin-forge/`。

### F0 / F1 / F2 设计问题

| 编号 | 位置 | 失效场景与影响 | 修复判据 |
|---|---|---|---|
| **F0-01　验收可脱离候选** | `autopilot.py:309,360`、`store.py:868`、`server.py:135,312`、`cli.py:92`、`tests/test_forge.py:364,419` | 任一意图合入后会扫描目标范围内所有 blocked 项，在主仓重跑各自命令。只要测试本来就绿，未交付、未关联修复的意图也可升为 verified、解锁下游并清理工作树。测试明确期待这种晋级。通用状态入口还允许直接填写 verified。 | verified 只能由绑定候选、目标完整 SHA、门禁证明与集成回执的内部操作产生。无关合入、旧证明和人工改状态均不能解锁依赖。 |
| **F0-02　提交早于脱敏，拒绝诊断又携带命中值** | `autopilot.py:41,97,189`、`../scripts/check_repo.py:check_redaction`、`../../docs/project/status.md:18` | 自动集成先 `add -A` 和 commit，再扫描末态变更；Go 同步还可能额外提交。即使末态干净，中间提交也可能带入敏感内容。Forge 扫描器把命中地址或匹配前缀写进问题描述，后续可进入事实与 Planner 输入。 | 在可信集成器中先审候选索引，再生成唯一可发布提交。诊断只含规则、路径、行号。拒绝时目标引用及发布候选引用均不前进；针对中间提交、超大文件和不可解码文件有明确处理。 |
| **F0-03　宿主验证权限和自修改边界过宽** | `planner.py:apply_planner_mutation`、`autopilot.py:189,309`、`worker.py:149,313`、`server.py:forge_upsert_intent` | Planner 可提供验证命令，集成器通过宿主 shell 和继承环境执行；空命令会跳过候选验证。可写工蜂另获共享 Git 目录访问权。工作树隔离不足以约束发布引用、门禁实现和自维护控制面。 | 意图引用由受信版本定义的 `gate_id`。候选代码和测试在无个人凭据的隔离环境运行。工蜂只输出候选差异，集成器独占目标引用写权。受保护路径的修改转人工独立审批。 |
| **F0-04　多提交合入不原子** | `autopilot.py:189` 的 `verify_and_integrate_intent`，特别是逐提交 `cherry-pick` 循环 | 候选在旧树上验证。第一笔提交成功、第二笔冲突时，abort 只撤销当前冲突，主干保留第一笔，函数返回失败。干净主仓检查也没有锁定检查后的目标 SHA。 | 在当前目标 SHA 的隔离集成树上生成一个 squash 候选，测试该精确候选，比较并交换目标引用。后半段冲突或目标前移时，目标不留下部分提交。 |
| **F1-01　进程先启动，运行权后登记** | `worker.py:dispatch_worker`、`store.py:950,986`、`autopilot.py:360` | wrapper 可能在 `create_worker_run` 前结束；`finish_worker_run` 查无记录直接返回，随后登记出永久 running 的任务。两个调度器还可从同一 ready 快照重复派发，迟到的旧 run 能把新 run 的意图改成 verifying 或 failed。 | 事务内先认领并创建 starting 记录，绑定 `active_run_id`，再启动进程。回调按 run ID 幂等结算，数据库强制每意图至多一个活跃运行。 |
| **F1-02　Daemon PID 不能证明所有权** | `autopilot.py:537,595,608`、`worker.py:is_pid_alive` | 父进程先启动 daemon，再写 running，子进程可能先读到 paused 而退出。并发 start 可生成双实例。旧 tick 末尾还可用先前读到的 running 覆盖刚提交的 pausing。现存活 PID 也不代表已加载新版本。 | 持久 generation 加单实例锁。先认领代次再启动，循环写状态带代次比较。暂停为持久期望状态，旧 tick 不得覆写。版本更新先排空再换代，并验证运行版本。 |
| **F1-03　工作树基线与作用域不稳定** | `worker.py:28,38,92,107,195`、`autopilot.py:146,189` | 新工作树从仓库当前 HEAD 创建，派发未透传配置目标分支。脏树和实质 rebase 冲突可返回旧基线继续工作。slug 截断可能碰撞，复用已有目录只检查 `.git` 存在。共享文档冲突有硬重置特例，混合代码变更也能携带共享文件。 | 按意图稳定唯一 ID、仓库身份、分支和完整 SHA 验明工作树。脏树或实质冲突置 blocked 并保留现场。集成时校验净差异完整路径集合，共享文件由指定集成人维护。 |
| **F1-04　树、依赖与状态没有共同规则** | `store.py:80,101,733`、`planner.py:163`、`tests/test_forge.py:281` | ready 仅看 `depends_on`；父子关系不约束父子谁能运行。新子项可另选域、阶段、门禁。只有验证命令为空才继承。未知依赖被过滤，批内指向后声明节点的边也会消失。 | 区分 subtask 和 repair；父项拆解时停止派工，修复时冻结失败基线。整批先解析 ID 与边，再统一验环、验继承并提交；未知端点应使整批失败。 |
| **F1-05　Planner 护栏按单个 ID 计数** | `planner.py:114,163,305`、`store.py:1159,1314` | 已有一层深度、每父两子、重排五次等限制，值得保留。但无父的新根可绕开同一目标的总预算。逐项调用 store 会分段提交，后半失败后重放可重复追加事实。 | Planner 使用绑定目标、源事件和图 revision 的幂等 patch。限制每目标累计运行与修复次数，将整包写入、事实和预算消耗置于同一事务。 |
| **F1-06　运行环境与依赖同步结果不一致** | `autopilot.py:68,97,189`、`worker.py:313`、`../scripts/run_go_tests.py:find_go_binary` | 集成验证显式补 Go snap 路径，实际工蜂直接继承环境。`go mod tidy` 忽略退出码，随后仍可能提交部分变更。两侧失败原因可能不同。 | worker 和 verifier 共享受限工具链解析；记录版本与结果。依赖变更显式声明，tidy 失败停止集成，仅允许登记的模块文件发生变化。 |
| **F2-01　阶段与跨阶段依赖在图上失真** | `store.py:80,147,685`、`ui/src/graphBuilder.ts:224`、`ui/src/types.ts:191` | 阶段由意图字符串聚合，空阶段消失；绘图只挑同阶段依赖。展开所有节点仍可能看不到跨阶段阻塞源，折叠后根节点的星型边更容易被理解为真实推进关系。 | Stage 持久化并有稳定 ID。先生成完整关系图，再做折叠投影；隐藏端点投影到阶段并保留关系数。全展开时逐条显示跨阶段依赖。 |
| **F2-02　历史事实被当作当前阻塞原因** | `store.py:126,906,1352`、`ui/src/graphBuilder.ts:74,224`、`ui/src/types.ts:76,155`、`ui/src/nodes.tsx:42` | blocker/hint 没有解决状态；图从 `recent_facts` 构建。较旧但活跃的 blocker 可以离开最近窗口，已修复的 blocker 仍能画成阻断边。 | 为 blocker/hint 增加 active/resolved、解决依据和时间。快照单独返回全部活跃阻塞，历史事实分页。仅 active blocker 参与阻断渲染。 |

### 可交给 `gpt-6.2-sol` 的 v0.4 蓝图

**最小交付目标**：给定一个父意图、两个并行子项和一个失败修复，系统能回答“谁有权运行、基于哪个提交、可以改哪些文件、何种证据允许合入、何时解锁下游”。一次无关合入、重启、重复回调或图谱折叠都不能改变这些答案。以下是拟议契约，需按项目规则审定后施工。

#### 1. 数据迁移与唯一写入口

沿用 SQLite 和现有 `intent_deps`，在 `store.py:_migrate_schema` 中进行版本化、可重复迁移。迁移应在调度暂停且旧进程退出后执行。依据见 `store.py:70–175,520,733,950`。

| 对象 | 最小变更 |
|---|---|
| `stages` | `id PRIMARY KEY, title, sort_order`。从现有 milestone 去重回填，保留未知名称。`intents.stage_id` 外键联入。阶段状态由成员及门禁推导，避免两处可写。 |
| `intents` | 增加 `relation_kind(root/subtask/repair)`、`revision`、`active_run_id`、`superseded_by`、`gate_id`、`candidate_sha`。加入 `decomposed`、`superseded` 状态。`parent_intent_id` 只表达分解或修复归属，`intent_deps` 只表达先决条件。 |
| `intent_scopes` | `(intent_id, repo_relative_path)` 联合主键。路径归一化，按目录段匹配，拒绝根外路径。每个可派工项必须有非空范围；旧意图缺范围时只能查看或等待补录。 |
| `worker_runs` | 保存 `intent_revision, target_ref, base_sha, candidate_sha, generation, status`。对 `starting/running` 建按 intent 唯一的部分索引。完整 SHA 参与比较，短 SHA 只供显示。 |
| `gate_receipts` | `intent_id, revision, candidate_sha, target_base_sha, gate_id, result, evidence_ref, integrated_sha`。唯一约束绑定意图版本、候选、目标基线及门禁。验收状态由可信集成器消费成功回执。 |
| `facts` | 新增 `lifecycle, resolved_at, resolved_by_ref`。blocker/hint 有 active/resolved；历史测试证明保持不可变。旧 blocker 若没有解决证据，迁移后显示“待复核”，不凭旧文本推断阻塞或解决。 |
| `autopilot_state` 与 `planner_patches` | 前者增加 `generation, desired_state, running_revision`。后者持久化唯一 `event_id`、`expected_graph_revision` 和执行结果，以支持重放同一结果。 |

旧 verified 记录保留为历史完成记录，标明 `legacy` 证据来源。禁止批量伪造 gate receipt；旧记录若要授权新的保护性合入，再针对当前候选补验。旧子项缺少可靠的 subtask/repair 来源时，进入待分类队列。见 `store.py:520,685,868`、`tests/test_forge.py:281,364`。

#### 2. 状态迁移与继承矩阵

机器迁移统一由 store 的事务方法执行。CLI、MCP、UI 和 daemon 共享入口，删除通用接口直接授予 verified 的能力。见 `store.py:733,868,986`、`server.py:135,312`、`cli.py:92`。

| 事件 | 状态与原子条件 |
|---|---|
| 正常派工 | `queued → ready` 要求真实先决项满足、作用域和 gate 已确定。`ready → running` 时同事务校验 revision、认领 scope、创建 starting run 并绑定 `active_run_id`。启动失败由该 run 结算。 |
| 正常交付 | 当前 run 成功只到 `verifying`。在目标基线上验证候选、取得集成回执后才到 `verified`。迟到回调只归档到自己的 run。 |
| 拆解 | 无活跃 run 的父项进入 `decomposed`，子项及边同事务创建。父项停止派工。全部必要子项交付后，父项进入 `verifying`，聚合候选还须过父 gate。依赖父项的下游继续等待。 |
| 修复 | `failed/blocked` 父项绑定失败候选和失败 gate，创建 repair。修复成功触发**该父项**重验。父门禁通过后再解决关联 blocker。无关合入不触发晋级。 |
| 替代 | `superseded` 必须有显式替代项、理由且无活跃 run。下游边在同一事务中明确改接并重新验环；未改接的边保持阻塞。历史状态仍可查询。 |

| 继承项 | `subtask` 并行拆解 | `repair` 失败修复 |
|---|---|---|
| 阶段、域与范围 | 默认继承父阶段与域。子范围必须是父范围子集，并行项范围不得重叠。 | 继承父阶段、域与受影响范围；扩域须显式重规划。 |
| 工作树基线 | 从拆解时冻结的父基线分别创建隔离树，在集成时适配最新目标。 | 从失败候选完整 SHA 建树，保留原候选与失败证据。若没有可恢复候选，先阻塞并说明原因。 |
| 门禁 | 子 gate 可以更窄，父 gate 始终保留，最后验聚合结果。 | 强制重跑失败 gate 和父级必需 gate，修复项不能自行降级。 |
| 依赖与预算 | 继承适用的外部先决项，兄弟顺序用显式依赖表示。全部子项共用目标总预算。 | 等待失败候选和诊断证据就绪，不依赖“父项 verified”。重试计入同一父目标预算。 |

这些规则直接取代 `planner.py:163` 的字符串继承和 `autopilot.py:309` 的全局 blocked 重验。

#### 3. 集成、进程与带外自维护

1. **把候选生成和发布分开。** Worker 在登记的基线和范围内生成候选。可信集成器在隔离树检查全部变更路径与索引、执行脱敏、生成单一 squash 候选，再运行固定 gate。发布端比较目标完整 SHA 并原子更新。目标前移时重新组装、重验。Git 更新与 SQLite 回执之间使用持久的待集成记录；崩溃重开先按目标 SHA 对账，再决定补写回执或重新验证。见 `autopilot.py:97,189`、`worker.py:28,107,149`。
2. **把 daemon 期望状态和观察状态分开。** `start` 先认领 generation，子进程取得单实例锁并回报自身版本。`pause` 只写期望状态，派发前再次读取。更新版本时停止新派发，等待在途 run 收尾，再由新版本认领下一代。工作树和日志只在集成回执持久化后清理。见 `autopilot.py:360,537,595,608`、`worker.py:dispatch_worker`。
3. **保留最小 OOB 权限边界。** 给 Forge 自身、门禁定义、审批策略、发布入口及不可变内核登记保护路径。普通工蜂可提交审查候选，保护路径的合入由独立身份批准；候选不能修改本次评判自己的 gate。执行器使用固定工具链、受限环境和独立工作目录，发布器持有唯一目标引用写权。保留上一可启动版本及数据库迁移前备份，并以隔离恢复验证退回方式。见 `worker.py:149,313`、`autopilot.py:189`、仓库 `AGENTS.md` 第 1.3、4 节。
4. **让 Planner 只提议可枚举操作。** 输入包包括目标预算、当前 revision、未解决 blocker、失败候选和允许范围；输出限定为拆解、修复、重排、解决提示等类型化操作。禁止 Planner 自行增加根目标、授予 verified 或引入宿主 shell 门禁。按 `event_id` 去重，整批验证并事务提交；预算耗尽后暂停并展示最后一个具体阻塞原因。见 `planner.py:114,163,305`、`store.py:1159,1314`。

#### 4. 后端接口与图谱

- **命令接口**：以 `transition_intent(id, expected_revision, operation)`、`apply_plan(event_id, expected_graph_revision, patch)`、`resolve_fact(id, evidence_ref)` 取代任意状态写入。`claim_run`、`finish_run`、`commit_integration` 仅供对应执行角色。CLI 与两套 MCP/UI 状态入口同时切换，否则旧入口仍能绕过新状态机。见 `server.py:100,135,176,312`、`cli.py:31,92`、`store.py:868,950,986`。
- **查询接口**：快照返回 `stages`、`intents`、完整类型化关系、活跃 blocker 和 `graph_revision`。详情返回运行基线、失败候选、继承来源、门禁回执及历史证据。最近事实流继续用于活动列表。见 `store.py:1063,1352`、`server.py:65,283,294`、`ui/src/types.ts:26,76,107`。
- **图谱渲染**：`graphBuilder.ts:224` 分两遍生成节点和边，去掉同阶段筛选。分别渲染 `contains / decomposes / repairs / depends / supersedes / blocks / proves`。折叠时将边端点投影到可见祖先，按两端和类型聚合并显示计数；展开后恢复真实端点。`edges.tsx:40` 负责方向和语义，`nodes.tsx:42` 展示状态与证据新鲜度，`main.tsx:AyinForgeApp` 的详情面板列出阻塞源与可执行操作。阶段折叠不改变调度数据。
- **验收夹具**：至少包含两个跨阶段依赖、两个兄弟子项、一个 repair、一个已解决 blocker、一个没有意图的阶段。断言完整图边集合、折叠后的聚合计数、展开还原和活动阻塞列表。现有 UI 资源测试主要检查工具注册及资源元数据，应保留并另补图语义测试。见 `tests/test_forge.py:425`、`ui/src/graphBuilder.ts:224`、`ui/src/types.ts:155`。

**建议施工顺序为验收授权与原子集成 → 运行认领与 daemon 代次 → 父子继承与 Planner → 图谱。** 第一批验收应故意让第二个候选提交冲突、让旧 worker 延迟回调、让无关意图在主干测试全绿，并在 Git 发布后、数据库回执前中断。四种情况下都能保住目标树、运行归属和交付证据，才有依据授权更高程度的自治。对应切入点为 `autopilot.py:189,309,360`、`worker.py:dispatch_worker`、`store.py:986`、`tests/test_forge.py:138,364`。

本报告由只读 `gpt-6.2-astra` 独立审计产出并归档于 `docs/audits/astra-v0.1-code-and-forge-review.md`，供人工审阅及后续 `ayin-forge` v0.4 改造与 v0.1 缺陷修复派单使用。