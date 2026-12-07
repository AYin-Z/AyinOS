# AyinOS 架构总纲（V3 草案 · 现实校准版）

> **版本演进说明**：本版由 V2.1 概念基线吸收 Phase 0.5 三项只读审计实证及 2026-12-07 交互与感知架构讨论升级而成。核心升级包括：**参谋交互层（Envoy Council）**、**大脑与手脚跨机解耦能力总线**、**单一环境底座**、**“感知用户的感知”通用事件源抽象**、**全局状态与可追溯事件面回流自维护**，以及面向未来多圈层协作与系统下沉的预留边界。

---

## 1. 操作系统分层映射

| 经典 OS 抽象 | AyinOS 对应层 | 核心职责与设计边界 |
|---|---|---|
| **Shell / 交互与参谋层** | **入口触达面**（飞书主力 + 微信 + 统一 Web 工作台/驾驶舱）+ **参谋交互层（Envoy Council Layer）** | 不再是单一全能秘书，而是按需挂载多个轻量声明式 `Envoy` 身份（日常总控、飞书智囊团、外派项目硬隔离个体）；遵循“一件事一话题、单卡片原地刷新、默认静默”的注意力预算原则 |
| **内核与调度器** | `ayin-axis`（规范会话与事务内核）+ `ayin-chronos`（时间流主动引擎）+ `ayin-gate`（现役 Authelia + 多级自动审批 + 终点隐私裁决） | 内核持有规范会话与单事务动作账本，支持**在可证明的交接点热切换 Model / Harness**（防双写与丢回执）；维护预算锁、未知回执对账与轻量个人多级自动审批（复用 Authelia SSO 与本人飞书审批，日常零打扰，仅核按钮动作唤起物理密钥；护栏对准外部来源与外派隔离） |
| **HAL、驱动与统一环境底座** | `ayin-vessel`（Harness 适配 + 单一环境底座 + 跨机能力总线 + Sentinel 凭据代理） | 以 **ACP + MCP + A2A** 为一等协议接入异构 Harness；全网唯一一份 Skills / MCP / 记忆 / 跨机工具在 Hub 注册后向任意节点投影；彻底分离“大脑推理节点”与“浏览器/GUI 执行节点” |
| **感官总线与记忆文件系统** | **Universal Sensory Bus（通用感知事件源）** + `ayin-strata`（事件湖 + 多模态索引 + 双时态图谱 + 纠错账本） | 以“**感知用户的感知**”为最高抽象，兼容文本/音频/视觉/生理/操作与系统遥测流；原始归档不可变、用户纠错版本绑定、隐私分级硬隔离 |
| **全局状态面与审计** | `ayin-lens`（**Global Telemetry & State Plane** + OTel 溯源账本 + 不可变评测核） | 记录全链路 `trace_id`（意图→记忆证据→节点→模型→费用→结果），同时把系统报错、漂移与健康异常作为一等系统事件回流至统一事件源，直接驱动带外自维护 |
| **网络协议栈（Ring-0）** | `AyinLink`（独立分仓 · 零向上依赖） | EasyTier 私网 P2P、原生 SSH/SFTP、Mihomo 命名出口策略池（fail-closed）与 R10 断点续传；主系统挂掉时仍保证带外逃生通道存活 |
| **包管理与带外恢复（BMC）** | `Upstream Registry`（Feature Card）+ 带外治理面（`Ops Surface` / 演进分诊台与对抗复审 / `ayin-forge` 工蜂） | 物理隔离于主运行面；由全局状态面事件触发三速自愈（常规分诊排队 + 重大改版双角色对抗复审），按 L1 黑盒包装优先纳管开源生态 |

---

## 2. 三张分工清晰的架构拓扑图与多维透视演进

> **架构可视化原则（告别扁平蜘蛛网）**：单张扁平大图天然在“详尽”与“可读”之间冲突。AyinOS 采用**双轨架构可视化**：
> - **静态文档层（Git 可审计，即本节）**：按 C4 切片思路拆分为多张单一职责的清爽拓扑图，每张图只讲清一个维度；
> - **交互式多维图谱 / 多层透视图层（演进目标）**：以 `registry/assets/`、`registry/harnesses/`、`docs/engineering/work-domains-and-scaffolding.md` 与 `ayin-lens` 实时状态为单一数据源，在 Ops Console（或先期生成的轻量交互 HTML 视图）中提供**按维度开关图层与节点下钻**——可一键在「控制面流 / 感知与隐私流 / 跨机网络与出口 / 故障自愈流 / 施工域归属」之间切换透视，点击任一模块直接展开其 Schema、内存占用与上下游依赖。

### 图 1：逻辑分层与主任务流（为什么单入口顺手且可热切模型/Harness）

```mermaid
flowchart TB
    L1["1. 多端入口面 — 主力: 飞书(单聊/智囊团/话题) · 微信 | 深度: 统一 Web 工作台 & 驾驶舱"]
    L2["2. 参谋交互层 (Envoy Council) — 总控参谋(简事直办/难事下派) · 智囊团多身份 · 外派项目隔离个体"]
    L3["3. 不可变微内核 (Core Kernel) — ayin-axis(规范会话热切/事务账本) · ayin-chronos(时间流 L0-L2) · ayin-gate(鉴权/隐私分级)"]
    L4["4. 统一环境与能力底座 (Unified Fabric) — ayin-vessel(ACP/MCP · 唯一Skill/MCP中心 · Sentinel凭据) · ayin-strata(多模态记忆)"]
    L5["5. Ring-0 网络与跨机执行面 — AyinLink(EasyTier P2P · 命名出口池 · SSH/R10) + 各节点 ayin-node 能力代理"]

    L1 <-->|"低噪状态卡 / 审批卡 / 自然语言"| L2
    L2 <-->|"任务委派 / 进度收敛"| L3
    L3 <-->|"按 Scope 检索记忆 / 调度执行"| L4
    L4 <-->|"透明调用本地或远端节点工具"| L5
```

### 图 2：跨机物理拓扑与“大脑 / 手脚”分离网格（V1 主从拓扑）

```mermaid
flowchart LR
    subgraph HUB["权威主核: ayin-server (Ubuntu · 45G RAM · 5060Ti 16G)"]
        CORE["AyinOS 微内核 + 统一 MCP/Skill 底座"]
        STRATA["ayin-strata (事件湖 / Qdrant / 双时态图谱)"]
        GPU["按需 GPU 租约 (实验 LLM / Whisper / 未来 VLM)"]
        DEV["本地代码工作区 / Docker / 测试沙箱"]
        CORE --- STRATA
        CORE --- GPU
        CORE --- DEV
    end

    subgraph MESH["Ring-0: AyinLink (EasyTier 私网 P2P + Mihomo 严格出口池)"]
        ET["私网加密互联 + 能力发现"]
        EGRESS["命名出口: SG-Agent-Pool(fail-closed) / cn-direct / campus-atrust"]
    end

    subgraph NODES["个人从节点 (轻量 ayin-node · 零重复配环境)"]
        W1["ayin-win1 (一号主力 Win): 登录态 Chrome · Computer Use · WeChat/Magic 采集"]
        W2["ayin-win2 (ONEXPLAYER X1 i): 便携工作端 · 一键直连 Hub 开发 · Magic 采集"]
        MOB["Android 手机: 移动触达 · 原生日历 · 审批确认"]
        ECS["阿里云 ECS (ali-relay): EasyTier 中继 · FRP 逃生口 · 外部心跳"]
    end

    HUB <--> ET
    ET <--> W1
    ET <--> W2
    ET <--> ECS
    CORE <-->|"移动桥接 / 飞书"| MOB
    CORE -->|"所有外部 API 强制走出口策略"| EGRESS
```

> **核心体验与安全边界**：运行在 `ayin-server` 上的强模型遇到需要浏览器或桌面操作时，经 `AyinLink` 与设备密钥双向认证调用 `ayin-win1` 能力代理；日常本人主动发起的桌面操作遵循成熟多级自动审批白名单顺畅执行，仅当涉及外部不可信网页/消息触发的高危外发、或越出白名单的敏感账号操作时才降级要求本人确认；在 `ayin-win2` 上连上唯一 Hub 即可复用统一环境与记忆，零重复配置。

### 图 3：统一感知事件源、全局状态面与带外三速自进化闭环

```mermaid
flowchart LR
    subgraph SENSORS["统一感知事件源 (Universal Event Bus)"]
        U_EV["用户感知流 env.user.* : 微信 / 录音 / 屏幕 / 日历 / 未来智能眼镜"]
        S_EV["全局状态与可追溯日志流 env.system.* : ayin-lens Trace · 服务报错 · Swap/IO · 采集漂移 · 人工介入"]
    end

    subgraph MAIN_CONSUME["主运行面消费 (严格与系统报错隔离)"]
        STRATA2["ayin-strata 多模态记忆"]
        CHRONOS2["ayin-chronos 主动事务 (L0-L2)"]
    end

    subgraph OOB["带外治理与自进化面 (物理故障域隔离)"]
        L1_WD["L1 反射弧 (秒级 · 无LLM): Watchdog / 自动回滚保险丝 / 故障摘除"]
        L2_CONG["L2 演进分诊台 + 重大变更对抗复审: 痛点聚类(人类最高权) -> 唯一 RFC (重大项触发双角色红队复审)"]
        REG["上游注册表 (Feature Card): L1黑盒优先 · 零信任沙箱纳新 · 定时追更"]
        L3_BEE["L3 工蜂执行器 (锁定版本 Coding Agent): 独立 Worktree 修复 + 一致性/回归评测"]
        OPS["可维护操作面 (Ops Surface · 无LLM): 只读白名单 / 灰度发布 / 快照回滚"]
    end

    U_EV --> STRATA2
    STRATA2 --> CHRONOS2

    S_EV -->|"秒级故障信号"| L1_WD
    S_EV -->|"反复摩擦与漂移聚类"| L2_CONG
    S_EV -.->|"按 trace_id 根因定位"| L3_BEE

    REG -->|"Breaking Change 提案"| L2_CONG
    REG -->|"纳新 / 常规兼容追更"| L3_BEE
    L2_CONG -->|"获批唯一 RFC"| L3_BEE
    L3_BEE -->|"调用确定性运维原语"| OPS
    L1_WD -->|"执行止血/回滚"| OPS
```

---

## 3. 六项核心机制说明

### 3.1 参谋交互层（Envoy Council）与可插拔编排
- 每个 `Envoy` 为轻量声明式实体（人格 + 记忆/项目 Scope + 通道绑定），零独立重进程开销；日常简事由 `Envoy` 直接响应，复杂工程/调研交由 `ayin-axis` 派发给最佳 `Harness × Model`。
- 三柱制衡（Architect/Arbiter、Scout/Builder、Auditor/Warden、Operator）作为 `ayin-axis` 的可选策略包，与单 Agent 强 Harness 策略按任务复杂度动态共存。

### 3.2 “感知用户的感知”通用事件源抽象
- 事件源设计目标不只是接微信或录音，而是**“感知用户的感知”**——任何外部或内部输入统一抽象为模态无关的 **Universal Sensory Envelope**（`stream_domain` / `modality` / `occurred_at` / `privacy_tier` / `payload_ref + time_span` / `provenance`）：
  - `env.user.*`：听觉（录音/语音）、视觉（屏幕/拍照/未来智能眼镜帧流）、信息流（微信/飞书/邮件/日历）、行动与生理情境流；
  - `env.system.*`：全局状态面、错误日志、Trace 异常、服务漂移与外部上游变更（与 `env.user.*` 物理分域，严禁系统报错污染个人生活记忆）。

### 3.3 时间流引擎与三级主动自治
- 组合四种驱动信号：**语义静默窗（Debounced Window）**、**周期节律（Rhythmic Pulse）**、**截止期势能（Deadline Pressure）**、**状态漂移检测（Drift Trigger）**。
- 严格挂接三档权限：**L0 静默落盘**（无外部副作用） / **L1 先行标注、一键撤销** / **L2 主动呈报、确认后行**（永不代签）。

### 3.4 全局状态面与三速带外自进化闭环（L1 / L2 / L3）
- **全局可追溯状态面（`ayin-lens` Telemetry & State Plane）** 是整套自维护的神经中枢：全网服务状态、运行报错、API 异常、采集器哈希漂移（如微信同步断链）、以及用户被迫手动救火的介入记录，全部携带唯一 `trace_id` 流入 `env.system.*` 事件源，再由三速闭环消费：
  - **L1 反射弧（毫秒~秒级、无 LLM）**：消费致命故障事件，执行确定性重启、摘除与自动回滚保险丝；
  - **L2 演进分诊台 + 重大变更精简双角色对抗复审（[ADR-0007](../adr/0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)）**：常规痛点、系统报错聚类、上游供应链变动与前沿情报按客观权重（**人类直提与注意力损耗权重最高**）进入统一分诊队列，零废话产出限额 Top-N 唯一 RFC；凡触及内核契约、权限边界或重大架构改版的 RFC，在送人类拍板前自动触发精简双角色对抗复审（提案方 vs 红队架构审查方），压缩成一页 ELI5 争议与回滚摘要后由人类定夺；
  - **L3 可维护操作面 + 统一带外蜂群基座（`ayin-forge`）**：先固化无 LLM 的确定性 `Ops Surface`（从 `/srv/ops` 与 `/srv/dsh-bridge` 演进），再在其上运行借鉴 ARTEX 双图意图链的极简编排引擎 **`ayin-forge`**（同时统一承担开发期检查点脚手架与运行期带外蜂群调度，详见 [work-domains-and-scaffolding.md](../engineering/work-domains-and-scaffolding.md)），调度锁定版本的工蜂凭 `trace_id` 追溯因果、在独立 Worktree 并发修补、跑一致性/回归测试并经灰度发布。`ayin-forge` 与 `Ops Surface` 自身禁止自动重构。

### 3.5 开源供应链三档集成与前沿研究定期吸收（赋能 RSI）
- **开源纳管与追更**：外部 Harness/采集器/组件统一登记于 `registry/`，强制按 **`L1 黑盒包装（Wrap，优先 ACP/MCP） > L2 声明式补丁（Patch） > L3 深度二开（Fork，严控）`** 纳管；纳新与追更必须在无私网、零凭据隔离沙箱跑通确定性协议一致性测试集（Conformance Suite）后才产出实测 Feature Card 入网。
- **前沿领域研究定期吸收（Frontier Research Radar → RSI）**：真正的 RSI 不应只在存量 bug 里原地打转。`ayin-chronos` 定期驱动低频**前沿情报雷达**，追踪 AI Agent Harness、记忆算法、多模态感知、安全隔离与自进化领域的最新论文、基准（如 LoCoMo / LongMemEval / EverMemBench）及高星开源项目，自动提炼结构化**研究简报**；对具备高性价比收益的新范式，生成结构化**候选演进提案**投入 **L2 演进分诊台（重大范式自动触发双角色对抗复审）**——经冲突评估、人类拍板与沙箱对比评测验证增益后，由工蜂吸收落地至外环适配器或编排策略（严禁绕过评测与门禁盲目追新）。

### 3.6 面向未来的远期战略边界预留（不过度设计）
关于**服务/项目双层注册机制**、**向不可变 Linux 镜像与 AI-Native OS 的三阶下沉演进**、**家人/朋友/团队多圈层协作与跨实例联邦（`owner_id` / `space_id` / `trust_zone`）** 以及**个人微信双向接入远期研究**的完整分析，统一沉淀于 [strategic-horizons.md](strategic-horizons.md)。现阶段仅在核心 Schema 中保留上述极轻预留字段与清晰接口边界，绝不在 V1 引入过度设计。
