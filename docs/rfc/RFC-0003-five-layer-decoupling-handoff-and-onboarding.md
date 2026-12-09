# RFC-0003：五层正交解耦、分层沙箱、双向热切与外部 Agent 纳新

- **状态**：`Converged (v5)`（Phase 1.5 冻结基线 · 已收口全部 P0/P1 红队缺陷：Tier S1 `bwrap --unshare-net` + 每步 UDS 代理防宿主机回环逃逸、`external_prod` 零密钥入沙箱的无 LLM Broker、服务端绑定 `ScopedToken` + 单调污点热切守卫、`egress-policy.yaml` Ring-0 锁定、生产禁用 Middleware 钩子、`Persona × SurfaceCap × SpaceACL`、`HarnessAdapter.Kind()` 对齐与永久禁用 `docker.sock`）
- **日期**：2026-12-08
- **关联共识**：`Q4`（双物理执行形态）、`Q7`（五层解耦 + 统一本机 MCP Gateway + 单源声明式 Skill）、`Q8`（双轨热切 + Token 吊销）、`Q9`（纵向 MCP × 横向 A2A）、ARTEX 实战压测（双向桥接 + 供应链纳新管线）
- **前置依赖**：[总蓝图](../architecture/master-blueprint.md) · [统一命名字典与全景图 (v3)](../architecture/canonical-glossary-and-map.md) · [ADR-0008](../adr/0008-tier0-egress-split-and-space-acl.md) · [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) · [RFC-0001 (v3)](RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002 (v4)](RFC-0002-multi-orchestration-and-self-evolution.md)

---

## 1. 设计目标：把一切异构模型、工具与 Agent 降级为可热换外设

当前宿主机最核心的架构债是**配置、凭据与状态多点复制**：Codex、DSH、Claude Code、Hermes、Paseo 各自维护一份 MCP 列表、技能目录、明文 API Key 和私有会话文件（导致 5 个 stdio MCP 被重复拉起吃 308 MiB、换工具就重开上下文、229 个本地脏补丁无法升级）。

本 RFC 在 **`AyinVessel`（`packages/vessel/`，Tier-2 可独立导出模块）** 确立**五层正交解耦模型**、**OS 原生五档分层沙箱（`bwrap --unshare-net` + UDS 能力代理）与层级暴露面收窄架构**、**双向接管与防污点双轨无损热切**，以及 **外部功能性 Agent（如 ARTEX）双向吸纳与二开管线**。按 [ADR-0009](../adr/0009-modular-monorepo-and-product-extraction.md) 倒置 DAG，`packages/axis` 定义 `HarnessAdapter` 等核心接口，`packages/vessel` 依赖 `{axis, strata, lens}` 实现之，消除任何循环依赖。

---

## 2. 五层正交解耦架构（Q7）

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ Layer 1 · Model & Sentinel 出口防火墙（UDS / 127.0.0.1，零明文密钥下发）      │
│   读取 Ring-0 `registry/providers/egress-policy.yaml` + ADR-0008 4 级出境格 │
│   逻辑路由名 → 服务端校验 taint_egress_rank <= DestClearance → AyinLink 出口│
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 2 · 统一本机 MCP Gateway（Streamable HTTP over per-step UDS / loopback）│
│   聚合 strata / blackboard / ops.read / extprod Broker / win1-cua / feishu  │
│   服务端按 `ScopedToken(jti)` 绑定 SpaceGrants + DestClearance + SurfaceCap  │
│   （严禁信任任何客户端 Header 声明 DestClearance！）                         │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 3 · 声明式知识与多常驻身份层（registry/ 单源托管）                     │
│   • registry/providers/egress-policy.yaml  【Ring-0 不可变，禁 Ring-2 自改】 │
│   • registry/skills/<id>/SKILL.md          声明式 SOP（lifecycle: draft|     │
│                                            active|deprecated；灰度归 lens）  │
│   • registry/envoys/<id>.yaml              Persona × SurfaceCap × SpaceACL   │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 4 · Plugin 扩展边界（严禁外部插件绕过 Gateway 直连核心 SQLite）        │
│   • 平台扩展：Strategy / 频道 Adapter / HarnessAdapter / MemoryBackend       │
│   • 外部原生插件：仅在各自沙箱内作黑盒工具运行，严禁直连 axis.db/strata-*.db │
├────────────────────────────────────────────────────────────────────────────┤
│ Layer 5 · 薄 Harness & A2A Adapter 层（无状态可替换执行壳，支持双向接管）    │
│   • 本地轻循环：InProcessThinRunner（Go 协程直调 L1 + L2）                   │
│   • 本地重 Harness：codex / dsh / claude / hermes-acp / deterministic_gate   │
│   • 横向黑盒 Agent：A2A Adapter（ARTEX / 开源专业 Agent / 未来联邦实例）     │
└────────────────────────────────────────────────────────────────────────────┘
```

### 2.1 Layer 1：Sentinel 本地模型与出境防火墙（消费 `ADR-0008` 与 `AyinLink`）
- **接入形态**：对 S0 进程内调用走内存直调，对 S1 沙箱通过每步独立 UDS（`/run/ayinos/steps/<step_id>/sentinel.sock`）提供 OpenAI Responses/Chat Completions 与 Anthropic Messages 兼容接口；
- **零明文密钥铁律**：真实 API Key 仅存宿主机受限目录 `/srv/data/ayinos/secrets/`（`0600`）并只加载进 Sentinel 内存；任何托管执行器只拿短期 `ScopedToken`（服务端内存绑定 `jti → {step_id, run_id, matter_id, writer_epoch, grant_epoch, dest_clearance, space_grants[], surface_cap, allowed_tools[], budget_subcap}`）；
- **Ring-0 `egress-policy.yaml` 强制执行**：
  - 所有模型/Embedding/Reranker 端点必须在 `registry/providers/egress-policy.yaml`（**显式定级 Ring-0，仅人工审批可改，严禁 Ring-2 RSI 自动修改**）中钉死 `base_url_pin`、`tls_sni_pin` 与 `egress_clearance`（`T0_LOCAL_ONLY > T0_TRUSTED_API > T1_OWNER_CLOUD > T2_SHAREABLE`，缺省 fail-closed `deny`）；
  - `T0_TRUSTED_API` 仅允许本机回环模型及经认证的 `official_compliant_direct` 官方直连端点（**DeepSeek Official**、**Alibaba Bailian Official**）；**硬封禁**第三方中转站及历史 `memos.memtensor.cn`；
  - 每次发往上游模型前，Sentinel 强制核验 `runs.taint_egress_rank <= provider.egress_clearance`，否则 fail-closed 拒发（绝不静默降级或偷送至更低清关等级模型）；
- **AyinLink 降级**：生产实例仅在已批准的目的地和路由允许时使用 local_direct；要求 sg_strict 时拒绝降级。离线 Demo 仅回放本地 Cassette。
- **生产禁用 `SentinelMiddleware` 钩子**：Sentinel 暴露有序中间件接口，用于 `adapters/eval/` 的 Cassette 录放与 Chaos 故障注入；**`profile == "prod"` 启动时若检测到任何 Cassette/Chaos 中间件处于启用态，内核必须拒绝启动**；录制前强制剥离 `ScopedToken` 及任何凭据头，且严禁在生产 `ayinosd` 进程内运行基准评测。合成基准另起隔离 eval 实例。MemOS S2 的 50 题盲评仅在第四种不可变 profile `private-bench` 中运行，独立只读进程仅挂冻结私有快照与只读黄金集，禁用 Cassette/Chaos、生产库写入、Forge/Ops 和外部动作。Sentinel 按每题及召回材料的最高 `egress_rank` 将推理限于本机 GPU 或 ADR-0008 签审直连 API，rank 3 只准本机 GPU。[实例启动契约](RFC-0001-control-plane-scheduler-and-dispatch.md)

### 2.2 Layer 2：统一本机 MCP Gateway（服务端绑定权限 + `external_prod` 无 LLM Broker）
- **传输协议**：全宿主机内部能力统一注册到 `ayinosd` 内嵌的 **MCP Gateway**（MCP Streamable HTTP over 每步独立 UDS `/run/ayinos/steps/<step_id>/mcp.sock`；S1 沙箱内通过极轻 `ayinos _s1-bridge` 映射到沙箱私网 `127.0.0.1`，老旧仅支持 stdio 客户端配 20 行 stdio-to-HTTP 转发器）；
- **服务端单一真相鉴权（绝不信任客户端 Header）**：
  - **严禁**接受客户端通过 HTTP Header（如 `X-Dest-Clearance`）自行声明出境清关等级（防止被提示词注入的 S1 Worker 伪造 `T0_LOCAL_ONLY` 读私密记忆）；
  - `DestClearance`、`SpaceGrants`（查 `axis.db` 权威 IAM 表）、`SurfaceCap` 与 `AllowedTools` 一律由 `axis` 在 `DispatchStep` 时从 Sentinel 路由与 `Matter.PolicyFloor` 服务端计算并锁死在 `ScopedToken(jti)` 中；
  - `tools/list` 仅列授权子集。每次调用和逐块返回都受短期租约、当前 grant_epoch、数据版本及交付围栏约束；返回前提交 `runs.taint_egress_rank = max(旧值, 实际输入.egress_rank)`，拒绝过期身份。
- **`external_prod` 无 LLM Broker 工具（修复密钥入沙箱风险）**：
  - 外部受托生产环境（`asset_domain = external_prod`）的 SSH 私钥与生产库密码仅存 `/srv/data/ayinos/secrets/external/<project>/`（`0600`），**绝不注入或挂载进任何持有 LLM 上下文的 S1 沙箱**；
  - S1 仅在沙箱编写、运行清洗代码并产出数据。沙箱外 Broker 按 [RFC-0005 §5](RFC-0005-surfaces-cockpit-and-permission-flow.md) 的封闭动词表解析目标、校验参数及不可变工件，复验 L2 后执行预装操作，返回清关回执。
- **生产禁用 `MCPMiddleware` 钩子**：同 Layer 1，仅允许在隔离 `--data-dir` 评测/演示实例启用 Cassette/Chaos 拦截（剥离 Token 与敏感头），生产配置硬拒绝加载。

### 2.3 Layer 3：声明式 Skill 与多常驻 Envoy 单源物化（`Persona × SurfaceCap × SpaceACL`）
- **Skill（`registry/skills/<id>/SKILL.md`）**：纯声明式 Markdown + 极简 YAML Frontmatter（仅保留 `lifecycle: draft | active | deprecated`、触发元信息与依赖 MCP 声明；**不在 YAML 中复制 `Quarantine/Promoted` 灰度或冷却状态**，灰度与冷却唯一真源归 `RFC-0002` 的 `EvolutionContract` 与 `lens.db: evolution_lessons`）。启动 `Step` 时按意图动态物化 `1–5` 条至隔离运行目录，结束即删，绝不污染 `~/.codex` / `~/.dsh` / `~/.hermes`；
- **多常驻 Envoy（`registry/envoys/<id>.yaml` · `Persona × SurfaceCap × SpaceACL` 正交解耦）**：
  - 每个 Envoy 由 **`人格 Profile × 交互面能力上限(SurfaceCap) × 空间授权(SpaceACL，权威存 axis.db) × 默认模型 × Skill 集`** 组合；只有人格/提示属于 Ring-2，工具权限、主体、SurfaceCap、SpaceACL 来自独立 Ring-0 IAM 声明；
  - **v0.2 首批 4 个个人常驻身份（`owner` 主人面）**：**秘书/总控**、**项目经理**、**架构师**、**老师**（共用 `ayinosd` 与黑板）；
  - **外派硬隔离投影（`Persona × external_group SurfaceCap × external:<slug> SpaceACL`，v0.3+）**：外部团队群绑定独立最小权限飞书 App，`SurfaceCap` 硬锁 `T2_SHAREABLE`，`SpaceACL` 仅授目标 `external:<slug>`，与 `owner:personal` 及各 `social:friend:*` 物理零交集；跨空间发布需人类 L2 签发脱敏新事件。

### 2.4 Layer 4：Plugin 边界硬切割
- 外部原生插件（如 IDE 格式化/专用插件）可在其沙箱内作黑盒运行，但**严禁直连 `axis.db` / `strata-user.db` / `strata-system.db` / `lens.db`**，彻底杜绝旧宿主机多插件硬编码直连 Neo4j `:7474` 导致一改底层全机崩溃的历史债；所有核心状态与记忆读写必须经统一 MCP Gateway 或事件总线。

### 2.5 Layer 5：薄 `HarnessAdapter` 与双向接管解耦

```go
// 定义在 Tier-1 叶子包 packages/axis（零向上依赖），由 packages/vessel 实现
type HarnessAdapter interface {
	Kind() string // "in_process" | "codex" | "dsh" | "claude" | "a2a" | "deterministic_gate" | "hermes-acp"
	Capabilities() AdapterCapabilities
	Start(ctx context.Context, env DispatchEnvelope) (RunnerHandle, error)
}
```

**双向接管协议（Human ↔ Envoy 完全双向解耦）**：
1. **人接管参谋起的 Run（Downstream Takeover）**：执行 `ayinos attach Run#42`（或在 Web 驾驶舱点「我来接管」）→ 走标准检查点交接吊销旧 AI Token，把同一 Worktree、黑板上下文与你的个人交互式终端/Codex 交到你手里，结束后写回 `human_override`；
2. **参谋接管人手起的工作（Upstream Adoption）**：无论通过 `ayinos run codex` 启动还是在本地目录执行 `ayinos adopt . --to architect`，一键将当前脏树基线与摘要登记为 `Matter/Run` 交由架构师或项目经理收尾；
3. **带外逃生保留（应急手动开关）**：`ayinosd` 异常或停机时，随时可在终端裸开原生 `codex` / `claude` 照常干活与救火，绝不被控制面锁死。

---

## 3. OS 原生五档分层沙箱与层级暴露面收窄（Sandbox Architecture · v5）

核心原则：**「上级编排宽视野 × 一线执行窄暴露 × 内核级断宿主机回环与密钥面锁死 × 高危样本独立内核」**。

### 3.1 五档物理沙箱矩阵（`S0 / S1 / S2 / S2-VM / S3`）

S1 启动前，调度器逐挂载核对来源空间/版本及其最高 `egress_rank`（定级不明按 3，来源空间不明拒挂），把整棵挂载连同历史输入计入 Run 污点并提交，然后才能启动进程。任何私有工作树一律禁挂通用 `egress.sock`。可变挂载的内容变更须重新定级再开放；无法冻结内容或截住更新则按最高秩处理。子 Run、重试与交接执行相同步骤。挂载登记与撤权共用围栏，覆盖从预留到退出的每个 attempt。撤销涉及该空间的 grant 时，内核必须在提交前同步冻结并杀净每个受影响的 S1 cgroup，拆除其 mount namespace，使已打开文件的 FD 随持有进程关闭。顺序、失败处理与验收见 [ADR-0008 §2.1](../adr/0008-tier0-egress-split-and-space-acl.md)。

| 每步 UDS（按需挂入，默认无能力） | 用途与唯一允许的对端 |
|---|---|
| `sentinel.sock` | 模型推理，只能到本步批准的模型端点，比较实际目的地清关与当前 Run 高水位。 |
| `mcp.sock` | 仅本步已授的 Gateway 动词/目标；读写和返回字节分别复核授权。 |
| `egress.sock` | 仅全公开输入且显式授权的 Step 可访问登记的公网目的地。后续读取更高秩数据前先撤销此能力并关流。 |
| `preview.sock` | 仅向本 Run 已认证、清关通过的预览代理反向供给页面、资源及 HMR。私有挂载或敏感输入触发 [RFC-0005 §2.3 的浏览器响应策略](RFC-0005-surfaces-cockpit-and-permission-flow.md)。 |

各 socket 绑定 step_id、jti、租约、grant_epoch、writer_epoch 与服务端目的地白名单。网络代理在最终连接时验证解析到的地址、主机、端口、TLS 身份和路由，逐跳重验重定向；通用代理拒绝回环、私网、链路本地及宿主机。租约到期、撤权、热切或 Step 退出时使能力失效并关闭存量连接、隧道和流。验收覆盖私有挂载无法外送，以及本地敏感进度经飞书投影时无正文。

| 沙箱档位 | 适用场景 | 底层隔离机制 | 文件系统与视野边界 | 网络、跨机 CUA 与资源护栏 | 启动开销 |
|---|---|---|---|---|---|
| **Tier S0 · 进程内只读** | `InProcessThinRunner`（参谋日常对话、智囊团、摘要） | 同进程受限 Go 协程（无 Shell） | 零本地写权限；按 `SpaceACL ∩ EgressClass` 经 MCP Gateway 读受权记忆与 `ops.read.*` | 内存直调 Sentinel + MCP Gateway（可经 MCP 调跨机只读查询与轻 CUA）；三段式活性超时 + 预算硬顶 | `< 1ms` |
| **Tier S1 · 日常工作树与多项目沙箱**（主力编码 / 协同 / 运维排查） | Codex / DSH / Claude 改代码、跨多仓联调、系统运维只读排查、跨机浏览器与桌面 CUA | **`bwrap --unshare-user --unshare-pid --unshare-ipc --unshare-net --die-with-parent` + `cgroups v2` 切片 + 独立 `PGID`** | **读全局（按上级裁剪）× 写精准**：<br>• 系统库只读；按 `Coordinator` 下发 `scopes` 挂 `0..N` 只读参考仓与 `ops.read.*`；<br>• 仅对获准 `1..N` 目标 Worktree 与 `/tmp/ayinos-run/<step_id>` 开放写权；<br>• **OS 级物理隐藏** `~/.ssh`、`/srv/data/ayinos/secrets`（含 `external/`）、`~/.hermes/.env`、`/srv/data/ayin-wechat`、`axis.db`、`strata-*.db`、`lens.db` | • **真断宿主机回环（解决共享 netns 漏洞）**：因启用 `--unshare-net`，S1 仅见私网 loopback，**内核级物理不可达宿主机 `127.0.0.1` 管理端口**（`:9090` Mihomo / `:7474` Neo4j / `:8000` MemOS / `:6333` Qdrant / `:8780` Cockpit API）；<br>• **每步 UDS 能力代理**：按上表为每步选挂 `/run/ayinos/steps/<step_id>/{sentinel,mcp,egress,preview}.sock`，沙箱内极轻静态 `ayinos _s1-bridge`（~150 LOC）将其映射至私网 `127.0.0.1:{18080,18081,18082}`；`egress.sock` 经 `AyinLink` 出网并硬拦截 RFC1918/回环/链路本地/宿主机端口；前端预览经 `preview.sock` 反向接隔离 `:8781`；<br>• **原生跨机协同**：经 `mcp.sock` 调受权 `desktop/browser/cua.win1.*`；`cgroups v2` 限 `MemoryMax`/`PidsMax` | **暖缓存 p95 `< 15ms`**（测量口径见总蓝图 §5），零镜像膨胀，无需 root/eBPF |
| **Tier S2 · 强隔离无网容器** | 陌生外部仓库体检（如 ARTEX）、未知依赖构建、外部 Agent Conformance 实测、`adapters/eval/` SWE-bench 容器 | **Rootless Podman / Docker 容器**（`--cap-drop=ALL`, `no-new-privileges`, `--read-only` 根；**永久禁止挂载 `/var/run/docker.sock`**；U06 和设备核验通过后重型 eval 使用 rootless Podman + `graphroot=/srv/vol1/eval/podman` 保护 `/`） | 仅挂临时可丢弃卷，宿主机目录零可见 | 体检强制 **`--network=none`（真断网）**；强制 `--memory`/`--cpus`/`--pids-limit` 硬限，跑完 `--rm` 销毁 | `~0.5–2s` |
| **Tier S2-VM · 独立微虚拟机（内核级强隔离）** | **网安恶意样本处理、未知二进制动态逆向分析**、独立假网/抓包/秒级快照还原 | **KVM / Firecracker / QEMU microVM**（独立 Guest Linux 内核，**绝不与宿主机共享内核**） | 仅挂只读样本卷 + 易失内存盘；报告经单向脱毒落黑板，跑完即毁快照 | 默认完全断外网或仅接模拟假网（INetSim / 独立抓包虚拟网卡）；支持秒级还原 | `~0.2–2s` |
| **Tier S3 · 宿主机受控操作面** | 运维排查定位根因后执行宿主机真实写操作；外部受托生产环境 `external_prod` 凭据执行 | **严禁给任何 Agent 沙箱开 `sudo` 或挂 `/var/run/docker.sock`** | 仅由无 LLM 确定性 **`Ops Surface`**（`ops/surface/`）与 `vessel` 无 LLM `extprod` Broker（白名单原语 + `shell=False` + `realpath` + 脱敏）执行 | 固定动作白名单 + L1/L2/Ring-0 审批回执 + 自动回滚保险丝 | 按操作 |

### 3.2 层级暴露面动态收窄（`Coordinator` → `Worker` 帕累托最优）

- **上级 `Coordinator`（常驻参谋 / 架构师 / DAG 编排主脑）**：在 `Matter.PolicyFloor` 内持有较宽的只读全局视野（多项目目录索引、`ops.read.*`、黑板目录、设备资产图），用于任务拆解与协调；
- **一线 `Worker`（Codex / DSH / Claude / 专项子 Agent）**：`Coordinator` 调用 `SpawnRun` / `DispatchStep` 时，按子任务需要显式向下裁剪 3 项暴露面（内核按 `child.AllowedTools ⊆ Matter.PolicyFloor.AllowedMCPTools` 及 `child.SpaceGrants ⊆ parent.SpaceGrants` 校验单调防降级，确保 S0 只读前台可通过 `axis.spawn_run` 在 `Matter.PolicyFloor` 范围内合法派生 S1 编码 Worker）：
  1. **文件系统挂载面**：仅挂该子步必须读写的 Worktree 与依赖子目录，无关项目不挂；
  2. **MCP 工具白名单**：前端改样式工蜂只见 `blackboard.read` + 本地构建/预览工具，不可见 `ops.*`、`extprod.*`、飞书发信或跨机桌面工具；
  3. **黑板句柄与记忆域**：仅注入与本子步相关的 `context_refs`（`≤ 800` 字摘要），保持上下文极净、推理更准且成本最低。

---

## 4. 防污点双轨无损热切状态机（Q8 · 锁定在途对账与污点守卫）

1. **轻会话轮次级秒切模型（`InProcessThinRunner` · 增补污点守卫）**：
   - 规范消息流由 `axis` 持有；在两轮间热切 `model_route` 时，内核与 Sentinel 强制检查 **`target_model.egress_clearance >= run.taint_egress_rank`**；
   - 若当前 Run 已接触 `T0_LOCAL_ONLY` 或 `T0_TRUSTED_API` 数据而目标模型清关等级更低（例如试图从 `deepseek-official` 切到海外 `anthropic-official`），内核 **fail-closed 阻断热切**，除非经显式脱敏/去敏重开干净上下文（`DeclassificationEnvelope`），彻底杜绝轮次重放泄密。
2. **重 Harness 检查点级无损热切（Codex ↔ DSH ↔ Claude ↔ ARTEX ↔ 人类终端）**：复用 [packages/axis/handoff.go](../../packages/axis/handoff.go) 4 态机：
   - **`BeginHandoff`**：服务端毫秒级吊销旧 `ScopedToken` → 通知旧 Runner 停稳（按 RFC-0001 §5.3 核验身份、5s 后终止本步 cgroup）；
   - **`InventoryHandoff`**：扫描同一 Worktree 脏文件精确 SHA-256（含 `human.worktree_delta`）；**若存在 unknown 或派发中未收回执的外部写入，强制先对账收口才放行切换**；旧阶段摘要（带 `space_id` + `egress_rank`）写黑板；
   - **`RevokeHandoff`**：事务递增 `writer_epoch`（拒绝一切旧纪元迟到回调）；
   - **`TakeOver`**：经 `HandoffPackBuilder`（默认 0-LLM 拼装含 `human_override`、脏文件清单与黑板句柄的交接包；可插拔支持因果最小充分切片）冷启目标 Harness（或交由人类终端）接管同一 Worktree，同时核验目标模型满足 `egress_clearance >= run.taint_egress_rank`。

---

## 5. 横向 A2A 协议与外部功能性 Agent（如 ARTEX）双向吸纳及二开管线（Q9）

### 5.1 协议分工红线
- **内部多 Agent 协作**：Go 原生 6 原语 + 黑板句柄；
- **纵向工具/数据源**：统一本机 MCP Gateway（Streamable HTTP over per-step UDS / loopback）；
- **横向黑盒/外域智能体**（过渡期现役 Hermes、开源完整功能性 Agent 如 ARTEX、未来联邦实例）：标准 **A2A Adapter** + `registry/agents/<name>.yaml` 能力卡。

### 5.2 外部功能性 Agent 的「双向桥接」与 4 步纳新二开管线

```text
         上行委派：ayin-axis ──(A2A / 薄 Runner Adapter)──→ [ARTEX 独立进程 (隔离沙箱/私网)]
                                                                   │
         下行接管：←──(Sentinel 防火墙：无明文 Key + 出境格 + 出口)─┤
                  ←──(统一 MCP Gateway：服务端绑定 ScopedToken)─────┘
```

1. **Step 1 · Tier S2 零信任无网沙箱体检**：Rootless Podman `--network=none` 浅克隆核查开源 License（如 AGPL 传染边界）、RAM/盘预算、协议面与外发遥测，报告落黑板；
2. **Step 2 · 纳管定级与 L2 部署确认**：遵循 `L1 双向黑盒 > L2 补丁 > L3 独立仓二开`；获批后按 `/srv/ops` SOP 落位：源码 `/home/ayin/Current_Works/<name>`、运行版 `/srv/apps/<name>/releases/<rev>`、数据 `/srv/data/<name>`，仅绑 `127.0.0.1` / UDS，登记 `/srv/ops/inventory/` 与 `registry/agents/`；
3. **Step 3 · 最高法院 Conformance Suite 验收（4 项全绿才启用）**：① 派发与流式事件归一；② 父 Run 取消级联终止子任务且已吊销 Token 被拒；③ 重启回执不重发；④ 越权访问未授权空间/出境级记忆被 MCP Gateway 硬拒；
4. **Step 4 · 独立二开与上游追更闭环**：二开在独立仓隔离 Worktree 推进，每次发版重跑 Conformance Suite 后原子切 release；低频在 Tier S2 沙箱试合上游新版并仅呈报冲突简报。

---

## 6. 分阶段交付边界（对齐 4 大里程碑）

| 里程碑 | `AyinVessel`（`packages/vessel/`）与适配层交付范围 |
|---|---|
| **`v0.2`（Core MVP）** | Sentinel（Ring-0 `egress-policy.yaml` + `ADR-0008` 出境格 + 高水位污点守卫 + `AyinLink` 优雅降级）+ 统一 MCP Gateway（服务端绑定 `ScopedToken` + 无 LLM `extprod` Broker）+ **Tier S0 & Tier S1（`bwrap --unshare-net` + `cgroups v2` + 每步 UDS 代理与 `ayinos _s1-bridge`）** + `InProcessThinRunner` / `codex` / `dsh` / `deterministic_gate` 适配器 + 4 个人常驻 Envoy + 双向接管 CLI 与防污点热切 |
| **`v0.2.x`（4C & Eval）** | 生产禁用 `SentinelMiddleware`/`MCPMiddleware` 挂接 `adapters/eval/`（Cassette 录放 + Chaos 注入）；U06 前仅用总蓝图 §4.1 的有界微型离线夹具。U06 通过并核验挂载后方可用 rootless Podman 跑大盘基准 |
| **`v0.25 / S1`** | `strata` Qdrant/KG 召回接入 `MCP Gateway`；post-v0.2 懒加载外部 Agent 记忆采集 Skill 经 MCP `strata.ingest` 接入 |
| **`v0.3+`** | Tier S2 自动化外部仓库纳新管线、**Tier S2-VM 微虚拟机沙箱（网安样本与动态逆向）**、横向 A2A 实接（Hermes / ARTEX）、`external_group` 外派硬隔离 Envoy、跨机 `ayin-node` |

## v0.3-alpha 步骤契约

`--pi-bin` 在 prod / eval 启用 Pi 0.73。Axis 的 `pi` 步骤由对话协调器持有租约，Vessel 在独立 PID、挂载和网络命名空间内运行 CLI。私有回环经单步套接字接入宿主的短时 HTTP 代理。同一令牌约束 MCP 和模型请求，代理逐轮读取 Axis 污点与授权代次。Pi 当前不支持接管。

主人空间内的 `blackboard.write(kind, summary)` 与 `axis.spawn_run(repository, task)` 使用原始人类写授权、生产 Run 身份和实时租约。每步最多创建一个 Codex 子任务。父检查点、子等待门与 L2 摘要绑定在同一个 Axis 事务。父步骤先结束时等待子 Run，拒绝、失败和取消均传回父策略。飞书另行持久化送达意图和回执，Cockpit 可以处理同一待决事项。
