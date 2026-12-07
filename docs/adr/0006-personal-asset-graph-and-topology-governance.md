# ADR 0006: 全域个人资产图（Personal Asset Graph）与三源分治治理

- **状态**：`Accepted`（已吸收 GPTAstra 复审 P1 约束，登记不等于授权，冻结进入 Phase 1）
- **决策日期**：2026-12-07
- **关联决策与依据**：承接 [ADR-0004](0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md)；依据 [Audit-3](../audits/audit-3-asset-inventory-and-graph.md)、[strategic-horizons.md](../architecture/strategic-horizons.md) 与 [GPTAstra 首轮复审](../audits/astra-design-review-v0.1.md)

## 1. 背景与问题

AyinOS 横跨多台物理主机、便携终端、手机、云中继节点、异地备份与外部平台，且当前存在 `/srv/ops/inventory/`、`AyinLink` 配置、项目目录与实时运行态之间的漂移（如未登记服务、归档未同步、非个人/项目/社区资产混杂）。必须确立统一的资产建模边界，既能驱动调度器与多维拓扑视图，又绝不制造平行双写账本。

## 2. 决策内容（已拍板）

1. **确立“三源分治、外键引用、确定性编译投影”原则（零双写）**：
   - `/srv/ops/inventory/`：唯一权威管辖 `ayin-server` 本机路径、服务单元、兼容软链、Worktree 与备份恢复证据（脱离 AyinOS 独立可用）；
   - `AyinLink`（`config/`）：唯一权威管辖 EasyTier 组网、Mihomo 出口模板与回滚规则（绝对零向上依赖）；
   - `AyinOS/registry/assets/`（Personal Asset Graph）：唯一权威管辖**跨节点拓扑、硬件/GPU 能力、归属与信任域、隐私级别及有向关系边**，通过 `ops_ref` / `ayinlink_ref` / `repo_path` 只读关联前两者，绝不复制宿主机细节或明文凭据。
   - **项目与服务双层注册**：具体代码项目通过根目录 `AGENTS.md` + 可选 `.ayin/project.yaml` 自描述物理事实（构建/测试命令、目录边界），Ayin 侧仅叠加认知与治理元数据（归属 `Envoy`、飞书群绑定、巡检策略）。

2. **冻结 7 类实体 × 8 类有向边 Schema 与脱敏 CI 门禁**：
   - **7 类实体**：`ComputeNode`、`NetworkLink / EgressPool`、`StorageTarget / BackupTarget`、`ComputeResource`、`DataSource`、`ExternalChannel / SaaS`、`ServiceDeployment`（逻辑投影）；
   - **8 类有向边**：`hosts`、`connects_via`、`routes_egress_via`、`syncs_to`、`backs_up_to`、`ingests_from`、`depends_on`、`trust_boundary`；
   - **预留多圈层字段**：实体统一携带 `ownership`（`personal | family | club | academic_project | delegated_third_party | external_community`）、`owner_id`、`space_id`、`trust_zone`；
   - **强制脱敏门禁**：`registry/assets/schema/redaction-rules.yaml` 机器拦截公网 IP、明文密钥/Token、私密域名、邮箱/手机号与原始敏感 UUID 入库。

3. **冻结 V1 首版个人核心资产基数、宿主机鉴权基础设施与隔离归类**：
   - **个人核心拓扑（5 节点）**：`ayin-server`（V1 唯一 Primary Full Node，且复用其上已健康常驻的 `authelia 4.39.28-touch3` ~23 MiB 作 Web SSO / 物理密钥解锁入口）、`ayin-win1`（一号主力 Win，EasyTier `.2`）、`ayin-win2`（ONEXPLAYER X1 i，EasyTier `.3` 待并网）、`ayin-phone-android`（Android 16 手机）、`ali-relay`（国内阿里云 ECS 中继，仅能作为单宿主掉电时的外部失联告警探针，非完整容灾节点）；
   - **显式剥离非个人核心资产**：`watch-a80-heatstress`（科研项目资产）、`tokyo-relay/tokyo-forum`（Hermes 社区资产）不进入个人调度域；额外 Windows Relay 会话归为 `delegated_third_party` 严控横向隔离；`overseas-vps-socks`（`vps-socks-relay.service`）标记为 `pending_audit` 待溯源核销。

4. **确定性编译三项下游产物（无 LLM）与“登记 ≠ 授权”铁律（GPTAstra P1 补强）**：
   - `node-capability-manifest.json`（携带源版本、证据时刻、有效期 TTL 与冲突态）→ 供给 `ayin-axis` / `ayin-vessel`；**严禁把静态登记等同于运行期授权**，实际调度准入必须取 **`登记能力 ∩ 实时健康与余量 ∩ 当前任务授权`** 三者交集，`pending_audit` / `delegated_third_party` / 过期节点一律拒绝进入个人调度；
   - **跨机设备身份与 GPU 租约准入**：设备以唯一设备密钥 + 所属域双向认证（绝不凭主机名或 IP 授信，解决双 Win 同主机名问题）；GPU 租约同时核验 RAM、VRAM 与宿主压力，租约过期必须先确认原进程组退出且显存回落才授予下一租约；
   - `topology-snapshot.json` → 供给运维驾驶舱多维透视图谱；
   - `drift-report.json` → 纳入 `ayin-ops` 定期只读巡检，发现漂移写入 `env.system.*` 全局状态面。

## 3. 备选方案与取舍理由

- **未选“全收进 AyinOS 数据库替代 `/srv/ops`”**：若 AyinOS 故障会导致宿主机失去独立运维账本，违反带外物理隔离铁律；
- **未选“全留在 `/srv/ops` 静态 JSON”**：`/srv/ops` 仅面向单台 Linux 宿主机治理，缺乏跨设备能力画像、隐私分级与图关系推理语义。

## 4. 影响与后续动作

- 拍板后在施工域 `D1` 落地 `registry/assets/schema/`、`nodes/links/storage/datasources/edges.yaml` 首版声明文件与无 LLM 编译器/漂移检查器；
- `Audit-3` 第 5 节剩余未确认的外部项（如 `ayin-win1`/`win2` 硬盘容量、是否有 NAS/冷备硬盘、885G NTFS 分区处置、`autodl` 现状）按 `unconfirmed` 先落占位，后续随确认增量补全，不阻塞一期施工。
