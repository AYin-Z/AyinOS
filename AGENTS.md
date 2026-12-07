# AyinOS 唯一开发入口与工程治理纪律

> 本文档是 `/home/ayin/Current_Works/AyinOS` 的工程施工宪法。所有参与规划、设计、重构、编码、审查与运维的 Agent（Antigravity / Codex / DSH / Claude / Hermes 等）及人类协作者必须遵守。

---

## 1. 工程总纲：面向 AyinOS 实际的降熵与收编原则

AyinOS 不是从一张白纸开始的全新单体 App，而是在 `ayin-server`（45 GiB RAM / 16 GB VRAM）上**整合过去数月自发长出的多套重叠控制面、采集器与脚本资产**的个人操作系统工程。因此我们的核心纪律不是空谈软件工程教条，而是用 **Day-1 Ideal（假设今天重造 AyinOS，但带着我们踩过的所有真实坑与全部真实需求）** 作为靶心，通过**安全、渐进、可验证的重构**向理想形态收敛。

### 1.1 开工前硬前置：归拢前项目阶段的散落组件（Pre-Coding Consolidation Gate）

**在向 `packages/` 写入正式核心运行代码之前，必须先完成前项目阶段所有 Ayin 相关散落组件的归拢台账与处置定性**，杜绝一边建新仓、一边继续在旧目录打补丁的双轨分裂：

- **纳入清点归拢的散落资产**：`ayin-control-core`（`/home/ayin/Current_Works/coworking/ayin-control-core`）、`ayin-autoloop`（`/srv/apps/ayin-autoloop` 与 Paseo 混合发布）、`ayin-paseo` 本地补丁与插件、`ayin-portal`、`ayinserver-status-mcp`、`~/.hermes/scripts/` 中 25+ 个非 Hermes 宿主机运维/健康/网络脚本、`hermes-memory-rot-test`、`dsh-memos-plugin`、`/srv/dsh-bridge`、`wemux` 等。
- **每项资产必须落入四类明确归属之一**（登记于 [consolidation-map.md](docs/architecture/consolidation-map.md) 与对应迁移单）：
  1. **收纳重构进本仓**：抽离其已验证的核心原语进入 `AyinOS` 对应模块（如 `ayin-control-core` 的状态机/预算锁/验收门禁、`/srv/dsh-bridge` 的只读白名单原语）；
  2. **独立分仓契约对接**：保持独立仓库与清晰接口（如 `AyinLink` Ring-0 底座、`ayin-wechat`、`ayin-magic`、`Hermesrelay`）；
  3. **降级冻结留档**：切为只读历史参考或隔离归档，不再新增功能；
  4. **验证后正式退役**：迁移调用方并备份确认后停服下线，回收内存与磁盘。

### 1.2 落地到 AyinOS 的七项工程属性

1. **Single Source of Truth（单一权威来源）**  
   进度与交接只在 [docs/project/status.md](docs/project/status.md)；已拍板架构边界只在 [docs/adr/](docs/adr/README.md)；上游组件与资产拓扑只在 `registry/`（外键引用 `/srv/ops/inventory/` 与 `AyinLink`，绝不复制双写）。禁止在 `/home/ayin`、`Current_Works` 顶层或聊天记录里散落平行规范。
2. **Canonical Implementation（唯一标准实现）**  
   同一语义只保留一套标准实现——例如统一事件信封、统一飞书卡片/通知通道、统一 MCP/Skill 注入入口、统一 GPU 租约调度。每次引入标准实现，必须同步规划旧调用方迁移，**禁止让“新内核 + 四套旧控制面”长期并存**。
3. **Deep Modules（深模块，封装复杂度而非造透传壳）**  
   参考 *A Philosophy of Software Design*：比如 `ayin-vessel` 对上只暴露简洁稳定的会话与工具调用接口，把 ACP/CLI 适配、进程托管、Sentinel 替身凭据与跨机路由的脏活全封在内部；绝不为了“分层好看”写一层层只做字段转发的薄包装。
4. **High Cohesion, Low Coupling（高内聚、低耦合、单向依赖）**  
   严格遵守依赖方向：`入口/参谋层 → 微内核（axis/chronos/strata/vessel/lens） → 跨机 ayin-node → Ring-0 AyinLink`。**`AyinLink` 与带外 `Ops Surface` 严禁反向依赖主运行面**；跨模块交互一律走 `docs/specs/` 冻结契约，杜绝共享可变全局状态和循环依赖。
5. **Locality of Change（变更局部性）**  
   新增一个 Harness、接入一种新传感器、或者加一个飞书智囊团 `Envoy` 身份，应当只在一个清晰边界（对应 `adapters/` 或声明式配置）内完成，而不是牵一发动全身去改内核、脚本和 36 个 systemd 单元。
6. **Deletion over Accumulation（删除优于堆砌）**  
   在 45 GiB RAM 宿主机上，**删掉一个僵尸服务或合并两条重复链路，和写出一个新功能同等重要**。审视任何新抽象必须通过 **Deletion Test**：*如果删掉这一层，复杂度是彻底消失了，还是会泄漏到调用方？* 只有真正吸收复杂度的层才保留。
7. **Enforceable Architecture（机器可执行的约束）**  
   不靠口头自觉维持秩序——通过 JSON Schema 校验（`registry/`）、脱敏提交门禁、类型检查、协议一致性测试套（`tests/conformance/`）和 `/srv/ops/scripts/filesystem-check.py` 把架构边界固化为自动化检查。

### 1.3 闭环重构纪律与反模式红线

- **完整闭环要求**：任何治理或重构按 `盘清真实调用方与依赖 → 选总复杂度最低方案 → 建立行为基线/测试 → 完成迁移 → 删除旧实现 → 独立复审与验证 → 补齐防回归约束` 执行；**禁止只建新目录/新抽象而不迁调用方、不清理旧债**。
- **四类反模式禁止**：禁止脱离当前真实需求的过度抽象；禁止无实质收益的目录大搬家；禁止为了省行数牺牲代码可读性；禁止为了表面统一把语义不同的概念强行合并（例如把个人隐私记忆与系统报错日志混进同一张表）。
- **自主推进与停顿门禁**：在已获准的隔离 Worktree 开发或只读审计任务中，可按既定边界连续收敛，无需每小步机械请示；**凡涉及产品方向抉择、重大架构变更、新增常驻服务、或对现役生产服务/数据库执行停启/切流/删除操作，必须停下交由用户明确确认**。
- **先建业务闭环、最后统一安全对抗加固（防上下文污染原则）**：在功能与架构开发阶段（如 `M0–M3`），只需守住不可逆的结构骨架（分库与领域边界、唯一 ID、零密钥入仓、零触碰现役服务），**禁止在写业务功能过程中反复穿插繁琐的安全对抗补丁**以免挤爆 Planner 上下文；等业务垂直闭环跑通后，在独立新上下文（如 `M4`）中统一集中完成安全边界收紧、容灾与红队对抗演练。

### 1.4 双视图文档拓扑：Owner & Architect Decision View vs Agent Engineering View

为同时守住**系统主人的高效决策质量**与**多 Agent 零歧义精准施工**，本仓文件拓扑严格分为两层视图，同源投影、绝不互相打架：

- **Owner & Architect Decision View（给人审阅与批注决策）**：落位 `README.md` 与 `docs/guide/`（[docs/guide/README.md](docs/guide/README.md) 及各专题决策/确认单）。
  - **写法红线**：面向具备完整系统上下文的**总架构师 / 系统主人**——**严禁使用低幼比喻或省略关键决策参数**；只过滤实现级样板噪音与过程流水，必须完整保留做决策所需的**真实成熟度状态（实做 / 模拟桩 / 未建）、具体服务名、监听端口、文件路径、内存/磁盘定量基线、上下游调用方、备选方案与硬代价**，并提供可直接逐条批注的决策区块。
  - **更新纪律**：每当发生里程碑交付、设计偏差复盘或对抗复审结论变化时同步刷新，严禁滞后或粉饰未完成能力。
- **Agent Engineering View（给 Agent 读 · 工程与施工真相层）**：落位 `AGENTS.md`、`docs/adr/`、`docs/specs/`、`docs/architecture/`、`docs/audits/`、`docs/engineering/`、`docs/project/status.md`、`registry/`。
  - **写法红线**：高密度、零歧义、强契约——完整暴露底层复杂度、并发与崩溃边界、字段 Schema、真实宿主机资源基线与自动化校验命令，是所有 Planner / Worker / 审计 Agent 施工的唯一权威事实来源。

---

## 2. 宿主机治理继承与跨仓边界

- 在 `ayin-server` 开展工作前，须同时遵守 `/srv/ops/AGENTS.md` 与 `/srv/ops/filesystem-sop.md`。
- **开发目录与生产运行物理隔离**：`/home/ayin/Current_Works/AyinOS` 仅用于设计、开发、测试与版本管理，**严禁作为任何长期常驻服务的运行位置**。未来正式发布统一落位 `/srv/apps/ayinos/releases/<rev>`，状态数据落位 `/srv/data/ayinos`，上线前须登记启动方式、健康探针、一致性备份与一键回滚方案。
- **独立仓保护**：`AyinLink`、`Hermesrelay`、`ayin-wechat`、`ayin-magic` 维持独立 Git 历史与运行状态，未经批准迁移单与回退检查点不得擅自搬动目录或修改现役运行配置。
- **临时文件纪律**：一次性实验脚本或诊断产物放 `/home/ayin/Scratch/<YYYYMMDD>-ayinos-<task>`，任务结束交代产物与残余文件，有效结论沉淀回本仓。

---

## 3. 多 Agent 协同与编码底线

遵循 `/home/ayin/Current_Works/project-standards/` 与 AyinServer 实操分工：

- **角色分工**：
  - **规划 / 架构 / 验收 Agent**（Antigravity / Gemini）：需求对齐、架构把关、ADR/Spec 审定、独立复审与任务拆解；
  - **主力实现 / 审计 Agent**（本机 `codex exec`）：核心实现、契约测试、代码审计与受控验证；
  - **轻量快工 Agent**（本机 `dsh`）：小范围精确改动、只读调研与结构化整理。
- **Worktree 隔离、施工域与提交流程**：
  - 并行开发遵循 [work-domains-and-scaffolding.md](docs/engineering/work-domains-and-scaffolding.md) 定义的六大施工域（`D0–D5`）与检查点自治脚手架规范；并行施工统一在隔离 Git Worktree（`/home/ayin/Worktrees/AyinOS/<domain>-<slug>`）执行并在 `/srv/ops/inventory/worktrees/` 登记，严禁多 Agent 无锁并发写同一工作树；
  - 严禁在仓库内堆砌大量碎片过程报告 Markdown（中间过程 trace 走本地不入 Git 的 `.local-state/` 账本），同时每次改动公开契约、边界或状态必须同步更新对应 `docs/`、`status.md` 与 `CHANGELOG.md`（时间精确到秒级 `YYYY-MM-DD HH:MM:SS +08:00`），避免多 Agent 读到落后文档；
  - 每批完整改进独立提交，遵循 `type(scope): subject`（`feat/fix/docs/refactor/test/chore/adr/spec`），合入 `main` 前须过测试与独立复审。
- **语言级底线**（继承 `project-standards/CODE_RULES.md`）：禁止空 `catch` 块；TypeScript 禁止 `any` 且过 `typecheck`；Python 函数带完整类型标注；Go 严禁忽略 `error`；所有业务代码禁止硬编码密钥/令牌。

---

## 4. AyinOS 架构与安全隐私红线

1. **不可变内核与外环分离**：微内核状态机、权限/预算硬护栏、版本快照与自动回滚、不可变评测裁决核禁止被任何自动进化流程（RSI）直接修改。
2. **写入、验收与数据主权铁律**：
   - 未知结果的外部写入**绝不盲目重试**，必须先对账回执；
   - 运行成功不等于人类验收，**绝不代签人工确认**；
   - 原始感知归档保持不可变，用户纠错版本绑定，上游更新或模型摘要不得静默覆写。
3. **脱敏与零信任纳新底线**：
   - **严禁入仓内容**：真实 API Key、Token、Cookie、私钥、密码、订阅 URL、个人公网 IP、私密聊天/录音原文与未脱敏现役配置；每次 `git commit` 前必须校验 `git diff --cached`；
   - 外部开源 Harness/工具纳新必须在无私网、零个人凭据的隔离沙箱完成静态检查与协议一致性测试。
