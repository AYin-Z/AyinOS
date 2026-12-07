# Audit-3：AyinOS 全域个人资产只读盘点与 Personal Asset Graph 架构设计提案（脱敏）

> **审计基线**：承接 [ADR-0004](file:///home/ayin/Current_Works/AyinOS/docs/adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md)（V1 主从拓扑与全域个人资产图前置），为后续拍板 **ADR-0006（个人资产图与节点能力模型）** 提供实证输入。  
> **采样日期**：2026-12-07（Asia/Shanghai）  
> **审计约束**：全程严格只读，未创建/修改/删除任何文件，未启停任何服务或容器。全部凭据、令牌、私钥、订阅链接、个人公网 IP（统一脱敏为 `<PUBLIC_IP>`）、敏感用户名/账号句柄（`<REDACTED_USER>` / `<REDACTED_ACCOUNT>`）、设备原始 UUID、隧道 ID、私密域名及聊天/录音正文均已严格脱敏。  
> **证据分级**：文中明确区分 **【实测事实】**（附文件路径或只读命令证据）、**【关联推断 / 漂移发现】** 与 **【待用户确认盲区】**。

---

## 目录

1. [`/srv/ops/inventory/` 与备份治理全景盘点](#1-srvopsinventory-与备份治理全景盘点)
2. [网络、SSH 路径与跨线索计算节点 / 终端全景](#2-网络ssh-路径与跨线索计算节点--终端全景)
3. [存储、本地算力 / 模型与异地备份资产盘点](#3-存储本地算力--模型与异地备份资产盘点)
4. [外部平台、通道、AI 供应商与校园集成全景（仅类别与能力）](#4-外部平台通道ai-供应商与校园集成全景仅类别与能力)
5. [资产发现盲区与待用户确认清单（Discovery Gaps）](#5-资产发现盲区与待用户确认清单discovery-gaps)
6. [Personal Asset Graph 声明式设计提案（ADR-0006 输入）](#6-personal-asset-graph-声明式设计提案adr-0006-输入)
7. [已核实节点与关系拓扑预览（脱敏 Mermaid）](#7-已核实节点与关系拓扑预览脱敏-mermaid)
8. [拟提交 ADR-0006 的核心决策项建议](#8-拟提交-adr-0006-的核心决策项建议)

---

## 1. `/srv/ops/inventory/` 与备份治理全景盘点

### 1.1 `/srv/ops/inventory/` 结构化汇总【实测事实】

证据来源：`/srv/ops/inventory/` 全部 JSON 清单与 `/srv/ops/reports/latest-filesystem-check.json`（核验时间 `2026-12-07T12:27:40+08:00`）。

| 资产账本目录 / 文件 | 登记数量 | 状态 / 分类细分（实测） | 观察到的漂移与治理缺口 |
|---|---:|---|---|
| `projects/*.json` | **108** | **按状态**：`active: 18`、`needs-review: 67`、`archived: 23`<br>**按分组**：`软件项目: 35`、`文稿与交付: 19`、`研究与实验: 17`、`学习与资料: 13`、`未分组(None): 11`、`工具与规范: 6`、`并行工作树: 5`、`待确认: 1`、`第三方镜像存档: 1` | `migrations-tiering-20261203.json` 已于 2026-12-03 将 **16** 个项目移至 `/home/ayin/Archives/2026/legacy-current-works/`，但对应 `projects/*.json` 路径未同步更新，导致 `latest-filesystem-check.json` 报 **16 项 `missing-project`**；另发现 **13 处 `unregistered-directory`**（11 处在 `/home/ayin/`，2 处在 `Current_Works/` 含 `ayinserver-status-mcp`）。 |
| `services/*.json` | **128** | `systemd(user): 72`、`docker: 26`、`systemd(system): 12`、`compound/meta: 10`、`systemd-user(ayin): 1`、`backup-hook: 1`、`offsite-backup: 1`、`deployment: 1`、`observability: 1`、`hermes-cron: 1`、`hermes-cron-and-desktop-task: 1`、`Codex MCP integration: 1`<br>**备份标记**：`needs-review: 71`、`needs-consistency-review: 19`、`unspecified: 11`、其余 27 项含明确导出/检查点记录 | 与实时进程对比存在明显漂移：<br>• 实时运行中 **53** 个用户 systemd 服务（扣除 12 个桌面会话基础守护后约 41 个业务服务），其中 **8 个未在 `inventory/services/` 登记**（`ayin-entry`、`campus-gateway`、`dsh-web-lan`、`mesh-gateway`、`vps-socks-relay`、`wstunnel-server`、`yinyun-app`、`yinyun-sub`）。<br>• 实时 `docker ps -a` 共 **37** 容器（**19 Up / 18 Exited**），含未登记的 `hermes-04961730`、`campus-mutual-v1` 及多组已退出实验/测试容器；**值得注意的是 `langfuse-*` 全部 6 个容器于约 4 小时前退出**（`web`/`worker` 为 `Exited (137)`，`postgres`/`redis`/`clickhouse`/`minio` 为 `Exited (0)`）。 |
| `resources/existing-models.json` | **4 组** | `/srv/resources/models/comfyui`（来源/独有性待核）、`/srv/resources/models/runtime`（全量纳入备份，含 2 个独有 LoRA）、`ccf-xiezhi/.hf_cache`（待核）、`zhijiang-cup/models`（待核） | 实盘已存在未登记的新模型目录：`/srv/resources/models/freevideo`（**14 GiB**）以及落在应用目录下的 `/srv/apps/freevideo/models`（**15 GiB**）。 |
| `exceptions/compatibility-aliases.json` | **13 条** | 10 条历史迁移过渡软链接/别名（复核期 `2026-11-15`，均已过期等待人工复核，不自动删除）+ 3 条 `cyberswat-workspace` 过渡链接（复核期 `2026-12-17`） | 1 条已失效：`/tmp/fraud-baseline -> /home/ayin/Worktrees/fraudagent/baseline`（因 `/tmp` 为 `tmpfs` 重启清空）。 |
| `exceptions/existing-home.json` | 登记在位 | 保留 `/home/ayin` 下程序原生目录、Conda/SDK、Agent 隐藏目录等例外（`registered-in-place`） | 合规保留，无异常。 |
| `worktrees.json` & `worktrees/*.json` | **15** + **5** | `worktrees.json` 登记 15 个工作树条目；`inventory/worktrees/*.json` 登记 5 份带交付/合并状态的工作树档案 | 存在双形态登记（汇总表 + 单文件），未来可统一投影。 |
| `agent-entrypoints.json` | **13 处** | 覆盖 Codex、Hermes（`AGENTS.md` + 主 `SOUL.md` + 7 个 Profile `SOUL.md`）、DSH、Claude（`CLAUDE.md`）、Gemini（`GEMINI.md`，本机未装 Gemini CLI） | 仅验证文件标记，部分平台新会话加载仍待实证；`zhanwei-sentinel` 第 8 个 Hermes Profile 未在 10-15 版清单中出现。 |
| 专项迁移台账 | 2 份（12-03） | `migrations-freeze-20261203.json`（21 项冻结）、`migrations-tiering-20261203.json`（16 项归档，含 Git bundle 留存） | 需补写对应 `projects/*.json` 状态同步。 |

### 1.2 备份覆盖与恢复边界总结【实测事实】

证据来源：`/srv/ops/runbooks/backup-coverage.md`、`/home/ayin/.hermes/docs/ops/quark-backup.md`、`/srv/ops/reports/quark-restore-verification.json`、`/home/ayin/.local/state/quark-mirror-state.json` 及 `systemctl --user list-timers`。

- **每日双段链路**：
  1. **03:30 本地加密备份**（`restic-backup.timer` → `/backups/restic-repo`，当前 **122 GiB**；保留策略 7 日 / 4 周 / 6 月）。备份前置运行 `/srv/ops/scripts/db-exports.py`，生成逻辑一致性导出（4 个 MySQL 应用库 + CyberSWAT/Wemux/Langfuse 3 套 PostgreSQL + Authelia SQLite backup API），导出失败阻断本轮备份。
  2. **06:00 夸克网盘异地只增镜像**（`quark-mirror.timer` → 夸克网盘加密 Restic 仓库镜像；由 `~/scripts/quark-mirror-restic.py` 维护，与本地 Restic 共享防重入锁；失败经 QQ SMTP 邮件告警）。**实测最新状态**：`lastRun = 2026-12-07T06:14:18`，`uploaded = 21,394` 对象，`failures = 0`。
- **当前保护范围**：
  - **已纳入**：`Current_Works`、`Worktrees`、`Archives`、`Library`、`Inbox`、Agent 全局入口、`/srv/ops`、`/srv/apps`（含 root 阶段完整内容）、`/srv/data`、Docker 原生 volumes、`/backups/exports`、回退后 NapCat 原路径、冷备检查点，以及显式纳入的 `/srv/resources/models/runtime`（覆盖 2 个独有自训练 LoRA）。
  - **未纳入日常成果备份**：`Scratch`、`/srv/ops/reports`、`.state`/`.git`、以及未列入 `unique-resources` 的大体积下载模型（`comfyui` 81 GiB、`freevideo` 14 GiB、`ccf-xiezhi`、`zhijiang-cup`）。
- **已验证边界与风险缺口**：
  - **已验证**：2026-10-15 完成隔离容器 SQL 逻辑导出恢复验证（PASS）及夸克云端生产快照单文件抽样下载+哈希校验恢复（PASS，`quark-restore-verification.json`）。用户已确认独立保管 Restic 仓库口令（未记录位置）。
  - **未验证 / 缺口**：① 本地 `/backups` 与源数据位于**同一块 SSD**，无硬件级本地冗余；② ClickHouse / Neo4j / Qdrant / Redis / MinIO 仅有 Docker 卷文件级快照，**不构成应用一致性备份**；③ 跨组件整套应用及整机灾难恢复尚未演练；④ 夸克登录态由 `~/.hermes/skills/quarkclouddrive` 与 `~/.dsh/skills/quarkclouddrive` 软链共用同一 access token（单点授权耦合）；⑤ `/srv/apps/freevideo`（**49 GiB**，含 `prepared` 22 GiB + `models` 15 GiB + `envs` 11 GiB）落在 `/srv/apps` 下，按 `backup-coverage.md` 规则会被 root 阶段 Restic 全量扫描，存在备份体积膨胀风险。

---

## 2. 网络、SSH 路径与跨线索计算节点 / 终端全景

### 2.1 `~/.ssh/config` 脱敏清单【实测事实】

证据来源：`/home/ayin/.ssh/config`（只读结构解析，共 **6** 个 Host 块；公网 IP、私密域名与非通用用户名全部脱敏）。

| SSH Host 别名 | 目标网络路径类型 | 端口形态 | 认证 / 跳板链路 | 推知 / 已核实角色 | 跨项目线索证据 |
|---|---|---|---|---|---|
| `ayin-win1` | EasyTier 私网（`10.126.126.2`） | 标准 `22` | `<REDACTED_USER>` + `id_ed25519` 直连 | 主力 Windows PC 一号机免密管理员管理口 | `AyinLink/docs/project/status.md`（P1 Step 3B 已实测打通） |
| `ecs` | 公网（`<PUBLIC_IP>`） | 标准 `22` | `<REDACTED_USER>` + `id_ed25519` 直连 | 国内阿里云 ECS（`cn-beijing`）中继/守护节点 | `/srv/ops/reports/20261015-ecs-*`、`easytier-20261116/STATUS.md` |
| `home` | 回环（`localhost`）经 `ProxyJump ecs` | 自定义端口 | `ayin` + `id_ed25519` 反向隧道 | 经由 ECS FRP/SSH 反向隧道回连 `ayin-server` 应急口 | `frpc.service`、`autossh-revtun/tunnel` |
| `autodl` | 云算力域（`<REDACTED_DOMAIN>`） | 自定义端口 | `root` + `id_ed25519` 直连 | AutoDL 按需云 GPU 实例（用于模型校验/训练） | `user--class-mansys-autodl-watch.service` |
| `tokyo-relay` | 公网（`<PUBLIC_IP>`） | 标准 `22` | `root`（默认密钥/口令） | 海外东京中继主机（作为 `tokyo-forum` 的 ProxyJump） | **仅见于 `~/.ssh/config`**，`/srv/ops` 与现役服务无引用（待确认） |
| `tokyo-forum` | 公网（`<PUBLIC_IP>`）经 `ProxyJump tokyo-relay` | 自定义端口 | `root` | 海外东京业务/论坛主机 | **仅见于 `~/.ssh/config`**，`/srv/ops` 与现役服务无引用（待确认） |

> **关键增量发现【实测事实】**：对 `vps-socks-relay.service`（本机回环 `10810` 应急海外 SOCKS5 通道）的目标公网 IP 做布尔比对（不输出 IP 值），确认其**与上述 6 个 SSH Host 别名均不重合**，是一台**独立于 `tokyo-relay` / `tokyo-forum` / `ecs` 之外的海外 VPS 节点**（登录用户已脱敏为 `<REDACTED_USER>`，自定义 SSH 端口）。

### 2.2 全域节点与终端跨源交叉盘点

交叉综合来源：`AyinLink`（`p0-inventory.md`、`node-proxy-conflicts.md`、`status.md`）、`/srv/ops/migrations/easytier-20261116/STATUS.md`、`Hermesrelay`（`README.md` 与 `/home/ayin/.hermes/hermes-relay-sessions.json` 脱敏元数据）、`ayin-magic`（`HANDOFF.md`、`/srv/ops/runbooks/ayin-magic.md`）、`ayin-wechat/README.md`、`Archives/.../onex-x1-win-pro/Install-Win11Pro.ps1`、`热应激预警系统/watch-app/README.md`、`Archives/.../dsh-mobile-app/`、`/srv/ops/reports/20261015-ecs-*` 与实时 `easytier-cli` / `tailscale` / `systemctl` / `docker`。

| 资产类别 | 逻辑节点 ID | 硬件 / OS / 形态（实测与线索） | 网络与接入现状 | 现役业务职责 | 状态与证据级 |
|---|---|---|---|---|---|
| **主力服务器** | `ayin-server` | MSI `MS-7E45` 台式机；Intel Core Ultra 5 245K (14C)；**45 GiB RAM** + 16 GiB Swap（当前已用 **15.8 GiB**）；**RTX 5060 Ti 16 GB VRAM**（15,008 MiB 被 `basalt` 占用）；1.8 TiB NVMe（Ubuntu 26.04 LTS Linux 7.0 占 977 GiB ext4，另存 885.4 GiB 未挂载 NTFS） | EasyTier `10.126.126.4/24`（Local）；Mihomo 已切 AyinLink 严格 `SG-Agent-Pool`；Cloudflare Tunnel + Authelia + FRP/AutoSSH + `aTrust` VPN + `vps-socks-relay` + `ayinserver-status-tunnel`；`tailscaled` 服务虽在运行但状态为 `NeedsLogin`（0 peers） | **V1 唯一 Primary Full Node**；全套 Agent 控制面、事件湖、记忆栈、本地推理、业务站群与备份枢纽 | **已核实·在线**（本机实测） |
| **桌面 PC 1** | `ayin-win1`（一号机） | Windows 11 64 位（`Windows_NT 10.0.26200` / 25H2）；主用桌面 PC，含本地大容量数据盘（`E:\AyinData\...`）；运行 WSL/Hyper-V、FlClash、aTrust、Tailscale、Radmin VPN；注：与二号机共享 Windows 主机名 `AYIN`，须按设备 ID 区分 | EasyTier `10.126.126.2/24`（**实时实测在线**：p2p `udp6`，延迟 `63.10 ms`，0% 丢包）；免密管理员 SSH 已通；Hermesrelay 桌面连接器在线；AyinLink P1 Step 3B 只读体检完成（受 FlClash/TUN/aTrust 冲突阻塞，待切模式 A） | 主力桌面 GUI 工作台；`ayin-wechat` 全账号微信采集源（原件留本机 `E:\`）；`ayin-magic` PC1 讯飞 Magic 录音采集源（v1.0.8，含时间证据） | **已核实·在线**（EasyTier 实时 + 12-01 体检） |
| **便携 PC 2** | `ayin-win2`（二号机） | **ONEXPLAYER X1 i**（三合一便携 Windows 掌机/平板，经 `onex-x1-win-pro/Install-Win11Pro.ps1` 实证由 Win11 Home 25H2 `26200` 升级至 **Win11 Pro**）；Windows 主机名同为 `AYIN` | EasyTier 预留 `10.126.126.3/24`，**尚未入网**（安装包投递阻塞于 `desktop_push_file` 原生审批）；现役依赖 Hermesrelay WSS 桌面连接器 + 本地 SSH 隧道生命线 | 便携 Windows 工作端；`ayin-magic` PC2 跨机去重录音采集源 | **已核实·待并网**（迁移证据 + `onex-x1-win-pro` + `ayin-magic`） |
| **他人代维桌面会话** | `relay-win-delegated` | `hermes-relay-sessions.json` 实测含多组额外 `Windows_NT 10.0.26200` 活跃会话（`desktop_only=True`，`grants={'desktop': 'never'}`） | 经 WSS 注册在 `hermes-relay` | **【用户已核销】**：前期草率接入 Hermesrelay 的他人待辅助运维机器（非个人节点，须与个人主网和信任域严格隔离） | **已核销·受托第三方**（`ownership: delegated_third_party`） |
| **移动终端（手机）** | `ayin-phone-android` | **Android 16 手机**；`hermes-relay-sessions.json` 实测有 **3 个不同 `device_id`** 的 Android 16 活跃会话与 3 个 `trusted_devices`（授权含 `chat`/`terminal`/`bridge`/`tui`/`voice:*`）；另 `ayin-magic/HANDOFF.md` 证实存在原版 App 与私有签名 `1.19.0-sideload-candidate` 共存（开启电池无限制 + 前台常驻服务 + 原生日历读写）；`ayin-paseo` 亦已配移动端控制；历史项目 `dsh-mobile-app`（Expo React Native）已于 12-03 归档 | 经 WSS 永久连接 `hermes-relay` 及 Paseo 移动控制；原生日历 GET 息屏 10 分钟通过，全程不亮屏写入与整夜稳定性未验收 | 移动端轻入口、语音/聊天触达、Magic 个人碎片自动写入 Android 原生日历 | **部分核实**（1 台实体手机多 App 配对 vs 多台手机待确认） |
| **科研项目 IoT 设备** | `watch-a80-heatstress` | **聚伟 A80 智能手表**（Android 8.1 Go / API 27，320×380 1.6" 屏，hrs3918 心率/血氧，GPS，4G LTE `seth_lte0` + WiFi，离线 SQLite 队列）；见 `热应激预警系统/watch-app/README.md` 与归档 `watch-app` | 经 4G LTE 直连外部 EMQX MQTT Broker（`<PUBLIC_IP>:1883`），USB ADB 调试；不接入 AyinLink/EasyTier | **【用户已核销】**：纯属`热应激预警系统`科研项目资产，**非个人日常终端**，不纳入个人感知平面 | **已核销·项目资产**（`ownership: academic_project`） |
| **国内公网云节点** | `ali-relay`（`ecs`） | 阿里云国内 ECS（`cn-beijing`）；**极轻规格**：7 天实测最低可用内存 ~**1.2 GiB**、根分区剩余 ~**7.3 GiB**、CPU 均值 2.03%；**100 Mbps 按流量计费（PayByTraffic）** | EasyTier 无特权 `no-tun` 私有中继（**实时实测在线**：`ali-relay`，p2p `tcp,udp`，延迟 **8.71 ms**，0% 丢包）；运行 `frps`（有自守护）+ `health_v2` 轻量无 Agent 定时任务；安全组 15 条规则待收敛，系统盘无自动快照（快照数=0），独立失联通知渠道未补全 | **Ring-0 带外网络中继**（EasyTier Relay + FRP 应急入口）+ 极轻外部存活观测 | **已核实·在线**（EasyTier 实时 + ECS 报告） |
| **来源待查海外出口 VPS** | `overseas-vps-socks` | 轻量海外 VPS（独立于 `~/.ssh/config` 所有 6 个别名；单元文件建于 `2026-10-30 12:00`） | 由 `vps-socks-relay.service` 建立 SSH `-N -D 127.0.0.1:10810` 隧道，描述为 `emergency egress for mihomo`（实测美国出口，未纳入 SG 严格池） | **【用户批注无印象】**：列为高优先溯源/核销对象，待查明该服务建于 10-30 的具体归属与续费主体后决定保留或停用 | **待溯源核销**（运行中但主人无印象） |
| **社区海外东京双机** | `tokyo-relay` / `tokyo-forum` | 仅在 `~/.ssh/config` 可见的双公网主机（`tokyo-relay` 作为跳板访问 `tokyo-forum`） | 公网 SSH（`<PUBLIC_IP>`），未见于 EasyTier、`/srv/ops` 或现役服务 | **【用户已核销】**：**Hermes 社区资产，非个人资产**，不纳入 AyinOS 个人拓扑图 | **已核销·外部社区资产**（`ownership: external_community`） |
| **弹性云 GPU** | `autodl-gpu` | AutoDL 租用云 GPU 实例（通过 `class-mansys-autodl-watch.service` 自动监测上线并接力校验/训练） | 公网自定义端口 SSH（`<REDACTED_DOMAIN>`） | 间歇性模型微调/训练弹性算力（如 `class_mansys` Qwen3-VL LoRA） | **线索存在·按需启停**（待确认当前租期/余额） |
| **外部项目服务器（3 台）** | `heatstress-emqx` / `heatstress-model` / `heatstress-dash` | 见 `热应激预警系统/watch-app/README.md`：EMQX 中继服务器（`<PUBLIC_IP>:1883`）、FastAPI 核心温度模型服务器（`<PUBLIC_IP>:8001`）、Django 大屏与热应激管理系统服务器（`<PUBLIC_IP>:8001`） | 独立公网服务，与 `ayin-server` 私有网隔离 | `热应激预警系统` 项目云端组件 | **仅文档线索·归属待确认**（是否个人付费/合作方主机） |

### 2.3 网络平面、隧道与策略出口汇总【实测事实】

1. **私有 Overlay Mesh（EasyTier v2.6.4）**：`ayin-server`（`10.126.126.4/24`）+ `ali-relay`（no-tun 中继，8.71ms）+ `ayin-win1`（`10.126.126.2/24`，63.10ms）构成现役 3 节点在线网；`ayin-win2`（预留 `.3`）待解阻；`mesh-gateway.service` 在网内代理回环业务。
2. **命名策略出口池（AyinLink / Mihomo Meta v1.19.21）**：
   - `ayin-server` 已完成 P1 Step 2B 真机试点，运行系统级 `mihomo.service`（`7890` 混合、`17890` YinYun 专用、`5354` fake-IP DNS、`9090` 控制器、`17909` SG 探针，TUN `Meta`）。
   - 严格 AI 出口池 `SG-Agent-Pool` 绑定两份已逐节点实测的新加坡文件快照（4+1 节点），首项置 `REJECT` 实现合规候选耗尽时 fail-closed，无 `DIRECT` 泄露；另挂 `yinyun-app` / `yinyun-sub` 订阅供给与 `vps-socks-relay` 静态应急链。
   - **安全遗留项**：`/etc/cloudflared/config.yml` 存在 **25 条 ingress 规则**（对应 `AyinLink` P0 盘点中发现的 2 条直连无鉴权 `127.0.0.1:9090` 旧路由）；但实时 `ps` 显示当前运行的 `cloudflared-tunnel.service` 实际加载 `/home/ayin/.cloudflared/config.yml`（仅 **3 条**规则：`port:8080`、`port:8083`、`http_status:404`，通过 drop-in 强制 IPv4 HTTP/2）。两份 Cloudflared 配置差异及公网入口 B 鉴权状态需进一步核实收口。
3. **其余专网与入站隧道**：
   - **校园专网**：Docker 容器 `atrust-vpn`（`hagb/docker-atrust`，Up 3 weeks）暴露回环 SOCKS `1080` / VNC `5901` / `8888` / `54631`，由 `atrust-keepalive.service` 保活防登出，Mihomo 按定向规则分流校园域名。
   - **入站代理与应急口**：`authelia`（OIDC/门禁容器）、`nginx`（6 个启用站点配置）、`frpc` + `autossh-frptun`（ECS 反向隧道）、`wstunnel-server`（SSH-over-WS，供 Codex Cloud 接入）、`ayinserver-status-tunnel.service`（独立状态 MCP 隧道客户端，使用 systemd `LoadCredential`）。
   - **历史残留网络组件**：`tailscaled.service` 在 `ayin-server` 仍处于运行态（但 `BackendState=NeedsLogin`，0 节点），`hermes-derp-proxy.service` 仍在运行，且 `ayin-win1` 仍并行运行 Tailscale、FlClash、Radmin VPN 与 aTrust。

---

## 3. 存储、本地算力 / 模型与异地备份资产盘点

### 3.1 `ayin-server` 物理磁盘与分区布局【实测事实】

证据来源：`lsblk`、`df -hT`、`swapon --show`。

| 设备 / 挂载点 | 介质与规格 | 文件系统 | 容量 | 已用 / 可用（占用率） | 备注与风险 |
|---|---|---|---:|---|---|
| `/dev/nvme0n1` | `KINGSTON SNV3S2000G` NVMe SSD | GPT 整盘 | 1.8 TiB | — | 单盘无本地 RAID，系统盘与本地 `/backups` 同盘 |
| `├─ nvme0n1p1` → `/boot/efi` | EFI 系统分区 | `vfat` | 300 MiB | 38 MiB / 263 MiB (13%) | 正常 |
| `├─ nvme0n1p2` | Microsoft Reserved | 未挂载 | 16 MiB | — | Windows 双系统保留分区 |
| `├─ nvme0n1p3` | 未挂载 Windows 分区 | `ntfs` | **885.4 GiB** | 未挂载（未扫描） | **【盲区】**双系统 Windows 现状与数据价值待确认 |
| `└─ nvme0n1p4` → `/` | Linux 主根分区 | `ext4` | 961 GiB | **706 GiB / 207 GiB (78%)** | 距 `filesystem-check.py` 85% 告警线仅余 **~65 GiB** 缓冲 |
| `/swap.img` + `/swap-extra.img` | 位于 `/` 上的双文件 Swap | swapfile | 16 GiB (8+8) | **15.8 GiB 已用** | 几乎打满（受 12-07 上午临时测试 `basalt` 影响叠加 MemOS 内存换出） |

> **一句话白话解读这张硬盘表**：  
> `ayin-server` 机箱里只插了**一块 1.8 TB 固态硬盘**，被一刀切成了两半：  
> 1. **前半块（885 GiB，Windows 格式 NTFS）**：目前 Ubuntu 根本没挂载它（大概率是这台台式机早年留下的双系统 Windows 盘）。  
> 2. **后半块（961 GiB，Linux 根目录 `/`）**：你现在跑的 Ubuntu 系统、Docker、模型、代码、以及本地 `/backups`（126 GiB）**全挤在这半块盘里**，已经用了 **78%（只剩 207 GiB）**。  
> 3. **两个核心风险**：① 本地 `/backups` 和业务数据在**同一块硬盘**上，盘一旦物理损坏会一锅端，所以每天 06:00 的夸克云端镜像才是真灾备；② 当内存吃紧时，Linux 会把溢出的内存写进 `/` 里的两个 **Swap 文件（共 16 GiB）** 当“硬盘虚拟内存”救急——采样时这块虚拟内存已撑满 15.8 GiB，磁盘疯狂读写就容易拖慢甚至卡死系统。

### 3.2 `/` 根分区顶层空间分布审计【实测事实】

证据来源：`du -sh`、`docker system df`（标注 `+` 者因存在 root 受限子目录而为严格下界）。

| 资产域路径 | 实测占用 | 核心构成与资产属性 | 备份 / 治理状态 |
|---|---:|---|---|
| `/srv/resources` | **143 GiB** | `models/comfyui`（81 GiB）、`models/runtime`（49 GiB）、`models/freevideo`（14 GiB） | 仅 `runtime` 显式纳入每日备份；`comfyui` 与 `freevideo` 未入备，且 `freevideo` 未入清单 |
| `/backups` | **126 GiB+** | `restic-repo`（122 GiB）、`checkpoints`（2.5 GiB+，9 个 root 子目录不可读）、`exports`（1.1 GiB） | 每日 06:00 增量镜像至夸克网盘（只增不减） |
| Docker 运行态（`/var/lib/docker`） | **~93.9 GiB** | 157 镜像（45.15 GB，32 活跃）、93 本地卷（47.85 GB，19 活跃，4.93 GB 可回收）、38 容器（791 MB）、构建缓存（156 MB） | 原生卷纳入 root 阶段 Restic，但图/向量/列式库无应用一致性保障 |
| `/srv/apps` | **58 GiB** | **`freevideo` 独占 49 GiB**（`prepared` 22G + `models` 15G + `envs` 11G）；其余 20 个服务合计 ~9 GiB（`wemux` 3.6G、`ayin-autoloop` 2.5G、`ayin-control` 814M、`ayin-paseo` 723M、`hermes-relay` 420M 等） | 全量纳入每日备份 → **`freevideo` 49 GiB 大模型/产物混入应用目录，建议后续按 SOP 迁离或剥离模型** |
| `/home/ayin/Current_Works` | **54 GiB** | 现役与待复核项目工作区（含 60+ 项目目录） | 纳入每日备份；旧 Syncthing 双向同步已暂停 |
| `/home/ayin` 工具与缓存层 | **~41 GiB** | `.hermes`（13G）、`.local`（11G）、`miniconda3`（8.0G）、`.cache`（6.3G）、`.npm`（1.9G）、`comfy`（566M）、`wiki`（259M） | `.hermes`/配置入备；缓存排除 |
| `/srv/data` | **27 GiB+** | `ayin-wechat`（24 GiB，截至 12-07 实测 1,525,627 条消息归档与媒体）、`ayin-magic`（1.1 GiB）、`ayin-control`（838 MiB）、`class-mansys`（303 MiB+，root MySQL 子目录未计入）等（共 9 个 root 子目录不可读） | 纳入 root 阶段 Restic；部分数据库另有每日逻辑导出 |
| `/home/ayin/Scratch` | **16 GiB+** | 临时实验/验收证据目录（5 个 root 子目录未计入；46 个目录超 30 天未动） | **不纳入**日常成果备份 |
| `/home/ayin/Worktrees` | **15 GiB** | 并行开发 Git Worktrees | 纳入每日备份 |
| `/home/ayin/Archives` | **4.6 GiB** | 2026 年归档项目与 Git bundle 留档 | 纳入每日备份 |
| `/home/ayin/Library` & `/home/ayin/Inbox` | **91 MiB** / **8 KiB** | 跨项目复用素材与未分类收件箱 | 纳入每日备份 |
| OS / Snap / Swapfiles / 系统日志 | **~127 GiB**（推算差值） | 含 16 GiB 双 Swapfile、22 个挂载 Snap、`/usr`、`/var/log` 与上述 root 受限子目录差额 | 系统层不入业务内容备份 |

### 3.3 本地 GPU 与模型权重资产清单【实测事实 + 用户口径修正】

- **重要现状修正（2026-12-07 用户批注核销）**：**`ayin-server` 当前没有任何长期服务依赖本地大模型，现役业务几乎全部走外部 API 接入**。采样时刻占用 RTX 5060 Ti 显存的 `basalt`（`Qwen4-35B-A3B-NVFP4.basalt`）仅为用户 `2026-12-07` 上午刚部署的**临时实验品**，并非“本地主力”。
- **GPU 算力**：单卡 `NVIDIA GeForce RTX 5060 Ti`（**16,311 MiB VRAM**，驱动 `595.99.02`）。采样时刻运行临时实验进程 `/home/ayin/opt/basalt-q4/bin/basalt`，临时占用 **15,008 MiB VRAM（92%）** 及 ~23 GiB 系统内存。
- **已盘点本地模型文件资产（静置磁盘 / 实验性质为主）**：
  1. **实验用本地 LLM（Runtime / 33 GiB）**：`Qwen4-35B-A3B-NVFP4.basalt`（2026-12-07 上午刚部署测试；ADR-0004 明确未来本地推理统一走 On-Demand 按需拉起，不作常驻主力）。
  2. **GGUF 模型与独有自训练权重（Runtime / 11 GiB）**：`Qwen3-VL-4B-Instruct-Q4_K_M.gguf` + `mmproj-F16.gguf`、**两份独有 LoRA 适配器**（`qwen3vl-agent-lora.gguf`、`qwen3vl-agent-lora-ckpt200.gguf` —— **不可再生高价值资产，已显式纳入异地备份**）、`Qwythos-9B-Claude-Mythos-5-1M-Q6_K.gguf`、`bge-large-zh-v1.5.Q8_0.gguf`。
  3. **本地语音模型（TTS / STT）**：`qwen3-tts-1.7b-customvoice`（4.3 GiB）、`qwen3-tts-0.6b-customvoice`（2.4 GiB）、`CosyVoice3`、`dsh-stt-whisper`（本地 OpenAI 兼容 STT 服务）。
  4. **本地文生图 / 视频模型（95+15 GiB）**：`/srv/resources/models/comfyui`（81 GiB：Flux1-dev、Z-Image-Turbo、Krea2、SDXL/Pony/RealVisXL、Qwen3-4B/VL、Wan2.1 VAE 等）、`/srv/resources/models/freevideo`（14 GiB：`h3-base`、`latent_upscaler`、`stage-dmd-step-250`）+ `/srv/apps/freevideo/models`（15 GiB）。

---

## 4. 外部平台、通道、AI 供应商与校园集成全景（仅类别与能力）

> 本节严格仅记录**平台类别、集成方向、能力范围与宿主机承载组件**，零凭据、零账号句柄、零 Token/URL。

| 分类域 | 外部平台 / 生态 | 交互方向与能力范围 | 宿主机承载服务 / 接口（实测） | 隐私 / 出口与风险注记 |
|---|---|---|---|---|
| **即时通讯与社交通道** | **飞书（Feishu）** | 双向对话交互、流式卡片回复、个人 Beta 作用域桥接、自检通知 | `hermes-gateway`、`hermes-feishu-card`、`ayin-personal-beta` | 耦合于 Hermes Gateway（Audit-1 重点解耦对象） |
| | **微信（WeChat 个人归档）** | 单向只读全账号持续采集（截至 12-07 实测 986 会话 / 1,525,627 条消息 / 380,728 媒体链接，原件留 PC1 `E:\`）、两会话受控 MemOS 桥接（11-24 起因哈希漂移暂停）、6 个只读 MCP 查询工具 | PC1 `Ayin-WeChat-TwoConversations` + `/srv/apps/ayin-wechat` + `integration--ayin-wechat-memos.timer` | **Tier-0 极高敏私有数据**；全账号模型处理已关闭，每日估算预算预留 ¥1。**【2026-12-07 批注】**：个人微信双向/主动接入纳入远期专项研究（见 `strategic-horizons.md`），**明确不加入一期工程建设** |
| | **微信（iLink 机器人）** | 班级管理系统双向长轮询对话与主动事务通知 | `class-mansys-ilink`、`class-mansys-channel-notify` | 面向班级业务作用域，独立于个人归档 |
| | **QQ（NapCat）** | 双向消息网关（白名单约束） | Docker `napcat`（host 网络）+ `hermes-gateway` | 原路径回退保留；需防账号风控 |
| | **知乎（Zhihu）** | 经反检测浏览器发布文章/回答 + 4 个只读检索/热榜 MCP 工具 | `zhihu-publish` + `camofox` + Hermes MCP（`zhihu-*`） | 涉及外部内容发布，需人工验收门禁 |
| | **电子邮件（163 POP3 / QQ SMTP）** | 每 5 分钟拉取 163 邮件；经 QQ SMTP 发送备份/班级日报告警 | `fetch-163`、`notify-mail.js`、`class-mansys-digest` | 备份失败告警通道依赖业务 SMTP，建议独立化 |
| | **其他预留聊天平台配置** | Hermes 配置节中存在 Telegram / Discord / Slack / Matrix / Mattermost 结构（未在 `gateway.platforms` 显式启用） | `~/.hermes/config.yaml` | 需确认哪些处于启用或闲置状态 |
| **AI 模型与 Harness 生态** | **DeepSeek / DSH 生态** | 主力云端推理、DSH Web UI、Codex 协议转接、grokbot 只读桥接 | `dsh-web`、`dsh-bridge`、`codex-relay`、`hermes` 默认模型 | 部分链路依赖 Web/Cookie 续期（`dsh-bridge-refresh`） |
| | **OpenAI / Codex / ChatGPT** | 多模型 Coding Harness（Paseo 配置）、无头 ChatGPT 桌面远程宿主机、Codex Cloud 隧道 | `ayin-paseo`、`chatgpt-remote-host` / `xvfb`、`wstunnel-server`、`codex-memory-worker` | 严格受 `AyinLink` `SG-Agent-Pool` 地区出口约束 |
| | **Google Gemini / Antigravity** | 多模型推理与 Agent Harness | `ayin-paseo`（`antigravity` enabled） | 严格受 `SG-Agent-Pool` 地区出口约束（已删 `DIRECT` 兜底） |
| | **Anthropic Claude** | Claude Code Web UI（Paseo 侧 `claude` disabled） | `cloudcli` | 严格受 `SG-Agent-Pool` 地区出口约束 |
| | **MiniMax / 第三方中转 API** | Hermes 配置 5 项 `custom_providers`（含本地 Qwythos、DeepSeek、MiniMax、两处第三方 API 中转） | `~/.hermes/config.yaml`、`campus-gateway` | 须在 Asset Graph 中显式标注数据出境信任边界 |
| | **多 Harness 与 MCP 聚合层** | Paseo 配置 13 个 Provider 槽位 + `ayin-tasks` 插件；Hermes 挂载 **12** 个 MCP 服务（`memos-mcp`、`ayin-magic`、`ayin-wechat`、`cloudflare`、`cloudflare-docs`、`wemux`、`zhihu-*`、`flash-mcp`、`agentkey`）；Codex 挂载 **4** 个 MCP（`memos`、`memos_write`、`node_repl` 等） | `ayin-paseo`、`hermes-gateway`、`acp-bridge`、`wemux-worker-personal` | 碎片化严重，承接 ADR-0003 统一控制面收口 |
| **个人知识与感知数据源** | **讯飞 Magic（iFlytek）** | PC1/PC2 双机只读读取本地 SQLite/MCP，跨机去重归档 77+ 录音、AI 摘要、版本绑定人工纠错、自动生成 23 个 Wiki 页与 13 门课程导航、自动创建 Android 原生日历 | `/srv/apps/ayin-magic` + PC1/PC2 `Ayin-Magic-Collector` + Hermes cron | **高敏私有语音/日程源**；不回写厂商云端 |
| | **自建记忆与可观测栈** | MemOS（Neo4j + Qdrant + Redis + API + Graph API + Reranker Proxy + Dream Batching）、Langfuse（PG + ClickHouse + MinIO + Redis + Web/Worker，**当前全部 6 容器已退出**） | `/srv/apps/memos`、`/srv/apps/langfuse` | 承接 Audit-2 与 ADR-0005 评估 |
| **云设施与开发运维平台** | **Cloudflare** | 公网 Tunnel 隧道、边缘 Access 鉴权、MCP 管理与文档检索 | `cloudflared-tunnel`、`/etc/cloudflared/`、Hermes MCP | 需核销两套 Tunnel 配置及 `9090` 历史路由 |
| | **阿里云 ECS** | 国内公网中继（EasyTier + FRP）与外部心跳/巡检 | `ali-relay`、`ayin-ecs-fetch`、`ecs-entry-guard` | 按流量计费，无系统盘快照 |
| | **夸克网盘（Quark Cloud）** | Restic 加密仓库每日异地只增镜像 | `quark-mirror.timer` + `quarkclouddrive` skill | 唯一现役异地灾备载体，需防 Token 失效与账号风控 |
| | **GitHub** | 自托管 Actions Runner（服务 `class_mansys`）+ 代码仓库托管 | `github-runner.service` | 需定期核查 Runner 权限隔离边界 |
| | **AutoDL / 代理订阅商（含 YinYun）** | 按需云 GPU 训练；多订阅代理节点刷新供给 | `class-mansys-autodl-watch`、`yinyun-app`、`yinyun-sub` | 代理订阅须经 AyinLink 实测出口地区方可进入严格池 |
| **校园与社团业务系统** | **校园内网（aTrust）** | 企业级零信任隧道接入校园内网资源 | Docker `atrust-vpn` + `atrust-keepalive` | 与 Mihomo TUN 共存边界敏感，已纳入 AyinLink 复验 |
| | **学习、班级、社团与科研站群** | `SchoolWorks`（学期周同步 + 课程录音导航）、`class_mansys`（Express+MySQL+本地小模型+iLink）、`campus-mutual`（容器+专用网关）、`cyberswat`（社团主站/开发/AI 6 容器栈）、`drone-insight`（低空安全情报）、`热应激预警系统`（A80 手表+外部三节点） | 对应 Docker 栈与 systemd 服务 | 与个人核心 OS 存在生命周期与信任域差异，宜在资产图中分层隔离 |

---

## 5. 资产发现盲区与待用户确认清单（Discovery Gaps）

以下资产或状态**超出 `ayin-server` 本机只读视野**或存在证据矛盾，需用户逐项确认后方可冻结全域资产基数与 ADR-0006：

1. **物理 Windows 设备真实总数与双重身份核销**：
   - `hermes-relay-sessions.json` 中存在 **4 个不同 `device_id`** 的 `Windows_NT 10.0.26200` 活跃会话，但 `ayin-server` 已知仅有 **2 台**实体 Windows 设备（`ayin-win1` 一号台式/主力机 + `ayin-win2` 二号机 ONEXPLAYER X1 i）。请确认：另外 2 个桌面会话是同一批机器的历史重绑残留，还是存在第 3、4 台 Windows 主机（如宿舍/实验室/备用电脑）？
   - `ayin-server` 同一块 1.8 TiB NVMe 上存在 **885.4 GiB 未挂载 NTFS 分区**（`nvme0n1p3`）。该分区是仍在偶尔切换使用的双系统 Windows，还是已废弃的历史系统/数据盘？
2. **手机、平板、穿戴与录音外设真实清点**：
   - `hermes-relay-sessions.json` 显示 **3 个不同 Android 16 手机 `device_id`**（及 3 个 `trusted_devices`）。请确认：全部属于**同一台主力 Android 手机**（因原版 + 侧载日历版 + 历史配对共存），还是存在第 2 台备用手机？
   - 是否有当前未接入 `ayin-server` 的**平板（iPad / Android Pad）、电子纸阅读器、个人日常智能手表/手环、智能眼镜（未来多模态采集目标）**？
   - `ayin-magic` 同步依赖讯飞 Magic 云端，是否存在独立的**物理讯飞录音硬件（如录音笔/智能本/耳机）**需要纳入边缘采集外设清单？
   - `热应激预警系统` 中的 **聚伟 A80 手表**：**【2026-12-07 已核销】** 确认为科研项目资产，非个人终端，不纳入个人感知平面。
3. **云主机、海外 VPS 与外部项目服务器归属核销**：
   - `~/.ssh/config` 中的 `tokyo-relay` 与 `tokyo-forum`：**【2026-12-07 已核销】** 确认为 **Hermes 社区资产**，非个人资产。
   - `vps-socks-relay.service` 指向的海外 VPS（单元建于 `2026-10-30 12:00`）：**【用户无印象，待溯源】** 需核查该应急 SOCKS 隧道的实际归属与续费来源后决定保留或下线。
   - 额外 Windows Relay 会话：**【2026-12-07 已核销】** 确认为前期草率接入的他人待辅助运维机器，须按 `delegated_third_party` 隔离或清理。
   - `autodl` 实例当前是否常驻租用还是纯按需启停？是否还有其他未写入 `~/.ssh/config` 的云服务器、轻量应用服务器、Cloudflare Workers/Pages、Vercel、独立域名或托管数据库？
   - `热应激预警系统/watch-app/README.md` 引用的 **3 台公网服务器**（EMQX、核心温度模型、Django 大屏）是否同属项目/合作方资产？
4. **本地与云端存储、NAS 及离线介质盲区**：
   - `ayin-win1`（已知含 `E:\AyinData`）与 `ayin-win2` 各自总硬盘容量、关键本地未同步资料及备份现状是什么？
   - 是否拥有未接入本机的 **NAS、移动硬盘/冷备硬盘、U 盘**？
   - 除夸克网盘外，是否依赖 **iCloud、Google Drive、OneDrive、阿里云盘、百度网盘、自建对象存储** 存放重要个人资产？
5. **高价值外部 SaaS / 订阅 / 数据源盲区**：
   - 除已接入的微信、讯飞 Magic、飞书、QQ、163 邮箱、知乎、GitHub、校网外，还有哪些**核心个人数据源与付费订阅**（如 Notion/Obsidian/Flomo、主用邮箱、B 站/RSS/播客、银行/账单、日历/待办 SaaS、OpenAI/Claude/Gemini/DeepSeek/Cursor 等账号与套餐配额边界）需纳入 Asset Graph 的 `ExternalChannel / SaaS` 层（仅登记类别、配额与信任域，不存凭据）？
6. **本次只读盘点发现的现役漂移项（需确认是否纳入后续清理工单）**：
   - `langfuse-*` 全部 6 个容器停机：**【Audit-2 + 用户已核销】** 已实证为 `2026-12-07 08:44:25 CST` 优雅 `SIGTERM` 停机（`OOMKilled=false`），且用户确认 Langfuse 从未真正投产（待 ADR-0005 决定回收 36.1 GB 磁盘）。
   - `/etc/cloudflared/config.yml`（25 条 ingress）与实际运行的 `/home/ayin/.cloudflared/config.yml`（3 条 ingress）存在配置分叉，哪份是当前权威生产配置？
   - 16 个 2026-12-03 已归档项目未更新 `inventory/projects/*.json`、8 个运行中用户服务未登记 `inventory/services/`、`/srv/apps/freevideo`（49 GiB 含 15 GiB 模型）混入日常 `/srv/apps` 备份范围。

---

## 6. Personal Asset Graph 声明式设计提案（ADR-0006 输入）

### 6.1 核心架构原则：三源分治 + 编译投影（零重复、零向上污染）

为避免在 `AyinOS` 中再造一套与 `/srv/ops/inventory/`、`AyinLink` 互相打架的平行清单，提出**“三源分治、外键引用、确定性编译投影”**模型：

| 真相源仓库 | 权威管辖范围（Single Source of Truth） | 严禁越界内容 |
|---|---|---|
| **`/srv/ops/inventory/`**（宿主运维治理层） | `ayin-server` 本机路径真相、文件迁移状态、兼容软链、Worktrees、备份覆盖与恢复证据 | 不承担跨设备拓扑、不承担 AI 调度能力契约 |
| **`AyinLink` (`config/`)**（Ring-0 网络与出口底座） | EasyTier 组网参数、Mihomo 策略模板、`SG-Agent-Pool` 合规校验与节点回滚规则 | **绝对零向上依赖 AyinOS**（遵循 ADR-0001） |
| **`AyinOS/registry/assets/`**（全域 Personal Asset Graph） | **跨节点实体图谱、硬件/GPU 能力画像、信任域边界、数据隐私分级、外部平台/SaaS 边界、以及 8 类有向关系边** | **严禁复制**宿主机部署路径、Mihomo 路由细节或任何明文凭据/公网 IP；一律通过只读外键（`ops_ref` / `ayinlink_ref` / `secret_ref`）关联 |

**编译与消费流水线（纯确定性、无 LLM、只读优先）**：

```text
[Git 声明源] AyinOS/registry/assets/*.yaml
   + [只读桥接] /srv/ops/inventory/{services,resources,projects}/*.json   (按 ops_ref 关联)
   + [只读桥接] AyinLink/config/{nodes,mihomo}/*.yaml                     (按 ayinlink_ref 关联)
   + [实时只读探针] EasyTier RPC / nvidia-smi / systemd / docker / quark-state
        │
        ▼  ayinos-asset-compile (确定性校验 + Schema Linter + 脱敏门禁)
        ├──► 1. node-capability-manifest.json  ──► AyinOS 调度器（GPU 租约 / Tier-0 本地硬路由 / 主从派发）
        ├──► 2. topology-snapshot.json         ──► Ops Console 驾驶舱（拓扑图 / 水位热力 / 影响面分析）
        └──► 3. drift-report.json              ──► 周期只读巡检（未登记服务 / 失效链接 / 过期备份 / 脱敏违规）
```

### 6.2 推荐仓库目录布局

遵循 `AyinOS/registry/README.md` 既有规划，在 `/home/ayin/Current_Works/AyinOS/registry/` 下新增 `assets/` 子树（全部 Git 版本化、严格脱敏）：

```text
AyinOS/registry/assets/
├── schema/                     # JSON Schema / Pydantic 校验契约（供 CI 与 pre-commit 强制校验）
│   ├── asset-graph.schema.json
│   └── redaction-rules.yaml    # 阻断公网 IP、Token、私钥、邮箱、手机、非白名单 UUID 入库
├── nodes.yaml                  # ComputeNode 清单（物理机、云节点、移动/穿戴、弹性 GPU）
├── links.yaml                  # NetworkLink & EgressPool 清单（Mesh、隧道、命名出口池）
├── storage.yaml                # StorageTarget & BackupTarget 清单（卷、网盘、Restic 仓、恢复验证）
├── compute.yaml                # ComputeResource 清单（GPU 算力池、本地模型与独有 LoRA）
├── datasources.yaml            # DataSource 清单（采集源、隐私级别、游标归属与不可变契约）
├── channels.yaml               # ExternalChannel & SaaS 清单（消息通道、AI 供应商、云/校园平台）
├── deployments.yaml            # ServiceDeployment 逻辑投影（经 ops_ref 指向 /srv/ops/inventory）
└── edges.yaml                  # 显式有向关系边（亦支持实体内联声明后由编译器归一化展开）
```

### 6.3 七类核心实体 Schema 规范（附基于真实环境的脱敏 YAML 示例）

所有实体共享公共头字段：`id`（稳定逻辑短 ID，如 `node:ayin-server`）、`kind`、`display_name`、`lifecycle`（`active | onboarding | degraded | dormant | decommissioned | unconfirmed`）、`ownership`（`personal | club | academic_project | shared`）、`trust_zone`（`tz_core_host | tz_personal_edge | tz_cloud_relay | tz_campus_intranet | tz_external_saas`）、`tags`、`refs`（`ops_ref` / `ayinlink_ref`）、`last_verified_at`。

#### 1) `ComputeNode`（计算节点）

```yaml
- id: node:ayin-server
  kind: ComputeNode
  display_name: AyinServer 主控节点
  lifecycle: active
  ownership: personal
  trust_zone: tz_core_host
  node_role: primary_full          # primary_full | subordinate_desktop | edge_mobile | edge_wearable | cloud_relay | cloud_egress | cloud_gpu_ephemeral
  platform:
    os: ubuntu-26.04-lts
    arch: x86_64
  hardware:
    cpu_cores: 14
    ram_gib: 45
    swap_gib: 16
    gpu_refs: [res:gpu-rtx5060ti-16g]
    storage_refs: [store:ayin-server-root]
  scheduling:
    accepts_tier0_data: true
    offline_capable: true
    memory_headroom_floor_gib: 6   # 触发调度器限流或告警的硬红线
    gpu_lease_mode: exclusive_on_demand  # 对齐 ADR-0004
  refs:
    ayinlink_node: ayin-server
    ops_inventory_root: /srv/ops/inventory
  last_verified_at: "2026-12-07"

- id: node:ayin-win2
  kind: ComputeNode
  display_name: ONEXPLAYER X1 i (二号机)
  lifecycle: onboarding            # 待 EasyTier 并网解阻
  ownership: personal
  trust_zone: tz_personal_edge
  node_role: subordinate_desktop
  platform:
    os: windows-11-pro-25h2
    arch: x86_64
  scheduling:
    accepts_tier0_data: true
    offline_capable: true
    wake_on_lan: false
    requires_interactive_login_for_collectors: true
  refs:
    ayinlink_node: ayin-win2       # 预留，待 P2 落地
  last_verified_at: "2026-11-20"
```

#### 2) `NetworkLink` / `EgressPool`（网络链路与命名出口池）

```yaml
- id: net:easytier-private-mesh
  kind: NetworkLink
  link_type: overlay_mesh          # overlay_mesh | reverse_tunnel | ingress_tunnel | enterprise_vpn | wss_relay | ssh_jump
  lifecycle: active
  protocol: easytier-v2.6.4
  overlay_cidr: "10.126.126.0/24"  # 仅允许 RFC1918 / CGNAT 内网段，严禁公网 IP
  encryption: aes-256-gcm
  zero_upward_dependency: true     # Ring-0 属性
  refs:
    ayinlink_ref: docs/project/status.md

- id: egress:sg-agent-pool
  kind: EgressPool
  lifecycle: active
  policy_mode: strict_allowlist
  allowed_regions: [SG]
  fail_closed_action: REJECT       # 合规候选耗尽严禁退回 DIRECT
  verified_snapshot_slots: 5       # 4 + 1 已核实节点
  refs:
    ayinlink_ref: config/mihomo/ayin-server-policy.yaml
```

#### 3) `StorageTarget` / `BackupTarget`（存储卷与备份目标）

```yaml
- id: store:ayin-server-root
  kind: StorageTarget
  lifecycle: active
  storage_class: local_nvme_ext4
  capacity_gib: 961
  alert_threshold_pct: 85
  same_physical_disk_as: [backup:restic-local]

- id: backup:quark-offsite-mirror
  kind: BackupTarget
  lifecycle: active
  target_type: cloud_drive_append_only_mirror
  encryption: restic_client_side_encrypted
  key_custody: external_confirmed_by_owner   # 不记录密码及存放地点
  schedule_cron: "0 6 * * *"
  consistency_class: file_plus_pre_backup_sql_dump
  unverified_consistency_stores: [neo4j, qdrant, clickhouse, redis, minio]
  last_sample_restore_verified_at: "2026-10-15"
  full_host_dr_tested: false
  refs:
    ops_ref: /srv/ops/runbooks/backup-coverage.md
```

#### 4) `ComputeResource`（GPU 与本地模型资源）

```yaml
- id: res:gpu-rtx5060ti-16g
  kind: ComputeResource
  resource_type: gpu
  lifecycle: active
  vram_mib: 16311
  lease_policy: single_exclusive_lease
  host_node: node:ayin-server

- id: res:model-qwen4-35b-nvfp4
  kind: ComputeResource
  resource_type: local_llm_weights
  lifecycle: active
  provenance: downloadable_weights
  disk_gib: 33
  runtime_footprint:
    ram_gib: 23
    vram_mib: 15008
  target_lifecycle_policy: on_demand_with_idle_unload  # ADR-0004
  current_observed_policy: temporary_experiment_20261207  # 用户 12-07 上午临时实验，无长期本地主力依赖
  refs:
    ops_ref: /srv/ops/inventory/resources/existing-models.json

- id: res:lora-qwen3vl-agent
  kind: ComputeResource
  resource_type: custom_lora_adapter
  lifecycle: active
  provenance: unique_self_trained                      # 强制要求异地备份边
  backup_required: true
  refs:
    ops_ref: /srv/ops/inventory/resources/existing-models.json
```

#### 5) `DataSource`（个人数据源与采集契约）

```yaml
- id: ds:wechat-personal-archive
  kind: DataSource
  lifecycle: active
  ownership: personal
  privacy_tier: tier0_local_only     # 严禁原始全文出境
  immutability_contract: append_only_source_with_versioned_overlays
  sync_mode: cursor_pull_and_overlap_rescan
  raw_archive_authority: node:ayin-win1
  server_mirror_node: node:ayin-server
  scale_snapshot:
    conversations: 986
    messages: 1525627
    snapshot_date: "2026-12-07"
  downstream_gate:
    memos_bridge_scope: two_conversations_only
    daily_budget_cny: 1.0
  refs:
    ops_ref: /srv/ops/inventory/services/ayin-wechat.json
```

#### 6) `ExternalChannel` / `SaaS`（外部通道、AI 供应商与 SaaS 平台）

```yaml
- id: chan:openai-codex-api
  kind: ExternalChannel
  channel_category: ai_provider      # messaging | ai_provider | cloud_infra | knowledge_saas | campus_system
  lifecycle: active
  capabilities: [llm_inference, coding_agent]
  write_risk_level: L1_bounded
  credential_boundary: host_managed_secret_ref   # 绝不存放真实 Key
  allowed_privacy_tiers: [tier2_cloud_ok, tier1_redacted]
  required_egress_pool: egress:sg-agent-pool

- id: chan:android-native-calendar
  kind: ExternalChannel
  channel_category: personal_device_action
  lifecycle: active
  capabilities: [calendar_read, calendar_create_gated, calendar_cancel_by_receipt]
  write_risk_level: L1_auto_create_with_receipt
  trust_zone: tz_personal_edge
```

#### 7) `ServiceDeployment`（逻辑服务投影）

```yaml
- id: svc:ayin-magic
  kind: ServiceDeployment
  lifecycle: active
  domain: personal_ingestion
  criticality: high
  consolidation_track: keep_and_wrap_as_collector  # 衔接 ADR-0003 收敛路线
  memory_budget_mb: 128
  refs:
    ops_ref: /srv/ops/inventory/services/integration--ayin-magic.json
```

### 6.4 八类有向关系边（Typed Directed Edges）

每条边均声明 `from`、`to`、`type`、`status`（`verified | pending | degraded | legacy`）及可选 `attributes`（如 `latency_ms`、`protocol`、`rpo_hours`、`boundary_policy`）：

| 边类型 | 方向语义（`from -> to`） | 对 `AyinOS` 调度器与 `Ops Console` 的直接价值 |
|---|---|---|
| `hosts` | `ComputeNode -> ServiceDeployment / ComputeResource / StorageTarget` | 渲染节点承载负载；单机停机/重启时一键计算受影响服务与模型清单 |
| `connects_via` | `ComputeNode -> NetworkLink`（或节点经链路互联） | 识别主通道与带外救援通路（如 `ayin-win1` 的 EasyTier 主通道 vs Relay/FRP 备份），防止变更锁死自身 |
| `routes_egress_via` | `ServiceDeployment / ExternalChannel -> EgressPool` | 硬性校验高风控 AI 供应商是否全部绑定 `SG-Agent-Pool` 且无 `DIRECT` 旁路 |
| `syncs_to` | `DataSource / ComputeNode -> StorageTarget / ComputeNode` | 追踪跨机数据主从归属与游标方向（如 `ayin-win1 -> ayin-server` 微信同步，确保不误启双向同步） |
| `backs_up_to` | `StorageTarget / ComputeResource / ServiceDeployment -> BackupTarget` | 自动检查所有 `provenance: unique_self_trained` 与 `criticality: high` 资产是否具备可验证异地备份边 |
| `ingests_from` | `ServiceDeployment -> DataSource / ExternalChannel` | 绘制个人数据血缘与隐私传播链，校验 `tier0_local_only` 数据源未连向云端供应商 |
| `depends_on` | `ServiceDeployment -> ServiceDeployment / NetworkLink / ComputeResource` | 支撑 **Audit-1 / ADR-0003** 服务退役影响分析（例如停用某个 Hermes 组件会影响哪些 Magic/备份/飞书任务） |
| `trust_boundary` | `Entity -> TrustZone`（或跨域桥接边标注跨越边界策略） | 标注鉴权门禁（Authelia / Cloudflare Access / 宿主替身凭据代换 / 只读白名单），自动标红无门禁暴露点 |

### 6.5 向上赋能双消费端

1. **驱动 `AyinOS` 调度器（`Node Capability Manifest` 编译产物）**：
   - **GPU 独占租约调度（ADR-0004）**：根据 `hosts` + `ComputeResource.runtime_footprint` 自动互斥编排 `basalt`（15 GiB VRAM）、`dsh-stt-whisper`、未来 VLM/OCR 与 `ComfyUI/FreeVideo`。
   - **隐私分级硬路由（ADR-0002）**：任务携带 `privacy_tier: tier0_local_only` 时，调度器仅选择 `accepts_tier0_data: true` 节点与本地模型，物理阻断外发。
   - **合规出口与离线降级**：任务访问 `ExternalChannel` 前，先查 `routes_egress_via` 对应的 `EgressPool` 实时健康状态（经 AyinLink 状态接口），池耗尽即拒绝而非降级直连；目标从节点离线时按 `offline_capable` 走本地队列缓冲。
2. **驱动 `Ops Console` 运维驾驶舱**：
   - **实时拓扑与健康叠层**：静态声明图叠加 EasyTier/systemd/Docker/Quark 实时探针，一眼定位断链、退出容器（如今日 `langfuse-*` 全退）与高危水位（Swap 99%、`/` 78%）。
   - **变更前影响面模拟（Blast Radius）**：在停用/迁移任意节点或旧控制面服务前，沿反向 `depends_on` / `connects_via` 边高亮所有受影响业务与备用救援通道。
   - **持续漂移对账（Drift Detection）**：把本次人工发现的“16 项已归档未更新清单 / 8 个未登记运行服务 / 2 份 Cloudflared 配置分叉 / `freevideo` 模型混入 `/srv/apps`”自动化为只读周检看板项。

---

## 7. 已核实节点与关系拓扑预览（脱敏 Mermaid）

> 仅绘制本次只读盘点中**具备直接现场或配置文件证据**的节点与关键边；虚线表示**待并网、未验证或待用户确认状态**。

```mermaid
flowchart TB
    subgraph TZ_CORE["Trust Zone: Core Local Host (ayin-server)"]
        SRV["ayin-server (Primary Full Node / Ubuntu 26.04 / 14C / 45G RAM / 10.126.126.4)"]
        GPU["RTX 5060 Ti (16G VRAM / basalt 15G temp experiment)"]
        STORE_ROOT["Local NVMe ext4 (961G / 78% used / 207G free)"]
        STORE_RESTIC["Local Restic Repo (/backups 122G / same SSD)"]
        SVC_CTRL["Control Planes (ayin-paseo / hermes / ayin-control stopped / wemux / dsh)"]
        SVC_INGEST["Collectors and Memory (ayin-wechat 1.525M / ayin-magic / MemOS / Langfuse Exited)"]
        SVC_BIZ["Apps and Campus (cyberswat / class-mansys / campus-mutual / freevideo)"]
        MIHOMO["AyinLink Mihomo (SG-Agent-Pool fail-closed REJECT)"]
        ATRUST["atrust-vpn Container (Loopback SOCKS 1080)"]
    end

    subgraph TZ_EDGE["Trust Zone: Personal Edge Devices"]
        WIN1["ayin-win1 PC1 (Win11 25H2 / EasyTier 10.126.126.2 / E: Archive)"]
        WIN2["ayin-win2 PC2 (ONEXPLAYER X1 i / Win11 Pro / Reserved .3)"]
        PHONE["Android 16 Phone (Hermesrelay WSS + Sideload Calendar + Paseo)"]
    end

    subgraph TZ_CLOUD["Trust Zone: Cloud Relays, Egress and Elastic Compute"]
        ECS["ali-relay / Aliyun ECS (cn-beijing / 1.2G free RAM / PayByTraffic)"]
        VPS_SOCKS["Overseas VPS (vps-socks-relay / Owner No Recollection - Audit)"]
        AUTODL["AutoDL Cloud GPU (On-Demand Training)"]
        CF["Cloudflare Edge (Tunnel + Access)"]
        QUARK["Quark Cloud Drive (Offsite Restic Mirror / 21394 objs)"]
    end

    subgraph TZ_EXT["Trust Zone: External Channels, Community and Project Assets"]
        AI_STRICT["Strict-Region AI Providers (OpenAI / Gemini / Claude / Antigravity)"]
        AI_CN["Domestic AI and Channels (DeepSeek / Feishu / QQ / WeChat iLink / Zhihu / GitHub)"]
        IFLYTEK["iFlytek Magic Cloud (Voice Notes Source)"]
        CAMPUS["Campus Intranet Systems"]
        TOKYO["tokyo-relay -> tokyo-forum (Hermes Community Asset - Non-Personal)"]
        WATCH["JuWei A80 Watch (Heat-Stress Project Asset - Non-Personal)"]
        HEAT_SRV["Heat-Stress Project Servers (EMQX / Model / Django)"]
    end

    %% Core internal hosts
    SRV -->|"hosts"| GPU
    SRV -->|"hosts"| STORE_ROOT
    SRV -->|"hosts"| SVC_CTRL
    SRV -->|"hosts"| SVC_INGEST
    SRV -->|"hosts"| SVC_BIZ
    SRV -->|"hosts"| MIHOMO
    SRV -->|"hosts"| ATRUST

    %% Backups
    STORE_ROOT -->|"backs_up_to (03:30 Restic + SQL dumps)"| STORE_RESTIC
    STORE_RESTIC -->|"backs_up_to (06:00 append-only mirror)"| QUARK

    %% Mesh & Tunnels
    SRV <-->|"connects_via (EasyTier p2p 8.7ms)"| ECS
    SRV <-->|"connects_via (EasyTier p2p udp6 63ms + SSH)"| WIN1
    ECS <-->|"connects_via (EasyTier Relay + FRP)"| SRV
    WIN2 -.->|"connects_via (EasyTier .3 pending approval)"| ECS
    WIN1 -->|"connects_via (Hermesrelay WSS)"| SVC_CTRL
    WIN2 -->|"connects_via (Hermesrelay WSS + SSH lifeline)"| SVC_CTRL
    PHONE -->|"connects_via (Hermesrelay WSS + Paseo)"| SVC_CTRL

    %% Ingestion & Sync
    WIN1 -->|"syncs_to (ayin-wechat Tier-0 + Magic PC1)"| SVC_INGEST
    WIN2 -->|"syncs_to (Magic PC2 deduplicated)"| SVC_INGEST
    IFLYTEK -->|"ingests_from (via PC1/PC2 read-only)"| WIN1
    IFLYTEK -->|"ingests_from (via PC1/PC2 read-only)"| WIN2
    SVC_INGEST -->|"depends_on (Calendar create/cancel)"| PHONE

    %% Egress & External
    SVC_CTRL -->|"routes_egress_via (SG-Agent-Pool)"| MIHOMO
    MIHOMO -->|"routes_egress_via (Verified SG 4+1)"| AI_STRICT
    MIHOMO -.->|"routes_egress_via (Emergency non-strict)"| VPS_SOCKS
    SRV -->|"connects_via (Cloudflare Tunnel)"| CF
    SVC_CTRL -->|"ingests_from / emits"| AI_CN
    ATRUST -->|"connects_via (Campus VPN)"| CAMPUS
    SVC_BIZ -.->|"depends_on (autodl-watch)"| AUTODL
    SRV -.->|"connects_via (SSH config unverified)"| TOKYO
    WATCH -.->|"connects_via (4G LTE MQTT)"| HEAT_SRV
```

---

## 8. 拟提交 ADR-0006 的核心决策项建议

完成第 5 节盲区确认后，建议在 **ADR-0006** 中一次性拍板以下 5 项设计决策：

1. **确立三源分治与外键引用原则**：`AyinOS/registry/assets/` 专注跨域拓扑、能力、隐私级别与关系边，通过 `ops_ref` / `ayinlink_ref` 只读桥接 `/srv/ops/inventory/` 与 `AyinLink`，绝不复制本机路径或代理规则，恪守 `AyinLink` Ring-0 零向上依赖。
2. **冻结 7 类实体 + 8 类有向边 Schema 与强制脱敏 Linter**：在 `AyinOS/registry/assets/schema/` 固化 JSON Schema 与 CI 脱敏门禁（阻断公网 IP、凭据、私密域名、原始设备 UUID 入 Git）。
3. **确立“核心个人资产”与“社团/科研项目资产”的 `ownership` 与 `trust_zone` 隔离**：如 `热应激预警系统`（A80 手表 + 外部三机）、`cyberswat`、`class_mansys` 按项目域隔离标记，不混入个人隐私记忆与核心调度平面。
4. **以 Asset Graph 作为 `node-capability-manifest.json` 唯一编译上游**：显式纳入 ADR-0004 所需的 `gpu_lease_mode`、`runtime_footprint`、`accepts_tier0_data` 与 `required_egress_pool` 字段。
5. **将只读漂移对账（Drift Check）纳入 Phase 1 Ops Surface 首批无 LLM 原语**：定期自动核对 Asset Graph、`inventory/`、`AyinLink` 与本机实时态，对未登记服务、退出容器、失效兼容链接及误入备份域的大模型目录输出只读告警。
