# ADR 0009: 模块化统一工作区、严格 DAG 与独立产品抽取架构

- **状态**：`Accepted`（修正并细化 [ADR-0001](0001-project-charter-and-repo-boundary.md) §2.2 仓库聚合与独立发布边界；冻结进入 Phase 1.5 基线）
- **决策日期**：2026-12-08
- **关联文档**：[ADR-0001](0001-project-charter-and-repo-boundary.md) · [canonical-glossary-and-map.md](../architecture/canonical-glossary-and-map.md) · [RFC-0001](../rfc/RFC-0001-control-plane-scheduler-and-dispatch.md) · [RFC-0004](../rfc/RFC-0004-ayinlink-ring0-and-cross-node.md) · [RFC-0005](../rfc/RFC-0005-surfaces-cockpit-and-permission-flow.md)

---

## 1. 背景与问题

1. **避免目录散落与多仓漂移**：随着 `AyinOS` 演进，网络层（`AyinLink`）、内核（`axis/vessel/strata/lens`）、驾驶舱（`cockpit`）、带外维修厂（`ayin-forge`）与评测框架（`eval`）既需要在一个统一工作区内协同演进与联调，又需要能够**导出为干净的独立开源产品、4C 2027 竞赛作品包与顶会论文可复现制品**，并让外部改进平滑反哺回 `AyinOS`。
2. **存量双 SQLite 引擎技术债**：v0.1 源码中 `packages/{axis,vessel,web}` 与 `adapters/feishu` 依赖 CGO `github.com/mattn/go-sqlite3`，而 `packages/{strata,lens}` 依赖纯 Go `modernc.org/sqlite`，导致单二进制同时链接两套 SQLite 引擎，破坏 `CGO_ENABLED=0` 静态发布并增加约 8–12 MiB 常驻内存。
3. **Ring-0 零反向依赖与 AyinServer 文件系统 SOP 必须同时成立**：将 `AyinLink` 收编进 `AyinOS` 统一工作区时，绝不可削弱其 Ring-0 零向上依赖保证，更不可违反 `/srv/ops/AGENTS.md` 与 `/srv/ops/filesystem-sop.md` 盲目搬移尚在试点的现役仓库。

---

## 2. 决策内容（已获用户批准）

### 2.1 八大可独立抽取产品模块与统一工作区布局

保留既有已验 v0.1 路径（零无效搬迁），通过根 `go.work`（消除子模块 `go.mod` 中脏相对 `replace`）与 `pnpm-workspace.yaml` 组织 **8 个独立抽取目标（逐项净室往返验收后方可声明可发布）**（`AyinNode` 延迟至 `v0.3+` 落位 `apps/ayin-node/`）：

| # | 产品名 | 工作区来源路径 | 依赖层级 | 独立抽取定位 |
|---|---|---|---|---|
| 1 | **`AyinLink`** | `ring0/ayin-link/` | Tier 0（Ring-0） | 全机智能网络、SG 严格池、EasyTier 按需子网与 R10 抗低 MTU 传输 |
| 2 | **`AyinAxis`** | `packages/axis/` | Tier 1 零依赖叶子 | 事务级五层控制核、权威 IAM、黑板、因果交接与核心 Go 接口定义 |
| 3 | **`AyinStrata`** | `packages/strata/` | Tier 1 零依赖叶子 | 零 JVM 双时态本地记忆湖、`EgressClass ⊥ SpaceACL` 与防复活撤销水位线 |
| 4 | **`AyinLens`** | `packages/lens/` | Tier 1 零依赖叶子 | 黑匣子 Trace/费用账本、SLO 裁决核与延迟人工返工去偏 Bandit 信号库 |
| 5 | **`AyinVessel`** | `packages/vessel/` | Tier 2 | `bwrap --unshare-net` 五档能力沙箱、`Sentinel` 出境防火墙与统一 MCP Gateway |
| 6 | **`AyinCockpit`** | `apps/cockpit/` *(+ Go 宿主 `packages/web/`)* | Tier 3 | 零 Node 嵌入式 Thin SPA（`:8780`）+ 隔离预览源（`:8781`）+ IDE `Forge Board` |
| 7 | **`AyinForge`** | `ops/ayin-forge/` | Tier 0 带外独立 | 物理独立 Python 带外维修与安全自进化施工厂（独立 `forge.db`） |
| 8 | **`AyinEval`** | `adapters/eval/` | Tier 2 | 真实内核可复现基准测试驱动（启动器按不可变 profile 隔离 OS 资源）与 4C `--demo-mode` |

- **保留 `packages/web/` 作为极薄 Go HTTP/WS/Preview + `//go:embed` 宿主**（仅淘汰 v0.1 简陋 HTML 模板），内置检入的 `!cockpit_embed` 占位存根，确保 `go test -race ./...` 永不依赖 `pnpm`/`node`；`cmd/ayinosd` 与 `cmd/ayinos` 保持 `< 200 LOC` 薄装配入口。
- **统一纯 Go SQLite 驱动（Sprint 1 强制完成）**：全工作区统一迁移至 **`modernc.org/sqlite`**（内置 FTS5，彻底移除 `github.com/mattn/go-sqlite3`），全链路支持 `CGO_ENABLED=0` 静态单二进制构建与轻量容器打包。

### 2.2 倒置四层严格依赖 DAG（CI 硬守护）

通过将 `HarnessAdapter`、`MemoryBackend`、`RouterPolicy`、`SLOEvaluator`、`DomainClock`、`ContextPackAssembler`/`HandoffPackBuilder` 接口定义下沉至 `packages/axis`，使 `axis`、`strata`、`lens` 成为 **3 个零内部兄弟依赖的 Tier 1 Go 叶子模块**，彻底消除 `axis ↔ vessel` 循环依赖：

- **Tier 0（零向上/内部依赖）**：`ring0/ayin-link/`、`ops/surface/`、`ops/ayin-forge/`（禁止 import 任何 `packages/*`、`adapters/*`、`apps/*`、`cmd/*`）。
- **Tier 1（零兄弟依赖 Go 叶子）**：`packages/axis/`、`packages/strata/`、`packages/lens/`。Axis 持有消费方接口与命名类型，Strata 暴露本域版本/墓碑 API，Lens 暴露本域遥测 API。Tier 2 或装配入口转换类型，路由授权后的投影与事件。三叶的直接及传递 import 均不得到达兄弟包，每叶分别以 `GOWORK=off` 构建。
- **Tier 2（执行面与驱动）**：`packages/vessel/`（可依赖 `axis`/`strata`/`lens`）、`adapters/feishu/`（依赖 `axis`）、`adapters/eval/`（依赖 `lens`，进程级拉起隔离 `ayinosd --data-dir`）。
- **Tier 3（装配与交互面）**：`packages/web/` + `apps/cockpit/` → `cmd/{ayinosd,ayinos}`。
- 以上边界计划在 Sprint 1 由 `ops/scripts/check_repo.py` 增设的 `check_import_boundaries()`、`check_single_sqlite_driver()`、`check_ring0_policy_guards()` 与 `check_domain_clock_ast()` 拦截。CI 分三项验收：`CGO_ENABLED=0` 发布构建及 FTS5/恢复冒烟，`CGO_ENABLED=1 go test -race`（使用前端 stub），以及 `pnpm build` 后带真实 SPA 的 `cockpit_embed` 发布构建与页面冒烟。

### 2.3 双向独立产品抽取管线（`ops/release/products.yaml` + `export_product.py`）

- **唯一对外 Go 模块前缀**：独立发布后的外部 Go 模块统一锁定前缀 **`github.com/ayin-os/ayin-*`**（例如 `github.com/ayin-os/ayin-axis`、`github.com/ayin-os/ayin-strata`）；工作区内部继续保持零改写摩擦的 `ayinos/*` + 根 `go.work`。
- **出仓抽取（`AyinOS → 独立产品仓`）**：`ops/scripts/export_product.py <product> --tag vX.Y.Z` 读取 `ops/release/products.yaml`，单前缀产品执行 `git subtree split --prefix=<path>`。Cockpit 在同一提交组合 `apps/cockpit/` 与 `packages/web/`，保留静态产物构建关系。清单逐项声明各来源前缀、目标路径、Go module 名与依赖版本、反向路径映射；对所有引用兄弟模块的产品把内部兄弟依赖改写为带标签的 `github.com/ayin-os/ayin-* vX.Y.Z`（Tier 0 与 Tier 1 叶子零依赖改写），随后在隔离临时目录执行 **可达 Git 历史脱敏门禁（从全部待发布引用遍历提交消息、路径、历史 blob 及标签，含已删除文件）**（零宿主机路径、零公网 IP、零凭据、零 `Tier-0` 私人样本）与 **`GOWORK=off go test -race` / `pytest` / `pnpm build`** 净室验收后方允许推送。
- **反哺合入（`外部产品/论文/4C 改进 → AyinOS`）**：外部仓的缺陷修复、UI 优化或算法实现单前缀产品通过 `git subtree pull --prefix=<path> <remote> main --squash` 经特性分支回流，过全量 `check_repo.py` 与 `tests/conformance` 后合入 `AyinOS/main`。组合产品按清单逆映射补丁至两个前缀。逐产品在无宿主凭据、无内部 checkout 的净室从发布引用构建，修改后回流、再导出并核对树内容、模块依赖与测试；记录 tag/树摘要和回执，八项齐全后才宣称八项均可独立抽取。重型论文源码、图表与脱敏数据集留在独立外部论文仓，避免污染 `AyinOS` Git 历史。

### 2.4 `/home/ayin/Current_Works/AyinLink` 四阶段 SOP 合规收编方案

严格遵循 `/srv/ops/AGENTS.md`（规则 2/5/7/10）与 `/srv/ops/filesystem-sop.md`（迁移操作），核验 `/srv/ops/inventory/projects/ayinlink.json` 与本机 `systemd` 后执行（严禁盲目 `mv` 或中断现役 Mihomo/EasyTier）：

1. **阶段 0（当前 · 原位不动）**：在 `/home/ayin/Current_Works/AyinLink` 原位完成 `ayin-win2` 先行、再 `ayin-win1`（原生 Mihomo 服务 + 可选只读托盘）的 P1 Step 2B 试点并打标签 `v0.2-pilot-stable`；`/home/ayin/.config/ayinlink/` 与 `/home/ayin/.config/mihomo/.ayinlink-switch/` 原位保留。
2. **阶段 1（盘点 + 回退点 + 无损子树导入）**：复核无 cron / systemd / 活跃工作树硬编码引用旧路径；按 `/srv/ops/filesystem-sop.md` 写入迁移单 `/srv/ops/migrations/<YYYYMMDD>-ayinlink-consolidate.json`（含回退单）并建立 `/backups/checkpoints/<YYYYMMDD>-ayinlink-consolidate` 快照；在 `AyinOS` 中执行 `git subtree add --prefix=ring0/ayin-link /home/ayin/Current_Works/AyinLink v0.2-pilot-stable`（100% 保留提交历史）。
3. **阶段 2（运行态剥离与等价验证）**：将 Ring-0 生产运行版本发布至 `/srv/apps/ayin-link/releases/<rev>`（遵守 SOP 规则 5：开发目录不得成为长期服务的唯一运行位置），通过 `unittest`、Linux `--dry-run` 等价校验与 `check_repo.py` 零向上依赖门禁。
4. **阶段 3（往返抽取验证与受控归档）**：实证 `export_product.py ayin-link --dry-run` 可还原干净独立仓；更新 `/srv/ops/inventory/projects/ayinlink.json`；**仅在获用户显式确认且核验备份覆盖后**，将旧目录归档至 `/home/ayin/Archives/<年>/AyinLink`。任一步异常可从 `/backups/checkpoints/` 与上一 `/srv/apps/ayin-link/releases/` 一键回退。
5. **其他存量仓保持原位**：`Hermesrelay`、`ayin-wechat`、`ayin-magic`、`hermes-memory-rot-test` 与 `/srv/ops` 继续按 [ADR-0001](0001-project-charter-and-repo-boundary.md) §2.3 原位保留至各自 `v0.3+` / `S3` 退役门禁。

---

## 3. 影响与后续动作

- [ADR-0001](0001-project-charter-and-repo-boundary.md) 头部标注“§2.2 仓库聚合与独立抽取条款由 `ADR-0009` 修正细化”。
- Sprint 1 落地根 `go.work`、纯 Go `modernc.org/sqlite` 统一与 `ops/scripts/check_repo.py` DAG/Ring-0 守护；`AyinLink` 子树收编按阶段 0→3 在 `win2→win1` 试点稳定后执行。
