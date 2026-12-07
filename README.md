# AyinOS

> **AI 时代的个人操作系统**：以单一入口、最小人类注意力成本，统一调度异构模型、异构 Harness、个人设备网与全源私有感知，并在物理隔离的带外维护面上实现受控自进化。

本仓库 `/home/ayin/Current_Works/AyinOS` 是 **AyinOS 的唯一正式立项、架构设计、工程规范、协议契约与代码开发入口**。后续所有关于 AyinOS 的讨论纪要、决策记录（ADR）、变更提案（RFC）、协议规范与实现均收敛于此，不再散落在跨会话聊天记录或零散目录中。

## 必读入口

- **施工纪律与多 Agent 规范**：[AGENTS.md](AGENTS.md)
- **项目立项章程**：[docs/project/charter.md](docs/project/charter.md)
- **当前进度与唯一交接真相源**：[docs/project/status.md](docs/project/status.md)
- **真实硬件与现役环境基线（脱敏）**：[docs/project/environment-baseline.md](docs/project/environment-baseline.md)
- **架构总纲（V2.1 基线 + 现实校准）**：[docs/architecture/overview.md](docs/architecture/overview.md)
- **现役资产收敛矩阵**：[docs/architecture/consolidation-map.md](docs/architecture/consolidation-map.md)
- **2026 社区与商业竞品调研**：[docs/architecture/market-research-2026.md](docs/architecture/market-research-2026.md)
- **架构决策记录（ADR）**：[docs/adr/README.md](docs/adr/README.md)
- **Phase 0.5 只读实证审计报告**：[docs/audits/README.md](docs/audits/README.md)

## 仓库目录归属

| 目录 | 职责 | 状态 |
|---|---|---|
| `docs/project/` | 立项章程、唯一进度交接表（`status.md`）、真实环境基线 | 现役维护 |
| `docs/architecture/` | 全局架构总纲、现役系统收敛路线图、竞品与技术调研 | 现役维护 |
| `docs/audits/` | 严格只读、脱敏的宿主机与存量系统实证审计归档 | 已完成 Phase 0.5 |
| `docs/adr/` | 不可推翻或需显式替代的编号架构决策记录（ADR） | 现役维护 |
| `docs/specs/` | 四份核心协议契约、Feature Card 规范与 Ops Surface 接口定义 | 规范起草区 |
| `docs/rfc/` | 迭代代表大会的痛点提案与集中决议档案（RFC） | 治理归档区 |
| `registry/` | 上游开源组件与 Harness 能力卡的单一事实来源（Git 声明式） | 准备就绪 |
| `packages/` | 不可变微内核与核心抽象包（`ayin-axis` / `vessel` / `strata` / `chronos` / `lens` / `gate`） | 待架构拍板后落码 |
| `adapters/` | 外环可进化适配层（Harness 包装、全源采集器、通知通道） | 待架构拍板后落码 |
| `ops/` | 无 LLM 确定性可维护操作面（Ops Surface）原语、校验与发布脚本 | 待从 `/srv/ops` 抽离封装 |
| `tests/` | 协议一致性测试集（Conformance Suite）与回归评测集（Eval Suite） | 规范先行 |

## 关联独立仓（保持分仓演进）

- **Ring-0 网络与出口底座**：`/home/ayin/Current_Works/AyinLink`（对 AyinOS 保持零向上依赖）
- **Windows 桌面连接器**：`/home/ayin/Current_Works/Hermesrelay`（`AYin-Z/Ayin-Relay`）
- **现役全源采集器**：`/home/ayin/Current_Works/ayin-wechat`、`/home/ayin/Current_Works/ayin-magic`
- **历史控制面原型**：`/home/ayin/Current_Works/coworking/ayin-control-core`
- **宿主机全机治理入口**：`/srv/ops`
