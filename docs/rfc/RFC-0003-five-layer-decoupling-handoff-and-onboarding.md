# RFC-0003：五层正交解耦、分层沙箱、双向热切与外部 Agent 纳新

- **状态**：`Revised Draft (v4)`（已同步统一命名总图与最新批注：补全 `S2-VM` 微虚拟机内核隔离档、Envoy `Persona × TrustZone` 正交解耦组合、`Coordinator → Worker` 层级暴露面动态收窄）
- **日期**：2026-12-08
- **关联共识**：`Q4`（双物理执行形态）、`Q7`（五层解耦 + 统一本机 MCP Gateway + 单源声明式 Skill）、`Q8`（双轨热切 + Token 吊销）、`Q9`（纵向 MCP × 横向 A2A）、ARTEX 实战压测（双向桥接 + 供应链纳新管线）
- **前置依赖**：[RFC-0001 (v2)](RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002 (v3)](RFC-0002-multi-orchestration-and-self-evolution.md) · [统一命名字典与全景图](../architecture/canonical-glossary-and-map.md)

---

## 1. 设计目标：把一切异构模型、工具与 Agent 降级为可热换外设

当前宿主机最核心的架构债是**配置、凭据与状态多点复制**：Codex、DSH、Claude Code、Hermes、Paseo 各自维护一份 MCP 列表、技能目录、明文 API Key 和私有会话文件（导致 5 个 stdio MCP 被重复拉起吃 308 MiB、换工具就重开上下文、229 个本地脏补丁无法升级）。

本 RFC 在 `vessel` 层确立**五层正交解耦模型**、**五档分层沙箱与层级暴露面收窄架构**、**双向接管与双轨无损热切**，以及 **外部功能性 Agent（如 ARTEX）双向吸纳与二开管线**。

---

## 2. 五层正交解耦架构（Q7）

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ Layer 1 · Model & Sentinel 代理层（本机 127.0.0.1，零明文密钥下发）          │
│   逻辑路由名 → Provider/Model + 流动民主权重 + GPU 租约 + AyinLink 智能出口  │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 2 · 统一本机 MCP Gateway（Streamable HTTP over 127.0.0.1，已锁定）    │
│   聚合 strata / blackboard / ops / win1-desktop / feishu / calendar        │
│   按单次 Step 短期 ScopedToken(jti) 服务端动态过滤可见工具与数据作用域       │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 3 · 声明式知识与多常驻身份层（registry/ 单源托管，Ring-2 可进化）      │
│   • registry/skills/*.md   纯声明式 SOP + 触发元信息 + 依赖 MCP 声明        │
│   • registry/envoys/*.yaml 4 个个人常驻身份 + v0.3 外派外部群硬隔离身份     │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 4 · Plugin 扩展边界（严禁外部插件绕过 Gateway 直连核心 SQLite）        │
│   • 平台扩展：Strategy / 频道 Adapter / HarnessAdapter / MemoryProjector    │
│   • 外部原生插件：仅在各自沙箱内作黑盒工具运行，严禁直连 axis.db/strata.db   │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 5 · 薄 Harness & A2A Adapter 层（无状态可替换执行壳，支持双向接管）    │
│   • 本地轻循环：InProcessThinRunner（Go 协程直调 L1 + L2）                   │
│   • 本地重 Harness：Codex / DSH / Claude / Hermes-ACP 薄包装                 │
│   • 横向黑盒 Agent：A2A Adapter（ARTEX / 开源专业 Agent / 未来联邦实例）     │
└────────────────────────────────────────────────────────────────────────────┘
```

### 2.1 Layer 1：Sentinel 本地模型与凭据代理（消费 `AyinLink` 智能多域路由）
- 监听 `127.0.0.1`（或 Unix Domain Socket），暴露标准 OpenAI Responses/Chat Completions 与 Anthropic Messages 兼容接口；
- **零明文密钥铁律**：真实 API Key 仅存宿主机受限目录 `/srv/data/ayinos/secrets/`（`0600`）并只加载进 Sentinel 内存；任何托管执行器只拿短期 `ScopedToken`（绑定 `step_id + run_id + budget_limit + model_route`）；
- **消费 `AyinLink` 全能路由底座（已按批注校准）**：Sentinel 不把流量硬编码写死成单一地区，而是按供应商/目标服务的逻辑出口策略（`smart_auto` 智能分流 / `cn_direct` 国内直连 / `sg_strict` 高纯净海外 IP 严格池 / `campus_atrust` 校网隧道）路由至本机 `AyinLink`（详见 [RFC-0004](RFC-0004-ayinlink-ring0-and-cross-node.md)）；所有调用费用与延迟实时记入 `matters.budget_spent` 与 `lens.db`。

### 2.2 Layer 2：统一本机 MCP Gateway（已锁定协议）
- 取代多套重复 stdio MCP 子进程：全宿主机内部能力统一注册到 `ayinosd` 内嵌的 **MCP Gateway**，主传输采用 **MCP Streamable HTTP over `127.0.0.1`**（带 `Authorization: Bearer <ScopedToken>`），对仅支持 stdio 的老旧客户端配 20 行极轻 stdio-to-HTTP 转发器；
- **服务端动态裁剪**：客户端查 `tools/list` 时仅见 `PolicyFloor.AllowedMCPTools` 子集；`tools/call` 实时校验作用域与 Token 吊销态（吊销后毫秒级 `401`）。

### 2.3 Layer 3：声明式 Skill 与多常驻 Envoy 单源物化
- **Skill（`registry/skills/<id>/SKILL.md`）**：纯声明式 Markdown + YAML Frontmatter，启动 `Step` 时按意图筛选 `1–5` 条动态物化至隔离运行目录，结束即删，绝不污染宿主机全局 `~/.codex` / `~/.dsh` / `~/.hermes`；
- **多常驻 Envoy（`registry/envoys/<id>.yaml` · `Persona × TrustZone` 正交解耦）**：
  - 每个 Envoy 均由 **`人格 Profile × 信任域(TrustZone) × 默认模型 × Skill 集 × MCP 视野`** 自由组合而成，不是僵化写死的重进程；
  - **v0.2 首批 4 个个人常驻身份（`trust_zone = owner`）**：**秘书/总控**、**项目经理**、**架构师**、**老师**（共用 `ayinosd` 与黑板）；
  - **外派硬隔离投影（`Persona × external_group`）**：像“项目经理”这样既需要管你内部全局、又需要在有外部合作方/同学的群里对外协调的身份，按信任域正交派生出**外派硬隔离分身**（独立最小权限飞书 App + `trust_zone = external_group`，物理隔离你的个人记忆、私密对话与宿主机权限；对外沟通形成的合规摘要经审核/脱敏后单向回流至对内版黑板，杜绝外部群一句话注入套出私人数据）。

### 2.4 Layer 4：Plugin 边界硬切割
- **为什么外部原生插件严禁直连 `axis.db` / `strata.db`？** 防止重演旧宿主机 `dsh-memos-plugin`、Claude 旧脚本硬编码直连 Neo4j `:7474` 导致一改底层 schema 全机 15 个调用方一起崩的历史债。外部 Harness 自带插件（如 IDE 格式化/专用插件）可在其沙箱内照常作为黑盒运行，但所有涉及 AyinOS 核心状态与记忆的读写**必须经统一 MCP Gateway 或事件总线**。

### 2.5 Layer 5：薄 Harness Adapter 与双向接管解耦（批注新增）

```go
type HarnessAdapter interface {
    Kind() string // "in_process" | "codex" | "dsh" | "claude" | "a2a"
    Capabilities() AdapterCapabilities
    Start(ctx context.Context, env DispatchEnvelope) (RunnerHandle, error)
}
```

**双向接管协议（Human ↔ Envoy 完全双向解耦，不再割裂为两套世界）**：
1. **人接管参谋起的 Run（Downstream Takeover）**：参谋派出的 `Run#42` 跑到一半你想亲自上手，执行 `ayinos attach Run#42`（或在 Web 驾驶舱点「我来接管」）→ 走标准检查点交接吊销旧 AI Token，把同一个 Worktree、黑板上下文与你的个人交互式终端/Codex 直接交到你手里，结束后写回 `human_override`；
2. **参谋接管人手起的工作（Upstream Adoption）**：你自己直接拉起的工作——无论是通过轻量包装 `ayinos run codex` 启动（原生享受 Sentinel 计费 + MCP Gateway + 留痕），还是在任意本地目录临时执行 `ayinos adopt . --to architect`——干到一半不想自己盯时，一键把当前脏树基线、近期命令/对话摘要登记为 `Matter/Run` 交接给架构师或项目经理继续收尾；
3. **带外逃生保留（应急手动开关）**：当 `ayinosd` 自身出 Bug 崩溃、死循环或升级停机时，你随时仍可在终端直接敲原生 `codex` / `claude` 照常干活与救火，绝不被控制面锁死。

---

## 3. 五档分层沙箱与层级暴露面收窄（Sandbox Architecture · v4）

Agent 工程既不能把个人助手关进“断网盲盒”，也不能把所有层级的一线工蜂都暴露在全盘视野和危险内核下。核心原则是 **「上级编排宽视野 × 一线执行窄暴露 × 写破坏半径与密钥面锁死 × 高危样本独立内核」**：

### 3.1 五档物理沙箱矩阵（`S0 / S1 / S2 / S2-VM / S3`）

| 沙箱档位 | 适用场景 | 底层隔离机制 | 文件系统与视野边界 | 网络、跨机 CUA 与资源护栏 | 启动开销 |
|---|---|---|---|---|---|
| **Tier S0 · 进程内只读** | `InProcessThinRunner`（参谋日常对话、智囊团、摘要） | 同进程受限 Go 协程（无 Shell） | 零本地写权限；按 `TrustZone` 经 MCP Gateway 读受权记忆与 `ops.read.*` 全局诊断视图 | 仅通本机 Sentinel + 内存 MCP Gateway（可经 MCP Gateway 调跨机只读查询与轻 CUA）；活性超时 + 预算硬顶 | `< 1ms` |
| **Tier S1 · 日常工作树与多项目沙箱**（主力编码 / 协同 / 运维排查） | Codex / DSH / Claude 改代码、跨多仓联调、系统运维只读排查、跨机浏览器与桌面 CUA | **`bubblewrap (bwrap)`（User + Mount + PID NS）+ `cgroups v2` 切片 + 独立 `PGID`** | **读全局（按上级裁剪）× 写精准**：<br>• 系统库只读；按 `Coordinator` 下发的 `scopes` 挂 `0..N` 个只读参考仓与 `ops.read.*`；<br>• 仅对获准的 `1..N` 个目标 Worktree 与 `/tmp/ayinos-run/<step_id>` 开放写权；<br>• **OS 级物理隐藏** `~/.ssh`、`/srv/data/ayinos/secrets`、`~/.hermes/.env`、`/srv/data/ayin-wechat`、`axis.db`、`strata.db` | • **原生跨机协同**：经本机 MCP Gateway（`desktop.win1.*` / `browser.win1.*` / `cua.win1.*` / `node.*`）原生操控 `ayin-win1`/`win2` 浏览器与桌面（通道由主核 + `AyinLink` 托管，沙箱不裸持 SSH 私钥）；<br>• **默认顺畅出网**：经 `AyinLink` 智能代理出网，仅阻断宿主机敏感内网管理端口（`9090/7474/8000/6333`）；<br>• `cgroups v2` 限 `MemoryMax` 与 `PidsMax` 防 OOM | **`< 15ms`**，零镜像膨胀 |
| **Tier S2 · 强隔离无网容器** | 陌生外部仓库体检（如 ARTEX）、未知依赖构建、外部 Agent Conformance 实测、不可信脚本 | **Rootless Docker / Podman 容器**（`--cap-drop=ALL`, `no-new-privileges`, `--read-only` 根） | 仅挂临时可丢弃卷，宿主机目录零可见 | 体检强制 **`--network=none`（真断网）**；强制 `--memory`/`--cpus`/`--pids-limit` 硬限，跑完 `--rm` 销毁 | `~0.5–2s` |
| **Tier S2-VM · 独立微虚拟机（内核级强隔离）** | **网安恶意样本处理、未知二进制动态逆向分析**、需要独立假网/抓包/秒级快照还原的高危任务 | **KVM / Firecracker / QEMU microVM**（独立 Guest Linux 内核，**绝不与宿主机共享内核**） | 仅挂只读样本只读卷 + 易失内存盘；分析产出摘要与报告经单向脱毒出口落黑板，跑完即销毁镜像快照 | 默认完全断外网或仅接模拟假网（INetSim / 独立抓包虚拟网卡）；支持执行前快照与秒级还原 | `~0.2–2s` |
| **Tier S3 · 宿主机受控操作面** | 运维排查出根因后执行真实写操作：启停 systemd、改宿主机配置、清磁盘、切 release | **严禁给任何 Agent 沙箱开 `sudo` 或挂 `docker.sock`** | 仅由无 LLM 确定性 **`Ops Surface`**（白名单原语 + `shell=False` + `realpath` + 脱敏）执行 | 固定动作白名单 + L1/L2/Ring-0 审批回执 + 自动回滚保险丝 | 按操作 |

### 3.2 层级暴露面动态收窄（`Coordinator` → `Worker` 帕累托最优）

不同层级的 Agent 所需视野截然不同，绝不能把全机几十个 MCP 工具和全部仓库一股脑塞给底层执行工蜂：
- **上级 `Coordinator`（常驻参谋 / 架构师 / DAG 编排主脑）**：在 `PolicyFloor` 内持有较宽的只读全局视野（多项目目录索引、`ops.read.*`、黑板目录、设备资产图），用于做精准拆解与全局协调；
- **一线 `Worker`（Codex / DSH / Claude / 专项子 Agent）**：`Coordinator` 调用 `SpawnRun` / `DispatchStep` 时，必须按子任务需要**显式向下裁剪 3 项暴露面**（且受内核单调防降级校验 `child.Scopes ⊆ parent.Scopes`）：
  1. **文件系统挂载面**：仅挂该子任务必须读写的 Worktree 与依赖子目录，无关项目不挂；
  2. **MCP 工具白名单**：一线前端改样式工蜂只见 `blackboard.read` + 本地构建/预览工具，不可见 `ops.*`、飞书发信或跨机桌面工具；
  3. **黑板句柄与记忆域**：只注入与本子步相关的 `context_refs`（`≤800` 字摘要），保持上下文极净、推理更准且成本最低。

> **如何支持“系统运维”与“多项目协同”闭环？**
> - **系统运维**：Agent 在 Tier S0/S1 内通过 `ops.read.*` MCP（systemd/journal/ss/df/docker/inventory 全机只读 + 自动脱敏）与只读挂载 `/srv/ops` **完整统观全机状态并定位根因** → 生成结构化变更单 → 获批后交由 **Tier S3 无 LLM `Ops Surface`** 确定性落地并留回滚点；
> - **多项目协同**：单个 `Matter` 可声明多个只读依赖仓与多个可写 Worktree（每个 Worktree 各自持锁、各跑对应门禁），统一由 `supervisor_dag` 编排跨仓联调。

---

## 4. 双轨无损热切状态机（Q8 · 已锁定在途对账原则）

1. **轻会话轮次级秒切模型（`InProcessThinRunner`）**：规范消息流由 `ayin-axis` 持有，任意两轮间更改 `model_route`，下一轮经 Sentinel 直接切模型。
2. **重 Harness 检查点级无损热切（Codex ↔ DSH ↔ Claude ↔ ARTEX ↔ 人类终端）**：复用 [packages/axis/handoff.go](../../packages/axis/handoff.go) 4 态机：
   - **`BeginHandoff`**：服务端毫秒级吊销旧 `ScopedToken` → 通知旧 Runner 停稳（5s 兜底 `-PGID SIGKILL`）；
   - **`InventoryHandoff`**：扫描同一 Worktree 脏文件精确 SHA-256（含 `human.worktree_delta`）；**若存在 `actions.state='unknown'` 外部写入，强制先对账收口才放行切换（已锁定）**；旧阶段摘要写黑板；
   - **`RevokeHandoff`**：事务递增 `writer_epoch`（拒绝一切旧纪元迟到回调）；
   - **`TakeOver`**：0-LLM 拼装含 `human_override`、脏文件清单与黑板句柄的交接包，冷启目标 Harness（或交由人类终端）接管同一 Worktree。

---

## 5. 横向 A2A 协议与外部功能性 Agent（如 ARTEX）双向吸纳及二开管线（Q9）

### 5.1 协议分工红线
- **内部多 Agent 协作**：Go 原生 6 原语 + 黑板句柄；
- **纵向工具/数据源**：统一本机 MCP Gateway（Streamable HTTP over `127.0.0.1`）；
- **横向黑盒/外域智能体**（过渡期现役 Hermes、开源完整功能性 Agent 如 ARTEX、未来联邦实例）：标准 **A2A Adapter** + `registry/agents/<name>.yaml` 能力卡。

### 5.2 外部功能性 Agent 的「双向桥接」与 4 步纳新二开管线

```text
         上行委派：ayin-axis ──(A2A / 薄 Runner Adapter)──→ [ARTEX 独立进程 (127.0.0.1)]
                                                                   │
         下行接管：←──(Sentinel 模型代理：无明文 Key + 智能出口)────┤
                  ←──(统一本机 MCP Gateway：按 Run 短期 Token)─────┘
```

1. **Step 1 · Tier S2 零信任无网沙箱体检**：浅克隆核查开源 License（如 AGPL 传染边界）、RAM/盘预算、协议面与外发遥测，报告落黑板；
2. **Step 2 · 纳管定级与 L2 部署确认**：遵循 `L1 双向黑盒 > L2 补丁 > L3 独立仓二开`；经你一键批复后按 SOP 落位：源码/二开仓 `/home/ayin/Current_Works/<name>`、运行版 `/srv/apps/<name>/releases/<rev>`、数据 `/srv/data/<name>`，仅绑 `127.0.0.1`，登记 `/srv/ops/inventory/` 与 `registry/agents/`；
3. **Step 3 · 最高法院 Conformance Suite 验收（4 项全绿才启用）**：① 派发与流式事件归一；② 父 Run 取消级联终止子任务且已吊销 Token 被拒；③ 重启回执不重发；④ 越权访问未授权记忆被 MCP Gateway 硬拒；
4. **Step 4 · 独立二开与上游追更闭环**：二开在独立仓隔离 Worktree 推进，每次发版重跑 Conformance Suite 后原子切 release；`ayin-chronos` 低频拉上游新版在 Tier S2 沙箱自动试合二开分支并跑回归，只把变更与冲突简报呈报给你拍板。

---

## 6. v0.2 必建边界 & 收敛状态

- **v0.2 必建**：Sentinel 本地代理 + 统一本机 MCP Gateway（Streamable HTTP）+ **Tier S0 & Tier S1（`bwrap` + `cgroups v2`，含 `Coordinator → Worker` 层级暴露面裁剪 + 原生跨机 CUA MCP 通道 + 默认经 `AyinLink` 出网）** + 单源 `registry/skills/` & 4 个个人常驻 `registry/envoys/`（支持 `Persona × TrustZone` 模型）+ `InProcessThinRunner` / `codex` / `dsh` 适配器 + 双向接管 CLI（`ayinos run/attach/adopt`）与双轨热切。
- **v0.3+ 预留**：Tier S2 自动化外部仓库纳新管线、**Tier S2-VM 微虚拟机沙箱（网安样本与动态逆向）**、横向 A2A 实接（Hermes / ARTEX 等）、外派硬隔离 Envoy（如项目经理外部群分身）。
- **状态**：已同步统一命名总图，待全部 6 篇 RFC 齐备后交 `gpt-6.2-astra` 统一红队审计。
