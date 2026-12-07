# AyinOS 唯一开发入口与施工纪律

> 本文档为 `/home/ayin/Current_Works/AyinOS` 的强制约束，所有参与规划、设计、编码、审查与运维的 Agent（Antigravity / Codex / DSH / Claude / Hermes 等）及人类协作者必须遵守。

## 1. 宿主机治理继承

- 在 `ayin-server` 开展工作前，须同时遵守 `/srv/ops/AGENTS.md` 与 `/srv/ops/filesystem-sop.md`。
- **开发目录与运行目录物理隔离**：本目录 `/home/ayin/Current_Works/AyinOS` 仅用于设计、开发、测试与版本管理，**禁止作为任何长期常驻服务的运行位置**。未来正式发布统一部署至 `/srv/apps/ayinos/releases/<rev>`，持久数据独立存于 `/srv/data/ayinos`，并在部署前登记启动方式、健康探针、备份与回滚方案。
- **跨仓边界**：`AyinLink`（Ring-0 网络层）、`Hermesrelay`（桌面连接器）、`ayin-wechat`、`ayin-magic`、`coworking/ayin-control-core` 均维持独立 Git 历史与现状，**不得在未经批准迁移方案前搬动目录、改写现役运行配置或破坏其工作树**。

## 2. 单一真相源原则（反散落铁律）

- **唯一落盘入口**：所有与 AyinOS 相关的架构设计、会议结论、调研沉淀、协议规范、ADR、RFC 与源码必须落盘在本仓库内，严禁在 `/home/ayin`、`Current_Works` 顶层或未归档的临时目录散落文档。
- **唯一进度入口**：阶段状态、未决拍板项、里程碑与交接上下文统一维护在 [docs/project/status.md](docs/project/status.md)，禁止制造多份互相冲突的 `CURRENT-STATE` / `HANDOFF` / `PLAN` 副本。
- **决策必入 ADR**：任何确定下来的架构边界、技术选型或旧服务退役方案，必须形成编号文档写入 `docs/adr/`；未拍板项仅可登记在 `docs/project/status.md` 的待决策表，**不得把假设写成既成事实**。
- **草稿与临时验证**：一次性脚本、抓包或中间产物放入 `/home/ayin/Scratch/<YYYYMMDD>-ayinos-<task>`，任务结束时明确交代产物与残余文件，有价值结论必须沉淀回本仓。

## 3. 多 Agent 分工与并行开发纪律

遵循 `/home/ayin/Current_Works/project-standards/` 与 AyinServer 现有多 Agent 协同约定：

- **角色分层**：
  - **规划 / 架构 / 验收 Agent**（如 Antigravity / Gemini）：负责需求对齐、架构把关、ADR/Spec 审定与任务书拆解，避免无必要地消耗主推理额度做重型机械施工。
  - **主力实现 / 审计 Agent**（如本机 `codex exec`）：负责核心实现、契约测试、代码审计与受控验证。
  - **轻量快工 Agent**（如本机 `dsh`）：负责小范围精确改动、只读调研与结构化整理。
- **单写者与工作树隔离**：
  - 同一任务目录禁止多 Agent 并行无锁修改同一文件；并行开发统一使用 Git Worktree（落位 `/home/ayin/Worktrees/AyinOS/<task-slug>`）并在 `/srv/ops/inventory/worktrees/` 登记。
  - 分支与提交遵循 `type(scope): subject`（`feat/fix/docs/refactor/test/chore/adr/spec`），合入 `main` 前必须经过独立验证或审查。
- **编码底线**（继承 `project-standards/CODE_RULES.md`）：禁止空 `catch` 块；禁止 TypeScript `any`；Python 函数必须带完整类型标注；Go 严禁忽略 `error`；所有业务代码禁止硬编码密钥/令牌。

## 4. 架构与工程宪法（不可违背的硬底线）

1. **减熵优先于堆功能**：`ayin-server` 为 45 GiB RAM / 16 GB VRAM 单机且 Swap 已近红线。每新增一层 AyinOS 统一抽象，必须明确对应的**现役服务收敛或退役清单**，避免叠出“第五套控制面”。
2. **注意力预算标尺**：所有交互与主动自治设计必须回答“它是在降低还是消耗人类注意力”，默认静默、低噪聚合，仅在高信噪比决策点中断人类。
3. **Ring-0 零向上依赖**：AyinOS 依赖 `AyinLink`，但 `AyinLink` 绝不反向依赖 AyinOS 任何运行时组件。
4. **不可变内核与外环分离**：核心状态机、权限与预算护栏、版本快照与自动回滚机制、评测裁决核禁止被任何自动进化流程（RSI）直接修改。
5. **写入与验收铁律**：
   - 未知结果的外部写入**绝不盲目重试**，必须先对账回执；
   - 系统运行成功不等于人类验收，**绝不代签人工确认**；
   - 原始采集数据保持不可变，用户纠错版本绑定，上游更新或模型摘要不得静默覆盖。
6. **只读优先与带外安全**：未经用户明确授权，不得对现役生产服务执行切换、重启、删库或改权限操作；外部新组件纳新必须在无私网、零凭据的隔离沙箱中完成体检与一致性测试。

## 5. 隐私与脱敏红线

- **严禁入仓内容**：真实 API Key、Token、Cookie、私钥、密码、机场订阅 URL、私人微信原文/联系人真实隐私数据、未脱敏的现役生产配置文件与日志。
- 涉及宿主机或节点描述时，仅记录结构化拓扑、角色与资源边界，生产凭据一律通过宿主机受限权限文件（`0600`）或既有凭据边界机制注入。
- 每次 `git commit` 前必须核查 `git diff --cached`，确认零敏感信息泄漏。
