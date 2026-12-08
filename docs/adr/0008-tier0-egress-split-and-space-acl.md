# ADR 0008: Tier-0 隐私分级二维正交拆分（`EgressClass ⊥ SpaceACL`）与 `/srv/vol1` 故障域边界

- **状态**：`Accepted`（修正并细化 [ADR-0005](0005-memory-strangler-and-lightweight-lens.md) §2.1 隐私出境条款；冻结进入 Phase 1.5 基线）
- **决策日期**：2026-12-08
- **关联文档**：[ADR-0005](0005-memory-strangler-and-lightweight-lens.md) · [ADR-0004](0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) · [RFC-0001](../rfc/RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0002](../rfc/RFC-0002-multi-orchestration-and-self-evolution.md) · [RFC-0003](../rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md) · [RFC-0006](../rfc/RFC-0006-strata-pipeline-and-data-plane.md)

---

## 1. 背景与问题

1. **一维 `Tier-0` 语义与本机算力现实冲突**：[ADR-0005](0005-memory-strangler-and-lightweight-lens.md) 最初把全部个人私密数据（微信聊天、`ayin-magic` 录音转写、私人日记等）一刀切锁定为“仅限本机 GPU 推理”，但 `ayin-server` 日常推理主力为受信任的官方合规直连 API（本地 `basalt` 按 [ADR-0004](0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) 按需冷启），导致日常私密检索与整理被迫停摆或诱发静默降级风险。
2. **数据出境敏感度与知识空间可见性混为一谈**：v0.1 代码中单维度 `privacy_tier` 既试图约束“字节可以发往哪类模型/重排器”，又试图表达“哪些 Envoy/朋友群/项目空间/外部群可以读取哪些记忆”，无法无爆炸地承载多个互斥朋友群、多项目仓、科研仓与外派隔离群。
3. **885.4 GiB 待回收分区的物理故障域陷阱**：`ayin-server` 根分区 `/` 仅余约 `62 GiB` 有效告警缓冲，需规划回收未挂载的 `885.4 GiB` NTFS 分区（`/srv/vol1`）；但该分区与 `/` 位于**同一块物理 1.8 TB NVMe SSD（`/dev/nvme0n1`）**，若未在存储注册表绑定同一故障域，将错误签发 `independent_replica_verified` 副本证明。

---

## 2. 决策内容（已获用户批准）

### 2.1 二维正交访问与出境模型（`EgressClass ⊥ SpaceACL`）

所有记忆记录、黑板条目、工具返回与模型请求均由**两条完全正交的维度**共同裁决：

1. **维度一 · `EgressClass`（严格全序格，约束字节可到达的算力/网络终点）**：
   $$\text{T2\_SHAREABLE}\;(0) \;<\; \text{T1\_OWNER\_CLOUD}\;(1) \;<\; \text{T0\_TRUSTED\_API}\;(2) \;<\; \text{T0\_LOCAL\_ONLY}\;(3)$$
   - **`T0_LOCAL_ONLY`（物理不出机，rank=3）**：`#local-only` 私密日记、医疗/财务敏感原文等（注意：真实 API Key / SSH 私钥永远不入 `strata`，仅留 `/srv/data/ayinos/secrets/`）。**仅允许**本机 SQL/FTS5、本机 CPU/ONNX、本机 GPU（`127.0.0.1` + `gpu:vram0` 租约）；**严禁任何网络外发**。本机 GPU 忙碌/停机时 fail-closed 降级为本机确定性 FTS5 或排队，绝不静默切云。
   - **`T0_TRUSTED_API`（原 `Tier-0` 默认主力档，rank=2）**：常规微信对话、`ayin-magic` 私人转写、个人日常对话等。允许全部 `T0_LOCAL_ONLY` 目标 **加上** 经显式签审的 **`official_compliant_direct` 国内官方合规直连 API**——首批锁定 **DeepSeek Official**（`api.deepseek.com`）与 **Alibaba Bailian Official**（`dashscope.aliyuncs.com`）直连 TLS；**硬性封禁**所有第三方中转/聚合代理（OneAPI/NewAPI 等）、历史 `memos.memtensor.cn` / `memreranker-proxy`、未签审海外 API 与外部群交互面。
   - **`T1_OWNER_CLOUD`（rank=1）**：工程代码上下文、RFC/ADR、去敏科研与日程；额外允许主人配置的海外官方直连 API（OpenAI / Anthropic / Gemini Official，经 `AyinLink` `sg_strict`/`smart_auto`）。
   - **`T2_SHAREABLE`（rank=0）**：公开文档、已发表论文、经人工脱敏签发的外部协作摘要；允许在匹配的 `SpaceACL` 内发往授权外部群/朋友群。
   - **单调传染与受控降密**：任何派生物（Chunk、转写、摘要、图边、黑板条目）必须继承 `max(input.egress_rank)`；跨级降密（如 `T0_* → T2_SHAREABLE`）严禁原地篡改，只能通过显式人类 L2 签发的 `DeclassificationEnvelope` 发布脱敏新事件。

2. **维度二 · `SpaceACL`（ReBAC-Lite 空间隔离图，约束谁可读哪座知识仓）**：
   - 规范分层命名空间：`owner:personal`、`owner:inbox`、`social:friend:<slug>`（各朋友群默认完全互斥）、`project:<slug>`、`research:<slug>`、`external:<slug>`（硬顶 `T2_SHAREABLE`，仅允许 rank 0 写入）、`system:<slug>`（物理隔离于 `strata-system.db`）。
   - **唯一权威 IAM 真源落 `axis.db`**：`spaces`、`space_edges`、`space_grants` 三张表由 **`axis.db` 唯一权威持有**（受保护 IAM 声明提供初始投影），确保即便 `strata-user.db` 离线或重建，Stage 0 `PolicyFloor` 仍能零漂移实时校验；**不保留**多余的 `allow_cross_egress` 字段（降密只走 `DeclassificationEnvelope`）。
   - **严格向下继承**：`space_edges(edge_kind='subspace_of')` 仅允许父空间授权**向下覆盖**子空间，绝不允许子 Worker 向上提权读取父空间；子 `Run/Worker` 的 `ScopedToken` 权限永远满足 $\text{ChildGrants} \subseteq \text{Matter.PolicyFloor}$ 且 $\text{ChildMaxEgress} \le \text{ParentMaxEgress}$。

3. **联合裁决与防伪造绑定**：
   - 服务端于 `DispatchStep` 签发 `ScopedToken`（`jti`）时，根据 `Sentinel` 解析出的目标模型出口清关等级 **`DestClearance`**、交互面硬顶 **`SurfaceCap`** 与 `axis.db` 活跃 `SpaceCeilings` 服务端绑定权限；**MCP Gateway 严禁信任客户端 HTTP Header 传入的 `DestClearance`**。
   - 比较、聚合、存储一律使用整数 `egress_rank`（0–3），类名只作显示。Run 的 `taint_egress_rank` 随实际输入取数值最大值。子 Run、重试、交接在首字节前计入重放历史、句柄解引用、摘要与挂载工作树；来源未知按 3，空间不明拒读。v0.2 拒绝跨空间持久化派生物（含等秩混合摘要、向量、日志与黑板）。唯一例外为人类 L2 签发、绑定来源版本及目标空间的脱敏发布新事件。未来若开放混合派生，逐版本记录 `source_spaces[]`，每次读取须同时具备全部来源空间的活跃 grant。
   - Axis 在撤权事务中单调递增全局 `grant_epoch`（含角色、边、上限收窄），使旧票据和在途流失效。装配层串行化同一来源的交付、IAM 变更和 Strata 版本/墓碑提交：取数先缓冲，在共享交付围栏内复核当前授权、epoch、数据版本、活动头与目的地，提交 Run 污点后才交付字节。任一步失败丢弃缓冲。流按块执行，撤权提交后禁止继续交付。详见 RFC-0001 §3.2 与 RFC-0006 §2.1。
   - 撤权方持有与 S1 派发、挂载和交付共用的围栏，阻止新启动及新挂载，并按实际挂载清单枚举该授权涉及的全部活动 Step（含启动中的 attempt 与继承授权的子空间）。提交 IAM 撤权前，内核必须逐步同步写独占 cgroup 的 `cgroup.freeze=1`，从 `cgroup.events` 确认 `frozen 1`，再写 `cgroup.kill=1`，等待整棵子树 `populated 0`。随后拆除各步 mount namespace 并释放宿主持有的命名空间引用。全部完成后方可提交 grant 变更及 epoch 并解除围栏。失败保持封锁，恢复先按预留 cgroup 对账。验收让子进程预先打开该空间文件并保留 FD，确认撤权提交时全组已退出、旧 FD 无法再读。[cgroup v2](https://docs.kernel.org/admin-guide/cgroup-v2.html)
   - 模型请求、通用 UDS、`progress.delta_text`、预览/HMR、飞书卡片及 Astra 全局复盘均在最终目的地应用同一裁决。收件人或平台清关不足仅可收到独立授权的安全投影。验收须覆盖同秩 A/B 混合摘要写入被拒、缓冲期间撤权后接收端零字节、携旧私有树交接到低清关模型被拒。
     $$\text{Permit}(P, D, R) \iff \text{HasActiveGrant}(P, R.\text{space\_id}, \text{op}) \;\land\; R.\text{egress\_rank} \le \min(\text{GrantCap}, \text{DestClearance}(D), \text{SurfaceCap}(P)) \;\land\; \neg\text{Revoked}(R) \;\land\; \text{IsActiveHead}(R)$$

### 2.2 Forge 独立保护清单与 Ring-0 审批

- Forge 独立持有版本化 `PROTECTED_PATHS`。在既有 `ops/ayin-forge/`、`docs/specs/`、`ops/scripts/check_repo.py`、`ops/scripts/run_go_tests.py`、`docs/project/status.md`、`CHANGELOG.md` 清单上，追加 `registry/providers/egress-policy.yaml`、其加载器与执行器、IAM grant 初始化/变更字段及解释代码、`packages/axis/`、`ring0/ayin-link/`、发布校验器与清单本身。按实际文件登记，匹配最终树相对目标基线的增删改及重命名两端。混合文件整体受保护。生产 `ayinosd` 对这些资产只读。
- Ring-2 Envoy 配置只含人格、显示和提示文本。主体映射、角色、空间边、工具权限与 SurfaceCap 等 IAM 字段由独立 Ring-0 声明初始化，Axis 持有运行授权。人格配置含授权键须拒绝装载。
- 按 [ADR-0007 的 Ring-0 审批修订](0007-microkernel-stack-feishu-surface-and-triage-arbiter.md)，桌面与手机在独立 Forge 审批页一键确认，硬件二因素随 Authelia 登录策略选用。IDE Forge Board 与飞书卡片仅呈现清关摘要及深链。由现有 Authelia SSO 鉴别人类，`ayin-forge` 直接服务页面、验证主体与一次性挑战并发布；禁止经 `ayinosd` 代理，保留带外本地 CLI。挑战绑定 `(human_subject, purpose='ring0_approve', candidate_sha, final_tree_sha, base_sha, nonce)`。完整交互、拒绝条件与现有共享 MCP 拒绝回归见 [RFC-0005 §4](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)。策略清单扩充、独立页面与 CI 守卫均属 v0.2 实现验收。
- 尽管 `registry/providers/egress-policy.yaml` 位于 `registry/` 目录下，但本 ADR 明确将其安全等级**强制锁定为 Ring-0 不可变资产**（写入 `ring_classification: ring0_human_only` 并在 v0.2 增设 CI 守卫）。
- 任何 Ring-2 / Ring-1 自动自进化流水线均**无权**修改该文件、添加供应商或放宽出口清关等级；变更必须经独立带外 `ayin-forge` 产出 `candidate_sha` 并由人类直接批准。

### 2.3 容量与物理故障域

- U06 只读核查与独立 L2 格式化授权后，规划挂载 ext4 至 `/srv/vol1`（`nofail`）。以 GiB 计，strata 300、staging 70、models 150、eval 90、scratch-heavy 40，合计 **650 ≤ 708**（885.4 的 80% 向下取整）。重型写入前按已登记设备 UUID 与挂载点、实际设备号核验，缺挂或错误设备拒写。按峰值计入 WAL、压缩双份、镜像解包与溢写，给根盘控制账本及其 WAL 预留专用余量。
- **不可违背的故障域铁律**：`/` 与 `/srv/vol1` 位于同一物理 NVMe（`/dev/nvme0n1`），在 `packages/strata/replica.go`（`RegisterStorageTarget`）中必须绑定**完全相同的 `failure_domain = "nvme0n1-ayin-server"`**；两者间拷贝永不构成 `independent_replica_verified`，真正独立故障域仅为 `win1-disk-e`、`quark-offsite-restic` 与未来外置 NAS/冷盘。

### 2.4 备份接收方与本机隔离区

v0.2 对 `T0_LOCAL_ONLY` 采用物理不出机策略，包括加密副本。备份清单按空间、等级及内容版本筛选，混合热库/快照含 rank 3 时整份排除异地复制；允许异地的洁净数据须单独生成合规备份集。原始 MemOS 取证区使用独立本机密钥、独立读者与保留规则（RFC-0006 §3.1），始终排除出常规备份。未来开放 rank 3 加密异地副本须另行决议指定接收方、仅本机持钥和恢复授权，当前无例外。

---

## 3. 影响与后续动作

- [ADR-0005](0005-memory-strangler-and-lightweight-lens.md) 头部标注“隐私出境条款由 `ADR-0008` 修正细化”，其余 8 条超大规模不变量与 Option C 绞杀路线保持不变。
- 同步落入 [RFC-0001](../rfc/RFC-0001-control-plane-scheduler-and-dispatch.md)、[RFC-0002](../rfc/RFC-0002-multi-orchestration-and-self-evolution.md)、[RFC-0003](../rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md)、[RFC-0005](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)、[RFC-0006](../rfc/RFC-0006-strata-pipeline-and-data-plane.md) 与 `packages/{axis,vessel,strata}` v0.2 实现。
