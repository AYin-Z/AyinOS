# RFC-0004：`AyinLink`（Ring-0）架构定位、向上确定性契约与跨机施工蓝图

- **状态**：`Revised Draft (v2)`（已新增「移动端跳板按需子网路由 On-Demand Subnet Router」，解决目标内网不在 aTrust VPN 覆盖段时的跨网协作场景）
- **日期**：2026-12-08
- **关联共识**：`Q12`（纯净 Ring-0 边界 + 独立仓施工）、用户批注校准（全机统一智能代理客户端 + 多域分流 + 校网 aTrust 隧道 + 多机聚合）
- **实盘基线**：`/home/ayin/Current_Works/AyinLink`（`main@ea83406`）、`AyinLink` [ADR-0001](file:///home/ayin/Current_Works/AyinLink/docs/adr/0001-scope-and-repo-boundary.md) & [ADR-0002](file:///home/ayin/Current_Works/AyinLink/docs/adr/0002-management-ingress-and-client-strategy.md)、AyinOS [ADR-0004](../adr/0004-on-demand-local-gpu-and-v1-primary-subordinate-topology.md) & [ADR-0006](../adr/0006-personal-asset-graph-and-topology-governance.md)

---

## 1. 定位校准：`AyinLink` 到底是什么？

`AyinLink` **不是**单一地区代理脚本，也不是 AyinOS 的业务子模块——它是你所有自有设备（`ayin-server`、`ayin-win1`、`ayin-win2`、以及未来新机）共享的 **Ring-0 全机智能网络、多隧道聚合与私网互联底座**。

**核心价值一句话**：任何一台自有设备只要接入 `AyinLink`，就能用**一套中心模板、一次维护**同时获得四项聚合能力，不再逐机手动维护 FlClash / Clash Verge / 零散隧道 / 重复代理规则：

| 聚合能力域 | 职责与分流规则 | 故障与安全底线 |
|---|---|---|
| **1. 统一智能代理客户端（多域分流）** | • **国内流量**：自动 `DIRECT` 直连，零绕路损耗；<br>• **普通海外流量**：按健康检查与延迟智能选优节点；<br>• **高海外 IP 纯净度服务（AI Agent / 海外模型 API 等）**：强制锁定多订阅 **`SG-Agent-Pool` 严格池**（健康热切，**合规节点耗尽显式 `REJECT`**，严禁隐式跨区或回落 `DIRECT`）。 | 订阅先拉至 `incoming/`，逐节点验证地区与内核解析后才原子发布 `verified/`；坏订阅保持旧缓存不污染运行态 |
| **2. 特种专网隧道聚合** | • **校网 / 企业内网资源**：智能分流至 **aTrust 隧道**（聚合专属 DNS、定向域名规则与路由优先级防冲突）；<br>• 保留独立直连例外与自定义 hosts 映射（如 YinYun / 媒体组 / 局域网）。 | 与 Mihomo fake-IP / TUN 严格做共存基线校验（防止热重载打断 aTrust DNS 或 SOCKS） |
| **3. 多机私网 P2P 互联与标准传输** | • **EasyTier 私网 Mesh**：跨 NAT 加密互联全自有设备与受托节点；<br>• **原生 OpenSSH + R10 断点续传**：取代不稳定中继做跨机文件/命令传输（R10 专门适配实测 `1180/1340` 低 MTU 防停滞）。 | 设备双向公钥/指纹独立核验；管理入口主用 EasyTier 内网直连 + 唯一带 Access/Authelia 门禁的应急 Cloudflare Tunnel |
| **4. 零向上依赖与本机自动回滚逃生** | • **Ring-0 物理自治**：对 `AyinOS`、`ayinosd`、LLM 保持 **0 反向依赖**；<br>• 任何配置切换必须按 `render → 静态防漏审计 → mihomo -t → 备份 → 武装 40s 本机定时回滚保险丝 → 原子切换 → 全量探测` 执行。 | 主系统彻底崩溃或网络切歪时，无需远程指令，40 秒内本机自动恢复已验证配置并复验 |

---

## 2. `AyinLink` 实盘基线核查（`main@ea83406`）

| 节点 / 阶段 | 当前已验证实盘状态 | 已知阻塞与缺口 |
|---|---|---|
| **`ayin-server`（P1 Step 2B）** | **已真机验收通过**（`trial-094qslgr`，28/28 真机复验 + 49/49 单测）；`mihomo.service` + `SG-Agent-Pool` + aTrust 共存 + 40s systemd 自动回滚均实测通过 | `~/.cloudflared/config.yml` 仍有 2 条无鉴权直达回环 `:9090` 的旧 ingress 待按 ADR-0002 窗口清理 |
| **`ayin-win1`（P1 Step 3C）** | EasyTier 在线 + 免密管理员 SSH 已通；`C:\ProgramData\AyinLink\bin\` 已落盘校验过的 Mihomo v1.19.21 + WinSW v2.14.2，隔离 dry-run 与 SYSTEM 计划任务自动回滚演练已过 | 现役 **FlClash**（占 7890 + TUN 默认路由）、Tailscale、aTrust 存在并存冲突（阻塞 `--apply`）；实测 **1180 / 1340 不对称 MTU** 导致 SSH 大文件传输停滞 |
| **`ayin-win2`（P2 只读体检）** | EasyTier 直连在线 + 免密管理员 SSH 已通；**无 FlClash 核心运行（较干净）**，仅有 FlClash 辅助服务、aTrust、WSL/Hyper-V | 同样存在 **1180 / 1340 不对称 MTU**；本机缺 Python 运行环境（需预打包独立工具或绿色 Python） |
| **向上给 AyinOS 的契约层** | 目前仅有 `tools.mihomo` 渲染与切换 CLI | 尚未提供面向 AyinOS 消费的 **`ayinlink status --json`** 与 **R10 抗低 MTU 续传封装** |

---

## 3. Ring-0 → AyinOS 向上确定性契约（单向依赖，严禁反向耦合）

`AyinOS`（`ayinosd` / Sentinel / `registry/` / `ayin-vessel`）**只能**通过以下 **4 个确定性原语**消费 `AyinLink`，绝不侵入 `AyinLink` 内部配置实现：

### 3.1 原语 1：`ayinlink status --json`（只读网络与节点健康真相源）

供 `AyinOS` 的 `registry/` 个人资产图、Sentinel 与 `ayin-lens` 定时只读采集（超时 `< 2s`，只读零副作用）：

```json
{
  "schema_version": "ayinlink.status.v1",
  "captured_at": "2026-12-08T10:20:00+08:00",
  "local_node": "ayin-server",
  "mihomo": {
    "healthy": true,
    "active_trial_id": "trial-094qslgr",
    "listeners": {
      "smart_mixed": "127.0.0.1:7890",
      "yinyun_http": "127.0.0.1:17890",
      "sg_strict_probe": "127.0.0.1:17909",
      "dns_fakeip": "127.0.0.1:5354"
    }
  },
  "egress_profiles": {
    "smart_auto":    { "ready": true, "mode": "rule_routing" },
    "cn_direct":     { "ready": true, "mode": "direct" },
    "sg_strict":     { "ready": true, "active_node": "SG-01", "verified_count": 5, "fail_closed": true },
    "campus_atrust": { "ready": true, "dns_ok": true, "socks_ok": true }
  },
  "mesh_peers": [
    { "node_id": "ayin-win1", "role": "owned", "online": true, "direct": true, "rtt_ms": 12.4, "mtu_tx": 1152, "mtu_rx": 1312, "ssh_ready": true },
    { "node_id": "ayin-win2", "role": "owned", "online": true, "direct": true, "rtt_ms": 18.1, "mtu_tx": 1152, "mtu_rx": 1312, "ssh_ready": true }
  ]
}
```

### 3.2 原语 2：逻辑出口策略接口（Sentinel 消费）
- `AyinOS` 的 Sentinel 代理不在业务层写死任何上游代理节点名或订阅链接，只维护**逻辑出口 profile 映射**：
  - `smart_auto` → 走 `AyinLink` 主混合入口（国内自动直连、海外智能选路、校网自动进 aTrust、AI 域名自动命中 `SG-Agent-Pool`）；
  - `sg_strict` → 强制走新加坡严格池探针/策略入口（用于需强保证 SG 出口且耗尽必拒的高敏海外 API）；
  - `cn_direct` / `campus_atrust` → 明确标注直连或校网隧道，并在发请求前可查询 `egress_profiles.<name>.ready` 实现前置 fail-closed 熔断。

### 3.3 原语 3：R10 抗低 MTU 断点续传封装（`ayinlink transfer`）
- 针对实测 `ayin-server ↔ ayin-win1/win2` 的 **1180 / 1340 不对称 MTU** 导致原生 SSH 大文件传输停滞的问题，在 `AyinLink` 独立仓提供确定性传输命令 `ayinlink transfer --src <path> --dst <node>:<path>`：
  - 底层复用 `rsync --partial --checksum`（SSH 通道）或受控 `rclone`/分片 HTTP-over-SSH（按小块/限窗避免触发 EasyTier PMTU 黑洞），支持**中断自动续传 + 传输前后双端 SHA-256 强制校验 + 明确退出码**；
  - 供 `AyinOS` 未来回填 `ayin-win1` 微信媒体原件、同步 Magic 录音、分发大镜像/模型包直接调用。

### 3.4 原语 4：受限 SSH / 逃生通路
- 统一使用 `AyinLink` 核验过主机密钥指纹的 `0600` SSH 配置；始终独立于 `ayinosd` 运行，主控面崩溃时可直接经 EasyTier SSH 或应急入口进入宿主机救援。

### 3.5 原语 5：按需子网路由（On-Demand Subnet Router · 移动端物理跳板）

> **真实场景驱动**：某些校内或企业内网服务器位于独立物理网段，连校园 `aTrust` VPN 也无法路由到达，但你携带笔记本（例如 `ayin-win2`）身处校内物理网口/Wi-Fi 现场时可以直接访问该服务器。

- **机制**：`AyinLink` 在 EasyTier 节点侧支持显式、限时、最小范围的 **On-Demand Subnet Proxy**（子网路由广播）：
  1. 你在现场笔记本上执行受控命令（或经 `ayinlink` 开关）临时宣告**仅限目标单个主机或极窄 CIDR**（例如 `--expose-subnet 10.x.y.z/32 --ttl 4h`），绝不整段盲目暴露整个校园网；
  2. `ayin-server` 经 EasyTier 私网自动把访问 `10.x.y.z` 的路由指向 `ayin-win2` 跳板，使 `ayinosd` 沙箱/工具链无需把代码搬来搬去，即可在获得 L2 确认后安全完成只读审计、热更新或数据导入；
  3. **自动撤回与零常驻风险**：TTL 到期、笔记本离开现场网络或手动关闭开关时，EasyTier 自动撤销该子网宣告，且所有跨子网流量均记入 `ayinlink status --json` 的 `advertised_subnets[]` 供 `axis` / `lens` 感知当前可达性（不可达时自动降级为离线打包交付模式，而非死等超时）。

---

## 4. `AyinLink` vs `Hermesrelay` vs `ayin-node` 跨机执行面边界（Q12）

| 层级与组件 | 所属仓库 | 精确职责 | 严禁越界 |
|---|---|---|---|
| **Ring-0 · `AyinLink`** | `/home/ayin/Current_Works/AyinLink` | 智能代理分流（国内直连 / 海外智能 / `SG-Agent-Pool` / 校网 aTrust）、EasyTier 私网、SSH、R10 断点续传、`status --json`、40s 自动回滚逃生 | **绝不写 AI 业务、绝不跑浏览器/GUI 自动化、绝不反向依赖 AyinOS** |
| **Ring-1 过渡期 · `Hermesrelay`** | `/home/ayin/Current_Works/Hermesrelay` | 承接现役 `ayin-win1` 桌面 GUI / 登录态 Chrome / 手机轻桥（v0.2/v0.3 先将其从 `~/.hermes/.env` 解耦、收口监听至私网/loopback，并以 L1 MCP 包装挂入统一 MCP Gateway） | 不再扩写新文件传输与底层组网逻辑（全让位给 `AyinLink` SSH/R10） |
| **Ring-1 远期 · `ayin-node`** | `AyinOS` 节点子包 | 跑在 `AyinLink`（EasyTier + 双向鉴权）之上的极轻跨机能力代理（按需暴露桌面/浏览器/本地采集工具给主核 MCP Gateway），逐步平稳替代 `Hermesrelay` | 崩溃或升级绝不影响下层 `AyinLink` 逃生通路 |

---

## 5. `AyinLink` 独立仓后续施工蓝图（与 `AyinOS` v0.2 异步并行，互不卡死）

在 `/home/ayin/Current_Works/AyinLink` 独立推进，严格保留每步真机切换前的用户批准门禁与自动回滚演练：

1. **Milestone L1（解除卡点 + 先攻最干净节点）**：
   - 先复现并根治 **1180 / 1340 不对称 MTU** 对大文件传输的影响，交付并实测验收 **R10 `ayinlink transfer`**（中断续传 + 双端 SHA-256 校验，覆盖 `server ↔ win1` 与 `server ↔ win2`）；
   - 率先在**无 FlClash 核心冲突的 `ayin-win2`** 完成 WinSW + 原生 Mihomo 服务化（或先回环模式试点）与智能分流（国内直连 + 海外智能 + `SG-Agent-Pool` + aTrust 共存）真机验收。
2. **Milestone L2（收口一号主力机 `ayin-win1`）**：
   - 在你批准的维护窗口确定 `ayin-win1` 现役 FlClash 处置模式（**原生系统服务接管 + FlClash 切只读消费或退出**，并核销 Tailscale 与 aTrust 路由优先级），完成回环 → TUN 渐进切换与自动回滚实测。
3. **Milestone L3（交付向上契约 + 收口旧入口安全债）**：
   - 交付只读原语 **`ayinlink status --json`**，正式接入 `AyinOS` 的 `registry/` 个人资产图与 Sentinel；
   - 按 `AyinLink` ADR-0002 执行窗口清理 `~/.cloudflared/config.yml` 中两条无鉴权直达 `:9090` 的旧 ingress，保留 EasyTier 主入口 + 唯一带门禁公网应急入口。
4. **Milestone L4（按需启动 P3）**：
   - 出现真实外部受托节点需求时，启用 EasyTier Secure Mode + 最小权限 ACL（`owned` / `delegated-ssh` / `delegated-proxy`）与轻量控制台。

---

## 6. 待你批注确认的 3 个细节点

1. **双 Windows 施工顺序**：先在没有 FlClash 核心冲突的 **`ayin-win2`** 跑通原生 Mihomo + R10 传输，积累真实 Windows 服务化与低 MTU 经验后再切主力机 **`ayin-win1`**，这个“先二号机、后主力机”的防翻车顺序是否认可？
2. **`ayin-win1` 上 FlClash 的目标形态**：未来在主力 Windows 上，你更希望保留 **FlClash 作为只读图形托盘**（方便偶尔手动切普通海外节点看 UI，核心仍由 AyinLink 原生服务管控），还是彻底用 **原生 Mihomo 系统服务 + 浏览器面板** 取代 FlClash？
3. **`ayinlink status --json` 交付优先级**：是否在 `AyinLink` 下一轮施工时就优先补出 `ayinlink status --json`（只读、零动现役网络），方便 `AyinOS` v0.2 直接读取真实节点与出口健康态？
