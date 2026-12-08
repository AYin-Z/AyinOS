# Wave 0–W5 宿主机实名维护与迁移决策单（`ayin-server`）

> **数据基线**：全部对象、端口、进程 RSS、磁盘占用、systemd 单元与 Restic 依赖均直接引自 2026-12-07 只读实证审计（[Audit-1](../audits/audit-1-hermes-and-control-planes.md)、[Audit-2](../audits/audit-2-memory-multimodal-and-observability.md)、[m1-consolidation-ledger.md](../architecture/m1-consolidation-ledger.md)）。
> **执行铁律**：**未经你在具体条目后明示批准，绝不启停任何现役服务、容器、cron 或删除任何数据目录。** 每张单子彼此独立，可逐项勾选、逐项执行、逐项回退；执行前均先做当日 live 复核并备份原配置。
> **宿主机硬水位基线**：
> - **内存**：45 GiB RAM（已用 ~33 GiB / 可用 ~11 GiB），15 GiB Swap（已用 ~15 GiB，仅余 ~750 MiB）——其中 `basalt` 占 `22.23 GiB`、MemOS 占 `10.46 GiB`（含 7.54 GiB Swap）、重叠控制面占 `3.41 GiB`。
> - **磁盘**：`/`（`/dev/nvme0n1p4`，961 GiB）已用 **707 GiB（78%）**，剩余 206 GiB；距 `85%` 告警线（剩余 144.15 GiB）有效余量仅 **62 GiB**（其中 AyinOS 硬预留 48 GiB + 安全垫 14 GiB）。
> - **备份策略漂移【已实测】**：`/home/ayin/scripts/backup.sh` 自 2026-12-03 已收紧为 `--keep-daily 3 --keep-weekly 2 --keep-monthly 2`，但 `/srv/ops/runbooks/backup-coverage.md` 仍写 `7 日 / 4 周 / 6 月`。

---

## 单 ① · `M1-W0-SEC-001`：安全止血、误杀修复与僵尸控制面减熵（不删任何业务数据）

### 1A. P0 安全暴露、明文凭据与误杀修复（8 项实名对象）

| 编号 | 实名对象 / 路径 / 端口 | 实测风险与现状 | 真实调用方与影响面 | 建议处置（选 A / B / 暂缓） | 验证与一键回退 | 你的批注/裁决 |
|---|---|---|---|---|---|---|
| **SEC-1** | `memreranker-proxy.service`（`/home/ayin/.config/memos/memreranker-proxy.py`，**`0.0.0.0:8001`**，26.3 MiB） | **Tier-0 隐私外泄**：监听全网卡 `0.0.0.0:8001`，并把 MemOS 检索 query 与候选文档发往第三方云端 `memos.memtensor.cn` | `memos-api-docker` 通过 `MOS_RERANKER_URL=http://host.docker.internal:8001` 调用 | **A**：改绑 Docker 网桥/本机且切为本地/禁用云端外发；**B**：先仅收口监听地址不再 `0.0.0.0` 裸露，保留重排待 MemOS 替换 | 查 `ss -ltnp :8001` + MemOS 检索冒烟；回退还原 unit 与脚本备份 | `[ ] A / [ ] B / [ ] 暂缓：` |
| **SEC-2** | `hermes-dashboard.service`（**`0.0.0.0:9119 --insecure`**，**308.2 MiB**，7 进程） | **公网/局域网裸奔无鉴权**，且重复拉起 5 个 stdio MCP 子进程；**7 天 0 日志**，无 Nginx/cloudflared 路由 | 未查到活跃调用方（仅确认你个人是否有直连 `:9119` 书签，见 U03） | **A（推荐）**：直接 `disable --now` 停用（立即省 `308 MiB` + 消除裸奔）；**B**：改回 `127.0.0.1:9119` 移除 `--insecure` | 查 `:9119` 消失 + `hermes-gateway` 与其 MCP 不受影响；回退恢复 unit 并 `start` | `[ ] A / [ ] B / [ ] 暂缓：` |
| **SEC-3** | `hermes-gateway.service.d/cleanup.conf` | 停服 `ExecStopPost` 执行全局 `pkill/pgrep -f "node.*_npx"`，**每次重启网关都会误杀 `acp-bridge` 及其他无关 `npx` MCP** | 影响所有 `node.*_npx` 用户进程 | **A（推荐）**：改为仅清理 `hermes-gateway` 自身 cgroup 或显式 PID，删掉全局 `pkill` | 模拟/检查 drop-in 语法，确认重启网关不影响 `acp-bridge`；回退恢复 `cleanup.conf.bak` | `[ ] A / [ ] 暂缓：` |
| **SEC-4** | `basalt` 孤儿进程（`Qwen4-35B-A3B-NVFP4.basalt`，`127.0.0.1:8086`，**22.23 GiB RSS + 15.07 GiB VRAM**） | 未以独立 unit 运行，直接落在 `hermes-gateway.service` cgroup 内，配合 `killmode.conf`（`KillMode=mixed`），**重启 Hermes 网关会直接 `SIGKILL` 杀掉本地模型**；且当前无长期服务依赖本地 LLM | 仅实验按需使用（你已核销无长期服务依赖） | **A（推荐）**：停止常驻并纳入独立按需 systemd 模板/显存租约脚本（**立刻释放 ~22 GiB RAM + 15 GB VRAM，根除 15 GiB Swap 满载**）；**B**：拆出独立 `basalt.service` 脱离 `hermes-gateway` cgroup 但保持运行 | 查 `free -h` / `nvidia-smi` / `hermes-gateway` 状态；随时可手动拉起 | `[ ] A / [ ] B / [ ] 暂缓：` |
| **SEC-5** | `~/.hermes/mcp-servers/memos-mcp/server.py` + `hermes-gateway.service.d/*.bak` | Claude Code 所用旧脚本含**明文硬编码 Neo4j 凭据直连 `:7474`**；`hermes-gateway.service.d/` 存在 `feishu-platform.conf.bak` 等明文凭据残留副本 | 仅 Claude Code 旧 MCP 配置引用该脚本 | **A（推荐）**：改为从受限环境文件（`0600`）注入并走统一 MemOS 桥，轮换 Neo4j 密码，安全清除 `.bak` 明文副本 | 验证 Claude Code MCP 仍可用（或停用该旧条目）+ 核对无明文残留 | `[ ] A / [ ] 暂缓：` |
| **SEC-6** | `acp-bridge.service`（**`*:3099`**，17.4 MiB，`rtk npx @rebornix/stdio-to-ws`） | 通配地址 `*:3099` 暴露 `hermes-acp`；依赖易断的 `npx`；7 天 0 日志 | 无明确活跃外部调用方（原为 ACP WS 原型） | **A**：改绑 `127.0.0.1:3099` 并固定本地路径；**B**：直接停用（待 v0.2 `ayin-vessel` 替代） | `ss -ltnp :3099` 校验；回退恢复原 unit | `[ ] A / [ ] B / [ ] 暂缓：` |
| **SEC-7** | `ayinserver-status-tunnel.service`（system，active，专用 `ayin-status-mcp` 账号） | journal 持续报 **401 `expired_secret_key` 空转重试**；无本地调用方证据（见 U02） | 若 OpenAI 侧已不再订阅该状态隧道，则完全无用 | **A（推荐）**：`disable --now` 停止空转，源码只读冻结；**B**：续期 `runtime-key` 继续保留 | `journalctl -u ayinserver-status-tunnel` 停止报错；回退 `enable --now` | `[ ] A / [ ] B / [ ] 暂缓：` |
| **SEC-8** | `hermes-relay.service`（`0.0.0.0:8767`，43.2 MiB）与 `cloudcli.service`（`0.0.0.0:3001`，41.9 MiB） | 均为全网卡 `0.0.0.0` 监听；`hermes-relay` 服务 Windows/Android 节点（活跃）；`cloudcli` 仅被 Nginx `admin-dashboard` 反代，被动扫 Codex 会话 | `hermes-relay` 需确认走公网/Nginx 还是仅走 EasyTier 私网；`cloudcli` 经 Nginx 反代无需 `0.0.0.0` | **A**：`cloudcli` 改绑 `127.0.0.1:3001`（或停用），`hermes-relay` 核实入口后收口到私网/loopback；**B**：保持现状先不动 | 验证 `ayin-win1`/手机 Relay 连通性与 Nginx 反代正常；回退原 unit | `[ ] A / [ ] B / [ ] 暂缓：` |

### 1B. 低风险僵尸控制面内存回收（合计可立即释放 **~1.48 GiB** 纯闲置 RSS，与上面 `hermes-dashboard` 308 MiB 合计 **~1.81 GiB**）

| 编号 | 实名单元 / 进程 | 实测 RSS | 现状证据 | 影响面与回退 | 你的批注/裁决 |
|---|---|---:|---|---|---|
| **ZOM-1** | `hermes-web-ui.service` 隐式拉起的 **3 个空闲 Profile 网关**（`code-worker`、`researcher`、`writer`；主服务共 `642.6 MiB`，端口 `0.0.0.0:8648`） | **~597 MiB**（整项 642.6 MiB） | 7 天仅 200 行 update-check 噪声日志；Nginx `admin-dashboard` 有反代 `:8648` | 若你不再用旧版第三方 Hermes Web UI，停掉整项省 642 MiB（或只关掉 3 个隐式 profile gateway） | `[ ] 整项停用 / [ ] 仅关 3 个隐藏网关 / [ ] 保留：` |
| **ZOM-2** | `hermes-api-game-dev.service`（`127.0.0.1:8663`，`disabled` 但 active）+ `hermes-web-ui-game-dev.service`（`enabled` 但 `failed`） | **262.8 MiB** | `state.db` 仅有 1 条 2026-05-20 会话，7 天 0 日志；Web UI 端口错配一直 failed | 停止 `hermes-api-game-dev` 并 disable 损坏的 `hermes-web-ui-game-dev`，无业务影响 | `[ ] 停用 / [ ] 保留：` |
| **ZOM-3** | `hermes-feishu-card.service`（`127.0.0.1:8766`）+ `memos-path-bridge.service`（`127.0.0.1:8010`） | **21.9 MiB**（9.4 + 12.5） | `feishu-card` 05-21 后无配置引用、7 天 0 日志；`memos-path-bridge` 最后一次真实请求在 2026-10-15 | 两者均为已废弃历史桥；停用前核对无 cron 引用，随时可 `start` 回退 | `[ ] 停用 / [ ] 保留：` |
| **ZOM-4** | `wemux-worker-personal.service`（116.6 MiB） | **116.6 MiB**（仅停坏循环 worker，先不动 PG/MinIO 容器） | **7 天狂刷 83,117 行 WSS 重连报错**（每 7 秒报错一次），Authelia OIDC 失败 | 仅止血坏循环日志与 CPU/内存消耗；数据保留在 PG/MinIO，等单②再决定整栈退役（请同步确认 U01） | `[ ] 先停 worker 止血 / [ ] 保留：` |

- **单 ① 总签字区**：`窗口：____ | 批准子项编号：____ | 不做范围：不动 MemOS/WeChat/Magic、不删任何数据目录与卷`

---

## 单 ② · `M1-W4-RECLAIM-002`：核销 Restic/探针依赖后的磁盘空间回收（预计释放 **~45–52 GB**）

> **铁律**：以下任何对象在**硬前置依赖未逐条核销并通过一次真实 `restic` 备份验证前，严禁删除卷或目录**；一次只操作一项，每项记录前后 `df -h /` 差分；**严禁触碰未挂载的 885.4 GiB NTFS 分区和同盘 `/backups/restic-repo`（122 GiB）**。

| 编号 | 实名待回收对象与路径 | 实测占用 | **必须先核销的硬前置依赖（未清零禁止删）** | 执行动作与回退 | 你的批注/裁决 |
|---|---|---|---|---|---|
| **REC-1** | **Langfuse 6 容器 + 数据卷 + 镜像**（`/srv/apps/langfuse/current`，6 容器已于 12-07 08:44 优雅 Exited，已核销从未投产） | **36.08 GB**（卷 `30.91 GB` 含 ClickHouse `27.05 GB` + 镜像 `5.17 GB`） | ① `/srv/ops/scripts/db-exports.py` 移除 `langfuse-postgres-1` SPEC；② `~/.hermes/health/health-spec.json` 移除 6 个 `langfuse-*` 容器；③ Nginx `admin-dashboard` 移除 `langfuse-admin` / `lf` 反代；④ DSH `langfuse` 插件与 Hermes `observability/langfuse` 配置关闭；⑤ 跑通一次备份验证不报错 | 先清 ①–⑤ → 可选冷导出 PG dump → 删除 6 停机容器、卷与镜像；确认释放 ~36 GB | `[ ] 批准按前置回收 / [ ] 暂缓：` |
| **REC-2** | **Wemux 完整退役**（`/srv/apps/wemux`，3 容器 `wemux-server-1`/`postgres`/`minio` `213.4 MiB` + `136.1 MiB` MCP 子进程 + 2 worker unit） | 内存 **~466 MiB** + Docker 卷（另待实测准确体积） | ① 确认 U01（12-03 任务事件与 12-07 节点心跳无真实外部依赖）；② 统一三套分叉 release 指针（`current`/`inventory`/`worker`）；③ 归档并校验 `wemux-postgres-1` 最终 dump；④ `/srv/ops/scripts/db-exports.py` 移除 `wemux-postgres-1`；⑤ 移除 Hermes / DSH 中的 `wemux` MCP 条目 | 清 ①–⑤ → 停容器与 worker → 归档冷备 → 删除容器/卷；回退靠最终 PG dump + 冻结 release | `[ ] 批准先核销后退役 / [ ] 暂缓：` |
| **REC-3** | **微信历史迁移备份目录**（`/srv/data/ayin-wechat/schema-backups/`，67 文件） | **9.75 GiB** | 抽样验证该目录历史快照已安全落入 Restic + 夸克异地仓且可恢复，确认当前 `state.sqlite` 完整无损 | 核销后移至冷归档或删除；**不动 `state.sqlite`（7.97 GiB）与 `archive/`（6.6 GiB）** | `[ ] 批准核销后回收 / [ ] 暂缓：` |
| **REC-4** | **Magic MemOS 退库审计副产品**（`/srv/data/ayin-magic/memory-retirements/`，22,115 个 JSON） | **723 MiB**（占 Magic 目录 67%） | 确认 `ayin-magic` 业务与审计不再读这批历史退库 JSON，且已进 Restic 备份 | 打包压缩单文件归档（预计缩至 <50 MiB）或核销后移除 | `[ ] 压成单文件归档 / [ ] 暂缓：` |
| **REC-5** | **备份依赖治理前置（必做修补，不删数据）** | 消除隐患 | ① 解除 `restic-backup.service.d/ayin-autoloop-export.conf` 对 Paseo release 路径 `/srv/apps/ayin-paseo/releases/20261129-bca54a7/.../export_native.py` 的硬绑定；② 对齐 `/srv/ops/runbooks/backup-coverage.md` 与 `backup.sh` 保留策略漂移（3d/2w/2m vs 7d/4w/6m）；③ 核查 `/srv/apps/freevideo`（49 GiB 含 15 GiB 模型）是否应排除出每日备份域 | 修复后实测一次增量备份 + 单文件恢复校验 | `[ ] 批准纳入近期运维 / [ ] 暂缓：` |

---

## 单 ③ · `M1-W5-MEMCUT-003`：MemOS 切流预检与媒体缺口对账（仅批准只读预检与影子，**不交接写权**）

> **必须直面的 5 组硬事实**：
> 1. **资源代价**：MemOS 四容器占 **10.46 GiB RAM+Swap**（占宿主机一半 Swap），其中 `redis-docker` keyspace=0 纯空转；`neo4j-docker` 4.97 GiB 中 **49.1% 是墓碑**、无 `id`/`status` 索引、13 组重复 ID、550 条 `>=50k` 巨型节点（最大 222 万字符）占 90.1% 正文；Qdrant 与 Neo4j 的活跃记录数相差 **6,616**，该总数仅供校核。
> 2. **不可删资产红线**：Neo4j `hermes` 34,124 活跃节点中，剔除 Magic/WeChat 上游可重建与 `cron_*` 噪声后，有 **约 20,975 条纯对话/手工沉淀 + 3,234 DreamDiary + 167 InsightMemory 仅存于 MemOS**，必须单列导出保护，绝不能“迁完即删”。
> 3. **微信媒体真空洞**：`media_links = 380,728` 条中 `371,546` 为 `pending_original`、`9,179` 为 `reference_missing`，**服务器 `objects/` 实测只有 1 个实物文件（150,417 B）**；原始图片/语音/视频全部仅在 `ayin-win1` 单盘（无服务器侧异地副本）。
> 4. **微信同步已停摆 13 天**：2026-11-24 `simple_struct.py` 哈希变更触发 `privacy_source_changed`（Fail-Closed），`integration--ayin-wechat-memos.timer` 每 2 分钟失败一次；另 Hermes `MEMORY.md`（4,389/4,400）与 `USER.md`（2,740/2,750）再次触顶锁死。
> 5. **切换硬门槛（G1–G10 全部满足才可另签写权交接单）**：50 题私有黄金集盲评胜出（越权/复活/纠错失效一票否决）+ 连续 14 天单向影子零差集 + 对 6,616 的活跃数差按 `(source_instance, space, ID, version, status)` 做图→向量和向量→图逐键对账，逐项归因处置，重嵌后双向差集均为零（[RFC-0006 §3.1](../rfc/RFC-0006-strata-pipeline-and-data-plane.md)） + 38 万条媒体状态落账 + 空目录独立副本恢复演练 + 15 个 Fan-In（含 `hermes-gateway.service.d/memos-health.conf`、`dsh-memos-plugin`、`portal-api`）逐一核销。

- **本单仅请你批注两件事**：
  1. **近期要不要先修 `ayin-wechat` 停摆与 `MEMORY.md` 触顶**，还是直接让它们保持冻结、改为在 v0.2/v0.3 直接接入 `ayin-strata`？
     - 你的批注：**后者（保持冻结，待 v0.2/v0.3 直接接入 `ayin-strata`）**（2026-12-08 已确认）
  2. **50 题私有黄金评测集**准备何时启动收集（你日常随手扔给我 50 个真实想查的回忆问题即可，我来建脱敏盲评框架）？
     - 你的批注：**到时候日常收集**（2026-12-08 已确认）

---

## 附：台账登记的 10 项待确认未知项（`U01–U10`，2026-12-08 已全部批注核销）

| 编号 | 待确认问题 | 实测现状 | 你的简短批注（2026-12-08 锁定） |
|---|---|---|---|
| **U01** | `wemux` 12-03 事件与 12-07 节点心跳来自哪台设备/流程？ | worker WSS 死循环，但 PG 仍有 12-07 心跳 | **已完成（2026-12-08）**：最终 PG 导出 `/backups/exports/wemux/20261208T172012.dump` → 移出 `db-exports.py`、禁用 Hermes/DSH `wemux` MCP → 停用 `wemux-worker-personal.service` 并清理 4 容器与 3 卷（保留 `/srv/apps/wemux` 只读目录） |
| **U02** | `ayinserver-status-tunnel` 是否还有 OpenAI 侧外部订阅需求？ | active 但持续 401 `expired_secret_key` | **这个是当时 Hermesgateway 需要暴露的**（纳入后期 Hermes 退役拆解清单） |
| **U03** | `hermes-dashboard` (`:9119`)、`hermes-web-ui` (`:8648`)、`cloudcli` (`:3001`) 是否仍有个人书签在用？ | 7 天日志均极低或为 0 | **目前没怎么用，等后期拆解退役现有 Hermes 再说吧**（暂不动，随 Hermes 一起拆解） |
| **U04** | `ayin-paseo` 是否计划跟进上游 0.17，还是在 AyinOS v0.2 后逐步退役？ | 当前为 0.16 + 本地 monkey-patch | **逐步退役**（保持原样作过渡期陪跑，v0.3+ 退役） |
| **U05** | `ayin-magic` 的 `phone_delivery_enabled=true`（runbook 写 disabled）是否刻意开启？ | 存在配置与 runbook 漂移 | **我不清楚这里的具体设计**（保持现役配置只读不动，待后续审计核实） |
| **U06** | 宿主机未挂载的 **885.4 GiB NTFS 分区**（已查明为 `/dev/nvme0n1p3`）内是什么数据？需要保持不动吗？ | 未挂载、未扫描 | **已完成（2026-12-08）**：已格式化 `ext4 -m 1`（`UUID=ffab38b1-cae6-4a2c-a639-8eb379f00328`）并持久化挂载至 `/srv/vol1`（实得 `871G` / 可用 `862G`，含 `strata`/`staging`/`models`/`eval`/`scratch-heavy`，同属 `nvme0n1-ayin-server` 故障域） |
| **U07** | PC1/PC2 微信与 Magic 原始媒体目前无异地副本，近期有无扩容盘/NAS 计划？ | 服务器控制盘余量 62 GiB 装不下全量媒体 | **扩容后处理**（`/srv/vol1` 落地后经 `AyinLink` R10 渐进回填） |
| **U08** | `ayin-autoloop-hub`（99.89% 空心跳，52.3 MiB）在 Paseo 过渡期是否保留？ | 与 `ayin-paseo-host`、`restic` 导出强绑定 | **这是旧设计的残留，目前不在实际工作**（随 Paseo 逐步退役，先解绑 Restic 导出依赖） |
| **U09** | `ayin-control`（`ayin-personal-beta` 已停）是否确认不再恢复运行，仅抽原语后退役？ | 源码与 `current-release.json` 分叉 | **好**（确认不恢复，仅抽原语后退役） |
| **U10** | `/srv/apps/freevideo`（49 GiB 含 15 GiB 模型）是否移出每日 Restic 备份域？ | 当前每天随备份域扫描 | **已完成（2026-12-08）**：已在 `/home/ayin/scripts/backup.sh` root 阶段加 `--exclude /srv/apps/freevideo` 并同步 `/srv/ops/runbooks/backup-coverage.md` |
