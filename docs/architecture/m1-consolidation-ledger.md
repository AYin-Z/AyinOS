# M1 前项目散落组件归拢与权威写者台账

> **台账编号**：`M1-1`（D1 施工域）
> **基线提交**：`19e0c26`
> **证据截止**：2026-12-07 16:15 +08:00（Asia/Shanghai）
> **性质**：只读盘点 + 处置定性。**本轮未启动、停止、迁移或删除任何现役服务，未写任何生产数据库，未触碰任何凭据。**
> **唯一新增文件**：`docs/architecture/m1-consolidation-ledger.md`。与并行工蜂 `M1-2` 零文件交集。

本台账回答四个问题，缺一不可：

1. 前项目阶段到底散落了哪些组件、副本与脚本，谁在真实调用；
2. 每一项落入 **收纳重构 / 独立分仓契约 / 降级冻结 / 验证退役** 中的哪一类、哪一波次；
3. 微信、Magic、MemOS 旧侧到底谁是**唯一权威写者**，影子期与切换期如何交接（Astra `P0-6`）；
4. 原件、独立副本、未验证媒体缺口与控制盘硬预留在什么水位。

---

## 0. 执行摘要（先看这一页）

### 0.1 盘点总量

| 口径 | 数量 | 说明 |
|---|---:|---|
| 必查散落组件 | **18** | 任务书逐项列出的 18 项，全部落入四类归属 |
| 关联副本 / 孤儿组 | **16** | 同一语义的多路径、多 release、无 Git 副本；见 §8 |
| `~/.hermes/scripts/` 顶层脚本 | **102** | 另有 2 个状态文件、8 个子目录；见 §3 |
| `~/.hermes/scripts/` 子目录 | **8** | `lib/`、`relay-desktop-mcp/`、`schoolworks-semester-sync/` 等 |
| 交叉引用的 systemd 单元 | **36+** | Audit-1 全扫结果；本台账只列与 18 项直接相关的单元 |
| 微信媒体引用 / 服务器实物对象 | **380,728 / 1** | 1 个对象 150,417 B；不是“已归档”，是“只有 1 个” |
| MemOS 仅存活跃事实 | **约 20,975 条** | 不能由微信/Magic 上游原件重建，必须单列保护 |
| Langfuse 停机占盘 | **约 36.08 GB** | 6 容器已 Exited；**不得计入新增可用空间** |

### 0.2 五项 P0 结论

1. **媒体缺口是真空洞，不是统计口径问题。** `media_links = 380,728`，其中 `pending_original = 371,546`、`reference_missing = 9,179`、`representation_archived = 2`、`archived/native_verified = 1`；服务器 `objects/` 实测**只有 1 个文件**（150,417 B）。恢复全部数据库仍取不到绝大多数原件。
2. **MemOS 旧库不能“迁完即删”。** 67,219 节点中约 34,124 条 `hermes` 活跃；剔除 Magic/WeChat 上游可重建部分与 `cron_*` 噪声后，**约 20,975 条纯对话/手工沉淀只存在于 MemOS**，其中 550 条 `>=50k` 字符巨型节点必须先拆块或降级为冷文档引用。
3. **Restic 与旧控制面存在硬耦合。** `restic-backup.service.d/ayin-autoloop-export.conf` 拉起 `ayin-autoloop-export.service`，后者实际执行 **Paseo release 内**的 `export_native.py`；`db-exports.py` 同时导出 **Wemux / Langfuse PostgreSQL** 与 Authelia SQLite。任何“先删目录再补备份”的顺序都会直接打断每日 03:30 备份。
4. **旧控制面存在真实版本分叉。** `ayin-autoloop-hub` 运行在 `/srv/apps/ayin-paseo/releases/20261129-bca54a7/candidate`，不是 `/srv/apps/ayin-autoloop/current`；`ayin-personal-beta.service` 固定在 release `99ae…`，而 `/srv/apps/ayin-control/current-release.json` 指向 `7c7b…`；Wemux 的 `current`、inventory 登记与 worker 固定 release 三者互不一致。
5. **控制盘没有独立物理盘。** `/` 是唯一活动分区（961 GiB，已用 707 GiB，剩 206 GiB，78%）；到 85% 告警线只有 **约 62 GiB** 有效余量。待回收的 36.1 GB、未挂载的 885 GiB NTFS、同盘 `/backups` 的 126 GiB **都不能**计入新增空间。

### 0.3 四类归属总览（18 项，脚本按组拆分）

| 归属 | 组件 | 数量 |
|---|---|---:|
| **1 收纳重构进 AyinOS** | `ayin-control-core`、`ayin-autoloop`（内核）、`ayin-paseo`（ACP/worktree/MCP 设计）、`dsh-bridge`、`acp-bridge`；`~/.hermes/scripts` 中宿主机运维/健康/网络组 | 5 项 + 1 组 |
| **2 独立分仓契约对接** | `authelia`、`ayin-wechat`、`ayin-magic`、`AyinLink`、`Hermesrelay`；脚本中业务采集/记忆桥组 | 5 项 + 1 组 |
| **3 降级冻结留档** | `ayin-portal`（前端/部署）、`hermes-memory-rot-test`；Paseo 过渡工作台（兼类）；脚本中 Hermes 自身/一次性归档组 | 2 项 + 1 兼类 + 1 组 |
| **4 验证后正式退役** | `ayinserver-status-mcp`、`dsh-memos-plugin`、`wemux`、`Langfuse`、`MemOS`（远期）；autoloop-hub / paseo-host / acp-bridge 旧实例 | 5 项 + 3 个旧实例 |

> “四类”是**处置归属**，不是运行状态。一个组件可以“1 收纳其原语、4 退役其旧实例”，表中以主归属 + 括号备注表达。  
> 计数口径：18 项 = 5（1）+ 5（2）+ 2（3）+ 5（4）+ 1（`~/.hermes/scripts/` 以组计入）；“旧实例”是退役子项，不重复计入 18 项。

---

## 1. 方法与证据边界

### 1.1 证据来源

| 类型 | 来源 |
|---|---|
| 仓内审计 | `docs/audits/audit-1-hermes-and-control-planes.md`、`audit-2-memory-multimodal-and-observability.md`、`audit-3-asset-inventory-and-graph.md` |
| 架构基线 | `docs/architecture/consolidation-map.md`、`docs/project/environment-baseline.md`、`docs/project/status.md`、`docs/engineering/checkpoint-v0.1-plan.md` |
| 运维事实库 | `/srv/ops/inventory/services/*.json`、`/srv/ops/runbooks/backup-coverage.md`、`/srv/ops/runbooks/ayin-magic.md`、`/srv/ops/runbooks/wemux-personal.md` |
| 单元与探针 | `/etc/systemd/system/*.service`、`~/.config/systemd/user/*.service`、`~/.config/systemd/user/restic-backup.service.d/*` |
| 文件与端口抽查 | `ls -l`、`readlink`、`git -C ... status/log`、`ss -ltn`、`docker ps`、`journalctl -n`（全部只读） |
| 应用自述 | `ayin-wechat` 的 `DATA_LOCATIONS.md` / `MULTIMODAL.md`、`ayin-magic` 的 `HANDOFF.md`、`dsh-memos-plugin` 的 README、`ayinserver-status-mcp` 的 README / INSTALL-STATUS |

### 1.2 只读与脱敏声明

- **未执行**：`systemctl start/stop/restart`、`docker start/stop/rm`、数据库写入、`restic backup/forget/prune`、任何 `git push` 或跨仓写入。
- **未读取**：`.env`、`secrets/`、`auth.json`、私钥、聊天原文、录音原文、Restic 密码。
- 本台账不记录任何 API Key、Token、Cookie、订阅 URL、公网 IP、隧道凭据或真实 Windows 用户名；必要处以 `<REDACTED>` / `<PC_USER>` 代替。
- 用户级 systemd 总线在当前工蜂会话不可达（`Failed to connect to user scope bus`），因此 user unit 的实时状态以 **Audit-1/2/3 采样 + 端口/进程/文件 mtime 交叉证据** 为准；system unit 状态为本次直接读取。
- 按本次硬红线，**未修改** `docs/architecture/consolidation-map.md`；本台账是其 M1 补充清册与权威写者附件，待后续专门变更单再合并回主矩阵，避免与并行工蜂产生合并冲突。

### 1.3 标记约定

- **【事实】**：本次直接读取或审计报告明确记录。
- **【推断】**：由路径、单元、时间戳与调用链推出，未被运行时验证。
- **【待确认】**：必须由用户或后续确认单裁决，本台账不替签。

---

## 2. 散落组件全量清册

### 2.1 主清册（18 项，逐项四类归属）

> 写权限缩写：`A` = `ayin` 用户可写；`R` = root 管理的 release / 容器；`S` = 专用服务账号；`RO` = 只读或需提权；`D` = Docker 卷（root）。  
> 波次：`W0` 安全止血与证据冻结、`W1` 收纳重构、`W2` 契约对接、`W3` 冻结留档、`W4` 验证退役、`W5` 远期记忆切流。

| # | 组件 | 当前路径 / 运行身份 | 真实调用方与依赖（systemd / Restic / 探针） | 写权限 | 四类归属 | 波次 |
|---|---|---|---|---|---|---|
| **A01** | **`ayin-control-core`** | 源码 `/home/ayin/Current_Works/coworking/ayin-control-core`（Git `7c7b547`，dirty=3）；运行 `/srv/apps/ayin-control`；数据 `/srv/data/ayin-control`（PG `pgdata/` 838 MiB） | `ayin-personal-beta.service`（user，static，当前 `ExecStart` 固定 `99ae…`）；端口 `18761–18763` **当前无监听**；Restic 经 `/srv/data` + PG 导出；无独立 health 探针，仅 HTTP `/health` 设计 | A（源码/数据）；R（release） | **1 收纳**：PG 状态机、预算锁、`awaiting_acceptance`、审查闸门、飞书卡回读；**4 退役**旧 `ayin-personal-beta` | W1（抽取）/ W4（旧实例） |
| **A02** | **`ayin-autoloop`** | `/srv/apps/ayin-autoloop`（`current -> 910e9bc…`，22 releases）；数据 `/srv/data/ayin-autoloop`；另有源码快照 `/home/ayin/Current_Works/coworking/ayin-autoloop-20261110`（无 Git） | **`ayin-autoloop-hub.service` 实际从 Paseo `20261129-bca54a7/candidate` 启动**（`127.0.0.1:18771`）；`ayin-autoloop-bridge.service` disabled/inactive；`restic-backup` → `ayin-autoloop-export` → Paseo `export_native.py`；Hermes 插件 `ayin-autoloop`（`:18771`） | A（数据 700）；R（releases） | **1 收纳**：`decide/evolve`、崩溃/不变量模拟、SQLite 在线导出；**4 退役** 99.89% 空心跳的 hub | W1（内核）/ W4（hub） |
| **A03** | **`ayin-paseo`** + 本地补丁/插件 | `/srv/apps/ayin-paseo/releases/20261117-v016`（运行）；`20261129-bca54a7`（集成/Hub）；数据 `/srv/data/ayin-paseo`（700）；补丁 `PATCH-antigravity-attachments.md` + `prompt.ts.orig-20261121-191453`；插件 `integration/paseo/plugin`（`ayin-tasks`） | `ayin-paseo.service`（`127.0.0.1:6767`，5 天）；`ayin-paseo-host.service`（`:18774`）；Hub `:18771`；Feishu 原生发送器 `:18775`；Hermes 插件 `ayin-paseo`；Restic 导出；移动 Relay 配对 | A（数据）；R（release/patch） | **1 收纳**：ACP/Provider 抽象、worktree、MCP 注入、插件 SDK；**3 冻结**：过渡执行工作台；**4 退役** `ayin-paseo-host` | W1（抽离）/ W3（过渡）/ W4（host） |
| **A04** | **`ayin-portal`** | 前端源码 `/home/ayin/Current_Works/ayin-portal`（Git `e9f82d5`，clean）；部署 `/var/www/ayin-portal`（Aug 15）；后端 `/home/ayin/scripts/portal_api.py` + `graph_api.py`（**不在仓内**） | `portal-api.service`（user，:8205，Hermes venv）；`ayin-entry.service`（:8080，公网根入口）；Nginx `admin-dashboard` :8083；`memory-graph-api` :8200；健康探针 `/health` | A（源码/部署）；A（后端脚本） | **1 收纳**：状态聚合 `/api/status`、`/api/public/status`、插件清单；**3 冻结**前端；**4 退役**待 Ops Console 对齐 | W1（端点）/ W3（前端）/ W4 |
| **A05** | **`ayinserver-status-mcp`** | 源码 `/home/ayin/Current_Works/ayinserver-status-mcp`（**无 Git**）；安装 `/srv/apps/ayinserver-status-mcp`（R，含 `venv/`、`tunnel-client`、2 个 `server.py.before-*`）；暂存 `staging/` | `ayinserver-status-tunnel.service`（system，active，专用 `ayin-status-mcp` 无登录 shell）；`ConditionFileNotEmpty=/etc/ayinserver-status-mcp/runtime-key`；`10-control-plane-proxy.conf` 指向 `127.0.0.1:7890`；**journal 持续 401 `expired_secret_key` 重试**；无本地 MCP 调用方证据 | R（安装）；S（运行）；RO（凭据目录） | **4 退役**：先确认无外部 client，再停 unit、撤销专用账号与隧道；源码 **3 冻结** | W4（需确认单①） |
| **A06** | **`dsh-memos-plugin`** | `/home/ayin/dsh-memos-plugin`（**无 Git**，v0.1.2，`lib/index.js`）；以 `link:` 挂入 `~/.dsh/profiles/web/package.json` + `cordis.patch.yml` | 仅 **DSH `web` profile**（`dsh-web.service`）加载；5 工具读写 MemOS `:8000`；**Restic `backup.sh` 直接包含 `/home/ayin/dsh-memos-plugin`** | A（源码）；Restic 包含 | **4 退役**：由 `ayin-strata` 统一 MCP 取代；**3 冻结**源码与 README | W4（先接 strata MCP） |
| **A07** | **`hermes-memory-rot-test`** | `/home/ayin/Current_Works/hermes-memory-rot-test`（**无 Git**）；`REPORT*.md`、`audit_20261014.py`、`behavior_probe.py`、`evaluation-20261021/` | **无 systemd / 无 cron / 无端口**；仅被 `/srv/ops/runbooks/hermes-memory-recall.md`、`hermes-memory-mutations.md` 作为历史证据引用 | A（部分 600） | **3 冻结留档**：保留 R1–R7 与 MEM-01~03 证据；测试方法可抽为 AyinOS conformance 样例 | W3 |
| **A08** | **`wemux`** | `/srv/apps/wemux`（750 A）；`current -> 20261015T165710`；inventory 登记 `20261021-task-acceptance.2`；worker 固定 `20261021-native-collaboration.3`；3 容器 `wemux-server-1` / `wemux-postgres-1` / `wemux-minio-1` | `wemux-worker-personal.service`、`wemux-worker-preview.service`（user）；Hermes/DSH MCP 条目；Restic `db-exports.py` 导出 Wemux PG；Authelia OIDC 失败；WSS 7 天 83,117 行错误 | A（app）；D（卷）；R（容器） | **4 退役**：先核销 12-03 调用方、归档 PG dump、移除 MCP/worker；**3 冻结**历史 release | W4（需确认单②） |
| **A09** | **`dsh-bridge`** | 策略/队列 `/srv/dsh-bridge`（750 A，`audit.log` 640）；服务端 `/usr/local/lib/dsh-bridge/server.py`；客户端 `/usr/local/bin/{dsh-bridge,dsh-ask,grok-dsh}` | `dsh-bridge.service`（system，active，`/run/dsh-bridge/bridge.sock` 0660）；`dsh-bridge-refresh.timer`（cookie 续期）；417 条审计（11-20~11-29）；无外部网络监听 | A（队列/审计）；R（安装） | **1 收纳**：L1 固定 argv 白名单、`realpath` 防逃逸、强制脱敏、L2 pending approval，直接升格 `ayin-ops` | W1 |
| **A10** | **`acp-bridge`** | `~/.config/systemd/user/acp-bridge.service`；`rtk npx @rebornix/stdio-to-ws -p 3099`；依赖 `~/.hermes/hermes-agent/venv` 与 `npx` 缓存 | user unit，运行身份 A；监听 `*:3099`（**通配绑定**）；被 `hermes-gateway.service.d/cleanup.conf` 的 `pkill node.*_npx` 误杀；7 天 0 journal | A（user unit / npx） | **1 收纳**：`stdio-to-ws` 最小 ACP 传输模式进 `ayin-vessel`；**4 退役**旧 unit（改 loopback + 固定本地二进制） | W1（模式）/ W4（旧 unit） |
| **A11** | **`~/.hermes/scripts/`** | `/home/ayin/.hermes/scripts`（A，混合 600/775）；102 脚本 + 8 目录；详见 §3 | 36+ systemd 单元 + 16 个启用 cron；`io-watch`、`mihomo-*`、`ayin-health-*`、`ecs-entry-guard`、`memos-path-bridge`、`codex-relay`、`dsh-web` 的 `relay-desktop-mcp` 等 | A（脚本）；RO（部分 600） | **1 收纳**宿主机运维/健康/网络；**2 契约**业务采集/记忆桥；**3 冻结** Hermes 自身与一次性；**4 退役**仅限确认无调用的归档项 | W1 / W2 / W3 / W4 |
| **A12** | **`authelia`** | `/srv/apps/authelia/current -> 20261015T165710`；容器 `ayin/authelia:4.39.28-touch3`；配置 bind `/srv/data/authelia/config`；`127.0.0.1:9092`；SQLite `db.sqlite3` | Docker `authelia`（healthy）；`db-exports.py` 用 SQLite online backup 导出；`cloudflared` / `ayin-entry` / Nginx 鉴权链；OIDC + WebAuthn 已验证 | R（config 600 `nobody`）；R（容器）；D（卷） | **2 契约对接**：保持独立运行底座，`ayin-gate` 复用 Web SSO / WebAuthn；**不改造其内部** | W2（v0.2 实钥接入） |
| **A13** | **`ayin-wechat`** | 源码 `/home/ayin/Current_Works/ayin-wechat`（**无 Git**）；运行 `/srv/apps/ayin-wechat/current -> 20261117-subject-grounding-v2`（55 releases）；数据 `/srv/data/ayin-wechat`（700，24 GiB） | `integration--ayin-wechat-memos.timer`（每 2 min，**11-24 起 Fail-Closed**）；`ayin-wechat-understanding-audit.service`（**User=root**）；`ayin-wechat-codex-two-conversations.service`（**User=root**）；Hermes cron `64c14fedd382`；6 个只读 MCP；PC1 采集器 | A（state/data）；RO（`understanding/` root 0700） | **2 契约对接**：保留独立采集与不可变归档，以 L1 适配器接 `Ingestion Event Schema` / `ayin-strata`；**不迁原件到服务器** | W2 |
| **A14** | **`ayin-magic`** | 源码 `/home/ayin/Current_Works/ayin-magic`（Git `2bc541d`，dirty=1）；运行 `/srv/apps/ayin-magic/current -> 97422a3…`；数据 `/srv/data/ayin-magic`（700，1.1 GiB） | Hermes cron `13060ac1ec9b`（每 2 min，`ayin-magic-memory.py`）；`ayin-magic-daily.py` / `weekly.py`；10 个 MCP 工具；3 个 MemOS 接口；PC1/PC2 `Ayin-Magic-Collector` | A（state）；PC1/PC2 本地 collector | **2 契约对接**：保留独立采集，将“不可变原件 + 版本绑定纠错 + 任务账本”升格为 `ayin-strata` 通用契约 | W2 |
| **A15** | **`MemOS`** | `/srv/apps/memos/current -> 20261029-dream-source-handle`；数据 `/srv/data/memos`（700）；容器 `memos-api-docker` / `neo4j-docker` / `qdrant-docker` / `redis-docker`；端口 8000 / 7474 / 7687 / 6333 / 8001 | **15 个 Fan-In（Audit-2 §1.3 全表）**：Hermes 主网关+2 Profile、MCP 桥、对话桥、Dream、Neo4j 统计、Magic、WeChat、Codex MCP、Codex memory、DSH、Autoloop、Portal、Claude MCP、path-bridge、health；`hermes-gateway.service.d/memos-health.conf` 阻塞启动探针；`memreranker-proxy` 监听 `0.0.0.0:8001` | D（容器/卷）；A（数据入口） | **4 退役**：绞杀期旧侧仍为唯一写者；新侧影子只读；核销 50 题 + 14 天影子 + 恢复演练后 W5 分批下线 | W5 |
| **A16** | **`Langfuse`** | `/srv/apps/langfuse/current -> 20261015T165822`；6 容器**全部 Exited**（12-07 08:44）；卷 `~36.08 GB` + 镜像 `5.17 GB` | `db-exports.py` 仍导出 `langfuse-postgres-1`；`health-spec.json` 仍列 6 容器；Nginx `admin-dashboard` 仍代理 `langfuse-admin` / `lf`；DSH `langfuse` 插件；Hermes `observability/langfuse` 配置 | R（容器/卷）；A（compose） | **4 退役**：先核销 Restic PG 导出、health 白名单、Nginx 路由、DSH 插件，再回收；**不得先删卷** | W4（需确认单②） |
| **A17** | **`AyinLink`** | `/home/ayin/Current_Works/AyinLink`（Git `98287ad`，clean）；配置 `config/`、工具 `tools/` | Ring-0：Mihomo 模板渲染/防漏校验/看门狗；`mihomo.service`、`mihomo-route-guard`、`mihomo-healthcheck` 消费其产物；`ayin-win1` P1 试点；无独立常驻 Web | A（仓库/config） | **2 契约对接**：保留独立 Git 与 Ring-0 边界；只通过 CLI/JSON 原语向上提供，不反向依赖主运行面 | W2 |
| **A18** | **`Hermesrelay`** | 源码 `/home/ayin/Current_Works/Hermesrelay`（Git `6fbcd909`，clean）；运行 `~/.hermes/hermes-relay`（Git）；release `/srv/apps/hermes-relay/releases/*`；下载门户 `/srv/apps/hermes-relay-download` | `hermes-relay.service`（user，`0.0.0.0:8767`，加载 `~/.hermes/.env` + Hermes venv）；`hermes-relay-download.service`（:18767）；Windows/Android 节点；`relay-desktop-mcp` 供 `dsh-web` | A（源码/运行）；R（release） | **2 契约对接**：保留独立仓；收缩为 Leaf GUI/手机桥，逐步让位 AyinLink 原生 SSH/R10；**解耦 `~/.hermes/.env` 与 venv** | W2 |

### 2.2 关键依赖补充（把“谁拉起谁”说透）

| 依赖链 | 证据 | 影响 |
|---|---|---|
| **Paseo → Autoloop Hub → Hermes 发送器** | `ayin-autoloop-hub.service` 的 `WorkingDirectory` / `ExecStart` 均指向 `/srv/apps/ayin-paseo/releases/20261129-bca54a7`；`host.json` 把 `paseo :6767`、`hub :18771`、`sender :18775` 串成一条链 | 停 Paseo 会连带停 Hub；停 Hub 会断 Paseo-host 的持久事务；不能按目录名单独“退役 autoloop” |
| **Restic → Paseo 导出脚本** | `~/.config/systemd/user/restic-backup.service.d/ayin-autoloop-export.conf` `Wants/After=ayin-autoloop-export.service`；`ayin-autoloop-export.service.d/native.conf` `ExecStart=/srv/apps/ayin-paseo/releases/20261129-bca54a7/integration/paseo/ops/export_native.py` | 删除 Paseo release 或改目录名会**直接打断每日备份**；必须先改 drop-in 并验证 |
| **Restic → Wemux / Langfuse / Authelia** | `/srv/ops/scripts/db-exports.py` `SPECS` 含 `wemux-postgres-1`、`langfuse-postgres-1`；`export_authelia()` 读 `/srv/data/authelia/config/db.sqlite3` | 退役 Wemux/Langfuse 前必须移除对应 SPEC 并验证备份不失败；Authelia 退役需先切 SSO |
| **Hermes 启动 → MemOS 健康** | `hermes-gateway.service.d/memos-health.conf` 在启动前要求 `http://localhost:8000/health` | MemOS 停机/迁移会阻塞 Hermes 启动；切流必须先改 drop-in |
| **状态 MCP → 外部隧道** | `ayinserver-status-tunnel.service` 运行 `tunnel-client`，`ConditionFileNotEmpty=runtime-key`；当前 journal 401 `expired_secret_key` | 该 unit 仍 active 但已无法连控制面，属于“空转重试”；退役前确认无外部订阅 |
| **Health → Langfuse** | `~/.hermes/health/health-spec.json` 仍列 6 个 `langfuse-*` 容器 | 容器已停，探针会持续产生告警噪声；回收前先改白名单 |
| **DSH Web → MemOS / Relay MCP** | `~/.dsh/profiles/web/package.json` link `dsh-memos-plugin`；`cordis.patch.yml` 注册 `memos-tools`；`dsh-web.service` 经 `relay-desktop-mcp/server.py` 接桌面 | 停 MemOS 前必须先给 DSH 换 `ayin-strata` MCP；否则 DSH 工具面直接缺失 |
| **Portal → Hermes venv / MemOS 图** | `portal-api.service` 的 `ExecStart` 是 `~/.hermes/hermes-agent/venv/bin/uvicorn`；`graph_api.py` 直连 Neo4j bolt | 迁 Portal 必须同时迁 venv 与图查询，否则停 Hermes 会连带停 Portal API |

---

## 3. `~/.hermes/scripts/` 全量分类清册

### 3.1 总量与分类

| 类别 | 数量 | 判定标准 | 默认处置 | 波次 |
|---|---:|---|---|---|
| **OPS 宿主机运维/健康/网络** | **30** | 与 Hermes 业务无关，服务的是主机、网络出口、健康探针、ECS/隧道 | **1 收纳**：迁 `/srv/ops/` + 独立 `/srv/ops/venv`，逐个改 unit | W1 |
| **MEM MemOS/记忆桥与探针** | **13** | 读写 MemOS、Neo4j 统计、召回评测、记忆迁移 | **2 契约**：桥接改 `ayin-strata`；评测脚本 **3 冻结** | W2 / W3 |
| **PIPE 业务采集/理解/通知** | **26** | 微信、Magic、Yahoo、学术、邮件、生日、文件传输 | **2 契约**：迁 `ayin-chronos` / 适配器；一次性 **3 冻结** | W2 |
| **H Hermes 本体与 Agent 工具** | **28** | Hermes 更新、MCP、Feishu 发送、Codex 代理、文档生成 | **3 冻结**：随 Hermes 降级为可选 ACP 适配器 | W3 |
| **ARC 一次性/归档** | **5** | 已归档、fraudagent 临时环境、一次性抓取 | **3 冻结**：只读留档，不迁 | W3 |
| **STATE 状态文件** | **2** | `.bridge_state.json` / `.lock` | 随调用方迁移或删除 | W1 |
| **DIR 子目录** | **8** | `lib/`、`relay-desktop-mcp/`、`schoolworks-semester-sync/` 等 | 按宿主分类 | W1–W3 |

> 合计：`30 + 13 + 26 + 28 + 5 + 2 = 104` 个顶层文件；另有 8 个目录。**每个文件恰好落入一类，无匿名孤儿。**

### 3.2 OPS：宿主机运维/健康/网络（30，非 Hermes 本体）

**全量文件**：
`add-remote-dns.py`、`add-remote-ingress.py`、`boot-gpu-check.sh`、`camofox-watchdog.py`、`cf_route.py`、`check-frp-tunnel.sh`、`derp_proxy.py`、`ecs-entry-guard.sh`、`egress-member-watchdog.py`、`gateway-probe.sh`、`gateway-watchdog.sh`、`health-report.py`、`health-v2.py`、`healthcheck.py`、`healthcheck.py.bak-20260923-082338`、`healthcheck.py.bak-20260930-0610`、`io-watch.sh`、`maint-20261006-swap.sh`、`mihomo-route-guard.sh`、`mihomo_healthcheck.sh`、`proton-tunnel.py`、`reboot-probe.sh`、`restart-gateway-safe.sh`、`session-cleanup.sh`、`tmp-dist-ingress.py`、`ts_serve_setup.py`、`ts_serve_setup.sh`、`update-remote-ingress-9119.py`、`update-tunnel-ingress.py`、`yinyun-sub.py`

**真实锚点【事实】**：

- `ayin-health-{fast,daily,weekly,functional,diagnose,external,notify}.service` 7 个 timer → `health-v2.py`；
- `ayin-selfcheck.service` / `ayin-selfcheck-canary.service` → `selfcheck.py` / `run-shadow.py`（在 `~/.hermes/health-selfcheck/`，不在 scripts）；
- `io-watch.service` → `io-watch.sh`（30 s 采样，死机溯源）；
- `mihomo-route-guard.service`（system）→ `mihomo-route-guard.sh`；`mihomo-healthcheck.service`（system）→ `mihomo_healthcheck.sh`；
- `hermes-derp-proxy.service` → `derp_proxy.py`；`ecs-entry-guard.service` → `ecs-entry-guard.sh`；`ayin-ecs-fetch.service` → `lib/ecs_client.py`；
- `boot-gpu-check.service` → `boot-gpu-check.sh`；`codex-relay.service` → `codex-relay.py`；`yinyun-sub.service` → `yinyun-sub.py`；
- Hermes cron：`camofox-watchdog`（10 min）、`egress-member-watchdog`（30 min）、`服务器体检日报 06:00`、`Session 自动清理`。

**处置**：W1 迁 `/srv/ops/scripts/` + `/srv/ops/venv`；**先双跑对照，后改 unit，最后才允许从 `~/.hermes` 移除**。`healthcheck.py.bak-*` 与 `maint-20261006-swap.sh` 属历史，随迁移 **3 冻结**，不进入新运行面。

### 3.3 MEM：MemOS/记忆桥与探针（13）

**全量文件**：
`memos-backup.sh`、`memos-conversation-bridge.py`、`memos-healthcheck.sh`、`memos-mcp-bridge.py`、`memos-path-bridge.py`、`memos-provider-verify.py`、`memos-recall-ab.py`、`memos-recall-probe.py`、`memos-recall-threshold.py`、`memos-topk-check.py`、`neo4j-stats-refresh.sh`、`ingest_image_memory.py`、`memory-curator-scan.py`

**真实锚点【事实】**：

- `memos-path-bridge.service`（user）→ `memos-path-bridge.py`，端口 `127.0.0.1:8010` **本次仍在监听**（审计称“休眠僵尸”，以“无请求”而非“无进程”为准）；
- Hermes cron `68f646e29dc8`（15 min）→ `memos-conversation-bridge.py`（已知 MEM-01 游标缺陷）；
- Hermes cron `ff113ed7e95e`（5 min）→ `neo4j-stats-refresh.sh` → `/var/www/ayin-dashboard/stats.py`；
- `memos-mcp-bridge.py` → Hermes `memos-mcp` 9 工具；`memos-healthcheck.sh` 已禁用；
- `memos-recall-*` / `memos-provider-verify` / `memos-topk-check` 为一次性评测，无 unit/cron；
- `ingest_image_memory.py` / `memory-curator-scan.py` 为早期记忆工具，当前无锚点。

**处置**：桥接类 W2 改 `ayin-strata`；`memos-path-bridge` 与评测脚本 W3 冻结；`memos-conversation-bridge` **不修第 22 个补丁**，随 MemOS 旧侧退役。

### 3.4 PIPE：业务采集/理解/通知（26）

**全量文件**：
`ayin-magic-daily.py`、`ayin-magic-memory.py`、`ayin-magic-weekly.py`、`ayin-wechat-understanding-watch.py`、`retry_wechat_docx.sh`、`verify-weixin-fix.py`、`weixin-heartbeat.sh`、`snapshot_yahoo.py`、`ecom-yahoo-audit.py`、`nppa_journal_check.py`、`nppa_journal_profile.py`、`cx_auto_study.py`、`clip_service.py`、`upload_server.py`、`jk_transfer_server.py`、`recv_put.py`、`sync-to-site02.sh`、`birthday_at_backup.sh`、`birthday_verify_inbox.py`、`birthday_wish.py`、`send_birthday_mail.py`、`send_competition_zips.sh`、`android-pages.py`、`android-shot.py`、`watch-portal-kanban.sh`、`fetch_163_pop3.py`

**真实锚点【事实】**：

- Magic：cron `13060ac1ec9b`（每 2 min）、`ecd1b5d7cce2`（22:30）、`1d638eb81fc2`（周日 21:00）；
- 微信：cron `64c14fedd382`（每 5 min，`ayin-wechat-understanding-watch.py` + LLM）；
- Yahoo：cron `763784210fc0`（21:00，`snapshot_yahoo.py`）；
- 邮箱：`fetch-163.service` → `fetch_163_pop3.py`；
- SchoolWorks：cron `cf7bfbc9a024` → `schoolworks-semester-sync/gate.py`；
- 其余（`retry_wechat_docx`、`verify-weixin-fix`、`nppa_*`、`cx_auto_study`、`clip_service`、`upload_server`、`jk_transfer_server`、`recv_put`、`sync-to-site02`、生日/竞赛/Android/Portal 看板）为**手工或一次性**，无当前 unit/cron 锚点。

**处置**：Magic/WeChat/Yahoo/SchoolWorks 归 W2 契约适配；一次性脚本 W3 冻结。`birthday_wish.py` 等含个人日程逻辑，**只保留脱敏后的行为说明，不复制运行数据**。

### 3.5 H：Hermes 本体与 Agent 工具（28）

**全量文件**：
`check-hermes-update.sh`、`check_ecs_hermes_updates.py`、`check_ecs_skill_updates.py`、`check_skill_updates.py`、`import_codex_cli_tokens.py`、`start-codex-proxy.sh`、`test-codex.py`、`codex-relay.py`、`flash-mcp.py`、`ayin-mcp-entry.py`、`tui-launcher.sh`、`qqfmt-selftest.sh`、`comfy2qq.py`、`feishu-maintenance-notify.py`、`feishu-openapi-send-20260911.py`、`feishu-recovery.sh`、`feishu-restart-notify.py`、`feishu-send.py`、`feishu-verify-ping.sh`、`feishu-watchdog.sh`、`send-maintenance-plan.py`、`academic_formatter.py`、`gen_review_docs.py`、`gen_scoring_docs.py`、`vision.py`、`gpt_image_gen.py`、`hermes-update-report.sh`、`desktop-inventory.txt`

**真实锚点【事实】**：cron `9898c613e2e6`（Hermes 更新检查，当前 error）、`42412a79b588`（第三方技能更新）、`93cc658042a6`（体检日报）；`codex-relay.service`；`flash-mcp` / `ayin-mcp-entry` 为 MCP 入口；Feishu 发送族与 Hermes 网关/卡片强耦合。

**处置**：W3 冻结，随 Hermes 降级为可选 ACP 适配器；**不把 Feishu 发送脚本直接搬进 AyinOS**，只在 `adapters/feishu` 重写统一出口。

### 3.6 ARC / STATE / DIR

| 类别 | 条目 | 处置 |
|---|---|---|
| **ARC 一次性/归档（5）** | `ecs-tcp-proxy-20260929.py.archived`、`tmp_fetch_xiap.py`、`fraudagent-env-setup-v2.sh`、`fraudagent-env-setup.sh`、`fraudagent-test.sh` | W3 只读留档；`fraudagent-*` 属他项目，不随 AyinOS 迁移 |
| **STATE（2）** | `.bridge_state.json`、`.bridge_state.lock` | 随 `dsh-bridge` / cookie 桥迁移或删除；**不是脚本** |
| **DIR：`lib/`** | `ecs_client.py` 等 | `ayin-ecs-fetch` 依赖；W1 随 OPS 迁移 |
| **DIR：`relay-desktop-mcp/`** | `server.py`、`guard-approve`、`headless-overlay.yml`、`server.py.bak-*`、`test_bridge.py` | `dsh-web` 调用；W2 随 Hermesrelay 契约化，**不得先删** |
| **DIR：`schoolworks-semester-sync/`** | `gate.py` 等 | cron `cf7bfbc9a024` 依赖；W2 迁 `ayin-chronos` |
| **DIR：`mcp-compat-venv/`、`mcp-oauth-manual/`、`skillzip/`、`selfcheck-candidate-20261030/`、`__pycache__/`** | 运行环境、手工 OAuth、技能包、候选自检、缓存 | `mcp-compat-venv` 随 MCP 迁移；其余 W3 冻结/清理（清理由确认单执行） |

### 3.7 迁移铁律

1. **绝不先删 `~/.hermes`。** 至少 36 个 unit 引用其 venv 或 scripts；任何“先归档再修 unit”的顺序都会造成网络出口、健康探针、ECS 隧道、MemOS 桥、Portal API 同时失效。
2. **先建 `/srv/ops/venv` 并双跑**，逐个 unit 切换 `ExecStart`，每个 unit 单独验证后再停旧路径。
3. **`health-v2.py` 是最大单点**：7 个 timer、告警状态库、Feishu 通知都经它；迁移必须保留同一 `state.db` 语义与告警冷却。
4. **`mihomo-*` 是网络生命线**：迁移窗口必须避开出口切换；先验证 `mihomo -t` 与节点选择，再改 unit。
5. **一次性脚本不入新运行面**：只留 README 级行为说明与脱敏样例。

---

## 4. 数据与记忆唯一权威写者表（Astra P0-6）

### 4.1 写者矩阵

> 原则：**每类记录、每个迁移批次只有一个权威写者；影子期只向新侧单向投影；新侧绝不回写旧库，也不派生用户动作。**

| 数据域 | 权威原件 / 主副本 | 影子期唯一写者（当前） | 切换期唯一写者（目标） | 允许的读者 / 投影 | 严禁回写 | 切换水位 / 前置 |
|---|---|---|---|---|---|---|
| **微信原始消息与媒体引用** | PC1 `E:\AyinData\ayin-wechat\collector`（唯一有效数据根）；`state.sqlite` + `archive/` 1,525,652 JSON | **`ayin-wechat` 采集/入库链**（PC1 collector → 服务器 `sync_worker` / `bridge`）；旧 MemOS 桥自 11-24 已停 | **仍为 `ayin-wechat`**；`ayin-strata` 只接其事件投影，不接管采集 | 只读 MCP、`ayin-strata` 影子投影、审计 | 新侧不得向 `state.sqlite` 写入；不得把 MemOS 旧节点当原文回灌 | 媒体清单 + 缺失状态先落账；`strata` 事件 ID 对照完成 |
| **微信媒体原件** | PC1 `E:\AyinData\ayin-wechat\collector`（图片/语音/视频）；微信自身附件目录只读 | **PC1 本机预处理链**；服务器只存 `ayin-wechat-object:<sha>` 引用 | **PC1 原件所有者**；服务器 `ayin-strata` CAS 只存“已校验字节”的副本/表示 | 按需取回、OCR/转写/摘要派生 | 服务器不得宣称“已归档”而未校验字节；不得用缩略图/普通图冒充 HD 原件 | 380,728 条逐条状态；至少先完成 1 个真实文档 + 1 个音频 + 1 个视频的接入—理解—检索—回溯 |
| **Magic 录音 / 转写 / 纠错** | PC1 / PC2 本地 Magic 应用数据 + 厂商云端；服务器 `state.sqlite` 只存转写/纪要/版本 | **`ayin-magic` 入库链**（PC1/PC2 collector → 服务器 `recording` / `automation` / `memory`） | **仍为 `ayin-magic`**；`ayin-strata` 接其版本化事件 | 只读 MCP（10 工具）、Wiki、课程页、`strata` 影子 | 新侧不得覆盖 `versions` / `recording_corrections`；不得回写厂商云端 | 123 docs / 282 versions 逐版本 SHA；纠错绑定精确源版本；PC1/PC2 原件独立副本 |
| **MemOS 旧库（Neo4j + Qdrant）** | `neo4j-docker` 67,219 节点 / `qdrant-docker` 71,431 点（2048d） | **`memos-api-docker` + Dream/Scheduler** 是旧侧唯一写者；`memreranker-proxy` 只读重排 | **切换后 `ayin-strata` 为唯一写者**；旧库转只读冷归档 | `ayin-strata` 影子单向读取；Portal 图谱只读；Hermes 旧桥只读 | **新侧绝不 `POST /product/add`、`/product/feedback`、`/product/delete_memory` 回旧库**；旧 Dream 不得消费新摘要；不得双写 | 50 题黄金集 + 14 天影子 + 逐 ID 差集 + 恢复演练 + Restic 依赖核销 |
| **仅存于 MemOS 的对话/手工事实** | Neo4j `hermes` 空间约 **34,124 活跃**；剔除上游可重建后约 **20,975 条** | **`memos-api-docker`**；Dream 的合并/演化也是写者 | **`ayin-strata`** 按迁移批次接管；旧库只读 | 迁移批次逐条导入；ID 对照表；派生链 | 不得用微信/Magic 上游“重建”这些记录；不得在导入时覆盖纠错/墓碑 | 550 条 `>=50k` 先拆块或降冷；13 组重复 ID 先裁决；逐条 `source_system/source_id/source_version` |
| **新 `ayin-strata`（影子期）** | 尚未上线（M2/M3） | **无权威写权**；只接收单向投影 | — | 影子读、评测、差集对账 | **禁止**任何用户动作、纠错、删除只在影子侧生效；禁止向旧库回写 | 影子期写入必须带 `projection_only=true` 与源游标 |
| **新 `ayin-strata`（切换期）** | M3 起 SQLite WAL 热库 + CAS 对象仓 | — | **唯一权威写者**：新事件、纠错、墓碑、源游标、向量 outbox | `axis` / `lens` / Portal / MCP | 旧侧只能读；禁止旧写者复活 | 写者代次 `writer_generation` 单调递增；旧写者失权回执 |
| **新 `ayin-axis` 控制账本** | M3 起独立 SQLite | — | **唯一权威写者**：任务、授权、预算、动作、回执 | `strata` 只读引用；`lens` 只读投影 | 不得把 MemOS/微信记录直接写入控制账本 | 分库 + 单写者 + 掉电持久 |
| **Hermes `state.db` 会话原文** | `~/.hermes/state.db` 2.45 GiB（WAL） | **`hermes-gateway`** | 降级为可选 ACP 适配器后，**新会话由 `ayin-vessel` 写入**；旧会话只读 | `strata` 可按批准范围导入 | 不得让 `strata` 反向覆盖 Hermes 会话；不得双写 | 先做 SQLite online backup；旧会话冻结 |

### 4.2 三阶段交接（S0 → S3）

| 阶段 | 旧侧 | 新侧 | 允许动作 | 禁止动作 |
|---|---|---|---|---|
| **S0 现状（旧侧唯一）** | MemOS / WeChat / Magic / Hermes 各自写 | 不存在或只读评估 | 旧侧正常写；审计只读 | 新侧写旧库；双写 |
| **S1 影子（单向投影）** | **仍是唯一权威写者** | 只读消费者 + 投影 | 旧→新单向；逐 ID 差集；50 题评测 | 新→旧回写；新侧派生用户动作；旧 Dream 消费新摘要 |
| **S2 切换（写权交接）** | 停写、转只读 | **唯一权威写者** | 新侧写；旧侧读；回退时停新写、对账纠错/墓碑、恢复旧读口 | 双写；旧写者复活；用旧备份覆盖新纠错 |
| **S3 退役（旧侧冷归档）** | 只读冷备 | 唯一权威 | 冷归档查询；恢复演练 | 删除未验证副本；丢弃仅存 MemOS 的事实 |

### 4.3 严禁回写边界（五条硬红线）

1. **新侧不得调用 MemOS 写接口**：`/product/add`、`/product/feedback`、`/product/delete_memory`、`/product/scheduler/*` 全部禁止；只允许只读检索做对照。
2. **旧 Dream 不得消费新侧摘要**：否则会把派生内容当新来源，形成“新→旧→新”的污染环。
3. **不得双写**：任何“先写旧库再写新库”或“双写保证一致”的方案直接否决；一致性靠 outbox + 对账，不靠双写。
4. **不得用上游原件重建旧库独有事实**：微信/Magic 只能重建其自身事件；MemOS 的对话/手工沉淀必须单列导入。
5. **不得让已删除/已纠错记录在回放中复活**：墓碑与纠错版本必须进入 `strata`，恢复时按版本/权限过滤；旧备份回放不得覆盖新墓碑。

### 4.4 切换前置条件（全部满足才可动写权）

- [ ] **G1 黄金集**：50 题私有黄金集，主指标胜出；越权、复活、纠错失效三项**一票否决**。
- [ ] **G2 影子期**：连续 14 天单向投影；逐 ID / 版本 / 空间差集为零；Qdrant 6,616 净差先逐 ID 查明。
- [ ] **G3 媒体清单**：380,728 条每条有 `available / missing / representation / native_verified` 状态；1 个实物对象不能宣称覆盖。
- [ ] **G4 恢复演练**：空目录 + 独立故障域副本恢复；已删不可读、纠错生效、外部动作不重发、媒体可读或明确缺失。
- [ ] **G5 Restic 核销**：Langfuse PG 导出、Wemux PG 导出、Paseo/Autoloop 导出 drop-in 全部改完并验证；新 `strata` 备份已覆盖。
- [ ] **G6 探针核销**：`memos-health.conf`、`health-spec.json`、Nginx `memory-graph`、DSH `memos-tools` 全部切换或移除。
- [ ] **G7 写者交接单**：旧写者停写回执、`writer_generation` 递增、旧侧只读账号、回退剧本签字。
- [ ] **G8 回退预演**：停新写 → 对账切换后的纠错/墓碑 → 恢复旧读口；用乱序、重复 ID、中间一条失败、删除后回放旧备份四种情况验收。
- [ ] **G9 Tier-0 边界**：`memreranker-proxy` 不再 `0.0.0.0:8001` 外发；本地 embedding/reranker 或明确批准的外发范围。
- [ ] **G10 控制盘配额**：`strata` / CAS / 向量 / 备份暂存均在 §5 硬预留内，85% 告警线不被击穿。

### 4.5 MemOS 独有事实保护清单

| 子集 | 规模【事实】 | 保护动作 |
|---|---:|---|
| `hermes` 活跃记忆 | 34,124 | 全量只读导出；建立 `source_system/source_id/source_version` |
| 上游可重建（Magic / WeChat） | 6,267 + 3,589 活跃 | 不重复导入；只保留 ID 对照与派生链 |
| `cron_*` 噪声 | 3,293 活跃 | 单独桶；默认不导入，需人工抽检 |
| **纯对话/手工沉淀** | **约 20,975** | **单列保护**；逐条决定导入/冷归档；不得用上游重建 |
| `>=50k` 巨型节点 | 550（均长 25 万字符，最大 2,225,399） | 先拆块或降级为冷文档引用；禁止整块进热库 |
| 重复 ID | 13 组 / 39 节点 | 先裁决保留版本；不得静默去重 |
| DreamDiary / InsightMemory | 3,234 / 167 | Qdrant 中为 0；只能从 Neo4j 导出，单列保护 |

---

## 5. 原件位置、独立副本与控制盘预留

### 5.1 原件与副本矩阵

| 数据域 | 权威原件位置 | 服务器副本 | 独立副本 / 异地 | 验证状态 | 缺口 |
|---|---|---|---|---|---|
| **微信消息** | PC1 `E:\AyinData\ayin-wechat\collector` + 微信自身附件目录（只读） | `/srv/data/ayin-wechat/state.sqlite`（7.97 GiB；**1,525,627 条消息 / 986 会话**）+ `archive/`（1,525,652 JSON，逻辑 2.25 GiB / 分配 6.6 GiB）+ `identity/state.sqlite` | 服务器数据在 Restic + 夸克镜像；**PC1 原件无服务器侧独立异地副本** | `state.sqlite` 在每日备份域；夸克单文件恢复 PASS | PC1 单盘；E 盘副本不等于异地；媒体未回填 |
| **微信媒体** | PC1 本机；微信附件目录 | **`objects/` 仅 1 个文件（150,417 B）**；`media_links` 380,728 条 | 无独立副本 | 1 条 `native_verified`；2 条 representation；9,179 条 `reference_missing` | **371,546 条 `pending_original`**；恢复数据库也取不到原件 |
| **Magic 录音/转写** | PC1 / PC2 本地 Magic 应用数据（`Ayin-Magic-Collector`，路径含 `<PC_USER>`）；厂商云端 | `/srv/data/ayin-magic/state.sqlite`（约 103 MiB）+ `archive/` 1,522 JSON（132 MiB）+ `memory-retirements/` 22,115 JSON（671 MiB / 分配 723 MiB） | 服务器数据在 Restic；**PC1/PC2 原件无服务器侧独立异地副本** | 123 docs / 282 versions；纠错台账存在；SQLite 完整性通过 | **服务器无原始音频**；PC 单盘；双 PC 本地 ID 需 `source_owners` / `cloud_aliases` 对齐 |
| **MemOS 图/向量** | `neo4j-docker` 67,219 节点；`qdrant-docker` 71,431 点 | Docker 卷（Neo4j 5.2 GB；Qdrant 约 290 MiB，峰值 4.57 GiB） | Restic 只覆盖 Docker 卷文件级；**无应用一致性备份** | 卷文件级快照；无整栈恢复演练 | 6,616 活跃净差；13 组重复 ID；恢复可能跨代 |
| **Hermes 会话** | `~/.hermes/state.db` 2.45 GiB + WAL | 同上 | `backup-hermes-state.py` 一致导出；Restic + 夸克 | SQLite online backup 设计 | 2.45 GiB 活跃写；不可 raw `cp` |
| **控制账本** | `/srv/data/ayin-control/pgdata` 838 MiB | 同上 | PG 逻辑导出 + Restic | 257/257 隔离测试；恢复校验 | 服务/release 分叉（见 §8） |
| **Restic 本地仓** | `/backups/restic-repo` **122 GiB** | 与源**同一块 NVMe** | 夸克镜像 21,394 对象；单文件抽样恢复 PASS | 单文件恢复 PASS；整机未演练 | **同盘不等于独立副本**；口令离线保管 |
| **Langfuse** | 6 Docker 卷约 36.08 GB | 无业务源价值（未投产） | Restic PG 导出现存 | 容器已停 | 回收前必须核销导出/白名单/路由 |

> **Restic 保留策略漂移【事实】**：`/home/ayin/scripts/backup.sh` 于 2026-12-03 已收紧为 `--keep-daily 3 --keep-weekly 2 --keep-monthly 2`；`/srv/ops/runbooks/backup-coverage.md` 仍写“7 日、4 周、6 月”。本台账以**脚本实际参数**为准，文档待修正。该漂移只影响可回滚历史深度，**不增加任何可用空间**；确认单②不得把“少留快照”当作新增配额。

### 5.2 控制盘硬预留基线（不把“待回收”当“已可用”）

**基线【事实】**：

- `/` = `/dev/nvme0n1p4`，961 GiB，已用 **707 GiB**，可用 **206 GiB**，**78%**。
- `filesystem-check.py` 85% 告警线 → 可用下限 `961 × 15% = 144.15 GiB`。
- **有效到线余量 = 206 − 144.15 = 61.85 GiB（约 62 GiB）**；审计文档四舍五入为“约 65 GiB”，本台账取更保守的 **62 GiB**。

**不得计入新增空间的项**：

| 项 | 数量 | 为什么不能算 |
|---|---:|---|
| Langfuse 待回收 | 36.08 GB | 尚未核销 Restic / health / Nginx；回收动作未获确认单 |
| 未挂载 NTFS 分区 | 885.4 GiB | 未挂载、未扫描、双系统数据价值未知 |
| 同盘 Restic `/backups` | 122 GiB | 与源同盘；不是可用新增空间，且删它会失去本地恢复点 |
| Docker 可回收卷 | 4.93 GB | 需逐卷确认非活跃；不是“空闲” |
| 微信 `schema-backups/` | 9.75 GiB | 迁移前备份，核销 Restic 覆盖后才可动 |
| Magic `memory-retirements/` | 0.7 GiB | 审计副产品，需确认可冷归档 |

**硬预留配额（总计 48 GiB，另留 14 GiB 安全垫）**：

| 域 | 硬上限 | 计入内容 | 说明 |
|---|---:|---|---|
| `axis` 控制账本 | **2 GiB** | SQLite + WAL + 临时排序 | 任务/授权/预算/动作/回执 |
| `forge` 工程账本 | **2 GiB** | SQLite + WAL + FTS | 施工意图与过程；可裁剪 |
| `strata` 热库 | **16 GiB** | SQLite + WAL + FTS + 临时 + 索引重建 | 事件、纠错、墓碑、源游标、outbox |
| CAS 对象仓（热窗） | **10 GiB** | 内容寻址对象 + 暂存 | **不含** 380,728 条原始媒体全量；只存已校验热窗 |
| 向量投影 / 重建暂存 | **6 GiB** | Qdrant 集合 + 重建临时 | 参考峰值 4.57 GiB；不把 290 MiB 当上限 |
| `lens` 遥测 | **3 GiB** | 有界 Trace + 聚合 + 滚动 | 超限先丢低优先级 |
| 备份 / 恢复暂存 | **5 GiB** | 独立 staging + 校验清单 | 不与 `/backups` 同盘冒充独立副本 |
| 构建 / 导入临时 | **4 GiB** | 批处理、DuckDB、解包 | 用完即清 |
| **硬预留合计** | **48 GiB** |  | 占 62 GiB 有效余量的 77.4% |
| **未分配安全垫** | **14 GiB** |  | 防止任一域超限即触发 85% 告警 |

> **结论**：控制盘不是“还有 206 GiB 可以随便用”，而是 **48 GiB 硬上限 + 14 GiB 安全垫**。任何新增长期数据域必须先在本表占额，再落盘。

### 5.3 强制与水位

| 水位 | 触发 | 动作 |
|---|---|---|
| **78%** | 当前 | 正常；每周复核 |
| **80%** | 软水位 | 停止非必要导入/回填；`lens` 降采样；清理临时 |
| **83%** | 预警 | 暂停 `strata` 批量导入与向量重建；只保控制账本与审批 |
| **85%** | 硬告警 | **禁止新增大对象**；冻结非关键写入；人工确认单 |
| **90%** | 应急 | 只允许 `axis` 关键提交与带外救援；停全部派生 |

**执行机制**：当前 ext4 未启用 project quota；第一期用 **目录级配额清单 + `filesystem-check.py` + 写入前预检** 做策略性硬预留，**不宣称内核级硬隔离**。若要内核级 quota，需在维护窗口评估 `prjquota` 挂载改造，属确认单②的独立动作。

---

## 6. 三张拆分维护确认单预览骨架

> 三张单均为**人工确认后**才执行；本台账只给骨架，不代替签字。字段固定：单号 / 范围 / 触发条件 / 前置核销 / 执行步骤 / 验证 / 回退 / 不做什么 / 批准与证据。

### 6.1 确认单①：Wave 0 安全止血

| 字段 | 内容 |
|---|---|
| **单号** | `M1-W0-SEC-001` |
| **范围** | 仅止血：绑定收口、凭据清理、误杀防护、探针降噪；**不迁移、不删数据** |
| **触发条件** | 用户批准；当前 `memreranker-proxy 0.0.0.0:8001`、`hermes-dashboard 0.0.0.0:9119`、`acp-bridge *:3099`、`hermes-relay 0.0.0.0:8767`、`cloudcli 0.0.0.0:3001` 仍暴露 |
| **前置核销** | 确认每个 listener 的真实调用方；备份当前 unit/config；准备回滚快照；确认不改 Feishu/微信单连接 |
| **候选动作** | ① `memreranker-proxy` 绑 `127.0.0.1` 或关闭外发；② `hermes-dashboard` 绑 loopback 或停；③ `acp-bridge` 改 loopback + 去 `npx`；④ `hermes-relay` 评估 `0.0.0.0:8767` 是否必须；⑤ 撤销 `memos-mcp` 硬编码 Neo4j 凭据；⑥ `cleanup.conf` 去掉全局 `pkill node.*_npx`；⑦ 清理明文 `.bak` 凭据副本；⑧ `ayinserver-status-tunnel` 401 空转先停或修 key |
| **验证** | 端口矩阵前后对比；`ss -ltn` 仅剩预期；Hermes/Paseo/DSH/Relay 冒烟；`journalctl` 无新错误；备份仍成功 |
| **回退** | 原 unit/config 文件回滚；重启对应服务；不恢复明文凭据副本，改用受限注入 |
| **不做什么** | 不停 MemOS/WeChat/Magic；不删 Langfuse 卷；不改 Nginx 主入口；不双写 |
| **批准 / 证据** | 用户签字 + 变更前后端口/日志/配置哈希 |

### 6.2 确认单②：核销 Restic 依赖后的空间回收

| 字段 | 内容 |
|---|---|
| **单号** | `M1-W4-RECLAIM-002` |
| **范围** | Langfuse 36.08 GB、Wemux 退役、微信 `schema-backups` 9.75 GiB、Magic `memory-retirements` 0.7 GiB、Docker 可回收卷 4.93 GB |
| **触发条件** | ① 替换链路已上线；② Restic 依赖已核销；③ 恢复演练通过；④ 用户批准 |
| **前置核销（硬门禁）** | ① `db-exports.py` 移除 `langfuse-postgres-1` / `wemux-postgres-1` 并验证备份成功；② `restic-backup.service.d/ayin-autoloop-export.conf` 与 `ayin-autoloop-export.service.d/native.conf` 改到新导出器；③ `health-spec.json` 移除 6 个 Langfuse 容器；④ Nginx `langfuse-admin` / `lf` 路由移除；⑤ DSH `langfuse` 插件移除；⑥ Wemux MCP 条目从 Hermes/DSH 移除；⑦ Wemux PG dump 归档并校验；⑧ 微信 `schema-backups` 确认在 Restic 中可恢复；⑨ 确认无 12-03 后新调用方 |
| **执行步骤** | 逐项停 → 归档 → 删除 → 测盘；**一次只动一项**，每项记录前后 `df` 差分 |
| **验证** | 每项删除后 `restic check` / 抽样恢复；`df` 实际释放与预期差；无新增告警；Hermes/DSH/Portal 无缺工具 |
| **回退** | 保留冷归档与 Docker 卷导出；按项回滚；不以“删了再恢复”作为默认路径 |
| **不做什么** | 不动未挂载 NTFS；不动同盘 Restic 仓；不把 36.1 GB 预支为新增配额；不删仅存 MemOS 的事实 |
| **批准 / 证据** | 用户签字 + 每项 `du`/`df` 前后 + 备份/恢复回执 |

### 6.3 确认单③：远期记忆切流预检

| 字段 | 内容 |
|---|---|
| **单号** | `M1-W5-MEMCUT-003` |
| **范围** | MemOS → `ayin-strata` 写权交接；微信/Magic 适配器切流；媒体回填 |
| **触发条件** | M2 契约冻结、M3 闭环跑通、G1–G10 全部满足；用户批准 |
| **前置核销** | 50 题黄金集；14 天影子；6,616 差集；13 组重复 ID；20,975 独有事实清单；550 巨型节点拆块；380,728 媒体状态；恢复演练；Restic/探针/路由核销 |
| **执行步骤** | ① 冻结旧写者；② 导出独有事实；③ 逐批导入 + ID 对照；④ 影子读回；⑤ 停旧 Dream；⑥ 切新写；⑦ 观察 14 天；⑧ 旧库冷归档；⑨ 分批下线 |
| **验证** | 逐 ID 差集为零；越权/复活/纠错失效零；媒体可读或明确缺失；外部动作不重发；回退演练通过 |
| **回退** | 停新写 → 对账切换后纠错/墓碑 → 恢复旧读口；旧库保留只读；不覆盖新纠错 |
| **不做什么** | 不双写；不新→旧回写；不用上游重建 MemOS 独有事实；不在 85% 水位上切流 |
| **批准 / 证据** | 用户签字 + 黄金集报告 + 影子差集 + 恢复报告 + 写者交接单 |

---

## 7. 四类归属汇总与迁移波次

### 7.1 波次定义

| 波次 | 对应里程碑 | 目标 | 退出条件 |
|---|---|---|---|
| **W0** | M1 | 只读台账、证据冻结、三张确认单 | 本台账合并；用户确认单①排期 |
| **W1** | M1–M2 | 收纳核心原语：control-core、autoloop 内核、dsh-bridge、acp-bridge 模式、paseo ACP/worktree/MCP、portal 聚合、OPS 脚本 | 原语在 AyinOS 内有测试；旧调用方可切换 |
| **W2** | M2–M3 | 独立分仓契约：Authelia、WeChat、Magic、AyinLink、Hermesrelay、业务脚本 | 契约测试通过；旧仓不改内部 |
| **W3** | M3–M4 | 降级冻结：Portal 前端、Paseo 过渡台、rot-test、Hermes 自身脚本 | 只读/冻结标记；无新增功能 |
| **W4** | M4–M5 | 验证退役：status-mcp、dsh-memos、wemux、Langfuse、acp-bridge 旧实例、autoloop-hub、paseo-host | 确认单②签字；备份/恢复/调用方核销 |
| **W5** | v0.2+ | MemOS 写权交接与媒体回填 | 确认单③ G1–G10 全过 |

### 7.2 依赖顺序（不可跳步）

```text
W0 账本/确认单
  └─ W1 收纳原语（control-core / autoloop kernel / dsh-bridge / paseo ACP / portal 聚合）
       ├─ W2 契约对接（authelia / wechat / magic / ayinlink / hermesrelay）
       │    └─ W3 冻结（portal 前端 / paseo 过渡 / rot-test / hermes 脚本）
       │         └─ W4 退役（status-mcp / dsh-memos / wemux / langfuse / 旧实例）
       │              └─ W5 记忆切流（MemOS → strata）
       └─ OPS 脚本迁移必须与 W1 的 systemd/health/mihomo 验证同步，不得先删 ~/.hermes
```

### 7.3 优先队列（建议）

1. **先做不依赖写权的**：`dsh-bridge` 收纳、`control-core` 原语提取、`autoloop` 内核/模拟、Paseo ACP 模型文档化。
2. **再做契约**：Authelia / WeChat / Magic / AyinLink / Hermesrelay 的接口清单与契约测试。
3. **止血与回收分离**：确认单①（安全）先于确认单②（回收）；不要在同一个窗口既改绑定又删卷。
4. **记忆切流最后**：W5 必须等 M3 闭环与 G1–G10，不在 M1/M2 提前“试切”。

---

## 8. 孤儿、重复副本与版本漂移

> 这些不是“新组件”，而是同一语义的多路径/多 release/无 Git 副本；不登记就会成为匿名孤儿。

| # | 对象 | 证据 | 风险 | 处置 |
|---|---|---|---|---|
| **O01** | `/home/ayin/Current_Works/coworking/ayin-autoloop-20261110` | 无 `.git`；与 `/srv/apps/ayin-autoloop` 同源快照；含 `candidate/`、测试日志、部署脚本 | 误当“源码真相”继续打补丁 | **3 冻结**；标注为历史快照；W4 归档 |
| **O02** | `/srv/apps/ayin-autoloop/releases/*` 22 个 release + `current -> 910e…` | `current` 与 Hub 实际运行 release 不一致 | 改 `current` 不影响运行中的 Hub；回滚指错版本 | 以 Hub unit 的 `WorkingDirectory` 为准；W4 统一 release 指针 |
| **O03** | `/srv/apps/ayin-control/current-release.json` vs `ayin-personal-beta.service` | JSON 指向 `7c7b…`；unit `ExecStart` 固定 `99ae…` | 部署“当前”与服务“实际”分叉 | W1 先对账；W4 停旧 beta |
| **O04** | `ayinserver-status-mcp` 源码 vs 安装 vs staging | 源码无 Git；安装含 `server.py.before-coverage-fix` / `.before-inventory`；`staging/` 保留官方 zip/wheelhouse | 三份 server.py 语义不同，误判能力 | **4 退役**；安装副本只读留档；不把 staging 当源码 |
| **O05** | `dsh-memos-plugin` 仅存在于 home + `~/.dsh` link + Restic | 无 Git；`~/.dsh/profiles/web/node_modules` 是 link；`backup.sh` 直接包含 | 删 home 目录会断 DSH + 备份路径 | **3 冻结** + **4 退役**；先换 strata MCP，再移 link，再改 backup 包含 |
| **O06** | `hermes-memory-rot-test` 无 Git + 多份 REPORT | `REPORT.md`、`REPORT_DEEP_20261014`、`REPORT_FULL_20261014`、`REPORT_HEALTHCHECK_CRON_20261015` | 证据版本多，引用易错 | **3 冻结**；以 `REPORT.md` + `REPORT_FULL_20261014.md` 为主证据，其余标注历史 |
| **O07** | `wemux` 三套指针 | `current=20261015T165710`；inventory `20261021-task-acceptance.2`；worker `20261021-native-collaboration.3` | 停错版本 / 归档错 DB | W4 先统一指针，再停 worker/容器 |
| **O08** | `ayin-paseo` 四个 `20261117-integration{1..4}` + `20261129` | 6 个 release；只有 `20261117-v016` 运行、`20261129` 集成 | 补丁/插件可能只打在其中一个 | W1 以运行 release 为准；W3 冻结其余 |
| **O09** | `ayin-portal` 源码 / `/var/www` / 后端脚本 | 前端 Git `e9f82d5`；部署 Aug 15；`portal_api.py` 不在仓内 | 改源码不等于改线上；后端无版本 | W1 把 `portal_api.py` 纳入契约定点；W3 冻结前端 |
| **O10** | `Hermesrelay` 源码 vs 运行 | 源码 `/home/ayin/Current_Works/Hermesrelay`；运行 `~/.hermes/hermes-relay`（另一个 Git）；release `/srv/apps/hermes-relay` | 三处版本可能不同 | W2 统一到 `current` release；解耦 `~/.hermes/.env` |
| **O11** | `ayin-wechat` 55 releases + 无 Git 源码 | `current` 只指一个；源码目录无 Git | 回滚/审计困难 | W2 固定 release 清单与 manifest；源码补 Git 或归档 |
| **O12** | `ayin-magic` 源码 dirty=1 + 25 releases | 工作区有未提交改动；运行 release `97422a3…` | 源码与运行不一致 | W2 先 diff 归档，再定 release |
| **O13** | `~/.hermes/scripts/healthcheck.py` 与 `.bak-*` | 当前 `healthcheck.py` 289 B；`.bak` 71 KB / 89 KB | 误把 bak 当运行版 | OPS 迁移时以 `health-v2.py` 为准；bak **3 冻结** |
| **O14** | `memos-path-bridge` “僵尸”但仍监听 | `ss` 显示 `127.0.0.1:8010`；审计称 10-15 后无请求 | 误判“已停”直接删 unit | W3 先停 unit 再归档；不按“无请求”当“无进程” |
| **O15** | `memreranker-proxy` 仍 `0.0.0.0:8001` | `ss` 显示 `0.0.0.0:8001`；Audit-2 P0 | Tier-0 查询/候选外发 | 确认单①止血 |
| **O16** | `hermes-dashboard` / `acp-bridge` / `hermes-relay` / `cloudcli` 通配绑定 | `ss` 显示 `0.0.0.0:9119`、`*:3099`、`0.0.0.0:8767`、`0.0.0.0:3001` | 未授权访问面 | 确认单①逐项收口 |

---

## 9. 待确认项与残余未知

| # | 事项 | 现状 | 需要谁裁决 |
|---|---|---|---|
| **U01** | `wemux` 12-03 事件与 12-07 节点心跳的真实来源 | worker WSS 死循环，但 PG 仍有事件/心跳 | 用户确认是否有外部设备/工作流仍用 `wemux` MCP |
| **U02** | `ayinserver-status-tunnel` 是否有外部订阅者 | unit active 但 401 过期；无本地调用方证据 | 用户确认 OpenAI 侧是否仍需该 tunnel |
| **U03** | `hermes-dashboard` / `cloudcli` / `ayin-portal` 是否有个人书签使用 | 7 天日志极低；Portal 仍被 Nginx 主入口使用 | 用户确认可退役范围 |
| **U04** | Paseo 0.17 升级与本地补丁去留 | 补丁待上游 0.17 稳定；当前 release 内 monkey-patch | 用户排期；升级后按 `PATCH` 文档验证 |
| **U05** | Magic `phone_delivery_enabled=true` 与 runbook“disabled”不一致 | `config.json` 为 true；runbook 写 disabled | 用户确认当前手机提醒是否应开启 |
| **U06** | 885.4 GiB 未挂载 NTFS 的数据价值 | 未挂载、未扫描 | 用户确认是否扫描/挂载/备份 |
| **U07** | PC1/PC2 原件独立副本 | 服务器有转写/引用，PC 单盘，无异地 | 用户确认是否采购/接入独立冷备 |
| **U08** | `ayin-autoloop-hub` 保留还是退役 | 99.89% 空心跳，但 Paseo-host 仍依赖 | 用户确认 Paseo 过渡期是否保留 |
| **U09** | `ayin-control` 服务与 current-release 分叉 | unit 固定旧 release | 用户确认是否先对齐再退役 |
| **U10** | MemOS 20,975 条独有事实的最终去留 | 只能人工/规则逐条裁决 | 用户 + 确认单③ |

> **无匿名孤儿声明**：本台账已把 18 项必查组件、104 个脚本文件、8 个脚本子目录、8 组重复副本/漂移全部登记到至少一个四类归属与波次。未发现“无名、无路径、无归属”的第三类对象。

---

## 10. 验收对照

| 验收标准 | 本台账位置 | 状态 |
|---|---|---|
| `consolidation-map.md` 与迁移清册补齐全部散落组件 | §2 主清册 18 项 + §3 脚本 104 文件 + §8 孤儿 16 组 | ✅ |
| 无匿名孤儿 | §8 + §9 声明；每项有路径/调用方/归属/波次 | ✅ |
| 明确微信/Magic/MemOS 旧侧唯一权威写者 | §4.1 写者矩阵；§4.2 三阶段 | ✅ |
| 明确未验证媒体缺口 | §5.1；380,728 vs 1；371,546 pending / 9,179 missing | ✅ |
| 控制盘硬预留配额 | §5.2；48 GiB 硬上限 + 14 GiB 安全垫；不计 36.1 GB / NTFS / 同盘 Restic | ✅ |
| 三张拆分维护确认单骨架 | §6.1 / §6.2 / §6.3 | ✅ |
| 不修改现役服务 / 不写密钥 | §1.2；本轮只新增本文件 | ✅ |

---

## 附录 A：只读核验命令（可复现）

```bash
# 路径与链接
ls -la /srv/apps /home/ayin/Current_Works /srv/data
readlink -f /srv/apps/ayin-paseo/releases /srv/apps/ayin-autoloop/current

# 单元与依赖
grep -l '/home/ayin/.hermes/scripts' ~/.config/systemd/user/*.service /etc/systemd/system/*.service
cat ~/.config/systemd/user/restic-backup.service.d/ayin-autoloop-export.conf
grep -n 'SPECS' /srv/ops/scripts/db-exports.py

# 端口与容器
ss -ltnp | grep -E ':(3099|6767|8000|8001|8205|8767|9119|18771|18774|18775)'
docker ps -a --format '{{.Names}}\t{{.Status}}'

# 媒体实数（只读）
find /srv/data/ayin-wechat/objects -type f | wc -l
ls -l /srv/data/ayin-wechat/objects

# 脚本清册
find ~/.hermes/scripts -maxdepth 1 -type f | wc -l
```

## 附录 B：术语

| 术语 | 含义 |
|---|---|
| **四类归属** | 1 收纳 / 2 契约 / 3 冻结 / 4 退役 |
| **W0–W5** | 迁移波次，见 §7.1 |
| **影子期** | 旧侧唯一写，新侧只读投影 |
| **切换期** | 新侧唯一写，旧侧只读 |
| **P0-6** | Astra 复审提出的“每类记录只能有一个权威写入方” |
| **CAS** | 内容寻址存储（Content-Addressable Storage） |
| **Tier-0** | 最高隐私等级的个人原始数据 |
| **Restic 依赖** | 备份/导出脚本对旧服务或旧 release 的硬引用 |

### W1 · Stage A 调用方与迁移范围

飞书普通消息与 Cockpit 对话共用 Sentinel 和只读 MCPGateway。飞书显式 `/codex` 与 Cockpit 的 L2 决定共用 Axis 等待门，批准后复用 Vessel 的子进程 Runner、Bubblewrap 及按租约分配的 cgroup。原宿主状态 MCP、Paseo 和带外运维按原登记独立运行。新入口的验收覆盖网络命名空间、隔离工作树、来源撤权与重复决定。

W1 Pi 批次收纳飞书与 Cockpit 对话的步骤装配及工具声明。外部 Pi 保持独立，通过 JSONL、显式扩展和私有步骤目录对接。子任务复用既有 Codex S1、Axis 审批及宿主仓库登记。未配置 Pi 的入口继续使用 Stage A 的直接调用。
