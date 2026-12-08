# ADR 0001: 项目立项范围、唯一开发入口与跨仓边界

- **状态**：Accepted（§2.2 仓库聚合与独立产品抽取边界由 [ADR-0009](0009-modular-monorepo-and-product-extraction.md) 修正细化，Ring-0 零向上依赖与存量仓原位原则维持不变）
- **决策日期**：2026-12-07
- **适用基线**：AyinOS Phase 0

## 1. 背景与问题

此前围绕个人超级 Agent 系统的探索与原型分散在多轮对话记录以及 `AyinLink`、`Hermesrelay`、`coworking/ayin-control-core`、`ayin-wechat`、`ayin-magic`、`/srv/ops` 等多个位置。随着 `AyinOS` 顶层架构确立，必须立刻建立唯一正式的开发与治理入口，终止纪律、架构文档与代码继续散落，同时避免破坏已上线且稳定运行的现役服务与独立仓库。

## 2. 决策内容

1. **确立唯一开发与设计入口**：`/home/ayin/Current_Works/AyinOS`（独立本地 Git 仓库，`main` 分支）正式立项为 AyinOS 的唯一设计、规范、源码、测试与治理文档入口，登记在 `/srv/ops/inventory/projects/ayinos.json`。
2. **确立 `AyinLink` 的 Ring-0 零向上依赖边界**：`/home/ayin/Current_Works/AyinLink` 保持独立分仓演进，负责 EasyTier 组网、原生 SSH/SFTP、Mihomo 命名出口策略池与 R10 传输封装。AyinOS 强依赖 `AyinLink`，但 `AyinLink` 对 AyinOS 保持绝对零向上依赖，确保主系统彻底失灵时带外管理通道依然存活。
3. **保持关联存量仓库独立原位**：`Hermesrelay`（`AYin-Z/Ayin-Relay`）、`ayin-wechat`、`ayin-magic`、`coworking/ayin-control-core` 与 `/srv/ops` 各自维持原有路径、Git 历史与运行边界；跨仓集成一律通过显式接口契约与版本锁定完成，未履行迁移检查与回退预案前不搬动目录。
4. **开发目录与生产运行物理隔离**：`/home/ayin/Current_Works/AyinOS` 严禁作为长期常驻服务的运行目录；未来正式组件按 `/srv/ops/filesystem-sop.md` 发布至 `/srv/apps/ayinos/releases/<rev>`，状态数据存于 `/srv/data/ayinos`。
5. **以存量收敛为演进原则**：AyinOS 采用绞杀榕（Strangler Fig）策略逐步收编重叠控制面与入口，禁止在不明确淘汰对象的情况下叠加新的常驻重型服务。

## 3. 影响与后续动作

- 后续所有 AyinOS 架构讨论结论直接提交至本仓库，统一以 `docs/project/status.md` 为交接入口。
- 待 `OD-01 ~ OD-04` 拍板后，按单变量、可回退原则制定具体现役资产的收敛与接口对接方案。
