# AyinOS 项目交接

**更新于 2026-12-09 13:07:46 +08:00**

**当前基线**　v0.2.1 已部署。Stage C 交付离线清单编译器和文档漂移门禁。开发工作从仓库根目录开始，正式部署及数据路径以宿主机 inventory 为准。

## 当前运行面

- 用户级 `ayinosd.service` 承载四个微内核原语。飞书长连接期间测得 RSS 约 22 MiB。S1 已在真实内核验证 Bubblewrap、cgroup v2 原子入组和空组回收。
- 嵌入式 React Cockpit 经 Cloudflare Access 提供主人入口。飞书 WebSocket 与 CardKit 2.0 接通 DeepSeek 流式对话，Sentinel 执行出口清关。Ring-2 路由支持按空间灰度、晋级和回滚。
- 模块、IAM、技能、供应商、浏览器 API 与 systemd 配置以[编译清单](../generated/system-manifest.md)为准。修改来源后运行 `ayinos inspect --export-docs`，再运行 `python3 ops/scripts/check_repo.py`。
- Stage A 接通飞书与 Cockpit 的只读多轮调用。外部群仅检索绑定空间。本机限定命中会终止云端续轮。飞书主人的 `/codex` 在 Axis 等待 L2，批准后在独立工作树内执行并更新原卡。生产单元尚未配置 `--adopt-repositories`，会回显登记提示。真实 Bubblewrap 与委托 cgroup 的执行验收使用离线仓库。

## 下一步

1. **Stage B**　验收 `/srv/vol1` Strata 数据湖、MemOS 对账和迁移回退后，再决定切流。
2. **Windows hands**　桌面执行端待接入。新增内核原语须先积累 30 天日用记录并列出三个具体痛点。

逐批交付、验收及历史检查点见[变更记录](../../CHANGELOG.md)。架构决议见 [ADR](../adr/README.md)，跨域契约见[规格索引](../specs/README.md)。
