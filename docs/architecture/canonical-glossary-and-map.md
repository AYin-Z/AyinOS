# AyinOS 统一架构命名字典与一页全景图（Canonical Glossary & Mental Map）

> **目的**：消除前期讨论中不断累积的近义词与概念重叠，把整套 AyinOS 架构压缩为 **6 块物理积木 + 4 组运行时核心概念**。后续所有 `RFC-0001 ~ RFC-0006`、代码模块与人类视图均以此表为唯一命名准绳，不再另造平行术语。
> **状态**：`Converged Draft (v2)`（已补全 `lens` 双向反馈环、Cockpit API 与 `ayin-node` 租约闭环；与 `RFC-0001 ~ RFC-0006` 保持 100% 同源术语）

---

## 一、一张图看清整座 AyinOS（6 块物理积木）

```mermaid
flowchart TB
    HUMAN["系统主人 Ayin<br/>轻交互：多常驻参谋层(Envoy) │ 重工作：驾驶舱/CLI 直操编排与执行器<br/>（双向接管 · 下层直操实时回流上层黑板，零意图割裂）"]

    subgraph CORE["积木 2：ayinosd（唯一常驻 Go 主核进程 · 四模块物理分库）"]
        AXIS["axis · 控制与调度核<br/>对象树(Thread/Matter/Run/Step/Action) · 编排策略 · 权限与预算 · 黑板索引 · 定时触发"]
        VESSEL["vessel · 统一底座与执行面<br/>模型代理(Sentinel) · 统一本机 MCP Gateway · 分层沙箱(S0/S1/S2/S2-VM) · 薄执行适配器(Codex/DSH/A2A)"]
        STRATA["strata · 感知与十年记忆仓<br/>多源采集 → 处理 → SQLite WAL + CAS → 纠错/遗忘 → 未来 Parquet+Qdrant"]
        LENS["lens · 黑匣子留痕与评测核<br/>全链路 Trace · 费用 · SLO 自主核验 · 每日进化日报 · 周期性事故复盘原料"]
        AXIS <--> VESSEL
        AXIS <--> STRATA
        AXIS --> LENS
        VESSEL --> LENS
        LENS -.->|"快环实时限流/熔断 + 慢环 SLO/Bandit/Astra 复盘反馈"| AXIS
    end

    REG["积木 5：registry/（单一声明式资产库 · Git 管理）<br/>参谋身份(Envoys) · 技能(Skills) · 外部 Agent 能力卡 · 设备资产图"]
    OPS["积木 4：Ops Surface（无 LLM 宿主机操作面）<br/>白名单只读诊断 + 受控写运维 + 自动回滚"]
    FORGE["积木 3：ayin-forge（带外维护厂 · 独立进程与库）<br/>专管改 AyinOS 自身代码与主核故障带外修复"]
    NODE["积木 6：ayin-node / 过渡期 Hermesrelay<br/>跑在 win1/win2 上的登录态浏览器、桌面与 CUA 手脚"]
    LINK["积木 1：AyinLink（Ring-0 独立仓 · 零向上依赖）<br/>全机智能代理(国内直连/海外智能/SG严格池/校网aTrust) · EasyTier私网与按需子网跳板 · R10传输 · 40s回滚"]

    HUMAN <-->|"飞书/CardKit · IDE侧边栏 · 二开Web驾驶舱 (统一 Cockpit API)"| CORE
    HUMAN -.->|"等 forge 修断点时的应急手动逃生口(裸开 codex/claude)"| FORGE
    CORE <--> REG
    VESSEL --> OPS
    CORE -.->|"Ring-1/0 代码演进与故障投递"| FORGE
    VESSEL <-->|"跨机 CUA/浏览器/桌面（带租约与失败重试）"| NODE
    VESSEL --> LINK
    NODE <--> LINK
```

---

## 二、统一命名规范表（彻底淘汰混乱同义词）

### 2.1 六块物理积木（物理部署边界）

| 标准名称 | 准确角色 | 收编/淘汰掉的旧混乱叫法 | 进程与仓库落位 |
|---|---|---|---|
| **`AyinLink`** | Ring-0 全机智能网络与多隧道聚合底座（国内直连 / 海外智能 / SG 严格池 / 校网 aTrust / EasyTier / R10 传输 / 40s 自动回滚） | 不再拆成“代理脚本 / 出口池 / 传输层”多个名字 | 独立仓 `/home/ayin/Current_Works/AyinLink`（0 反向依赖） |
| **`ayinosd`** | 唯一常驻 Go 主控守护进程（CLI 叫 **`ayinos`**），内部由 `axis` / `vessel` / `strata` / `lens` 4 个清晰包组成 | 淘汰把 `chronos`、`gate` 单独说成独立常驻服务的混乱表述（它们是 `axis` 内的定时触发模块与策略规则模块） | 本仓 `cmd/ayinosd` + `packages/{axis,vessel,strata,lens}` |
| **`ayin-forge`** | 物理独立的带外维护与自进化施工厂——**自动化医生**：主核改代码、主核挂掉后的带外修复均由它承担 | 明确与「原生裸跑逃生口」区分：**`ayin-forge` 负责自动修断点，逃生口是你在等修好期间跳出 AyinOS 裸开原生 `codex`/`claude` 照常干活** | 独立进程 + 独立 `forge.db`（`ops/ayin-forge/`） |
| **`Ops Surface`** | 无 LLM 的确定性宿主机运维操作面（读侧全局诊断 + 写侧受控变更与回滚） | 统一 `/srv/dsh-bridge` 原型与宿主机脚本边界 | 独立受控白名单执行面（`ops/`） |
| **`registry/`** | 全网唯一的声明式配置真源（Envoys / Skills / 外部 Agent 能力卡 / 个人设备资产图） | 淘汰“Feature Card 库 / Agent Card 库 / 资产图谱”三套并列叫法，统一归口 `registry/` | 本仓 `registry/`（受 JSON Schema 校验） |
| **`ayin-node`** | 远端从节点轻代理（承接 `ayin-win1`/`win2` 登录态浏览器、桌面与 CUA）；过渡期由解耦后的 `Hermesrelay` 承担 | 明确不塞进 `AyinLink`，不污染 Ring-0 逃生底座 | 过渡期独立仓 `Hermesrelay` → 远期 `ayin-node` |

### 2.2 四组运行时核心概念（逻辑概念边界）

#### A. 交互与身份（`Envoy` × `Workbench`）
- **`Envoy`（常驻参谋身份）**：不是重进程，而是 `registry/envoys/` 里的**可解耦组合配置 = `人格 Profile × 信任域/作用域 × 默认模型 × Skill × MCP 视野`**。
  - 同一套“项目经理”人格可以按信任域派生两个完全隔离的投影：**对内版项目经理**（看全机进度与私人备忘）与 **外派隔离版项目经理**（拉进外部多人协作群，独立飞书 App + `external_group` 作用域，零私人记忆与密钥，对外协调完把合规摘要回流给对内版）。
- **重工作直操（Direct-Drive）+ 双向接管**：你可以直接越过参谋操作编排器与执行器；**你干到一半有事要忙，一键交给参谋接手（`ayinos adopt`）；参谋干到一半你想亲自上，一键接管（`ayinos attach`）**；一切下层直操实时写入黑板最高优先级（`human_override`），上层参谋与主脑 100% 同步感知，绝不意图割裂。

#### B. 状态五级树 + 黑板（控制面 vs 数据面）
- **`Thread`**（聊天线程映射） ↔ **`Matter`**（长期事项 + 预算 + 共享黑板容器，原生同时承载业务事项与系统自进化事项） → **`Run`**（一次编排运行，可嵌套，最多 4 层） → **`Step`**（单次原子执行） → **`Action`**（外部副作用幂等回执）。
- **黑板（Blackboard）**：不是新服务，而是 `axis.db` 里按 `Matter` 分区的**共享索引公告栏**（每条存 `RefID + ≤800 字摘要 + 数据本体 URI/SHA-256`）。控制面只传摘要和句柄，原文留在 `strata`/Worktree，按需经 MCP Gateway 读取。

#### C. 编排与分级暴露面（帕累托最优）
- 淘汰“Supervisor / Planner / 包工头 / 调度者 / Worker / Runner / Adapter”混用：全系统统一只用三个角色名——
  1. **`Strategy`（编排策略）**：挂在 `axis` 6 原语上的 5 种纯状态机插件（`single_agent` / `supervisor_dag` / `envoy_group` / `event_actor` / `reflection_debate`），支持并存与嵌套；
  2. **`Coordinator`（上级编排节点，如参谋 / Planner）**：拥有较宽只读全局视野，**负责拆解任务并动态裁剪下级暴露面**；
  3. **`Worker`（一线执行单元，底层由薄 `Adapter` 驱动 Codex / DSH / Claude / ARTEX）**：只拿到上级精确裁剪后的**极窄最小暴露面**（局部 Worktree + 极少工具 + 精准黑板句柄），既保护上下文不被污染，又最大化效率与成本帕累托最优。

#### D. 五档分级沙箱 + 三环闭环自进化
- **沙箱统一编号（明确补入网安样本/动态逆向隔离档）**：
  - **`S0`（进程内只读）**：轻循环参谋对话，无 Shell，仅经 MCP Gateway 读受权数据；
  - **`S1`（`bwrap` + `cgroups v2` 日常沙箱）**：主力编码/多仓协同/运维排查；**读全局（按上级授予的宽/窄视野）× 写精准（仅获准 Worktree）**；经本机 MCP Gateway **原生操控跨机浏览器/桌面/CUA**；默认经 `AyinLink` 智能出网（仅屏蔽宿主机敏感内网管理端口与密钥文件）；
  - **`S2`（Rootless 无网容器）**：陌生开源仓库体检（如 ARTEX）、未知依赖安装与 Conformance 测试，强制 `--network=none`；
  - **`S2-VM`（独立微虚拟机 / KVM 内核级强隔离，批注新增）**：专用于**网安恶意样本处理、动态逆向分析**等可能触发内核漏洞逃逸或需要独立假网/抓包/秒级快照还原的高危场景，**绝不与宿主机共享 Linux 内核**；
  - **`S3`（无 LLM `Ops Surface`）**：宿主机真实写运维，绝不给任何 Agent 沙箱 `sudo` 或 `docker.sock`。
- **三环闭环自进化**：
  - **`Ring-2`**（声明式 Skill / 参谋模板 / 流动民主模型权重）& **`Ring-1`**（外环代码 Adapter / 编排模板）：过确定性门禁 + 正交审计 + 不可篡改前置 SLO 自主核验 → 自动灰度 + 自动回滚保险丝；失败实时报，成功汇成**每日进化日报**；详细日志独立存 `/srv/data/ayinos/evolution-logs/`；
  - **`Ring-0`**（不可变核：`AyinLink` / `axis` 核 / 验证核 / `ayin-forge` 自身）：严禁自动改，飞书/侧边栏一键人工审批；
  - **周期性系统级事故复盘**：定期或同类故障 7 天内反复止血 `≥3` 次时，由 `gpt-6.2-astra` 跳出单点补丁抽象高阶根因并产出重构 RFC。

---

## 三、与六篇详细 RFC 的映射索引

- **总控与调度**：[RFC-0001](../rfc/RFC-0001-control-plane-scheduler-and-dispatch.md)（`axis` 五级对象树、双轨入口、活性超时与租约协议）
- **编排与自进化**：[RFC-0002](../rfc/RFC-0002-multi-orchestration-and-self-evolution.md)（6 原语、5 策略、黑板、`lens` 双向闭环与 Contextual Bandit + 5 步 RSI）
- **底座与沙箱**：[RFC-0003](../rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md)（五层解耦、S0–S3 + S2-VM 沙箱、层级暴露面收窄、双向接管与 ARTEX 纳新）
- **Ring-0 网络**：[RFC-0004](../rfc/RFC-0004-ayinlink-ring0-and-cross-node.md)（`AyinLink` 全机智能代理、R10 续传与按需子网跳板）
- **交互与权限**：[RFC-0005](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)（`Cockpit API`、飞书/IDE/二开 Web 驾驶舱、`/preview` 实时反代、四档权限心流与外部生产最小护栏）
- **记忆与数据面**：[RFC-0006](../rfc/RFC-0006-strata-pipeline-and-data-plane.md)（`strata` 采集→处理→入库→消费全链路、MemOS 20,975 资产迁徙与 GB 级业务 ETL 暂存区）
