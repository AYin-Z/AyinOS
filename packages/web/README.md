# Cockpit、预览与离线状态页

## Sprint 3C 实时投影与控制

浏览器读请求须提供精确 Host 和 `Sec-Fetch-Site: same-origin`，可省略 Origin。若携带 Origin，服务端要求唯一且精确匹配。既有非浏览器 `GET /api/v1/matters` 可在匹配 Host 时省略两个头。写操作与 WS 握手同时验证 Origin 和 Fetch Metadata。WS 兑换一次性票据，SSE 以 `Accept: text/event-stream` 请求 `/api/v1/stream?matter_id=…&run_id=…`。每帧交付期间持有会话与授权代次围栏，空闲期间每 100 ms 复核。

| 路径（统一前缀 `/api/v1`） | 行为 |
| --- | --- |
| `GET /matters/{id}/tree`、`GET /runs/{id}/trace` | 读取可见的编排节点、黑板消息和运行事件。 |
| `GET /approvals?state=pending`、`POST /approvals/{id}/decide` | 读取 L2 意图，提交 `approval_id`、`action_digest`、`decision`。决定须在 TTL 内，并复核当前运行输入及事项写权。Axis 在同一事务推进对应的等待门、写入黑板回执并登记已应用状态。门已推进或 writer epoch 已变化时返回 409。 |
| `GET /evolutions/daily-digest`、`POST /evolutions/{id}/rollback` | 按 UTC 日和可见空间投影。对当前晋级修订提交空对象即可恢复前序快照。 |
| `GET /previews`、`POST /runs/{id}/preview/decide` | 列举活跃候选，父页面提交 `{"decision":"adopt"}` 或 `{"decision":"discard"}`。 |
| `GET /lens/summary`、`GET /assets/nodes`、`GET /strata/provenance/{id}` | 返回可见的预算、Run 与指标，本机节点，以及按当前版本和出口等级清关的来源。 |

同 UID 的私有 UDS 接受两种生产者请求。

- `POST /runs/{id}/approval-intents` 登记精确意图、SHA-256 摘要和过期时间，默认 30 分钟。L2 登记时 Run 必须已进入等待门。Axis 将意图绑定到事项、Run、步骤、门、检查点修订及 writer epoch。升级前缺少门绑定的待批 L2 标为 `stale_unbound`，生产者需在当前等待门重新登记。
- `POST /matters/{id}/evaluate-ring2` 接受已有 `system.evolution` 事项的 `contract`、`diff_summary` 与 `gate_summary`。首次冻结时间由 Axis 产生。请求中的 `samples` 会返回 400。观察期内接受提案返回 204。自动路由按空间和 Run 确定性分配实验组或对照组，显式指定模型仍执行清关和熔断检查。步级观测来自与派发记录匹配的 Lens 原始遥测。晋级需要观测窗结束、样本达标及护栏通过。缺少模型计量的成功退出不能作为晋级证据。

`--evolution-log-dir` 默认为实例目录的 `evolution-logs/`，创建权限 0700。首次裁决写入 `EVO-*.md`，后续人工回滚写入 `rollbacks/EVO-*.md`。隔离配置使用实例内的审计目录。`--feishu-env` 读取私有凭据文件，demo 与 private-bench 配置拒绝该选项。显式 `FEISHU_OWNER_OPEN_ID` 将主人面的指定发件人绑定至 owner，外派群绑定单一 `external:<slug>` 空间。收件箱位于实例的 `feishu-inbox.db`。飞书测试使用本机模拟 WS/OpenAPI；宿主接入登录和 TLS 后方可使用生产浏览器会话及独立 HTTPS 预览源。

## Sprint 2C 编排与接管

从仓库根目录启动时默认读取 `registry/`，也可用 `ayinosd --registry-dir <目录>` 指向安装副本。浏览器接口核验 Host、Origin、同源 Fetch Metadata、`__Host-ayinos` 人工会话及对应的 `cockpit.<操作>` 权限。本地直操使用 Linux 同 UID 的 Unix 连接，默认套接字为 `/srv/data/ayinos/run/cockpit.sock`。自定义实例使用 `--socket <路径>` 或 `--addr unix://<绝对路径>`。

| 路径（统一前缀 `/api/v1`） | 输入或输出 |
| --- | --- |
| `GET /envoys` | 返回 `envoys[]`，每项分别含 `persona` 与 `iam_projection`。 |
| `GET /matters/{id}/blackboard` | 返回按登记顺序排列的 `entries[]`，摘要读取受空间授权和目的地清关共同限制，完整读取授权才返回内容引用。 |
| `POST /runs` | 指定 `strategy`、可选的 `run_id`、已有 `matter_id` 及 `plan`。本机直操省略事项 ID 时建立新事项，返回事项、Run、初始 epoch 和子 Run ID。 |
| `POST /runs/{id}/attach` | 提交 `expected_writer_epoch`、`summary` 和可选 `lease_id`。成功返回新 epoch 和黑板条目 ID。待对账的外部动作返回 409。 |
| `POST /matters/adopt` | 指定绝对 `repo_path`、`target_envoy` 与策略。默认按本地专属秩记录工作树基线，创建事项并启动编排。 |
| `POST /runs/{id}/handoff` | 与 attach 使用相同输入。以已登记的工作树或实例的 `worktrees/<run_id>` 核验人工交接，返回新 epoch、脏文件清单与上下文包。多个候选租约须明确指定。 |
| `POST /runs/{id}/cancel` | 提交 `reason`。返回已取消的 Run ID；重复请求可继续结算上次中断的租约清理。 |

守护进程以 `--adopt-repositories <JSON 文件>` 加载受信登记表，缺省为空。键为工作树的规范绝对路径，每项均须显式登记 `git_dir`，例如 `{"/srv/work/repo":{"git_dir":"/srv/work/repo/.git","source_space_id":"owner:personal","min_egress_rank":3}}`。旧登记表须补齐该字段后才能重启。对于链接工作树，填写该工作树专属的 Git 元数据目录。每次启动均校验 `git_dir` 是规范绝对路径，且与工作树的 `.git` 目录或 gitfile 解析目标完全一致，否则拒绝启动。adopt 和后续交接继续与宿主登记的目录比对，再经该目录的文件描述符读取。读权不足、未登记或请求降低最低秩均返回 403。交接复核 HEAD、Git index 模式与 blob、脏文件字节，在读授权和会话围栏内刷新响应。活动 S1 的 attach 成功表示物理退出已确认，新人工租约已安装。

eval 实例可用 `--offline-s1-harness /usr/bin/cat` 让已提交的 S1 命令调用隔离环境内的指定离线程序。需预备实例的每个 Run 工作树并授予 Run 主体对应的 `read_full` 权限，未分类挂载使用秩 3。Run ID 无法直接作为 S1 路径时使用 `hash-<SHA-256>`。已提交创建后若离线派发失败，响应保留 Run ID 并返回 `dispatch_error` 供对账。正常退出的租约结算与策略完成事件在同一事务提交。

CLI 自动对含斜杠的子 Run ID 做路径编码。写命令也接受 `--json` 传入完整请求体。

```sh
ayinos envoys
ayinos run supervisor_dag --plan '{"dag":{"nodes":[{"id":"review"},{"id":"verify"}]}}'
ayinos attach <run-id> --epoch 1 --summary '接管审查'
ayinos adopt . --to architect --goal '继续处理本地修改'
ayinos handoff <run-id> --epoch 1 --summary '转入人工检查点'
ayinos cancel <run-id> --reason '结束本轮'
```

## Sprint 1C 浏览器接口

`ayinosd` 默认在 `127.0.0.1:8780` 提供首页、`GET /api/v1/health`、`GET /api/v1/profile` 与按当前会话列出事项 ID 的 `GET /api/v1/matters`。默认构建内置占位页，`cockpit_embed` 构建嵌入 `webdist/`，仓内含可独立构建的首页。

已认证会话以 `POST /api/v1/ws-ticket` 提交以下 JSON。PTY 对应 `endpoint="pty"`，用途取 `pty.read` 或 `pty.write`。签票和兑换都复核会话主体、用途、Run、授权代次与时效。持有读取权限的观察者可兑换读票。写票在签发、兑换与每个输入帧交付前均复核当前写锁、活动租约和 writer_epoch。接管、撤权或读票发送输入会触发关闭码 1008，输入不会交付。

```json
{"endpoint":"stream","matter_id":"m","run_id":"r","purpose":"events"}
```

签发与握手都需要匹配配置的 `Origin` 和 `Sec-Fetch-Site: same-origin`。返回的 `ticket` 可在 30 秒内用于一次 `GET /api/v1/stream?ticket=...` 或对应的 `GET /api/v1/runs/{id}/pty?ticket=...` WebSocket 升级。事件连接在 101 后持续推送订阅的 Run 更新。PTY 端点接受带掩码的文本、二进制及控制帧，帧与完整消息上限均为 16 KiB，读取期限为 30 秒。完整消息在授权围栏内交给可注入的 `PTYInputSink`；默认装配尚无终端后端，已授权的写入返回关闭码 1011。装配层使用受信调度器签发的内存能力，Cockpit 读取 `__Host-ayinos`，预览读取 `__Host-ayinos-preview`；生产登录和会话签发 UI 待接入。

每次签发预览能力时分配独立的 `<preview_id>.preview.localhost`，监听 `127.0.0.1:8781`。经会话及 Run 校验后，GET/HEAD 资源请求通过 `<data-dir>/run/previews/<run_id>.sock` 发往对应 Worker。升秩或撤权取消在途请求，后续私有预览需重新签发源与凭据。发送每块响应前复核 grant epoch 与 Run 秩。代理仅转发资源所需的 Accept 头，响应按白名单重建。私有响应及其错误页附带逐 Run CSP、no-referrer 和 same-origin CORP，Worker 正文按纯文本返回。

## 离线业务状态页


`OpenStatus` 返回一个只读 HTTP handler。向它请求 `GET /status?action=<业务动作键>`，即可查看任务状态、引用事件与版本、审批人、模拟回执及验收人。页面根据 axis 已提交的决策与交付记录渲染，从 Axis 的权威绑定回读前序检索回执，并核对所绑定的引用摘要。渲染前重新裁决来源谱系。缺少权威绑定时返回 503。

`PrepareReference` 在同一个 Axis 事务提交动作、预算预留与引用绑定。Lens 记录只包含两个动作 ID，可在写入失败或数据库丢失后用 `ReplayReferenceTrace` 按准备动作 ID 补写。状态页可以在 Lens 缺失时打开。

从仓库根目录执行 `python3 ops/scripts/run_go_tests.py --module packages/web` 可重放完整示例。测试在临时目录内建立账本和 CAS，用进程内 HTTP 请求读取页面。模拟租户按 UTC 自然月给每条新消息预留一次最终回复额度；额度耗尽后保留本地消息，ACK 的 ReplyReserved 为 false。离线测试中的已核验身份由夹具提供。

示例先按 L1 白名单授权限定空间、查询与事件的本地检索，再将返回的纠错版本绑定到 L2 动作。模拟提供方按业务键持久保存回执，执行成功后由独立的验收调用登记结果。


## M4-1 离线安全验收

- 终点过滤按服务端绑定的空间和来源谱系裁决。公网模型请求体只接收 `public`，外派项目检索和卡片只接收同空间的 `public` / `project`。任何其他或缺失分级都会阻断；更正版本继承同源历史的最严分级。混合载荷遇到不可读证据时整份拒绝。检索错误返回固定诊断。状态页证据复核失败返回 503，新的引用 Trace 只保存不透明动作 ID。
- 离线外派入口按独立的 App、租户、群、空间绑定打开项目收件箱。绑定随数据库持久化；项目命令只进入项目检索，卡片生成必须有已提交的额度预留。部署接入需由可信传输层验签并选择对应入口。外派工具和执行器尚未接入。
- Lens 准入维护任务前按服务、故障类型、版本合并，同一故障间隔至少十分钟，最多三次，确认恢复后方可清除。全局滚动一小时最多八次，最多保留 256 个持续故障。维护产生的事件不能再次触发维护。配额与聚合跨进程重开保留。

通过 `python3 ops/scripts/run_go_tests.py` 执行离线回归。用例覆盖同名人物与项目、已知私人证据 ID、纠错谱系、固定错误输出、卡片与云请求体、同名服务身份、网页派发和并发故障风暴。
