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
   - **单调传染与受控降密**：任何派生物（Chunk、转写、摘要、图边、黑板条目）必须继承 $\max_j \text{egress\_class}(I_j)$；跨级降密（如 `T0_* → T2_SHAREABLE`）严禁原地篡改，只能通过显式人类 L2 签发的 `DeclassificationEnvelope` 发布脱敏新事件。

2. **维度二 · `SpaceACL`（ReBAC-Lite 空间隔离图，约束谁可读哪座知识仓）**：
   - 规范分层命名空间：`owner:personal`、`owner:inbox`、`social:friend:<slug>`（各朋友群默认完全互斥）、`project:<slug>`、`research:<slug>`、`external:<slug>`（硬顶 `T2_SHAREABLE`，严禁存入任何 `T0_*`）、`system:<slug>`（物理隔离于 `strata-system.db`）。
   - **唯一权威 IAM 真源落 `axis.db`**：`spaces`、`space_edges`、`space_grants` 三张表由 **`axis.db` 唯一权威持有**（`registry/envoys/*.yaml` 提供声明式初始投影），确保即便 `strata-user.db` 离线或重建，Stage 0 `PolicyFloor` 仍能零漂移实时校验；**不保留**多余的 `allow_cross_egress` 字段（降密只走 `DeclassificationEnvelope`）。
   - **严格向下继承**：`space_edges(edge_kind='subspace_of')` 仅允许父空间授权**向下覆盖**子空间，绝不允许子 Worker 向上提权读取父空间；子 `Run/Worker` 的 `ScopedToken` 权限永远满足 $\text{ChildGrants} \subseteq \text{Matter.PolicyFloor}$ 且 $\text{ChildMaxEgress} \le \text{ParentMaxEgress}$。

3. **联合裁决与防伪造绑定**：
   - 服务端于 `DispatchStep` 签发 `ScopedToken`（`jti`）时，根据 `Sentinel` 解析出的目标模型出口清关等级 **`DestClearance`**、交互面硬顶 **`SurfaceCap`** 与 `axis.db` 活跃 `SpaceCeilings` 服务端绑定权限；**MCP Gateway 严禁信任客户端 HTTP Header 传入的 `DestClearance`**。
   - 任意读取满足：
     $$\text{Permit}(P, D, R) \iff \text{HasActiveGrant}(P, R.\text{space\_id}, \text{op}) \;\land\; R.\text{lineage\_egress} \le \min(\text{GrantCap}, \text{DestClearance}(D), \text{SurfaceCap}(P)) \;\land\; \neg\text{Revoked}(R) \;\land\; \text{IsActiveHead}(R)$$
   - `blackboard_entries` 与 `runs` 同步追踪 `space_id` 与单调高水位 **`taint_egress_class`**，防止 `Step 1 (T0)` 经黑板或模型热切/2 次失败自动升格泄漏至 `Step 2 (T1)` 海外模型。

### 2.2 `registry/providers/egress-policy.yaml` 锁定为 **Ring-0**

- 尽管 `registry/providers/egress-policy.yaml` 位于 `registry/` 目录下，但本 ADR 明确将其安全等级**强制锁定为 Ring-0 不可变资产**（写入 `ring_classification: ring0_human_only` 并由 `ops/scripts/check_repo.py` CI 强制守护）。
- 任何 Ring-2 / Ring-1 自动自进化流水线均**无权**修改该文件、添加供应商或放宽出口清关等级；变更必须经独立带外 `ayin-forge` 产出 `candidate_sha` 并由人类直接批准。

### 2.3 `/srv/vol1` 885.4 GiB 存储拓扑与同盘物理故障域声明（当前仅文档锁定）

- 待用户另行完成 `U06` 只读确认与 L2 格式化授权后，未挂载 `885.4 GiB` 分区按 `ext4 -L ayin-vol1 -m 1 -O dir_index,metadata_csum` 挂载至 `/srv/vol1`（`fstab` 强制 `defaults,noatime,nofail,x-systemd.device-timeout=10s`），承载容量重型数据面：`/srv/vol1/strata/`（350G）、`/srv/vol1/staging/`（80G）、`/srv/vol1/models/`（180G）、`/srv/vol1/eval/`（100G，专供 rootless Podman `graphroot` / Cassette / 隔离评测实例，排除出 Restic）、`/srv/vol1/scratch-heavy/`（40G），保留 ~100 GiB NVMe 磨损与 SLC 缓存余量。
- **不可违背的故障域铁律**：`/` 与 `/srv/vol1` 位于同一物理 NVMe（`/dev/nvme0n1`），在 `packages/strata/replica.go`（`RegisterStorageTarget`）中必须绑定**完全相同的 `failure_domain = "nvme0n1-ayin-server"`**；两者间拷贝永不构成 `independent_replica_verified`，真正独立故障域仅为 `win1-disk-e`、`quark-offsite-restic` 与未来外置 NAS/冷盘。

---

## 3. 影响与后续动作

- [ADR-0005](0005-memory-strangler-and-lightweight-lens.md) 头部标注“隐私出境条款由 `ADR-0008` 修正细化”，其余 8 条超大规模不变量与 Option C 绞杀路线保持不变。
- 同步落入 [RFC-0001](../rfc/RFC-0001-control-plane-scheduler-and-dispatch.md)、[RFC-0002](../rfc/RFC-0002-multi-orchestration-and-self-evolution.md)、[RFC-0003](../rfc/RFC-0003-five-layer-decoupling-handoff-and-onboarding.md)、[RFC-0005](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)、[RFC-0006](../rfc/RFC-0006-strata-pipeline-and-data-plane.md) 与 `packages/{axis,vessel,strata}` v0.2 实现。
