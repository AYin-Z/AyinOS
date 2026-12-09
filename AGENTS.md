# AyinOS 工程入口与施工纪律

本仓是 AyinOS 唯一开发入口。开工先读[项目交接](docs/project/status.md)、相关 [ADR](docs/adr/README.md) 与[冻结契约](docs/specs/README.md)。宿主机为 `ayin-server` 时，同时遵守 `/srv/ops/AGENTS.md`、`/srv/ops/filesystem-sop.md` 及相应 inventory。

## 归拢与模块边界

- 写入 `packages/` 正式核心代码前，在[归拢台账](docs/architecture/consolidation-map.md)与迁移单中清点旧控制面、插件、采集器、运维脚本及调用方。每项登记为收纳重构、独立仓契约对接、冻结留档或验证后退役。
- 同一语义保留唯一实现。先建立行为基线，再迁移调用方、删除旧实现、独立复核并补防回归约束。仅在抽象能吸收复杂度时引入，避免透传层、纯目录搬迁及合并不同语义。
- 入口和参谋经 Axis、Strata、Vessel、Lens 调用节点与 Ring-0 AyinLink。依赖单向，模块间使用冻结契约。AyinLink 与带外运维保持独立。新 Harness、传感器及 Envoy 变更局限在对应适配器或声明。
- 四原语先经 30 天日用；提出新原语须提供三个具体痛点。业务闭环先行，始终保留分库、领域、唯一 ID、凭据和生产隔离边界，集中对抗加固留在独立阶段。

## 文档与验证

- 项目状态仅写入[交接页](docs/project/status.md)，决议归 ADR，上游组件与资产拓扑归 `registry/`，外键引用宿主 inventory 及 AyinLink。中间过程放未入 Git 的 `.local-state/`。
- README 与[主人决策视图](docs/guide/README.md)保留真实成熟度、资源基线、调用方、备选方案与代价。工程视图在 `docs/{adr,specs,architecture,audits,engineering}/` 和注册表。里程碑、设计偏差与复审变化同步刷新相应视图。
- 更新清单来源后运行 `ayinos inspect --export-docs`。以[编译清单](docs/generated/system-manifest.md)查模块、策略、技能、路由及运行配置。`python3 ops/scripts/check_repo.py` 校验生成字节、导入边界、契约、脱敏及链接。
- 契约、边界或状态变化须更新对应文档、交接与 [CHANGELOG](CHANGELOG.md)，时间精确到秒（`YYYY-MM-DD HH:MM:SS +08:00`）。

## 开发、部署与审核

- 遵循 `/home/ayin/Current_Works/project-standards/`。规划与验收、Codex 实现或审计、DSH 小范围施工分别承担相应职责。并行开发按[六大施工域](docs/engineering/work-domains-and-scaffolding.md)使用隔离 Git Worktree 并登记到 `/srv/ops/inventory/worktrees/`，避免并发写同一树。
- 每批完整改动独立提交，使用 `type(scope): subject`。提交前审核 `git diff --cached`，合入 main 前完成测试与独立复审。禁止空 catch、TypeScript any、无类型标注的 Python 函数、忽略 Go 错误及硬编码凭据；TypeScript 须过 typecheck。
- 开发目录仅用于设计、测试与版本管理。正式发布目标为 `/srv/apps/ayinos/releases/<rev>`，数据在 `/srv/data/ayinos`。发布须登记启动、探针、备份及回退。临时实验放 `/home/ayin/Scratch/<YYYYMMDD>-ayinos-<task>`，结束交代产物、验证与残留。
- 隔离开发及只读审计在授权范围内自主推进。产品方向、重大架构、新常驻服务、现役生产服务或数据库的停启、切流、删除须主人明确确认。AyinLink、Hermesrelay、ayin-wechat 与 ayin-magic 的迁移须获批并有回退点。

## 权限与数据主权

- 自动进化流程不得修改内核状态机、权限与预算护栏、版本快照、自动回滚及不可变评测裁决核。
- 外部写入结果未知先对账，人工验收由人签署。感知原档不可变，纠错绑定版本，上游更新与摘要不得静默覆盖。
- 禁止提交真实凭据、订阅 URL、个人公网 IP、私密聊天或录音原文及未脱敏现役配置。外部 Harness 或工具在无私网、无个人凭据的沙箱中做静态检查与协议一致性验证。
