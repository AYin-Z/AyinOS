# AyinOS 项目交接

**更新于 2026-12-10 15:53:13 +08:00**

**当前基线**　v0.3-alpha 将 Pi 0.73 接入生产 daemon，启动和回退证据以宿主服务登记为准。开发工作从仓库根目录开始，正式部署及数据路径以宿主机 inventory 为准。

## 当前运行面

- 用户级 `ayinosd.service` 承载四个微内核原语。飞书长连接期间测得 RSS 约 22 MiB。S1 已在真实内核验证 Bubblewrap、cgroup v2 原子入组和空组回收。
- 嵌入式 React Cockpit 经 Cloudflare Access 提供主人入口。飞书 WebSocket 与 CardKit 2.0 接通 DeepSeek 流式对话，Sentinel 执行出口清关。Ring-2 路由支持按空间灰度、晋级和回滚。
- 模块、IAM、技能、供应商、浏览器 API 与 systemd 配置以[编译清单](../generated/system-manifest.md)为准。修改来源后运行 `ayinos inspect --export-docs`，再运行 `python3 ops/scripts/check_repo.py`。
- RFC-0003 五层落位。每步专属 Sentinel 代理逐轮清关，宿主持有供应商凭据。Pi 扩展仅注册本步 MCP 工具，按人格、生命周期和出境上限装配技能。Bubblewrap 隔离数据库、宿主文件与私网。Pi 适配器管理进程退出，飞书与 Cockpit 共用流式事件。
- 主人授权的参谋可以写最多 800 字符的摘要或工件说明，并在每步发起一个登记仓库的 Codex 子 Run。飞书 L2 卡与 Cockpit 指向同一 Axis 决定，批准后 S1 才派发。外部群仅检索绑定空间的可分享记录。主人私聊优先返回清关匹配；仅命中本机限定记录时停止云端续轮。生产启动参数包括 `--pi-bin`、`--providers-env` 和 `--adopt-repositories`。
- 真实 Pi、真实 Sentinel 与本地模拟供应商的联测覆盖授权工具、技能、卡片按钮、WS 事件源、进程回收、S1 审批与 T0 清关。Pi 单并发以适应 256 MiB 的服务内存上限。命中可撤回的 Strata 正文后，仅允许从原始用户请求提取持久化文字，防止未来会话回放已撤回内容。

配置 DeepSeek 后，飞书主人新对话采用与 Cockpit 相同的 T0_TRUSTED_API 上限；历史话题沿用建档上限。`strata.search` 默认最多 8 条，指定 `limit` 最多 15 条，每条正文最多 400 个 Unicode 码点，回复按 8 KiB 预算封装。Pi 步骤按 `agent_end` 收尾，失败状态通过 Cockpit 事件推送。

## Stage B 隔离批次

本机 CLI 已安装。Neo4j 只读事务选取 `hermes` 中 ID 唯一、有文本的活动 Memory 节点。图边、向量和历史版本不在本批范围。隔离报告位于 `/srv/vol1/strata/quarantine/memos-hermes-20261209/report.json`，生产热库只读计数为 33,880 个来源、44,852 个 FTS5 分块。

| 输入 | 保留 | 精确重复 | 规范化重复 | 短文本隔离 | 触发脱敏 | 等级 0 / 2 / 3 |
|---:|---:|---:|---:|---:|---:|---:|
| 34,214 | 33,880 | 318 | 2 | 14 | 39 | 0 / 18,950 / 14,930 |

合成临时库的五题烟测覆盖撤回、纠错、空间隔离和出口上限。评测按实际检索顺序计算 Recall@5、MRR，逐条查禁返键。各指标仅统计含相应断言的题目。冷湖导出以 SHA-256 标识的 JSONL 段及 `manifest.json` 发布。

## 下一步

1. **MemOS 后续验收**　保留原系统，继续核对跨源一致截止点、私有黄金集和回退演练。
2. **Windows hands**　桌面执行端待接入。新增内核原语须先积累 30 天日用记录并列出三个具体痛点。

逐批交付、验收及历史检查点见[变更记录](../../CHANGELOG.md)。架构决议见 [ADR](../adr/README.md)，跨域契约见[规格索引](../specs/README.md)。
