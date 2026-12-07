# 飞书开放平台技术能力与约束调研（2025–2026 · AyinOS 交互面基线）

> **调研日期**：2026-12-07  
> **调研口径与用途**：本文档基于 2025–2026 年飞书开放平台（`open.feishu.cn`）现行 OpenAPI、事件/回调规范及免费版（个人自建测试企业）实际配额政策实证整理，面向 **AyinOS V3** 的主 IM 触达面、参谋交互层（`Envoy Council`）、时间流主动排期（`ayin-chronos` L0–L2）与带外治理视图提供架构选型依据与避坑基线。
>
> **核心结论速览**：
> 1. **零公网依赖闭环已成立**：企业自建应用通过 **WebSocket 长连接**同时接收事件（`im.message.receive_v1`、`application.bot.menu_v6` 等）与新版卡片交互回调（`card.action.trigger`），无需公网 IP/域名/内网穿透即可部署于 `ayin-server`。
> 2. **“一件事一话题 + 单卡片原地刷新”原生可行**：`chat_mode: group` + `group_message_type: thread`（话题格式群）或 `reply_in_thread: true` 配合 **CardKit v1（JSON 2.0）** 流式卡片与 `reactions` 表情微回执，可直接落实 AyinOS 的低噪注意力预算原则。
> 3. **免费版 API 额度已阶段性放宽但须按底线设计**：2026 年 3 月 5 日起基础免费版月度 API 额度由 1 万次阶段性提升至 **100 万次/月**，但官方标注为**限时权益**；AyinOS 必须按 1 万次/月兜底约束做节流、缓存与防轮询设计。
> 4. **智囊团编排必须放在 AyinOS 服务端**：飞书默认屏蔽 Bot-to-Bot 消息事件（需显式申请 `.include_bot` 权限才可穿透），无论是否开通，多身份 `Envoy Council` 的轮次调度与防循环控制必须在 `ayin-axis` 内核侧完成，飞书仅作为多身份渲染与展示面。
> 5. **外部群接入存在实名/企业认证硬门槛**：未认证企业自建应用的「对外共享」能力默认置灰不可用，外派隔离 Envoy 进入外部团队群前需先完成个人实名认证或企业认证。

---

## 1. 飞书卡片 JSON 2.0 与 CardKit 流式更新卡片

飞书现行卡片体系已全面演进为 **Card JSON 2.0**（必须显式声明 `"schema": "2.0"`）+ **CardKit v1（卡片实体）**，与旧版直接靠 `message_id` 整卡覆盖的 `IM PATCH` 存在本质区别。

### 1.1 两种“原地刷新”链路对比

| 维度 | 传统 IM 卡片更新（`IM PATCH`） | CardKit v1 卡片实体（推荐主力） |
|---|---|---|
| **核心接口** | `PATCH /open-apis/im/v1/messages/:message_id` | 创建：`POST /open-apis/cardkit/v1/cards`；流式文本：`PUT /open-apis/cardkit/v1/cards/:card_id/elements/:element_id/content`；改配置：`PATCH /open-apis/cardkit/v1/cards/:card_id/settings`；全量更新：`PUT /open-apis/cardkit/v1/cards/:card_id`；批量局部：`POST /open-apis/cardkit/v1/cards/:card_id/batch_update` |
| **底层锚点** | IM `message_id` | 独立卡片实体 `card_id` + 组件 `element_id` |
| **更新粒度** | 每次整卡 JSON 全量替换 | 支持**单组件文本流式增量渲染**与局部批量更新 |
| **流式打字机** | 不支持 | 原生支持 `streaming_mode: true` + `streaming_config` |
| **时序保证** | 无内置序号，并发易覆盖 | 强制要求严格单调递增的 `sequence` 序号（+ `uuid` 幂等） |
| **单卡更新频控** | **5 QPS / 消息** | 建议控制 **≤ 10 QPS / 卡片实体**（OpenAPI 全局 1000 次/分、50 次/秒） |
| **卡片模式限制** | 必须 `"update_multi": true`（共享卡片） | **强制 `"update_multi": true`**，不支持独享卡片（`false`） |
| **有效期** | 发送后 **14 天内**可更新 | 卡片实体有效期 **14 天**；单实体仅可发送一次 |

### 1.2 CardKit 流式更新的关键规则与陷阱

1. **全量传入、平台算增量**：调用 `PUT .../elements/:element_id/content` 时，需向 `plain_text` 或 `markdown` 组件传入**当前累积全量文本**；若前缀一致则客户端自动呈现打字机效果，若前缀变化则直接整段替换。
2. **客户端渲染节奏可控**：在 `config.streaming_config` 中可分端（`default`/`pc`/`ios`/`android`）配置 `print_frequency_ms`（如 `70`）、`print_step`（如 `1`）及 `print_strategy`（如 `"fast"`）。
3. **10 分钟自动超时与必须主动收尾**：开启 `streaming_mode: true` 后若持续 **10 分钟**未关闭，服务端会自动终止流式态。输出完成时务必调用 `PATCH /open-apis/cardkit/v1/cards/:card_id/settings` 将 `streaming_mode` 设为 `false`，消除末尾打字光标并释放流状态。
4. **流式态与按钮交互互斥（关键陷阱）**：卡片处于 `streaming_mode: true` 期间，用户触发的卡片交互回调**无法可靠即时动态刷新卡片**。正确模式是：**流式阶段仅展示进度/正文（或非阻塞链接）→ 收尾关闭 `streaming_mode: false` → `PUT/batch_update` 挂出 L1 一键撤销或 L2 审批按钮**。
5. **本地节流保护额度与体验**：严禁按 LLM token 逐字调用 API；建议在 `ayin-vessel` 飞书适配器中合并推送（每 **250ms–500ms** 或按阶段里程碑刷新一次），兼顾顺滑度、QPS 与月度额度。
6. **体积与时效硬限制**：
   - CardKit 创建接口 `data` 字段最大允许 3,000,000 字符，但作为 IM 消息渲染时**卡片 JSON 体积应严格控制在 ≤ 30 KB**（超限会发送/更新失败或渲染异常）。
   - **更新有效期 14 天，交互有效期 30 天**：第 15–30 天用户点击按钮仍会触发后端回调，但前端卡片更新不会生效（需改发新消息或回复提示）。

### 1.3 交互回调（`card.action.trigger`）与 L1/L2 审批组件

- **长连接原生支持**：新版卡片回传交互 **`card.action.trigger` 原生支持 WebSocket 长连接**（旧版 `card.action.trigger_v1` 仅支持 Webhook，务必停用旧版避免双发）。
- **3 秒硬超时与禁止 3xx 重定向**：收到 `card.action.trigger` 后服务端必须在 **3 秒内** 返回响应（HTTP 200 / 长连接正常返回），不得返回 3xx；超时客户端直接报“请求错误”。
- **异步耗时操作标准解法（两步法）**：
  1. 3 秒内立即返回轻量 `toast`（`success` / `info` / `warning` / `error`）或同步切为“处理中...”态；
  2. 后台异步执行实际动作（如撤销日历、触发工蜂、热切模型），完成后通过 CardKit 接口（推荐）或延时更新接口 `POST /open-apis/interactive/v1/card/update`（凭回调中的 `token: c-xxxx`，**30 分钟内有效，最多更新 2 次**）刷新最终态。
- **适配 AyinOS L1/L2 交互的核心 JSON 2.0 组件**：
  - `button` + **`confirm` 二次确认弹窗**：适合 L2 不可逆操作（如删除数据、外发邮件、强制覆盖）防误触。
  - `form` 表单容器：内嵌 `input`、`select_static`、`multi_select_static`、`picker_datetime`、`checker`，一次性打包收集用户审批意见/改期时间/RFC 裁决参数。
  - `collapsible_panel` 折叠面板：收纳 `trace_id`、Tool Call 详情、推理摘要、多柱评审明细，保持卡片首屏极简。**硬限制：折叠面板不支持内嵌 `form` 容器；容器总嵌套深度上限 5 层。**
  - `markdown` + `table`：JSON 2.0 的 `markdown` 原生支持 Markdown 表格与代码块；结构化列表可用原生 `table` 组件。

---

## 2. 话题群与话题回复（Topics / Threads）

飞书 IM 原生提供“**一件事一话题**”的隔离能力，是将长任务过程、多轮追问与日常通知彻底分离、消除群聊刷屏的核心原语。

### 2.1 话题群 vs 普通群话题回复

| 形态 | 创建 / 触发方式 | 视觉与通知特性 | 适用场景 |
|---|---|---|---|
| **话题格式群（API 创建）** | `POST /open-apis/im/v1/chats`，传 `"chat_mode": "group"` + `"group_message_type": "thread"`（已有普通群可用 `PUT /im/v1/chats/:chat_id` 切换） | 群内每条顶层消息天然为一个独立话题卡片，跟帖全部收纳于右侧/次级话题面板，不打扰未关注成员 | **`Ayin 智囊团` 主协作群 / 项目作战群 / 带外治理群** |
| **客户端纯话题群** | 飞书客户端手动建群选择“话题群”（`chat_mode: "topic"`） | 同上，具备完整原生话题群交互体验 | 人工初始化的核心长期群 |
| **普通群单条消息转话题** | `POST /open-apis/im/v1/messages/:message_id/reply`，传 `"reply_in_thread": true` | 首次回复时自动派生新话题并返回 `thread_id`（`omt_xxx`）；后续在话题内回复自动归拢 | 日常通知群临时展开某个告警/审批的深度排查 |

### 2.2 `thread_id` / `root_id` 路由与上下文拉取

- **路由键映射**：入站 `im.message.receive_v1` 携带 `root_id`（`om_xxx`）与 `thread_id`（`omt_xxx`）。AyinOS 可直接建立确定性映射：`(chat_id, thread_id) ↔ ayin-axis session_id / task_id`，实现跨端无缝续聊与热切模型/Harness。
- **拉取完整话题上下文**：`GET /open-apis/im/v1/messages?container_id_type=thread&container_id=omt_xxx`。**权限陷阱**：读取群聊或群话题历史必须开通 **`im:message.group_msg`**，仅凭 `im:message:readonly` 会报 `230027`。
- **免 `@` 话题内续聊**：开通 `im:message.group_msg` 后，机器人可接收群内全部用户消息，`ayin-axis` 检查 `thread_id` 是否已绑定活跃任务即可**免 `@` 连续对话**。
- **话题整包转发**：`POST /open-apis/im/v1/threads/:thread_id/forward` 可将整个任务讨论打包转存或转发。
- **零噪微确认（Reactions 联动）**：结合 `POST /open-apis/im/v1/messages/:message_id/reactions`（贴 `Typing` / `OnIt` → 完成后换 `DONE`）与 `im.message.reaction.created_v1` 事件，不发多余文本消息即可完成“已接收 / 处理中 / 👎 触发纠错”极轻交互。

---

## 3. 多身份参谋团（`Envoy Council`）与外部团队群

### 3.1 多身份方案对比：多自建应用 vs 单机器人换头卡片

| 维度 | 方案 A：多自建应用（1 身份 = 1 App ID） | 方案 B：单自建应用 + 动态卡片 Header 人设 | 推荐：混合模式（核心固定 + 长尾动态） |
|---|---|---|---|
| **原生身份感** | 独立头像、名称、独立 `@` 提及、独立单聊窗口 | 头像/名称始终为同一个总控机器人 | 3–4 个常驻核心身份用独立 App，其余临时/子 Agent 用卡片 Header 区分 |
| **长连接开销** | 每个 App 需 1 条独立 WebSocket（同进程多 Client 极轻） | 仅 1 条 WebSocket | 3–4 条轻连接，零额外重进程开销 |
| **API 额度消耗** | **同租户下所有自建应用共享同一份月度 API 总额度** | 同左 | 总额度无本质差异 |
| **运维与发版** | 改权限/事件需对每个 App 逐一发版（4 个以内可控） | 仅维护 1 个 App | 高频迭代能力集中主控 App，其余参谋只开极简发消息权限 |
| **数据边界隔离** | 可按 App 粒度配置最小权限集（适合外派隔离 App） | 全能力集中在单一 App | **外派项目 Envoy 强制独立 App + 最小权限** |

### 3.2 飞书 Bot-to-Bot 事件抑制规则（关键实证）

- **平台默认策略**：飞书 `im.message.receive_v1` **默认过滤所有机器人发出的消息**（普通群权限只推 `sender_type == "user"`）；机器人 A `@` 机器人 B 时，B 默认收不到事件。
- **显式放行权限（Opt-in Scopes）**：`im:message.group_at_msg.include_bot:readonly` 与 `im:message.group_msg.include_bot:read` 可放行机器人间消息，需按 `event.sender.sender_type` 严格防环。
- **AyinOS 架构裁决（严禁通过飞书事件做 Bot-to-Bot 编排）**：
  - **飞书只负责收人话 + 多身份出站展示，所有参谋间协作在 `ayin-axis` 服务端编排**：① 仅主控接收器摄入人类发言（`event_id` + `message_id` 去重），杜绝多 App 重复推理扣费；② 发言顺序与预算锁由 `ayin-axis` 精确掌控，杜绝群内死循环烧光额度；③ 编排器选定发言参谋后，调用对应 App 的 `tenant_access_token` 向同一 `thread_id` 发消息/卡片即可。

### 3.3 外部团队群（外派项目硬隔离个体）硬限制

- **认证门槛**：企业自建应用默认仅限本租户内部群；未认证个人企业的「对外共享」选项默认置灰不可用。需先完成**个人实名认证**或企业认证，发版时勾选「对外共享」（与「关联组织应用共享」互斥），审核通过后才可拉入外部群。
- **双重硬隔离**：外派至外部团队群的 Envoy 强制使用**独立最小权限自建应用**（仅开 `im:message` / 卡片回调，**严禁授予个人日历、云文档、任务或内部记忆检索权限**），在飞书平台层与 AyinOS `trust_zone` 层形成双重隔离。

### 3.4 WebSocket 长连接模式 vs Webhook 规范

| 特性 | WebSocket 长连接模式（AyinOS 首选） | HTTP Webhook 模式 |
|---|---|---|
| **适用范围** | 仅支持企业自建应用 | 自建应用与商店应用均支持 |
| **支持内容** | 事件订阅 + 新版卡片回调 `card.action.trigger` | 事件订阅 + 新旧卡片回调 |
| **网络前提** | **无需公网 IP / 域名 / HTTPS 证书 / FRP** | 需公网可达 HTTPS 端点 + 验签解密 |
| **连接数上限** | 单 `App ID` 最多 **50 个并发长连接** | 不适用 |
| **多实例投递** | **集群负载均衡模式**（随机单节点投递，非广播） | 取决于自身负载均衡器 |
| **ACK 超时与重试** | 须 **3 秒内**无异常返回；超时或断线按 **15 秒 → 5 分钟 → 1 小时 → 6 小时** 最多重推 **4 次** | 同左 |
| **去重机制** | 必须以 `header.event_id` 幂等去重（TTL **≥ 24 小时**）+ `message_id` 兜底 | 同左 |
| **配置坑点** | 后台保存「长连接」前客户端须**已在线建连**；修改权限/事件/菜单后**必须发版生效** | 修改后同样需发版生效 |

---

## 4. 飞书日历 v4（Calendar v4）

飞书日历 v4 是 `ayin-chronos` 实现 **L1 主动排期（先行标注、一键撤销）** 的天然载体，且**免费版个人企业具备完整 Calendar v4 OpenAPI 调用权限**（标准频控 1000 次/分、50 次/秒，受租户月度总 API 额度约束）。

### 4.1 专用辅助日历 `[Ayin 拟定]` 落地路径

1. **创建共享辅助日历**：`POST /open-apis/calendar/v4/calendars`。**最佳实践**：使用**应用身份 `tenant_access_token`** 创建 `[Ayin 拟定]` 共享日历（设为专属辨识色），作为 Owner 写入 L1 日程**永远不依赖用户 OAuth `user_access_token` 续期**，适合长期无人值守运行。
2. **赋权与订阅可见性**：通过 `POST /open-apis/calendar/v4/calendars/:calendar_id/acls` 将个人账号加为 `owner` 或 `writer`，一次性订阅后即可在飞书日历侧栏一键开关 `[Ayin 拟定]` 叠加层，视觉与主日历解耦。
3. **日程 CRUD、提醒与重复规则**：`POST/PATCH/DELETE /open-apis/calendar/v4/calendars/:calendar_id/events`，原生支持 `reminders`、RFC 5545 `RRULE`、`attendees`、`location`、`vchat`、`color`。点击卡片「一键撤销」即调用 `DELETE` 并原地更新卡片终态。

### 4.2 冲突检测盲区与双向感知

- **`freebusy/list` 仅查主日历（关键陷阱）**：`POST /open-apis/calendar/v4/freebusy/list` 仅返回**用户主日历**忙闲块，**不会聚合辅助/共享日历**。正确做法：`freebusy/list`（查主日历）**+** `GET .../calendars/:calendar_id/events`（`sync_token` 增量同步辅助日历）→ 在 `ayin-chronos` 本地归并时间区间判定冲突。
- **感知用户手工改期/删改**：订阅 `calendar.calendar.changed_v4` 与 `calendar.calendar.event.changed_v4`，捕获手工调整并反写 `ayin-strata` 偏好/纠错账本。
- **桥接系统原生日历（CalDAV）**：支持通过 `POST /open-apis/calendar/v4/settings/generate_caldav_conf` 生成 CalDAV 账密同步至外部日历客户端。

---

## 5. 其他高价值飞书原生界面评估

| 原生能力 | 核心 API / 事件 | 免费版限制与关键坑点 | 对 AyinOS 的最佳定位 |
|---|---|---|---|
| **飞书任务 v2 (`task/v2`)** | `POST/PATCH /task/v2/tasks`、`tasklists`、`task.task.updated_v1` | 写约 10 QPS、读 50 QPS；读 `my_tasks` 强制 `user_access_token`；共享清单可用 `tenant_access_token`，但**机器人必须在清单成员内**否则报 `1470403` | **轻量 GTD 与截止期提醒面**：承接不宜占满时间块的待办事项，复用飞书原生移动端强提醒 |
| **多维表格 (`bitable/v1`)** | `bitable/v1/apps/:app_token/tables/:table_id/records`、`drive.file.bitable_record_changed_v1` | 免费版单表默认 **2,000 行**，后台可免费领权益升至 **20,000 行/表**；频控 **10–20 QPS**，**官方建议单表写并发 = 1**；**公式字段变动不触发事件** | **只读为主的人类可视化投影层**：展示 Pain Ledger、L2 RFC 看板、前沿情报雷达与学习复习表；权威数据留在本地 SQLite/Git |
| **云文档 (`docx/v1`) & 知识库 (`wiki/v2`)** | `POST /docx/v1/documents`、`blocks/convert`、`descendant`、`wiki/v2` | **高频大坑**：`blocks/convert` 转换含 Markdown 表格时返回只读字段 **`merge_info`**，写入 `descendant` 前**必须代码剔除**否则报错；单次最多插 **1,000 块**；频控约 **~3 QPS / 100 次/分**；机器人须手动加为知识空间成员 | **长内容溢出与活文档归档面**：自动维护项目周报、前沿长简报、RFC 正文与会议纪要；IM 仅发 5 行摘要卡 + 文档直链 |
| **机器人菜单 & 群菜单** | 单聊菜单：`application.bot.menu_v6`；群菜单 API | 单聊可切换菜单最多 **3×5**、悬浮菜单最多 **5×10**（名限 60 字符）；群菜单最多 **3×5**；无原生参数化 `/slash` 自动补全，需以菜单 + 文本前缀指令组合 | **高频固定控制入口**：单聊悬浮菜单放「健康快照 / 切换 Model·Harness / 发起议题 / 今日日程 / 静音开关」 |

---

## 6. 个人自建免费企业配额、频控与跨端体验避坑清单

### 6.1 核心配额与硬限速总表（2026 实证）

| 项目 | 免费版 / 个人自建测试企业现行规格 | 关键注意与兜底策略 |
|---|---|---|
| **月度 OpenAPI 总调用量** | **2026-03-05 起阶段性提升至 100 万次/月**（此前长期 **10,000 次/月**）；自然月 1 日刷新；同租户多应用共享；超限 HTTP `429` + 错误码 **`99991403`** | 官方标注**限时权益**，须按 1 万次/月底线设计；认证授权、长连接入站事件、通讯录与 AI 能力不计入额度。**严禁 1 分钟级高频轮询健康检查** |
| **自建应用数量上限** | 公开规则未设极低硬个数门槛，足以支持 3–6 个核心 Envoy + 外派隔离应用 | 瓶颈不在应用个数，而在共享月度总调用量及版本发布管理复杂度 |
| **通用 API 频控** | 读接口通常 **1000 次/分、50 次/秒**；Task/Bitable 写 **10–20 QPS**；Docx/Wiki 写 **~3 QPS / 100 次/分** | 适配器层统一令牌桶限流 + 读取 `x-ogw-ratelimit-reset` 指数退避 |
| **单卡刷新频控** | 传统 `IM PATCH`：**5 QPS/消息**；CardKit 实体：建议 **≤ 10 QPS/卡** | 流式更新节流至 **2–3 次/秒**（300–500ms 合批 flush） |
| **消息撤回 / 编辑窗口** | 撤回默认 **24 小时内**；编辑仅支持 `text`/`post`（**不支持卡片**）且最多 **20 次** | 凡需原地刷新的状态消息一律用 CardKit 卡片 |
| **卡片生命周期** | 主动更新 **14 天**；按钮回传 **30 天**；延时更新 `token` **30 分钟 / 最多 2 次** | 超 14 天审批卡被点击时，回调内改发新回复卡告知过期 |
| **长连接限制** | 单 App 最多 **50 连接**；集群随机单投；3 秒 ACK 超时重推 4 次（15s/5m/1h/6h） | 单机每核心 App 1 连接即可；异步入队 + `event_id` 24h 去重 |

### 6.2 移动端 vs 桌面端 UX 差异避坑

1. **分栏挤压（`column_set`）**：默认 `flex_mode: "none"` 在手机窄屏会把多列挤成竖排单字。指标/信息卡一律设 `"flex_mode": "stretch"`，双按钮审批栏设 `"flex_mode": "bisect"`。
2. **卡片宽度与字号**：宽状态卡设 `"width_mode": "fill"`，轻量审批卡设 `"compact"`（约 400px），用 `config.style.text_size` 分设 PC 与 Mobile 字号。
3. **长代码与宽表**：超过 15 行代码/Diff 或多列长表一律写云文档（`docx`）或跳转 AyinOS Web 驾驶舱，防止手机端折行崩坏与逼近 30 KB 上限。
4. **单聊 vs 群聊菜单**：`application.bot.menu_v6` 仅在单聊出现，群内配置独立群菜单或卡片常驻操作栏。
5. **话题群手机端首屏自解释**：每条话题第一张根卡片的标题与首行状态摘要必须自解释（如 `[执行中 · Codex] 修复 wx-sync 漂移`），不点进话题即可扫一眼掌握全局。

---

## 7. AyinOS × 飞书原生集成架构推荐

### 7.1 推荐通信与身份拓扑

```mermaid
flowchart TB
    subgraph FEISHU["飞书开放平台 (个人自建企业)"]
        APP_MAIN["App 1: 总控参谋 Ayin Prime (全权限 · 单聊菜单 · 日历/任务/多维表格/云文档)"]
        APP_COUNCIL["App 2..3: 智囊团常驻身份 (仅发消息与卡片权限 · 独立头像与名称)"]
        APP_EXT["App 4: 外派隔离 Envoy (已实名开对外共享 · 极简最小权限 · 零个人数据权限)"]
    end

    subgraph ADAPTER["ayin-vessel :: Feishu Adapter (ayin-server 内运行 · 零公网暴露)"]
        WS["多 App WebSocket 长连接池 (3s 立即 ACK · event_id 24h 去重)"]
        THROTTLE["出站调度与额度守卫 (令牌桶限流 · 300ms 流式合批 · 零无效轮询)"]
        ROUTER["路由与身份投影器 ((chat_id, thread_id) <-> session_id · 长尾走卡片 Header)"]
    end

    subgraph CORE["AyinOS 核心层"]
        AXIS["ayin-axis 规范会话与多参谋编排器"]
        CHRONOS["ayin-chronos 时间流 (L0–L2)"]
        STRATA["ayin-strata 本地权威账本 (SQLite/Git)"]
        OOB["L2 演进分诊台与对抗复审 / 前沿雷达"]
    end

    APP_MAIN <-->|"WS 事件 + card.action.trigger"| WS
    APP_COUNCIL -.->|"仅出站发声 (不互听 Bot 事件)"| THROTTLE
    APP_EXT <-->|"WS 事件 (独立 trust_zone)"| WS
    WS --> ROUTER --> AXIS
    AXIS --> THROTTLE --> APP_MAIN
    AXIS --> THROTTLE --> APP_EXT
    CHRONOS <-->|"Calendar v4 / Task v2 双向事件"| THROTTLE
    STRATA <-->|"低频单并发投影"| THROTTLE
    OOB -->|"Docx / Bitable"| THROTTLE
```

### 7.2 AyinOS 功能 → 飞书最佳原生原语映射表

| AyinOS 功能模块 | 推荐飞书原生原语 | 核心 API / 事件 / 权限 | 关键架构守则与防坑约束 |
|---|---|---|---|
| **日常总控单聊与高频指令** | 主控 App 单聊 + **悬浮菜单 (5×10)** + 文本前缀指令 | `im.message.receive_v1`、`application.bot.menu_v6` | 长连接直连；菜单覆盖无参高频动作，带参动作走 `/cmd` 或弹出 `form` 卡片 |
| **长任务执行与过程降噪** | **话题格式群**（或 `reply_in_thread: true`）+ **单张 CardKit v1 流式状态卡** | `cardkit/v1/cards`、`elements/:id/content`、`settings`、`im:message.group_msg` | **一任务一 `thread_id`**；流式节流 **300–500ms**；收尾关 `streaming_mode: false`；详情进 `collapsible_panel` |
| **零噪接收确认与轻量反馈** | **消息表情回复（Reactions）** | `im/v1/messages/:id/reactions`、`im.message.reaction.created_v1` | 收到贴 `Typing`/`OnIt`，完成换 `DONE`；用户贴 👎 直接写入 `ayin-strata` 纠错账本 |
| **L0 静默落盘** | 默认零 IM 推送；周期汇总至单张日报卡或静默投影 | — | 严守注意力预算，不制造小红点 |
| **L1 先行标注、一键撤销** | 专用共享辅助日历 **`[Ayin 拟定]`** + 极简可更新状态卡（带「一键撤销」） | `calendar/v4/calendars` + `acls` + `events`、`card.action.trigger`、`calendar.calendar.event.changed_v4` | 应用身份建日历防 OAuth 过期；冲突检测**合并 `freebusy/list`（主日历）+ 辅助日历增量事件**；监听手工改期回流偏好 |
| **L2 主动呈报、确认后行** | Card JSON 2.0 **交互审批卡**（`button` + `confirm` / `form` 改参） | `card.action.trigger`（长连接）+ 3 秒返 `toast` + 异步 CardKit 更新终态 | **切勿把 `form` 放进 `collapsible_panel`**；双按钮用 `flex_mode: "bisect"`；超 14 天卡判失效 |
| **参谋智囊团（`Envoy Council`）** | 话题格式群 + **混合多身份**（2–3 常驻核心 App + 其余动态卡片 Header） | 仅主控 App 监听人话；`ayin-axis` 编排后分别用各 App `tenant_access_token` 回复同一 `thread_id` | **不开 Bot-to-Bot 事件驱动编排**，杜绝死循环与重复推理 |
| **外派项目硬隔离协作** | **独立外派自建应用**（实名/企业认证开「对外共享」）加入外部团队群 | 仅开最小 IM 与卡片权限，严禁个人日历/云文档/任务 Scope | 飞书权限层 + AyinOS `trust_zone` 双重隔离 |
| **个人待办与到期强提醒** | **飞书任务 v2** 共享清单（机器人为 Editor） | `task/v2/tasks`、`tasklists`、`task.task.updated_v1` | 替代不宜占日历块的碎片待办，复用原生移动推送 |
| **Pain Ledger / RFC 看板 / 前沿雷达 / 复习表** | **多维表格（Bitable）** | `bitable/v1/.../records`、`drive.file.bitable_record_changed_v1` | 免费领满 **20,000 行/表**；单表写并发 **= 1**；仅作本地 SQLite/Git 投影层 |
| **长篇研究简报 / 项目周报 / RFC 正文** | **飞书云文档 (`docx/v1`)** + **知识库 (`wiki/v2`)**，IM 仅发 5 行摘要卡 + 直链 | `docx/v1/documents/blocks/convert` + `descendant` | 写入前**必须剔除表格块 `merge_info`**；超 1000 块分批；限速 ≤ 3 QPS |
| **带外故障止血告警（`ayin-lens`）** | 独立「系统运维」话题群 / 单聊高优红色 Header 紧凑卡 | `im/v1/messages`（折叠 `trace_id` 详情 + 「回滚 / 忽略」） | 搭配 `AyinLink` / 阿里云 ECS 独立心跳降级告警通道 |
