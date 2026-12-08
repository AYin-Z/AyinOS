# AyinOS 系统主人决策总览（Owner & Architect View）

> **定位**：面向系统主人与总架构师的高密度决策总控视图。只过滤实现样板噪音，**完整保留真实代码成熟度、与原初设计的偏差、服务/端口/资源硬基线及待拍板代价**。
> **状态基线**：`v0.1`（`M0–M6`，`main@e393b3d`，隔离环境验证通过，GPT-6.2-Astra 复审裁决 `GO`；现役生产服务零触碰）。
> **批注入口**：所有待你裁决的事项集中在三份可直接批注的决策单中，见 [§4 批注决策单导航](#4-可批注决策单导航)。

**v0.2 Sprint 4 S1** 已在临时 systemd 用户单元验证真实 cgroup v2 清理。生产模板限制整个单元内存为 256 MiB，Cockpit 与 Preview 分别监听回环端口 8780、8781。当前交付为仓内模板，部署状态仍为空。变更根目录前须先结清同次开机的旧租约，否则 `ayinosd` 将拒绝启动。[生产模板](../../ops/systemd/ayinosd.service) · [验收记录](../project/status.md#sprint-4-s1-cgroup-v2)

**v0.2 Sprint 3C** 已打通嵌入式 Cockpit、飞书卡片和 Ring-2 审计。主人可从 Cockpit 检查审批目标与摘要、采纳或丢弃预览，并将当前空间的晋级策略回滚至原修订。回环端口沿用 8780、8781，L2 审批与等待门在 `axis.db` 同事务落账，旧版未绑定的待审批项需重新登记。灰度分组随步骤派发写入 Axis，`lens.db` 保存原始信号及模型熔断期限，`cockpit.db` 保存累计观测和策略修订，六段审计默认位于 `evolution-logs/`。飞书验收使用回环协议服务器。生产接入仍需配置私有飞书身份、浏览器会话签发和 HTTPS 预览源；远程节点状态待接 AyinLink。[本轮交接](../project/status.md#v02-sprint-3c-integration)

**v0.2 Sprint 2C** 已在本地 eval 实例装配四位 Envoy 的目录、两种编排策略和人工双向接管。浏览器入口为 `127.0.0.1:8780`，CLI 使用实例私有的 `run/cockpit.sock`。本轮验收覆盖 SQLite 检查点、MCP 撤权、Git 暂存区变化、持有可写文件描述符的 S1 人工接管，以及从策略派发到 S1 退出回写的离线闭环。接纳外部工作树前需在宿主登记表写明来源空间、最低秩及规范绝对路径 `git_dir`。工作树改指其他 Git 元数据目录后，守护进程拒绝重启。准入后、建组前退出的租约可在同次开机重启时释放。策略运行器空闲超时后，即使租约仍在预留阶段，失败事件和租约释放也一起提交。Bubblewrap 运行真实进程，接管测试用可控的 cgroup 确认点验证 CAS 顺序；生产部署仍为空。[装配范围与验收记录](../project/status.md#v02-sprint-2c-assembly)

**v0.2 Sprint 1C** 已在隔离 eval 实例实跑 `ayinosd` 与 `ayinos`。Cockpit、逐 Run 预览与 MCP 各用独立监听端点；浏览器端目前提供占位首页与票据握手，终端和事件生产者待接入。本轮审查修复在交付点复核事件版本、Run 秩与授权代次，私有预览重新签发独立域名和凭据。S1 上线前须提供可写 cgroup v2 子树并确认真实内核的清空回执。本机已实跑 Bubblewrap，撤权的内核事件由测试控制器提供。private-bench 读取冻结的双库快照，demo 已接入本地合成回放桩。生产部署仍为空。下表保留 v0.1 历史基线。[当前装配和验证记录](../project/status.md#v02-sprint-1c-assembly)


---

## 1. 原初 V3 设计 vs v0.1 实际落盘成熟度矩阵

> 下表对照 [V3 架构总纲](../architecture/overview.md) 与当前仓库真实落盘代码（Go 8 模块合计 `6,060` 行含测试 + `ops/ayin-forge` Python/TS），**明确区分“已落码实证”、“仅离线模拟桩”与“尚未动工”**，避免误将隔离基线当作可运行本体。

| 架构层 / 模块 | 原初 V3 设计目标 | v0.1 实际落盘代码与位置 | 真实成熟度 | 关键缺口（v0.2 决定是否补齐） |
|---|---|---|---|---|
| **主控守护进程** (`cmd/ayinos`) | 常驻单入口主核，承载统一会话、路由、Web/飞书/节点接入 | **不存在**（无 `cmd/`，无 CLI/Daemon 启动入口，不监听端口） | **未建** | 无法开机试跑；所有 Go 包当前只能靠 `go test` 驱动 |
| **参谋交互层** (`Envoy Council`) | 多声明式身份（总控 / 智囊团 / 外派硬隔离），统一任务路由 | **不存在**（仅有设计文档与测试夹具中的 `GroupBinding` 结构） | **未建** | 无真实多身份路由、无话题到会话映射、无卡片展示层 |
| **飞书适配器** (`adapters/feishu`) | WebSocket 长连接收件 + CardKit 2.0 流式卡 + 话题映射 + 月配额账本 | [inbox.go](../../adapters/feishu/inbox.go)（`222` 行）：离线 JSON 解析、`(tenant, delivery/message)` 双层去重、月配额预留、群作用域硬检 | **离线解析桩** | 无 WebSocket 长连接客户端、无 CardKit 发卡/回调、无凭据注入 |
| **微内核事务与交接** (`packages/axis`) | 规范会话持权、热切交接点、单事务动作账本、预算锁、多级自动审批 | `12` 个 Go 文件（含测试 `2,010` 行）：动作幂等/预算冻结/`unknown` 回执对账、[handoff.go](../../packages/axis/handoff.go) 交接状态机、[gate.go](../../packages/axis/gate.go) 5 门禁 + 独立人工验收、30 条 `control-core` 基线全部通过 | **内核原语实做** | 仅库级 API，未挂接真实 Harness/会话流；`StartGatedRun` 5 门禁偏重型审计流，与轻量日常交互尚需分档 |
| **Harness 与跨机底座** (`packages/vessel`) | ACP/MCP 统一接入异构 Harness、唯一 Skill/MCP 投影、Sentinel 凭据代理、跨机调 `ayin-win1` | [local.go](../../packages/vessel/local.go)（`59` 行 SQLite 假回执模拟器）+ [lookup.go](../../packages/vessel/lookup.go) / [projection.go](../../packages/vessel/projection.go)（`87` 行本地检索壳） | **模拟桩** | **零真实 Harness 接入**（Codex/DSH/Paseo/Claude 均未接）、无 MCP/Skill 投影、无 Sentinel、无跨机调用 |
| **感官与记忆仓** (`packages/strata`) | 通用感知信封、SQLite WAL + CAS 原件仓、版本绑定纠错、四阶段遗忘、后续 Parquet+Qdrant 演进 | `6` 个 Go 文件（含测试 `881` 行）：SQLite WAL + FTS5 + 本地 CAS 对象目录、版本纠错、软删防复活、独立撤销水位、分空间检索隔离 | **热库原语实做** | 未接入任何真实数据源（WeChat / Magic / MemOS 均未接投影）、无 Parquet 封段、无 Qdrant 影子、无 50 题黄金评测集 |
| **全局状态与留痕** (`packages/lens`) | 全链路 `trace_id` 账本 + OTLP 收集 + 系统事件回流驱动带外自维护 | `4` 个 Go 文件（含测试 `373` 行）：独立 SQLite Trace 存储 + [faults.go](../../packages/lens/faults.go) 故障风暴冷却/重试上限控制 | **基础原语实做** | 无 OTLP/真实宿主事件采集、未与宿主机 `health-v2.py` 衔接、未形成真实回流闭环 |
| **Web 工作台与鉴权** (`packages/web`) | 接入现役 `authelia 4.39.28-touch3`（WebAuthn），提供统一总控台与驾驶舱 | [status.go](../../packages/web/status.go)（`153` 行只读 `GET /status` HTML 模板）+ [offline_test.go](../../packages/web/offline_test.go) / [security_test.go](../../packages/web/security_test.go) | **最小读页桩** | 不开端口、未接 Authelia、无交互审批/任务管理 UI、无法替代 `ayin-portal` / `dsh-web` |
| **时间流主动引擎** (`ayin-chronos`) | 静默窗 / 周期节律 / 截止期 / 漂移四信号驱动 L0–L2 主动事务 | **不存在** | **未建** | 宿主机现有 16 个 Hermes cron 仍全量跑在旧网关内 |
| **个人资产图与注册表** (`registry/`) | 声明式 5 个人节点 + 非个人边界 + 上游 Feature Card，单一真相源 | 仅有 [registry/README.md](../../registry/README.md)（空目录，无实体文件） | **未建** | `Audit-3` 盘点的 5 节点与 18 组件尚未结构化入库 |
| **容灾与契约门禁** (`tests/` & `ops/scripts/`) | 4 组跨域 JSON Schema、跨语言一致性、强杀/满盘/断电恢复实测 | [docs/specs/](../specs/README.md) 4 组冻结 Schema + [check_repo.py](../../ops/scripts/check_repo.py) + `tests/resilience/`（`1,090` 行真 `SIGKILL`/满页/原子 `Renameat2` + `flock` 并发水位测试） | **实做且强验证** | 物理断电、独立物理介质/异地副本恢复与宿主机整盘耗尽待后续实机验证 |
| **带外自治施工引擎** (`ops/ayin-forge/`) | 隔离 Worktree 多工蜂编排、双图看板、受控自维护原型 | 完整实现 **v0.4**（SQLite WAL+FTS5、一等 Stage/Scope、`GATE_REGISTRY`、`gate_receipts`、净树 CAS 集成、Plan A 蛇形拓扑 UI `board.html`、22 项单测） | **已投入实战** | 受保护路径审批当前被锁定为“共享 MCP 禁批，仅本地 TTY CLI”，需你定档安全 vs 顺手；OS 级进程/钥匙隔离尚未落地 |

---

## 2. v0.1 复盘：三处已确认的设计漂移

1. **漂移 ①：重心滑向“离线合规与事务测试库”，离“开机可用本体”存在断层**
   - **成因**：首轮 GPTAstra 评审把 v0.1 范围收敛为“隔离离线安全与事务不变量验证”，随后 M3–M6 + 两轮红队修补将 90% 代码算力投入了状态机、门禁防绕过、恢复演练与 Forge 自身集成安全。
   - **现实影响**：底层持久原语（`axis` / `strata` / `lens` / `resilience`）非常扎实且**不必推翻**；但原初设计最核心的体验价值——**真进程运行、真 Harness 热切、真飞书接入、脑手跨机调 `ayin-win1`**——在代码层仍为零。
2. **漂移 ②：审批与门禁摩擦度向“重型审计流程”回弹**
   - **成因**：你在 `d77ac82`（[ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)）明确纠偏为“单人个人模式效率优先、护栏防外人不折腾主人”；但后续为了满足红队无条件 `GO`：
     - `packages/axis` 的业务垂直闭环绑定了 `StartGatedRun`（5 道门禁回执 + 独立 reviewer + 独立人工 `Accept`），若直接照搬到日常对话/编码流会过度繁琐；
     - `ops/ayin-forge` 的受保护路径（`ops/ayin-forge`、`ops/scripts`、`AGENTS.md`、`docs/specs`）审批从侧边栏 UI 一键点击改为了“共享 MCP 禁批，必须切本地终端 TTY 显式提交候选、目标基线与最终树三个完整 SHA”。
   - **需要你的裁决**：哪些路径/动作必须保留强物理/终端门禁，哪些降回高效单人档位（见 [决策单 D2](v0.2-realignment-decisions.md#d2-审批与门禁摩擦度重新定档axis--ayin-forge)）。
3. **漂移 ③：人类视图曾错配为“低信息量科普”，掩盖了实做差距与具体维护对象**
   - **已修正**：已同步修订 [AGENTS.md §1.4](../../AGENTS.md) 与本目录文档体系——今后 `docs/guide/` 一律按总架构师决策视图维护，不再隐藏端口、服务名、真实代码缺口与硬代价。

---

## 3. 已冻结架构决策（ADR-0001 ~ 0007）落盘核对

| ADR | 核心决定 | 当前落盘状态 | 是否需要复议 / 调整 |
|---|---|---|---|
| [ADR-0001](../adr/0001-project-charter-and-repo-boundary.md) | `AyinOS` 唯一开发仓；零触碰现役服务；`AyinLink` 等独立分仓 | **严格执行**（53 提交零碰生产） | 无需调整 |
| [ADR-0002](../adr/0002-architectural-principles-and-invariants.md) | 未知回执先查账不重发、不可自批验收、原档不可变、Tier-0 终点拦截 | **已在 `axis`/`strata`/`web` 测试实证** | 保持底线，需明确 L0/L1/L2 适用边界（D2） |
| [ADR-0003](../adr/0003-control-plane-consolidation-and-hermes-decoupling.md) | 自研统一控制面；先拆清 Hermes 36 个 unit 依赖再按单处置 | **仅完成只读盘点**（[m1-consolidation-ledger.md](../architecture/m1-consolidation-ledger.md)），尚未动现役 | 待批复 [Wave 0 实名确认单](wave0-confirmations.md) |
| [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) | 16G VRAM 按需租约；V1 主从拓扑（Server 主核 + Win1/Win2/手机从节点） | **未落码**（`basalt` 22.23 GiB 仍在 `hermes-gateway` cgroup 内） | Wave 0 先隔离 `basalt`；v0.2 确定跨机路径（D4） |
| [ADR-0005](../adr/0005-memory-strangler-and-lightweight-lens.md) | 记忆混合绞杀 + `D 起步 → A 演进` + 50 题黄金盲评 + 退役 Langfuse 换 `ayin-lens` | `strata`/`lens` 原语已落码；**未接真实数据源、未停 Langfuse、未建 50 题集** | 待定 v0.2 优先级（D1 & D6） |
| [ADR-0006](../adr/0006-personal-asset-graph-and-topology-governance.md) | 5 个人节点核心 + 非个人隔离；三源分治；登记 ≠ 授权 | **仅文档与审计**，`registry/` 尚空 | v0.2 落首批声明式资产图（D4） |
| [ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md) | Go+SQLite 分 4 库微内核；个人轻量鉴权（Authelia + 自动审批 + 核按钮）；飞书混合多身份；L2 分诊台+对抗复审 | 分 4 库结构已建；**鉴权摩擦需回正、飞书与 Authelia 未实连** | 重点在 [D2 / D5](v0.2-realignment-decisions.md) 批注校准 |

---

## 4. 可批注决策单导航

> 请直接按顺序审阅并批注以下三份文档（已补全全部实测服务、端口、内存/磁盘数字与方案代价）：

1. **[v0.2 回正与核心架构决策批注单（D1–D6）](v0.2-realignment-decisions.md)** — 决定 v0.2 北极星路线、审批/门禁松紧档位、首个真实 Harness 与热切方案、`ayin-win1` 跨机路径、飞书形态与整体节奏。
2. **[Wave 0–W5 宿主机实名维护与迁移决策单](wave0-confirmations.md)** — 三张填满实名对象、端口、体积、依赖与回滚方案的确认单（① 安全止血与 1.81 GiB 僵尸控制面清理、② 核销 Restic 后的 36+ GB 磁盘回收、③ MemOS 切流与媒体缺口预检 + 10 项未知待裁决 `U01–U10`）。
3. **[飞书测试租户与 v0.2 工程接入前置单](feishu-setup-guide.md)** — 当前离线代码能力边界、平台硬约束（长连接 / CardKit / 额度 / 外部群认证）、凭据隔离落位规范、15 分钟实操清单与接法拍板。

---

### 底层工程真相源索引（供溯源查阅）

- **唯一进度与交接账本**：[docs/project/status.md](../project/status.md)
- **前项目散落组件 526 行全量台账**：[docs/architecture/m1-consolidation-ledger.md](../architecture/m1-consolidation-ledger.md)
- **三项宿主机只读实证审计 & 五份 GPTAstra 审计原文**：[docs/audits/README.md](../audits/README.md)
- **四组冻结跨域 Schema 契约**：[docs/specs/README.md](../specs/README.md)
- **变更秒级流水**：[CHANGELOG.md](../../CHANGELOG.md)
