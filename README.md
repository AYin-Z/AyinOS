# AyinOS

> **面对恐惧，创造未来。**  
> **AI 时代的个人操作系统**——以单一入口、最小人类注意力成本，统御异构模型、异构 Harness、个人设备网与全源私有感知，并在物理隔离的带外维护面上实现受控自进化。

---

## 为什么叫 Ayin

这个名字承载着一点藏了很久的私心，也锚定了整套系统的哲学骨架。

它最初源自月亮计划（Project Moon）《脑叶公司》里的那位创始人 **Ayin（A）**。他不是光芒万丈、站到台前接受欢呼的英雄，而是甘愿抹去自我、退居幕后，在漫长而残酷的试错与循环中统筹整座设施、构筑剧本与约束边界的架构师——最终只为了把“光之种”播撒出去，而让自己的存在悄然隐入光芒之中。把这份执念投射到工程上，恰恰是我们对“超级 AI 底座”最深的向往：**真正顶级的底层系统不该喧宾夺主、不该制造噪音，它应该默默承接所有混乱与复杂度，把清醒、力量与创造的空间完整还给人。**

回到希伯来语与卡巴拉词源，**Ayin** 恰好还拥有两层近乎为操作系统而生的意象：

- **`אין`（无 / 未显化的潜能）**：在显化万物之前，先有虚空与“收缩（Tzimtzum）”。AI 时代最危险的不是能力太弱，而是未经约束的高熵能力失控膨胀；只有主动收缩上下文噪音、把不确定性关进严密的“容器（Keli）”，抽象意图才能安全显化为确定的现实产物。
- **`עין`（眼睛 / 泉源）**：全局的洞察、全链路的清明与可溯源。系统不是不可解释的黑盒，每一次感知、调用、记忆演化与自我修复，都在明澈的“凝视”之下有迹可循。

传统操作系统的第一性原理，是屏蔽底层硬件的异构性，去高效调度当时最稀缺的资源——CPU 时间片与内存。到了 AI 时代，模型能力与算力正在急速通胀，真正成为绝对瓶颈的稀缺资源变成了**人类的注意力**。

**AyinOS 想做的，正是这场代际迁移**：不再让人沦为十几个终端窗口、聊天群和代理配置的监工，而是把不断换代的模型、各有所长的 Harness、散落各处的个人设备算力与全源私有上下文，全部降级为受管的“外设与进程”——让系统去消化技术栈的剧烈迭代，让人从单一入口，以最小的注意力成本，获得这个时代全部的 AI 能力增幅。

---

## 仓库定位

本仓库 `/home/ayin/Current_Works/AyinOS` 是 **AyinOS 的唯一正式立项、架构设计、工程规范、协议契约与代码开发入口**。后续所有关于 AyinOS 的讨论纪要、决策记录（ADR）、变更提案（RFC）、协议规范与实现均收敛于此，不再散落在跨会话聊天记录或零散目录中。

## 必读入口

- **施工纪律、架构降熵与多 Agent 规范**：[AGENTS.md](AGENTS.md)
- **项目立项章程**：[docs/project/charter.md](docs/project/charter.md)
- **当前进度与唯一交接真相源**：[docs/project/status.md](docs/project/status.md)
- **真实硬件与现役环境基线（脱敏）**：[docs/project/environment-baseline.md](docs/project/environment-baseline.md)
- **架构总纲**：[docs/architecture/overview.md](docs/architecture/overview.md)
- **现役资产收敛矩阵**：[docs/architecture/consolidation-map.md](docs/architecture/consolidation-map.md)
- **2026 社区与商业竞品调研**：[docs/architecture/market-research-2026.md](docs/architecture/market-research-2026.md)
- **2026 前沿记忆与轻量可观测性专题调研**：[docs/architecture/memory-and-observability-frontier-2026.md](docs/architecture/memory-and-observability-frontier-2026.md)
- **架构决策记录（ADR）**：[docs/adr/README.md](docs/adr/README.md)
- **Phase 0.5 只读实证审计报告**：[docs/audits/README.md](docs/audits/README.md)

## 仓库目录归属

| 目录 | 职责 | 状态 |
|---|---|---|
| `docs/project/` | 立项章程、唯一进度交接表（`status.md`）、真实环境基线 | 现役维护 |
| `docs/architecture/` | 全局架构总纲、现役系统收敛路线图、竞品与前沿技术调研 | 现役维护 |
| `docs/audits/` | 严格只读、脱敏的宿主机与存量系统实证审计归档 | 已完成 Phase 0.5 |
| `docs/adr/` | 不可推翻或需显式替代的编号架构决策记录（ADR） | 现役维护 |
| `docs/specs/` | 核心协议契约、Feature Card 规范与 Ops Surface 接口定义 | 规范起草区 |
| `docs/rfc/` | 迭代代表大会的痛点提案与集中决议档案（RFC） | 治理归档区 |
| `registry/` | 上游开源组件、能力卡与个人资产图的单一事实来源（Git 声明式） | 准备就绪 |
| `packages/` | 不可变微内核与核心抽象包（`ayin-gate` / `axis` / `chronos` / `vessel` / `strata` / `lens`） | 待架构拍板后落码 |
| `adapters/` | 外环可进化适配层（Harness 包装、全源采集器、通知通道） | 待架构拍板后落码 |
| `ops/` | 无 LLM 确定性可维护操作面（Ops Surface）原语、校验与发布脚本 | 待从 `/srv/ops` 抽离封装 |
| `tests/` | 协议一致性测试集（Conformance Suite）与回归评测集（Eval Suite） | 规范先行 |

## 关联独立仓（保持分仓演进）

- **Ring-0 网络与出口底座**：`/home/ayin/Current_Works/AyinLink`（对 AyinOS 保持零向上依赖）
- **Windows 桌面连接器**：`/home/ayin/Current_Works/Hermesrelay`（`AYin-Z/Ayin-Relay`）
- **现役全源采集器**：`/home/ayin/Current_Works/ayin-wechat`、`/home/ayin/Current_Works/ayin-magic`
- **历史控制面原型**：`/home/ayin/Current_Works/coworking/ayin-control-core`
- **宿主机全机治理入口**：`/srv/ops`
