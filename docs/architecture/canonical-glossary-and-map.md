# AyinOS 统一架构命名字典与一页全景图（Canonical Glossary & Mental Map）

> **目的**：消除前期讨论中不断累积的近义词与概念重叠，把整套 AyinOS 架构压缩为 **6 块物理积木（日常核心 4 块） + 4 组运行时核心概念 + 8 大可独立产品模块**。后续所有 `ADR-0001..0009`、`RFC-0001..0006`、代码模块与人类视图均以此表和 [master-blueprint.md](master-blueprint.md) 为唯一命名准绳，不再另造平行术语。
> **状态**：`Converged (v3)`（Phase 1.5 冻结基线：已合入 [ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) 二维隐私格、`egress-policy.yaml` Ring-0 锁死、嵌入式 Thin SPA `:8780` + 独立预览源 `:8781`、`bwrap --unshare-net` UDS 隔离、`strata-{user,system}.db` 物理分库、纯 Go `modernc.org/sqlite` 统一与 [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) 八大可抽离产品模块）

---

## 一、一张图看清整座 AyinOS（6 块物理积木）

```mermaid
flowchart TB
    HUMAN["系统主人 Ayin<br/>轻交互：多常驻参谋层(Envoy) │ 重工作：驾驶舱(:8780)/IDE侧边栏/CLI 直操<br/>（双向接管 · 下层直操实时回流上层黑板，零意图割裂）"]

    subgraph CORE["积木 2：ayinosd（唯一常驻纯 Go 主核 · CGO_ENABLED=0 · 四库物理分离）"]
        AXIS["axis · 控制、调度与权威 IAM 核 (axis.db)<br/>对象树(Thread/Matter/Run/Step/Action) · SpaceACL · 黑板 · 编排策略 · 内置定时调度"]
        VESSEL["vessel · 统一底座与零信任执行面<br/>模型出境墙(Sentinel) · 本机 MCP Gateway · 分层沙箱(S0/S1无网UDS/S2/S2-VM) · 薄执行适配器"]
        STRATA["strata · 感知与十年记忆仓 (strata-user.db / strata-system.db)<br/>二维隐私(EgressClass ⊥ SpaceACL) · 热层 WAL+FTS5+CAS · 撤销防复活水位 · 远期 Parquet+DuckDB"]
        LENS["lens · 黑匣子留痕与评测核 (lens.db)<br/>全链路 Trace · 费用 · SLO 自主核验 · 去偏 Bandit 原始信号 · 每日进化日报"]
        WEB["web + apps/cockpit · 嵌入式 Thin SPA<br/>//go:embed (:8780 Cockpit API) + 独立预览源 (:8781 零主控 API/Cookie)"]
        AXIS <--> VESSEL
        AXIS <--> STRATA
        AXIS --> LENS
        VESSEL --> LENS
        WEB <--> AXIS
        LENS -.->|"快环实时限流/熔断 + 慢环 SLO/Bandit/Astra 复盘反馈"| AXIS
    end

    REG["积木 5：registry/（单一声明式资产库 · Git 管理）<br/>参谋(Envoys) · 技能(Skills) · 外部 Agent 能力卡 · 设备图谱<br/>providers/egress-policy.yaml（LOCKED Ring-0，严禁 Ring-2 自改）"]
    OPS["积木 4：Ops Surface（无 LLM 宿主机操作面 · ops/surface/）<br/>白名单只读诊断 + 受控写运维 + 自动回滚"]
    FORGE["积木 3：ayin-forge（带外维护厂 · 独立进程与 forge.db）<br/>专管改 AyinOS 自身代码与主核故障带外修复 · 直连人工校验 Ring-0 审批"]
    NODE["积木 6：ayin-node（v0.3+ · 过渡期 Hermesrelay）<br/>跑在 win1/win2 上的登录态浏览器、桌面与 CUA 手脚"]
    LINK["积木 1：AyinLink（Ring-0 独立底座 · 零向上依赖）<br/>全机智能代理(国内直连/海外智能/SG严格池/校网aTrust) · EasyTier私网与按需子网跳板 · R10传输 · 40s回滚"]

    HUMAN <-->|"飞书/CardKit · IDE侧边栏 · 嵌入式 Web (:8780 / 预览 :8781)"| WEB
    HUMAN -.->|"Ring-0 审批直连校验（不经 ayinosd） + 应急裸开逃生口"| FORGE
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

六块是部署清单。日常视图投影为主核 ayinosd、registry、AyinLink、带外维护四块。带外维护内 Ops Surface 执行白名单宿主机动词，Forge 独立持有候选树、审批和发布账本；两者各自部署。第六块远端 ayin-node 到 v0.3+ 接入。

| 标准名称 | 准确角色 | 收编/淘汰掉的旧混乱叫法 | 进程与仓库落位 |
|---|---|---|---|
| **`AyinLink`** | Ring-0 全机智能网络与多隧道聚合底座（国内直连 / 海外智能 / SG 严格池 / 校网 aTrust / EasyTier / R10 传输 / 40s 自动回滚）；Windows 按 `ayin-win2 → ayin-win1` 顺序推进 | 不再拆成「代理脚本 / 出口池 / 传输层」多个名字 | 当前原地试点 `/home/ayin/Current_Works/AyinLink` → 稳定后按 [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) 四阶段 SOP 归并 `ring0/ayin-link/`（0 向上依赖，运行时部署 `/srv/apps/ayin-link/`） |
| **`ayinosd`** | 唯一常驻纯 Go 主控守护进程（`CGO_ENABLED=0`、全仓统一 `modernc.org/sqlite`，目标空载 `≤ 80 MiB` / 硬上限 `< 150 MiB` RSS；CLI 叫 **`ayinos`**）；内含 `axis` / `vessel` / `strata` / `lens` 与嵌入式 `web`（`:8780` + 独立预览源 `:8781`），物理分库 `axis.db`、`strata-user.db`、`strata-system.db`、`lens.db` | 彻底淘汰把定时调度或策略门禁说成独立常驻服务的表述（它们均内置于 `axis` 包内）；淘汰把 `strata` 写成单文件 `strata.db` 或 `user.db` 的漂移叫法 | `cmd/{ayinosd,ayinos}` + `packages/{axis,strata,lens,vessel,web}` + `apps/cockpit/` + `adapters/{feishu,eval}` |
| **`ayin-forge`** | 物理独立的带外维护与自进化施工厂——**自动化医生**：主核改代码、主核挂掉后的带外修复均由它承担；**所有 Ring-0 审批（Authelia 后独立页面一次性挑战，另保留本地 CLI）均由 `ayin-forge` 直连人工独立校验，绝不轻信 `ayinosd` 代理** | 明确与「原生裸跑逃生口」区分：**`ayin-forge` 负责自动修断点，逃生口是你在等修好期间跳出 AyinOS 裸开原生 `codex`/`claude` 照常干活** | 独立 Python 进程 + 独立 `/srv/data/ayinos-oob/forge.db`（`ops/ayin-forge/`，0 `packages/*` 依赖） |
| **`Ops Surface`** | 无 LLM 的确定性宿主机运维操作面（读侧全局诊断 + 写侧受控变更与回滚） | 统一 `/srv/dsh-bridge` 原型与宿主机脚本边界 | 独立受控白名单执行面（`ops/surface/`，0 `packages/*` 依赖） |
| **`registry/`** | 全网唯一的声明式配置真源（Envoys / Skills / 外部 Agent 能力卡 / 个人设备资产图 / 供应商出境策略）；其中 **`registry/providers/egress-policy.yaml` 显式锁死为 Ring-0 不可变资产**（严禁 Ring-2 RSI 自动修改） | 淘汰「Feature Card 库 / Agent Card 库 / 资产图谱」三套并列叫法，统一归口 `registry/` | 本仓 `registry/`（受 JSON Schema 与 `check_repo.py` 校验） |
| **`ayin-node`** | 远端从节点轻代理（承接 `ayin-win1`/`win2` 登录态浏览器、桌面与 CUA）；过渡期由解耦后的 `Hermesrelay` 承担，正式归并排期 `v0.3+` | 明确不塞进 `AyinLink`，不污染 Ring-0 逃生底座 | 过渡期独立仓 `Hermesrelay` → `v0.3+` `apps/ayin-node/` |

### 2.2 四组运行时核心概念（逻辑概念边界）

#### A. 交互与身份（`Envoy` × `Workbench`）
- **`Envoy`（常驻参谋身份）**：不是重进程，而是 `registry/envoys/` 里的**可解耦组合配置 = `人格 Profile × SurfaceCap × SpaceACL × 默认模型 × Skill × MCP 视野`**（由 `axis.db` 的权威 IAM 表 `spaces`/`space_edges`/`space_grants` 统一裁决，彻底替代旧一维 `TrustZone`）。
  - 同一套「项目经理」人格可按 `SurfaceCap × SpaceACL` 派生完全隔离的投影：**对内版项目经理**（`owner_dm`，看个人与受权工程仓）与 **外派隔离版项目经理**（`external_group`，`SurfaceCap = T2_SHAREABLE`，仅可见 `external:*` 空间，零私人记忆与密钥，仅经人类显式签发才可向对内空间发布洁净新摘要）。
- **重工作直操（Direct-Drive）+ 双向接管**：你可以直接越过参谋操作编排器与执行器；**干到一半一键交给参谋接手（`ayinos adopt`）；参谋干到一半一键接管（`ayinos attach`）**；一切下层直操以可空 `producer_run_id` 的最高优先级条目写入黑板（`human_override`，`authority_rank = 100`），并携带单调整数 `egress_rank` 防污点降级泄露。
- **三源交互面隔离**：`ayinosd` 主控驾驶舱跑在 `127.0.0.1:8780`（`//go:embed` React 19 Thin SPA，4 视图，配合 `Origin`/`Sec-Fetch-Site`/短时 WS 票据防御 CSWSH），AI 生成的前端预览独立跑在 `127.0.0.1:8781`（`<run_id>.preview.<domain>`，零 `/api/v1/*` 路由与零主控 Cookie，决策条仅渲染在父驾驶舱框内），Ring-0 看板与飞书仅给清关摘要及深链，浏览器直达独立 Forge 审批页。

#### B. 状态五级树 + 黑板 + 二维正交隐私（[ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md)）
- **`Thread`**（聊天线程映射，飞书规范键 `thread_id || root_message_id || message_id`） ↔ **`Matter`**（长期事项 + 微美元/Token 双轨预算 + `asset_domain` + 共享黑板容器） → **`Run`**（一次编排运行，可嵌套最多 4 层，跟踪单调 `taint_egress_rank` 与可空实验标签 `experiment_id/treatment_arm/seed/epoch_idx`） → **`Step`**（单次原子执行） → **`Action`**（外部副作用幂等回执与 `unknown` 对账）。
- **黑板（Blackboard）**：`axis.db` 里按 `Matter` 分区的**共享索引公告栏**（每条存 `RefID + ≤800 字摘要 + 数据本体 URI/SHA-256 + space_id + 单调 egress_rank`，`producer_run_id` 可空以承载 Matter 级 `human_override`）。控制面只传摘要和句柄，原文留在 `strata`/Worktree，按需经 MCP Gateway 读取。
- **二维正交隐私格（`EgressClass ⊥ SpaceACL`）**：
  - 维度一 `EgressClass`（数据可去往哪类算力/出境端点）：`T2_SHAREABLE (0) < T1_OWNER_CLOUD (1) < T0_TRUSTED_API (2, 默认个人私密：本机 GPU + 经认证官方直连 DeepSeek / 阿里云百炼) < T0_LOCAL_ONLY (3, 严格本机零出网)`；所有派生物遵循单调传染 $\max$，严禁静默降级至云端，仅允许显式签名的 `DeclassificationEnvelope` 降密。
  - 维度二 `SpaceACL`（谁能读写哪个知识空间）：`owner:*`、`social:friend:<slug>`、`project:*`、`research:*`、`external:*`、`system:*`、`eval:*`（仅隔离 eval profile）由 `axis.db` 权威维护，`subspace_of` 严格**仅向下继承**，并由服务端直接签入 `ScopedToken`（零信任客户端 Header）。

#### C. 编排与分级暴露面（帕累托最优）
- 淘汰「Supervisor / Planner / 包工头 / 调度者 / Worker / Runner / Adapter」混用，全系统统一只用三个角色名：
  1. **`Strategy`（编排策略）**：挂在 `axis` 6 原语上的纯状态机插件；`v0.2` 硬交付 **2 种**（`single_agent` / `supervisor_dag`），`envoy_group` / `event_actor` / `reflection_debate` 归入 `v0.2.x–v0.3+` 演进；
  2. **`Coordinator`（上级编排节点，如参谋 / Planner）**：拥有较宽只读全局视野，负责拆解任务并按 `ChildGrants ⊆ ParentGrants`、`child.AllowedTools ⊆ Matter.PolicyFloor.AllowedMCPTools` 动态裁剪下级暴露面；
  3. **`Worker`（一线执行单元，底层由薄 `HarnessAdapter` 驱动 Codex / DSH / Claude / ARTEX）**：只拿到上级裁剪后的**极窄最小暴露面**（局部 Worktree + 极少工具 + 精准黑板句柄）。

#### D. 五档分级沙箱 + 三环闭环自进化 + 物理隔离评测
- **沙箱统一编号**：
  - **`S0`（进程内只读）**：轻循环参谋对话，无 Shell，仅经 MCP Gateway 读受权数据；
  - **`S1`（`bwrap --unshare-net` + `cgroups v2` + UDS 代理日常沙箱）**：主力编码/多仓协同/运维排查；**强制 `--unshare-net` 使宿主机 `127.0.0.1` 管理端口物理不可达**，每步按需选挂 UDS。私有工作树在启动前计入最高秩并禁用通用出网；**外部生产 SSH/DB 密钥绝不进入 `S1` 沙箱**（`external_prod_write` 经无 LLM `vessel` 代理执行）；
  - **`S2`（Rootless 无网容器，`v0.3+`）**：陌生开源仓库体检（ARTEX）、未知依赖安装与 Conformance 测试，强制 `--network=none`（严禁暴露 `docker.sock`）；
  - **`S2-VM`（独立微虚拟机 / KVM 内核级强隔离，`v0.3+`）**：专用于网安恶意样本处理、动态逆向分析等高危场景，绝不与宿主机共享 Linux 内核；
  - **`S3`（无 LLM `Ops Surface`）**：宿主机真实写运维，绝不给任何 Agent 沙箱 `sudo` 或 `docker.sock`。
- **三环闭环自进化**：
  - **`Ring-2`**（声明式 Skill / 参谋人格字段 / 流动民主模型权重；Skill YAML 仅存 `lifecycle: draft|active|deprecated`，灰度与冷却唯一真源在 `EvolutionContract` 与 `lens.db: evolution_lessons`）& **`Ring-1`**（外环代码 Adapter / 编排模板）：过确定性门禁 + 正交审计 + 不可篡改前置 SLO 自主核验 → 自动灰度 + 自动回滚；详细日志存 `/srv/data/ayinos/evolution-logs/`；
  - **`Ring-0`**（不可变核：`AyinLink` / `registry/providers/egress-policy.yaml` / 策略加载与执行器 / IAM 授权字段 / `axis` 核 / 验证核 / `ayin-forge` 自身）：严禁自动改，必须由 `ayin-forge` 直连人工审批；
  - **周期性系统级事故复盘**：定期或同类故障 7 天内反复止血 `≥3` 次时，仅基于对该模型获准的投影由 `gpt-6.2-astra` 抽象高阶根因并产出重构 RFC；
  - **评测与演示物理隔离**：`AyinEval`（`adapters/eval/`）与 `--demo-mode` 必须拉起经不可变 profile 启动器拉起 OS 隔离进程 `ayinosd --data-dir <ephemeral>`（绝不混用生产 `ayinosd`、虚拟 `DomainClock`、真实密钥或 `strata-user.db`）。

### 2.3 八大可独立产品模块、四大创新与四阶段里程碑速查

详细产品矩阵、反转分层 DAG 与防膨胀裁剪表见 **[master-blueprint.md](master-blueprint.md)** 与 **[ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md)**：

- **8 项独立导出目标（发布前逐项按 ADR-0009 验证）**（Go 导出前缀统一 `github.com/ayin-os/ayin-*`）：
  1. `AyinLink`（`ring0/ayin-link/`，Tier 0）
  2. `AyinAxis`（`packages/axis/`，Tier 1 零内部依赖 Go 叶包）
  3. `AyinStrata`（`packages/strata/`，Tier 1 零内部依赖 Go 叶包）
  4. `AyinLens`（`packages/lens/`，Tier 1 零内部依赖 Go 叶包）
  5. `AyinVessel`（`packages/vessel/`，Tier 2）
  6. `AyinCockpit`（`apps/cockpit/` + `packages/web/`，Tier 3）
  7. `AyinForge`（`ops/ayin-forge/`，Tier 0 带外 Python）
  8. `AyinEval`（`adapters/eval/`，Tier 2 独立实例评测与 4C 演示驱动）
- **4 大前沿创新支柱**：① 延迟人类覆盖去偏安全 Bandit RSI；② 因果最小充分交接切片与无损双向接管；③ 零 JVM 双时态二维隐私记忆湖与防复活撤销水位；④ OS 原生零回环 UDS 五档沙箱与三源信任切分。
- **4 个规范里程碑**：`v0.2`（核心 MVP，`2027.02`）→ `v0.2.x`（4C 一键 Docker `--demo-mode` + `AyinEval` + 1 篇左翼论文，`2027.03–05`）→ `v0.25 / S1`（`/srv/vol1` 扩容 + MemOS 6 阶段洗涤 + Qdrant/双时态 KG + 外部 Agent 懒采集 `authority_rank = 40` + S2 盲评）→ `v0.3+`（Parquet/DuckDB 冷湖、微信 38 万媒体回填、`S2`/`S2-VM`、ARTEX、`external_group` 参谋、`AyinNode`、MemOS/`ayin-paseo` 退役、`AyinLink` subtree 归并与开源发布）。

---

## 三、与总蓝图、核心 ADR 及六篇 RFC 的映射索引

- **一页产品与架构总蓝图**：[master-blueprint.md](master-blueprint.md)
- **核心新增架构决议**：[ADR-0008（二维隐私与 SpaceACL）](../adr/0008-tier0-egress-split-and-space-acl.md) · [ADR-0009（模块化 Monorepo 与产品抽离）](../adr/0009-modular-monorepo-and-product-extraction.md)
- **总控与调度**：[RFC-0001](../rfc/RFC-0001-control-plane-scheduler-and-dispatch.md)（`Converged v3`：`axis` 五级对象树、权威 IAM、双轨入口、`DomainClock`、活性超时与物理隔离 `--data-dir`）
- **编排与自进化**：[RFC-0002](../rfc/RFC-0002-multi-orchestration-and-self-evolution.md)（`Converged v4`：6 原语、可插拔策略与接口、黑板污点/可空覆盖、`lens` 原始信号与 Ring-0 `egress-policy.yaml` 保护）
- **底座与沙箱**：[RFC-0003](../rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md)（`Converged v5`：五层解耦、`bwrap --unshare-net` UDS 沙箱、无密钥 `external_prod` 代理、服务端绑定 `ScopedToken` 与污点安全热切换）
- **Ring-0 网络**：[RFC-0004](../rfc/RFC-0004-ayinlink-ring0-and-cross-node.md)（`Converged v3`：`AyinLink` 5 原语、`advertised_subnets[]`、`standalone` 降级、`win2→win1` 顺序与 `ADR-0009` 归并路径）
- **交互与权限**：[RFC-0005](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)（`Converged v2`：嵌入式 Thin SPA `:8780` + 独立预览源 `:8781` + CSWSH 防御、直连 `ayin-forge` Ring-0 审批、`--demo-mode` 与 `WS /api/v1/stream`）
- **记忆与数据面**：[RFC-0006](../rfc/RFC-0006-strata-pipeline-and-data-plane.md)（`Converged v2`：`EgressClass ⊥ SpaceACL`、四层记忆湖演进、MemOS 6 阶段洗涤、`/srv/vol1` 拓扑与上线后懒采集外部 Agent 记忆）
