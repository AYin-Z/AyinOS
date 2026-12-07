# AyinOS 真实硬件、设备网与现役环境基线（脱敏）

> **采样日期**：2026-12-07（Asia/Shanghai）
> **数据口径**：基于 `ayin-server` 本机只读盘点与 `/srv/ops/` 既有登记证据，已严格脱敏，不含任何凭据、订阅链接、私钥或私密原文。

---

## 1. 物理设备网全景

| 节点标识 | 形态与位置 | 硬件 / 系统关键指标 | 网络与访问现状 | 在 AyinOS 中的自然角色 |
|---|---|---|---|---|
| **`ayin-server`** | 主力桌面级 Linux 服务器 | Ubuntu 26.04 LTS (Linux 7.0)；Intel Core Ultra 5 245K (14C)；**45 GiB RAM**；**RTX 5060 Ti 16 GB VRAM**；1.8 TB NVMe（`/` 961G 已用 78%，剩 207G；另有 885G 未挂载 NTFS） | EasyTier `10.126.126.4`；Mihomo 已切 AyinLink 严格 `SG-Agent-Pool`；Cloudflare Tunnel + Authelia + FRP 应急口 + 校园 `aTrust` | **V1 唯一权威主控节点（Primary Full Node）**、事件湖与记忆主库、按需本地 GPU 算力宿主 |
| **`ayin-win1`** | 主力 Windows PC（一号机） | Windows 11 25H2 桌面；本地挂载大容量数据盘（`E:\AyinData`）；运行 WSL/Hyper-V、aTrust、FlClash（待切 AyinLink 原生 Mihomo 模式 A） | EasyTier `10.126.126.2`（P2P 在线，63ms）；`ayin-server → ayin-win1` 免密管理员 SSH 已通 | **主力桌面 GUI 节点**（登录态浏览器 / Computer Use 手脚）+ **WeChat/Magic 本地采集源** + 离线降级工作台 |
| **`ayin-win2`** | 便携 Windows PC（二号机） | **ONEXPLAYER X1 i**（Win11 Pro 25H2）；已运行 Magic 采集桥 | 已有 Relay 连接；EasyTier（预留 `.3`）待在 AyinLink P2 解开 `desktop_push_file` 原生审批阻塞 | **便携 Windows 节点** + 一键直连 Hub 开发 + Magic 采集源 |
| **Android 手机** | 个人随身终端 | Android 16 手机（注：聚伟 A80 手表已核销为`热应激预警系统`项目资产，非个人终端） | 手机已配 Paseo 移动控制与永久 Relay Bridge；手机日历/通知写入尚未在生产验证 | **移动端轻入口 / 审批触达端** |
| **国内 ECS** | 轻量公网云服务器 | 极轻资源：最低可用内存约 **1.2 GiB**，根分区剩余约 **7.3 GiB**，公网按流量计费 | 运行 EasyTier 中继与 FRP 服务端（注：历史报告提示需补全守护、快照与失联告警） | **带外网络中继 + 极轻外部失联心跳/告警探针**（严禁放重运行时） |
| **来源待查海外 VPS** | 历史应急 SOCKS 节点 | 建于 `2026-10-30`，主人无印象，待溯源核销 | 经由本机 `vps-socks-relay.service` 接入 | 待确认归属后决定保留或停用 |

---

## 2. `ayin-server` 现役资源红线（2026-12-07 实测）

- **内存与 Swap 告警**：
  - `Mem`: 45 GiB total / 33 GiB used / 11 GiB available
  - `Swap`: **15 GiB total / 15 GiB used（仅剩 742 MiB）**
  - 宿主机运行 `io-watch.service`（死机溯源 IO 探针，30s 采样），说明高内存/Swap/IO 压力已构成真实稳定性风险。
- **GPU 显存与内存头部占用**：
  - **临时实验进程 `basalt`**（`/home/ayin/models/basalt/Qwen4-35B-A3B-NVFP4.basalt`，约 34 GB；用户 `2026-12-07` 上午刚部署的实验品，**目前无任何长期服务依赖本地 LLM，几乎全部走外部 API**）：采样时刻临时占 **~23 GiB RAM + 15,008 MiB / 16,311 MiB VRAM**。
  - **结构性常驻内存大户**：MemOS 四容器栈实测占 **`2.92 GiB RAM + 7.54 GiB Swap = 10.46 GiB`**（其中 `neo4j-docker` 4.97 GiB、`memos-api-docker` 5.11 GiB）；多个重叠控制面与僵尸进程合计占 **~3.50 GiB**（其中约 1.81 GiB 可直接回收）。
- **磁盘约束**：`/` 分区使用率已达 78%（距 `filesystem-check.py` 85% 告警线仅差 7%，约 65 GB 缓冲空间），大权重、媒体原件与数据库备份必须受控纳管。

---

## 3. 现役核心软件资产清单（按功能域归类）

### A. 网络、入口与鉴权（成熟度：高）
- **AyinLink**（`/home/ayin/Current_Works/AyinLink`）：EasyTier + Mihomo 模板渲染/防漏校验/看门狗回滚；`ayin-server` 已真机试点成功，`ayin-win1` 待推进 P1 Step 3C。
- **入口与安全**：`cloudflared-tunnel`、`authelia`、`ayin-entry`、`ayin-desktop`、`frpc`、`wstunnel-server`、`atrust-vpn` + `atrust-keepalive`。
- **桌面通道**：`Hermesrelay`（`/home/ayin/Current_Works/Hermesrelay`）+ `hermes-relay` / `hermes-relay-download`。

### B. Agent 运行时与多入口编排（成熟度：高但碎片化严重）
- **`ayin-paseo`**（`/srv/apps/ayin-paseo`，监听 `127.0.0.1:6767`）：多 Harness 守护进程 + 移动端控制 + MCP 注入，已配置 4 个跨厂商 Profile（Antigravity `gemini-4-neon-high`、Codex `gpt-6.2-astra` / `gpt-6.2-sol`、DSH `deepseek-v4-flash`）。
- **`hermes-agent` 生态**：`hermes-gateway`（飞书/微信/TG/Napcat + 16 个启用 cron，其中 12 个无模型脚本）、`hermes-feishu-card`、`hermes-dashboard`（`0.0.0.0:9119 --insecure` 闲置）、`hermes-web-ui`（后台多拉起 3 个僵尸 Profile 网关）、`hermes-terminal`、`acp-bridge`（`3099`）、`default` + 8 个 Profile（`zhanwei-sentinel` 复用在主网关内；其余 `code-worker` / `ops-worker` / `researcher` / `security` / `writer` / `game-dev` / `carnice` 均处于空转或休眠）。另有 36 个 systemd 单元硬编码引用 `~/.hermes/`。
- **`ayin-control-core` & `ayin-autoloop`**（`/home/ayin/Current_Works/coworking/ayin-control-core`、`/srv/apps/ayin-control`、`/srv/apps/ayin-autoloop`）：`ayin-control-core` 当前**已停机**（`0 MiB`，隔离 257/257 测试通过，是核心确定性原语的主要复用源）；`ayin-autoloop-hub` 当前由 Paseo 发布目录拉起，但 99.89% 为空心跳。
- **其他并发入口**：`dsh-web` + `/srv/dsh-bridge`（grokbot 只读优先白名单桥，Ops Surface L1 原型）、`cloudcli`、`wemux`（worker 陷 WSS 报错死循环）、`ayin-portal`、`codex-relay`。

### C. 全源采集与记忆（成熟度：极高，但协议未统一）
- **`ayin-wechat`**（`/home/ayin/Current_Works/ayin-wechat`，运行在 `/srv/apps/ayin-wechat`）：全账号持续只读同步已启，截至 2026-12-07 实测归档 **1,525,627 条消息（986 会话、380,728 媒体链接）**，含身份变化映射与 6 个只读 MCP 工具（受控 MemOS 同步因 `simple_struct.py` 哈希漂移已于 11-24 起 Fail-Closed 暂停；个人微信双向接入列为远期研究、不入一期）。
- **`ayin-magic`**（`/home/ayin/Current_Works/ayin-magic`，运行在 `/srv/apps/ayin-magic`）：PC1/PC2 跨机去重录音采集（123 份文档 / 282 版本）、不可变原件、版本绑定用户纠错、任务账本、课程锚定、Wiki 视图与只读/受控 MCP。
- **`MemOS` 栈**（`/srv/apps/memos`）：`memos-api-docker` + `neo4j-docker` + `qdrant-docker` + `redis-docker`（0 键空转）+ `memory-graph-api` + `memos-path-bridge`（僵尸）+ `memreranker-proxy`（`0.0.0.0:8001` 外发云端），四容器合计占 10.46 GiB RAM+Swap。
- **记忆健康度测试**：`hermes-memory-rot-test`。

### D. 可观测性与全机运维治理（成熟度：高，待原语化封装）
- **观测**：本机 `Langfuse`（**已核销从未真正投产**；6 个容器已于 `2026-12-07 08:44` 优雅停机，仍占 36.1 GB NVMe 磁盘）、`ayinserver-status-mcp`、`io-watch`。
- **运维规范与备份**：`/srv/ops/` 全套 SOP、`inventory/`、`filesystem-check.py`、每日 03:30 本地 Restic + 06:00 夸克网盘异地镜像（已抽样验证恢复）。

### E. 个人高频业务场景背景（影响时间流与优先级设计）
- 日常同时跨越 **大学课程与考试学习（SchoolWorks / 录音纪要 / 复习规划 / 校网通知）**、**社团与站群工程运维（CyberSWAT 站群、班级系统）**、**安全研究与竞赛（CTF/AI 安全/科研项目）** 及 **多 Agent 协作软件开发** 四类高频场景。
