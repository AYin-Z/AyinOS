# AyinOS 架构总纲（V2.1 概念基线 + 现实校准）

> 本文档承接 2026-12-07 架构讨论的 V2.1 概念基线，并引入 `ayin-server` 真实硬件与存量资产约束。待 `docs/project/status.md` 中的 **OD-01 ~ OD-04** 拍板后，将进一步冻结为 **V3 实施架构基线**。

---

## 1. 操作系统视角与核心隐喻

AyinOS 将 AI 时代的复杂能力抽象为经典操作系统的七个对应层，并在概念层保留克制的“中柱调和 / 容器控光 / 三柱制衡”原语，在代码层统一采用清晰直白的工程命名：

| 经典 OS 抽象 | AyinOS 对应模块 / 平面 | 核心职责与设计意图 |
|---|---|---|
| **Shell / 桌面环境** | 单入口双态面（Single Entry UI + 旁路秘书 + Ops Console） | 日常态极简降噪，支持“委托旁路秘书”或“手动指定 Model × Harness × Node”；治理态随时切入运维驾驶舱 |
| **内核与调度器** | `ayin-axis`（编排内核）+ `ayin-chronos`（时间流引擎） | 维护不可变状态机、任务账本、预算与审批护栏；挂载可插拔多 Agent 策略（含三柱制衡）与四类时间流主动触发器 |
| **HAL 与设备驱动** | `ayin-vessel`（Harness 适配与隔离容器）+ 异构采集器 | 以 ACP/MCP 为首选标准屏蔽不同 Harness、模型与数据源协议差异；宿主机边界执行替身凭据代换 |
| **文件系统与内存** | `ayin-strata`（不可变事件湖 + 分层记忆） | 承接全源私有上下文（微信/录音/桌面/未来穿戴），执行异步清洗、版本绑定纠错、隐私分级与离线提炼 |
| **审计与性能分析** | `ayin-lens`（全链路可观测性与不可变评测核） | 统一 Trace ID、Token/注意力开销审计、协议一致性测试套与防作弊回归评测集 |
| **网络协议栈（Ring-0）** | `AyinLink`（独立分仓，零向上依赖） | EasyTier 组网、NAT 穿透、原生 SSH、命名出口策略池（fail-closed）与 R10 断点续传 |
| **包管理器与 BMC** | 上游注册表（Feature Card）+ 带外治理面（Ops Surface / 代表大会 / 工蜂） | 零信任沙箱纳新、上游定时追更、物理隔离的带外自愈与民主集中制演进 |

---

## 2. 全局分层与数据/控制流视图（V2.1 基线）

```mermaid
flowchart TB
    %% ==================== 主运行面 ====================
    subgraph MAIN["主运行面 (Main Runtime)"]
        direction TB

        subgraph L1["1. 单入口双态面 (User Surface)"]
            UI["日常交互入口<br/>Single Entry UI / 移动与飞书通道"]
            SEC["旁路秘书<br/>Sidecar Secretary"]
            OPS_UI["运维驾驶舱<br/>Ops Console"]
        end

        subgraph L2["2. 不可变微内核与时间流 (Core Kernel)"]
            GATE["ayin-gate<br/>入口鉴权 / 意图路由 / 隐私分级"]
            AXIS["ayin-axis<br/>编排内核 / 任务账本 / 可插拔策略"]
            CHRONOS["ayin-chronos<br/>时间流引擎 / L0-L2 自治门禁"]
            STRATA["ayin-strata<br/>不可变事件湖与分层记忆"]
            VESSEL["ayin-vessel & ayin-lens<br/>ACP/MCP Harness协议 / 替身凭据 / Trace评测"]
        end

        subgraph L3["3. 全源感知面 & 4. 个人设备网执行面"]
            COLLECT["异构采集器<br/>ayin-wechat / ayin-magic / 未来穿戴与屏幕"]
            PRIMARY["主全功能节点<br/>ayin-server (本地 Qwen4 + 存储主核)"]
            NODES["桌面与边缘节点<br/>ayin-win1 / ayin-win2 / 手机 / 手表 / ECS"]
        end

        LINK["Ring-0: AyinLink 基础设施层（独立分仓 · 零向上依赖）<br/>EasyTier 组网 / 原生 SSH / 命名出口策略池 / R10 续传 / 看门狗回滚"]
    end

    %% ==================== 带外治理与自进化面（物理隔离） ====================
    subgraph OOB["带外治理与自进化面 (Out-of-Band · 故障域物理隔离)"]
        direction TB
        CONGRESS["迭代代表大会<br/>民主集中制（痛点账本 → 唯一 RFC）"]
        REGISTRY["上游注册表与能力卡<br/>Upstream Registry / Feature Card<br/>L1黑盒包装优先 · 自主纳新 & 定时追更"]
        BEE["工蜂执行器<br/>Worker Bee (Codex / DSH 锁定版本)"]
        OPS_SURF["可维护操作面 Ops Surface<br/>无LLM确定性原语 / Watchdog / 沙箱评测 / 灰度回滚"]
    end

    %% 主任务执行流
    UI -->|委托 / 手动组合| SEC
    SEC --> GATE
    GATE --> AXIS
    AXIS <--> STRATA
    AXIS --> VESSEL
    VESSEL --> PRIMARY
    VESSEL --> NODES
    VESSEL -.->|聚合进度与产物| SEC

    %% 全源感知与时间流主动自治
    COLLECT -->|Ingestion Event 信封| STRATA
    STRATA -->|静默窗 / 节律 / DDL / 漂移| CHRONOS
    CHRONOS -->|主动拉起工作流| AXIS
    CHRONOS -.->|L1/L2 确认卡| UI

    %% Ring-0 底座支撑
    LINK --- PRIMARY
    LINK --- NODES
    LINK --- COLLECT

    %% 带外治理、纳新与追更流
    UI -.->|用户发起大会 / 纳新指令| CONGRESS
    PRIMARY -.->|节点痛点提案| CONGRESS
    NODES -.->|采集/胶水痛点| CONGRESS
    CHRONOS -.->|定时上游巡检| REGISTRY
    REGISTRY -.->|能力画像供调度| SEC
    REGISTRY -->|Breaking Change 提案| CONGRESS
    REGISTRY -->|纳新 / 常规追更任务| BEE
    CONGRESS -->|集中决议唯一RFC| BEE
    BEE -->|调用确定性运维原语| OPS_SURF
    OPS_UI <-->|直连运维接管| OPS_SURF
    OPS_SURF -.->|沙箱验证 / 灰度热更 / 秒级回滚| VESSEL
    OPS_SURF -.->|修复采集器| COLLECT
    OPS_SURF -.->|节点启停与快照恢复| PRIMARY
```

---

## 3. 五项关键架构机制

### 3.1 可插拔多 Agent 编排（不写死在微内核）
- 随着基座模型长程推理增强，简单任务强拆 Sub-agent 反而引入通信损耗；因此“三柱制衡”拓扑（中柱 `Architect / Arbiter`、右柱 `Scout / Builder`、左柱 `Auditor / Warden`、显化层 `Operator`）作为 `ayin-axis` 的**内置可选编排策略包**，与单 Agent 强 Harness 策略平等共存，由任务复杂度动态选用。

### 3.2 时间流引擎与三级主动自治
- **四种驱动信号**：语义静默窗（Debounced Window）、周期节律（Rhythmic Pulse）、截止期势能（Deadline Pressure）、状态漂移检测（Drift Trigger）。
- **三档自治权限**：
  - **L0 静默落盘**：无外部副作用（整理纪要、复习草稿、更新私有进度笔记）；
  - **L1 先行标注、一键撤销**：可逆个人副作用（带标记的个人日程、Draft PR + 通知栏撤销）；
  - **L2 主动呈报、确认后行**：外部沟通、共享变更、删除或高预算动作，必须人类显式确认，系统永不代签。

### 3.3 隐私数据分级与本地算力边界
- **Tier-0（严禁出境）**：全量微信原始库、未脱敏私密录音、联系人身份库与宿主机敏感配置，仅限本地推理（`basalt` / `Qwen4-35B-A3B`）或纯确定性 SQL/FTS 处理。
- **Tier-1（脱敏摘要 / 白名单会话 / 常规工程）**：经由 `AyinLink` 声明式出口池（`egress:sg-agent-strict` / `egress:cn-direct` / `egress:campus-atrust`）路由至云端模型与 Harness。
- **凭据隔离模式**：`ayin-vessel` 在宿主机边界做替身凭据代换，Agent 进程不得直接持有明文外部密钥。

### 3.4 三速带外自进化闭环（L1 / L2 / L3）
- **L1 反射弧（秒级、无 LLM）**：本地确定性 Watchdog、自动回滚保险丝（如 `AyinLink` 40s systemd / 180s Windows Task Scheduler）、节点摘除与备用路由。
- **L2 迭代代表大会（周期/人工发起、民主集中制）**：各节点提交结构化痛点提案卡（**人类注意力损耗为最高权重**），归并排序产出限额 Top-N 唯一 RFC；重大边界变更由人类集中拍板；全网统一执行，严禁私自打补丁。
- **L3 可维护操作面 + 工蜂执行器（异步沙箱）**：先固化无 LLM 的确定性 `Ops Surface`（CLI/MCP 原语），再将版本锁定的极简 Coding Agent（工蜂）挂载在其上执行修补、跑一致性/回归测试与灰度发布。工蜂自身禁止自动重构。

### 3.5 开源供应链纳新与追更（三档集成铁律）
所有接入的 Harness、采集器与基础组件统一登记在 `registry/`，强制按优先级归类：
1. **L1 黑盒包装（Wrap，首选）**：零修改上游源码，通过 ACP/MCP/CLI 编写薄 Adapter。
2. **L2 声明式补丁（Patch / Overlay）**：上游锁版本只读引用，仅维护最小 `.patch` 文件。
3. **L3 深度二开（Fork，严控准入）**：必须人工审批并承担周期合并成本。

任何纳新与上游升级必须先在**无私网、零个人凭据**的隔离沙箱完成静态检查与确定性**协议一致性测试集（Conformance Suite）**，全绿后更新实测 Feature Card 并经门禁入网。
