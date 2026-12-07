"""SQLite WAL + FTS5 Dual-Graph state store for ayin-forge.

Tracks two coupled graphs inspired by ARTEX:
1. Work Domain Coverage Graph (D0..D5)
2. Directed Acyclic Intent Chain (M0..M5) + Verified Facts + Worker Trace Runs
"""

from __future__ import annotations

import json
import sqlite3
import subprocess
import uuid
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Iterator

VALID_INTENT_STATUSES: frozenset[str] = frozenset(
    {"queued", "ready", "running", "verifying", "verified", "blocked", "failed"}
)
VALID_FACT_TYPES: frozenset[str] = frozenset(
    {"decision", "baseline", "contract", "test_proof", "artifact", "blocker"}
)


def utc_now_iso() -> str:
    return datetime.now(timezone.utc).astimezone().isoformat(timespec="seconds")


def git_head_info(repo_path: Path) -> dict[str, Any]:
    """Read-only git metadata for display & base_commit pinning."""
    def _run(args: list[str]) -> str:
        proc = subprocess.run(
            ["git", "-C", str(repo_path), *args],
            capture_output=True,
            text=True,
            check=False,
        )
        return proc.stdout.strip() if proc.returncode == 0 else ""

    head_full = _run(["rev-parse", "HEAD"])
    head_short = _run(["rev-parse", "--short", "HEAD"])
    branch = _run(["rev-parse", "--abbrev-ref", "HEAD"])
    dirty = bool(_run(["status", "--porcelain"]))
    raw_log = _run(["log", "-n", "6", "--format=%h|%ai|%s"])
    commits: list[dict[str, str]] = []
    for line in raw_log.splitlines():
        parts = line.split("|", 2)
        if len(parts) == 3:
            commits.append({"hash": parts[0], "date": parts[1], "subject": parts[2]})
    return {
        "repo": str(repo_path),
        "branch": branch or "main",
        "head_full": head_full,
        "head_short": head_short,
        "dirty": dirty,
        "recent_commits": commits,
    }


SCHEMA_SQL = """
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;

CREATE TABLE IF NOT EXISTS domains (
    id TEXT PRIMARY KEY,
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    milestone_scope TEXT NOT NULL DEFAULT '',
    owner_paths_json TEXT NOT NULL DEFAULT '[]',
    summary TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS intents (
    id TEXT PRIMARY KEY,
    domain_id TEXT NOT NULL REFERENCES domains(id) ON DELETE RESTRICT,
    milestone TEXT NOT NULL,
    title TEXT NOT NULL,
    goal TEXT NOT NULL,
    acceptance_json TEXT NOT NULL DEFAULT '[]',
    status TEXT NOT NULL DEFAULT 'queued',
    worker_kind TEXT NOT NULL DEFAULT 'codex',
    assigned_model TEXT NOT NULL DEFAULT '',
    worktree_path TEXT NOT NULL DEFAULT '',
    branch_name TEXT NOT NULL DEFAULT '',
    base_commit TEXT NOT NULL DEFAULT '',
    contract_digest TEXT NOT NULL DEFAULT '',
    head_commit TEXT NOT NULL DEFAULT '',
    files_touched_json TEXT NOT NULL DEFAULT '[]',
    summary_fact TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS intent_deps (
    intent_id TEXT NOT NULL REFERENCES intents(id) ON DELETE CASCADE,
    depends_on_id TEXT NOT NULL REFERENCES intents(id) ON DELETE CASCADE,
    PRIMARY KEY (intent_id, depends_on_id),
    CHECK (intent_id != depends_on_id)
);

CREATE TABLE IF NOT EXISTS worker_runs (
    id TEXT PRIMARY KEY,
    intent_id TEXT NOT NULL REFERENCES intents(id) ON DELETE CASCADE,
    worker_kind TEXT NOT NULL,
    model TEXT NOT NULL DEFAULT '',
    mode TEXT NOT NULL DEFAULT 'worktree',
    pid INTEGER NOT NULL DEFAULT 0,
    worktree_path TEXT NOT NULL DEFAULT '',
    command_preview TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'running',
    exit_code INTEGER,
    started_at TEXT NOT NULL,
    finished_at TEXT NOT NULL DEFAULT '',
    diff_stat TEXT NOT NULL DEFAULT '',
    stdout_tail TEXT NOT NULL DEFAULT '',
    log_path TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS facts (
    id TEXT PRIMARY KEY,
    intent_id TEXT NOT NULL DEFAULT '',
    domain_id TEXT NOT NULL DEFAULT '',
    fact_type TEXT NOT NULL,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    evidence_ref TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS traces_fts USING fts5(
    kind,
    ref_id,
    intent_id,
    domain_id,
    title,
    body,
    tokenize='unicode61'
);

CREATE INDEX IF NOT EXISTS idx_intents_domain ON intents(domain_id);
CREATE INDEX IF NOT EXISTS idx_intents_milestone ON intents(milestone);
CREATE INDEX IF NOT EXISTS idx_runs_intent ON worker_runs(intent_id);
CREATE INDEX IF NOT EXISTS idx_facts_intent ON facts(intent_id);
"""


DEFAULT_DOMAINS: list[tuple[str, str, str, list[str], str]] = [
    (
        "D0",
        "治理、脚手架与契约",
        "M0 / M1 / M2 / M5",
        ["AGENTS.md", "docs/specs/", "docs/adr/", "ops/ayin-forge/", "docs/guide/"],
        "ARTEX 施工插件 ayin-forge、旧资产归拢台账、4 组核心结构契约与双视图文档保鲜",
    ),
    (
        "D1",
        "资产图与宿主机原语",
        "M1 / M4",
        ["registry/assets/", "ops/", "docs/architecture/consolidation-map.md"],
        "三源分治个人资产图、无 LLM 只读运维原语与 Wave 0 拆单核销",
    ),
    (
        "D2",
        "微内核控制账本",
        "M2 / M3 / M4",
        ["packages/axis/", "packages/gate/", "packages/chronos/"],
        "Go 单事务动作账本、预算锁、轻量个人多级自动审批与会话交接状态机",
    ),
    (
        "D3",
        "异构 Harness 与交接",
        "M2 / M3 / M4",
        ["packages/vessel/", "adapters/harnesses/"],
        "受限执行器适配、空环境白名单、会话交接协议与跨机能力路由边界",
    ),
    (
        "D4",
        "长期记忆与轻量溯源",
        "M2 / M3 / M4",
        ["packages/strata/", "packages/lens/"],
        "四域分库 SQLite WAL、CAS 原件编号仓、8 条超大规模不变量、纠错账本与轻量 OTel 留痕",
    ),
    (
        "D5",
        "飞书入口与极简状态页",
        "M3 / M5",
        ["adapters/feishu/", "packages/web/"],
        "离线飞书兼容入站、月配额硬账本、极简状态页与 15 分钟飞书测试租户手册",
    ),
]


DEFAULT_INTENTS: list[dict[str, Any]] = [
    {
        "id": "M0-1",
        "domain_id": "D0",
        "milestone": "M0",
        "title": "搭建 ayin-forge 施工核心与 Worktree 派发器",
        "goal": "落地 SQLite WAL 双图账本、FTS5 跨工蜂 Trace 检索、隔离 Git Worktree 派发器（codex/dsh）与 FastMCP 服务端。",
        "acceptance": [
            "SQLite WAL + FTS5 建表与循环依赖拦截单测全绿",
            "Worktree 创建/基线提交绑定/日志落盘测试通过",
            "MCP Server 工具与 ui:// 资源契约校验通过",
        ],
        "status": "running",
        "worker_kind": "planner",
        "deps": [],
        "files": ["ops/ayin-forge/store.py", "ops/ayin-forge/worker.py", "ops/ayin-forge/server.py"],
    },
    {
        "id": "M0-2",
        "domain_id": "D0",
        "milestone": "M0",
        "title": "构建 ARTEX 双图侧边栏 MCP App 并安装激活 AGY 插件",
        "goal": "使用 @modelcontextprotocol/ext-apps 打包单文件交互式双图 HTML（施工域覆盖图 × 意图推进链 + FTS5 检索 + 一键打开工作区文件），封装为 ~/.gemini/config/plugins/ayin-forge/ 插件。",
        "acceptance": [
            "esbuild 单文件打包 < 500 KiB 且兼容默认 CSP（无外部 CDN）",
            "GetAllPlugins 清单检出 ayin-forge 插件与 MCP Server",
            "右侧边栏 aux_pane 与左侧全局页均可打开 Ayin Forge 实时刷新",
        ],
        "status": "queued",
        "worker_kind": "planner",
        "deps": ["M0-1"],
        "files": ["ops/ayin-forge/ui/src/main.ts", "ops/ayin-forge/ui/build.mjs"],
    },
    {
        "id": "M1-1",
        "domain_id": "D1",
        "milestone": "M1",
        "title": "完成前项目散落组件归拢台账与权威写者盘点",
        "goal": "逐项查清 ayin-control-core、ayin-autoloop、ayin-paseo 补丁、ayinserver-status-mcp、dsh-memos-plugin、hermes-memory-rot-test 与 ~/.hermes/scripts/ 真实调用方及四类处置归属，盘清原件副本缺口。",
        "acceptance": [
            "consolidation-map.md 与迁移清册补齐全部散落组件，无匿名孤儿",
            "明确微信/Magic/MemOS 旧侧唯一权威写者与未验证媒体缺口",
        ],
        "status": "queued",
        "worker_kind": "dsh",
        "deps": ["M0-2"],
        "files": ["docs/architecture/consolidation-map.md", "registry/"],
    },
    {
        "id": "M1-2",
        "domain_id": "D2",
        "milestone": "M1",
        "title": "提取旧 ayin-control-core 257 项核心行为移植基线",
        "goal": "只读分析 /home/ayin/Current_Works/coworking/ayin-control-core 的状态机、动作派发锁、未知费用冻结、幂等冲突与验收规则，固化为可重放行为基线用例。",
        "acceptance": [
            "产出一份机器可重放的核心状态迁移与动作幂等样例集",
            "零修改旧仓库或生产服务",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M0-2"],
        "files": ["docs/specs/", "tests/"],
    },
    {
        "id": "M2-1",
        "domain_id": "D0",
        "milestone": "M2",
        "title": "冻结 4 组最小跨域结构契约（docs/specs/）",
        "goal": "写死授权与轻量多级审批/动作账本、会话交接协议、通用感知事件与 8 条超大规模不变量、四域分库与版本化恢复清单，仅锁定结构骨架不堆繁琐安全补丁。",
        "acceptance": [
            "4 份规范文档与 JSON Schema 落盘 docs/specs/",
            "覆盖全部 8 条超大规模不可逆不变量与轻量多级审批扩展位",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M1-1", "M1-2"],
        "files": ["docs/specs/"],
    },
    {
        "id": "M2-2",
        "domain_id": "D0",
        "milestone": "M2",
        "title": "建立跨语言（Go/Python/TS）契约合成样例与自动门禁",
        "goal": "构造重复提交、异载荷冲突、迟到纠错、原件四档回执与遗忘水位合成样例，并接入脱敏、死链与文档一致性校验脚本。",
        "acceptance": [
            "Go 与 Python 对同一组合成样例产出完全一致的状态/错误分类",
            "一键校验脚本（Schema + 脱敏 + 链接 + 文档新鲜度）全绿",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M2-1"],
        "files": ["tests/conformance/", "ops/"],
    },
    {
        "id": "M3-1",
        "domain_id": "D2",
        "milestone": "M3",
        "title": "实现 Go 微内核控制账本（axis / gate / chronos 骨架）",
        "goal": "以独立 SQLite WAL 实现单事务动作账本（action_id/预算冻结/unknown 对账）、轻量个人多级自动审批（L0/L1/L2）与基础会话交接状态机。",
        "acceptance": [
            "通过 M1-2 提取的全部核心行为基线重放测试",
            "go vet 与 go test -race 全绿",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M2-2"],
        "files": ["packages/axis/", "packages/gate/"],
    },
    {
        "id": "M3-2",
        "domain_id": "D4",
        "milestone": "M3",
        "title": "实现 strata 本地热库、CAS 原件编号仓与 lens 留痕",
        "goal": "以独立 SQLite WAL 落盘通用事件信封、本地 CAS 对象目录（四档回执）、版本绑定人工纠错与 FTS5 确定性检索，并建立独立 lens 留痕库。",
        "acceptance": [
            "支持带合成原件与人工纠错的记录写入、查询与版本追踪",
            "原件缺失/已验字节状态可精确区分",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M2-2"],
        "files": ["packages/strata/", "packages/lens/"],
    },
    {
        "id": "M3-3",
        "domain_id": "D5",
        "milestone": "M3",
        "title": "贯通垂直业务核心闭环（离线飞书入站 + 受限适配器 + 极简状态页）",
        "goal": "串起离线飞书入站（持久化 ACK + 去重 + 月配额账本）→ axis 记账 → 1 个受限适配器 → strata 检索与纠错 → 多级审批/验收 → 可查回执模拟动作 → 极简 Web 状态页。",
        "acceptance": [
            "一条端到端业务闭环隔离运行全绿，可在 Web 状态页查看引用版本、审批人与动作回执",
            "零触碰宿主机现役服务与生产端口",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M3-1", "M3-2"],
        "files": ["packages/vessel/", "adapters/feishu/", "packages/web/"],
    },
    {
        "id": "M4-1",
        "domain_id": "D3",
        "milestone": "M4",
        "title": "独立新上下文统一安全对抗加固（防上下文污染）",
        "goal": "在业务闭环跑通后，集中补齐 Tier-0 终点四出口拦截、AI 冒充本人验收拦截、外派群资源隔离、网页间接越权降级与故障风暴聚合限流。",
        "acceptance": [
            "同名人/同项目/合成私密标记在四条出口路径 0 泄漏",
            "服务身份冒充人类验收、外部群越权、故障洪峰均被确定性拦截",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M3-3"],
        "files": ["packages/gate/", "packages/lens/", "tests/"],
    },
    {
        "id": "M4-2",
        "domain_id": "D4",
        "milestone": "M4",
        "title": "全套断电、热切、满盘与空目录灾备恢复实战演练",
        "goal": "实测丢回执重启对账、脏文件+后台进程热切交接、长读+回填+Trace 洪峰限盘保审批、对象发布中断/坏原件/旧快照防复活及空目录完整恢复。",
        "acceptance": [
            "从空目录独立恢复整条垂直闭环，已删数据不可读、未知动作不重发",
            "实测记录恢复耗时、内存峰值与控制盘预留指标",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M4-1"],
        "files": ["tests/", "ops/"],
    },
    {
        "id": "M5-1",
        "domain_id": "D0",
        "milestone": "M5",
        "title": "独立终审审计 + 飞书 15 分钟接入手册 + 拆单 Wave 0 确认单",
        "goal": "由独立审计 Worker 对全量 Diff 做代码/安全终审，产出《飞书测试租户 15 分钟配置手册》与三张拆单确认单（安全止血 / 核销 Restic 后空间回收 / 记忆切流预检）。",
        "acceptance": [
            "全仓测试、脱敏、死链与双视图文档一致性门禁 100% 通过",
            "人类交付包与验证证据完整落盘并同步更新 docs/guide/README.md",
        ],
        "status": "queued",
        "worker_kind": "codex",
        "deps": ["M4-2"],
        "files": ["docs/guide/", "docs/project/status.md", "CHANGELOG.md"],
    },
]


DEFAULT_FACTS: list[dict[str, str]] = [
    {
        "intent_id": "M0-1",
        "domain_id": "D0",
        "fact_type": "decision",
        "title": "Phase 0.5 全部 7 项 ADR 与三轮 GPTAstra 复审已冻结",
        "body": "确立 D 起步→A 演进超大规模记忆（8 条不变量）、SQLite 四域分库、现役 Authelia(4.39.28-touch3) + 成熟多级自动审批轻量个人鉴权、以及 M0 插件先行→M3 业务闭环→M4 统一安全加固节奏。",
        "evidence_ref": "docs/project/status.md",
    },
    {
        "intent_id": "M0-1",
        "domain_id": "D1",
        "fact_type": "baseline",
        "title": "宿主机真实资源红线（2026-12-07 实测）",
        "body": "ayin-server 45 GiB RAM / RTX 5060 Ti 16 GB VRAM / 根分区剩余 ~207 GiB（距 85% 告警线约 65 GiB）；authelia 4.39.28-touch3 占 23.4 MiB；全程隔离开发零触碰现役服务。",
        "evidence_ref": "docs/project/environment-baseline.md",
    },
]


@dataclass
class ForgeStore:
    db_path: Path
    repo_path: Path

    def __post_init__(self) -> None:
        self.db_path.parent.mkdir(parents=True, exist_ok=True)
        with self._connect() as conn:
            conn.executescript(SCHEMA_SQL)

    @contextmanager
    def _connect(self) -> Iterator[sqlite3.Connection]:
        conn = sqlite3.connect(str(self.db_path), timeout=5.0)
        conn.row_factory = sqlite3.Row
        conn.execute("PRAGMA foreign_keys = ON;")
        try:
            yield conn
            conn.commit()
        except Exception:
            conn.rollback()
            raise
        finally:
            conn.close()

    def seed_v01_if_empty(self) -> bool:
        """Seed AyinOS v0.1 domains, intent DAG, and Phase 0.5 facts if DB is empty."""
        now = utc_now_iso()
        with self._connect() as conn:
            count = conn.execute("SELECT COUNT(*) FROM domains").fetchone()[0]
            if count > 0:
                return False

            for code, name, scope, paths, summary in DEFAULT_DOMAINS:
                conn.execute(
                    """
                    INSERT INTO domains (id, code, name, milestone_scope, owner_paths_json, summary, updated_at)
                    VALUES (?, ?, ?, ?, ?, ?, ?)
                    """,
                    (code, code, name, scope, json.dumps(paths, ensure_ascii=False), summary, now),
                )

            git_info = git_head_info(self.repo_path)
            base_commit = git_info.get("head_short", "")

            for item in DEFAULT_INTENTS:
                conn.execute(
                    """
                    INSERT INTO intents (
                        id, domain_id, milestone, title, goal, acceptance_json, status,
                        worker_kind, base_commit, files_touched_json, created_at, updated_at
                    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        item["id"],
                        item["domain_id"],
                        item["milestone"],
                        item["title"],
                        item["goal"],
                        json.dumps(item["acceptance"], ensure_ascii=False),
                        item["status"],
                        item["worker_kind"],
                        base_commit,
                        json.dumps(item["files"], ensure_ascii=False),
                        now,
                        now,
                    ),
                )

            for item in DEFAULT_INTENTS:
                for dep_id in item["deps"]:
                    conn.execute(
                        "INSERT INTO intent_deps (intent_id, depends_on_id) VALUES (?, ?)",
                        (item["id"], dep_id),
                    )

            for fact in DEFAULT_FACTS:
                fact_id = f"F-{uuid.uuid4().hex[:8]}"
                conn.execute(
                    """
                    INSERT INTO facts (id, intent_id, domain_id, fact_type, title, body, evidence_ref, created_at)
                    VALUES (?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        fact_id,
                        fact["intent_id"],
                        fact["domain_id"],
                        fact["fact_type"],
                        fact["title"],
                        fact["body"],
                        fact["evidence_ref"],
                        now,
                    ),
                )
                conn.execute(
                    """
                    INSERT INTO traces_fts (kind, ref_id, intent_id, domain_id, title, body)
                    VALUES ('fact', ?, ?, ?, ?, ?)
                    """,
                    (fact_id, fact["intent_id"], fact["domain_id"], fact["title"], fact["body"]),
                )

            self._recompute_ready_states(conn, now)
            return True

    def _has_cycle(self, conn: sqlite3.Connection, intent_id: str, new_deps: list[str]) -> bool:
        """Return True if adding edges intent_id -> dep creates a cycle."""
        adj: dict[str, list[str]] = {}
        for row in conn.execute("SELECT intent_id, depends_on_id FROM intent_deps"):
            adj.setdefault(row["intent_id"], []).append(row["depends_on_id"])
        adj[intent_id] = list(new_deps)

        visited: set[str] = set()
        stack: list[str] = list(new_deps)
        while stack:
            cur = stack.pop()
            if cur == intent_id:
                return True
            if cur in visited:
                continue
            visited.add(cur)
            stack.extend(adj.get(cur, []))
        return False

    def _recompute_ready_states(self, conn: sqlite3.Connection, now: str) -> None:
        """Promote queued intents whose dependencies are all verified to ready (and vice versa)."""
        statuses: dict[str, str] = {
            r["id"]: r["status"] for r in conn.execute("SELECT id, status FROM intents")
        }
        deps_map: dict[str, list[str]] = {k: [] for k in statuses}
        for r in conn.execute("SELECT intent_id, depends_on_id FROM intent_deps"):
            deps_map.setdefault(r["intent_id"], []).append(r["depends_on_id"])

        for iid, cur_status in statuses.items():
            if cur_status not in ("queued", "ready"):
                continue
            deps = deps_map.get(iid, [])
            all_done = all(statuses.get(d) == "verified" for d in deps)
            desired = "ready" if all_done else "queued"
            if desired != cur_status:
                conn.execute(
                    "UPDATE intents SET status = ?, updated_at = ? WHERE id = ?",
                    (desired, now, iid),
                )

    def upsert_intent(
        self,
        *,
        intent_id: str,
        domain_id: str,
        milestone: str,
        title: str,
        goal: str,
        acceptance: list[str] | None = None,
        depends_on: list[str] | None = None,
        status: str | None = None,
        worker_kind: str = "codex",
        files_touched: list[str] | None = None,
        summary_fact: str | None = None,
        head_commit: str | None = None,
    ) -> dict[str, Any]:
        if status is not None and status not in VALID_INTENT_STATUSES:
            raise ValueError(f"Invalid status: {status}")
        now = utc_now_iso()
        with self._connect() as conn:
            existing = conn.execute("SELECT * FROM intents WHERE id = ?", (intent_id,)).fetchone()
            if depends_on is not None and self._has_cycle(conn, intent_id, depends_on):
                raise ValueError(f"Dependency cycle detected for intent {intent_id}")

            if existing is None:
                git_info = git_head_info(self.repo_path)
                conn.execute(
                    """
                    INSERT INTO intents (
                        id, domain_id, milestone, title, goal, acceptance_json, status,
                        worker_kind, base_commit, head_commit, files_touched_json, summary_fact,
                        created_at, updated_at
                    ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                    (
                        intent_id,
                        domain_id,
                        milestone,
                        title,
                        goal,
                        json.dumps(acceptance or [], ensure_ascii=False),
                        status or "queued",
                        worker_kind,
                        git_info.get("head_short", ""),
                        head_commit or "",
                        json.dumps(files_touched or [], ensure_ascii=False),
                        summary_fact or "",
                        now,
                        now,
                    ),
                )
            else:
                conn.execute(
                    """
                    UPDATE intents SET
                        domain_id = ?, milestone = ?, title = ?, goal = ?,
                        acceptance_json = ?, status = ?, worker_kind = ?,
                        head_commit = ?, files_touched_json = ?, summary_fact = ?, updated_at = ?
                    WHERE id = ?
                    """,
                    (
                        domain_id,
                        milestone,
                        title,
                        goal,
                        json.dumps(
                            acceptance if acceptance is not None else json.loads(existing["acceptance_json"]),
                            ensure_ascii=False,
                        ),
                        status if status is not None else existing["status"],
                        worker_kind or existing["worker_kind"],
                        head_commit if head_commit is not None else existing["head_commit"],
                        json.dumps(
                            files_touched if files_touched is not None else json.loads(existing["files_touched_json"]),
                            ensure_ascii=False,
                        ),
                        summary_fact if summary_fact is not None else existing["summary_fact"],
                        now,
                        intent_id,
                    ),
                )

            if depends_on is not None:
                conn.execute("DELETE FROM intent_deps WHERE intent_id = ?", (intent_id,))
                for dep_id in depends_on:
                    conn.execute(
                        "INSERT INTO intent_deps (intent_id, depends_on_id) VALUES (?, ?)",
                        (intent_id, dep_id),
                    )

            self._recompute_ready_states(conn, now)
        return self.get_intent_detail(intent_id)

    def set_intent_status(
        self,
        intent_id: str,
        status: str,
        *,
        summary_fact: str | None = None,
        head_commit: str | None = None,
        files_touched: list[str] | None = None,
    ) -> dict[str, Any]:
        if status not in VALID_INTENT_STATUSES:
            raise ValueError(f"Invalid status: {status}")
        now = utc_now_iso()
        with self._connect() as conn:
            row = conn.execute("SELECT * FROM intents WHERE id = ?", (intent_id,)).fetchone()
            if row is None:
                raise KeyError(f"Unknown intent: {intent_id}")
            conn.execute(
                """
                UPDATE intents
                SET status = ?,
                    summary_fact = COALESCE(?, summary_fact),
                    head_commit = COALESCE(?, head_commit),
                    files_touched_json = COALESCE(?, files_touched_json),
                    updated_at = ?
                WHERE id = ?
                """,
                (
                    status,
                    summary_fact,
                    head_commit,
                    json.dumps(files_touched, ensure_ascii=False) if files_touched is not None else None,
                    now,
                    intent_id,
                ),
            )
            self._recompute_ready_states(conn, now)
        return self.get_intent_detail(intent_id)

    def record_fact(
        self,
        *,
        title: str,
        body: str,
        fact_type: str = "artifact",
        intent_id: str = "",
        domain_id: str = "",
        evidence_ref: str = "",
    ) -> dict[str, Any]:
        if fact_type not in VALID_FACT_TYPES:
            raise ValueError(f"Invalid fact_type: {fact_type}")
        fact_id = f"F-{uuid.uuid4().hex[:8]}"
        now = utc_now_iso()
        with self._connect() as conn:
            if intent_id and not domain_id:
                row = conn.execute("SELECT domain_id FROM intents WHERE id = ?", (intent_id,)).fetchone()
                if row is not None:
                    domain_id = str(row["domain_id"])
            conn.execute(
                """
                INSERT INTO facts (id, intent_id, domain_id, fact_type, title, body, evidence_ref, created_at)
                VALUES (?, ?, ?, ?, ?, ?, ?, ?)
                """,
                (fact_id, intent_id, domain_id, fact_type, title, body, evidence_ref, now),
            )
            conn.execute(
                """
                INSERT INTO traces_fts (kind, ref_id, intent_id, domain_id, title, body)
                VALUES ('fact', ?, ?, ?, ?, ?)
                """,
                (fact_id, intent_id, domain_id, title, f"{body}\n{evidence_ref}".strip()),
            )
        return {
            "id": fact_id,
            "intent_id": intent_id,
            "domain_id": domain_id,
            "fact_type": fact_type,
            "title": title,
            "body": body,
            "evidence_ref": evidence_ref,
            "created_at": now,
        }

    def create_worker_run(
        self,
        *,
        run_id: str,
        intent_id: str,
        worker_kind: str,
        model: str,
        mode: str,
        pid: int,
        worktree_path: str,
        branch_name: str,
        base_commit: str,
        command_preview: str,
        log_path: str,
    ) -> None:
        now = utc_now_iso()
        with self._connect() as conn:
            conn.execute(
                """
                INSERT INTO worker_runs (
                    id, intent_id, worker_kind, model, mode, pid, worktree_path,
                    command_preview, status, started_at, log_path
                ) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'running', ?, ?)
                """,
                (run_id, intent_id, worker_kind, model, mode, pid, worktree_path, command_preview, now, log_path),
            )
            conn.execute(
                """
                UPDATE intents
                SET status = 'running', worker_kind = ?, assigned_model = ?,
                    worktree_path = ?, branch_name = ?, base_commit = ?, updated_at = ?
                WHERE id = ?
                """,
                (worker_kind, model, worktree_path, branch_name, base_commit, now, intent_id),
            )

    def finish_worker_run(
        self,
        *,
        run_id: str,
        exit_code: int,
        diff_stat: str,
        stdout_tail: str,
        full_trace_text: str,
        head_commit: str = "",
    ) -> None:
        now = utc_now_iso()
        run_status = "completed" if exit_code == 0 else "failed"
        with self._connect() as conn:
            row = conn.execute("SELECT intent_id, worker_kind FROM worker_runs WHERE id = ?", (run_id,)).fetchone()
            if row is None:
                return
            intent_id = str(row["intent_id"])
            intent_row = conn.execute("SELECT domain_id, title FROM intents WHERE id = ?", (intent_id,)).fetchone()
            domain_id = str(intent_row["domain_id"]) if intent_row else ""
            title = f"[{row['worker_kind']}] {intent_row['title']}" if intent_row else run_id

            conn.execute(
                """
                UPDATE worker_runs
                SET status = ?, exit_code = ?, finished_at = ?, diff_stat = ?, stdout_tail = ?
                WHERE id = ?
                """,
                (run_status, exit_code, now, diff_stat, stdout_tail, run_id),
            )
            next_intent_status = "verifying" if exit_code == 0 else "failed"
            conn.execute(
                """
                UPDATE intents
                SET status = ?, head_commit = CASE WHEN ? != '' THEN ? ELSE head_commit END, updated_at = ?
                WHERE id = ? AND status = 'running'
                """,
                (next_intent_status, head_commit, head_commit, now, intent_id),
            )
            conn.execute(
                """
                INSERT INTO traces_fts (kind, ref_id, intent_id, domain_id, title, body)
                VALUES ('worker_run', ?, ?, ?, ?, ?)
                """,
                (run_id, intent_id, domain_id, title, full_trace_text[:24000]),
            )

    def search_traces(self, query: str, limit: int = 15) -> list[dict[str, Any]]:
        clean_q = query.strip()
        if not clean_q:
            return []
        safe_limit = max(1, min(limit, 50))
        with self._connect() as conn:
            try:
                rows = conn.execute(
                    """
                    SELECT kind, ref_id, intent_id, domain_id, title,
                           snippet(traces_fts, 5, '«', '»', '…', 24) AS excerpt
                    FROM traces_fts
                    WHERE traces_fts MATCH ?
                    ORDER BY bm25(traces_fts)
                    LIMIT ?
                    """,
                    (clean_q, safe_limit),
                ).fetchall()
            except sqlite3.OperationalError:
                like = f"%{clean_q}%"
                rows = conn.execute(
                    """
                    SELECT kind, ref_id, intent_id, domain_id, title, substr(body, 1, 220) AS excerpt
                    FROM traces_fts
                    WHERE title LIKE ? OR body LIKE ?
                    LIMIT ?
                    """,
                    (like, like, safe_limit),
                ).fetchall()
        return [dict(r) for r in rows]

    def get_intent_detail(self, intent_id: str) -> dict[str, Any]:
        with self._connect() as conn:
            row = conn.execute("SELECT * FROM intents WHERE id = ?", (intent_id,)).fetchone()
            if row is None:
                raise KeyError(f"Unknown intent: {intent_id}")
            deps = [
                r["depends_on_id"]
                for r in conn.execute("SELECT depends_on_id FROM intent_deps WHERE intent_id = ?", (intent_id,))
            ]
            dependents = [
                r["intent_id"]
                for r in conn.execute("SELECT intent_id FROM intent_deps WHERE depends_on_id = ?", (intent_id,))
            ]
            runs = [
                dict(r)
                for r in conn.execute(
                    "SELECT * FROM worker_runs WHERE intent_id = ? ORDER BY started_at DESC LIMIT 8",
                    (intent_id,),
                )
            ]
            facts = [
                dict(r)
                for r in conn.execute(
                    "SELECT * FROM facts WHERE intent_id = ? ORDER BY created_at DESC LIMIT 12",
                    (intent_id,),
                )
            ]
        data = dict(row)
        data["acceptance"] = json.loads(data.pop("acceptance_json"))
        data["files_touched"] = json.loads(data.pop("files_touched_json"))
        data["depends_on"] = deps
        data["dependents"] = dependents
        data["runs"] = runs
        data["facts"] = facts
        return data

    def get_snapshot(
        self,
        *,
        domain_id: str | None = None,
        milestone: str | None = None,
    ) -> dict[str, Any]:
        with self._connect() as conn:
            domains_raw = [dict(r) for r in conn.execute("SELECT * FROM domains ORDER BY id")]
            intents_raw = [dict(r) for r in conn.execute("SELECT * FROM intents ORDER BY milestone, id")]
            edges = [
                {"from": r["depends_on_id"], "to": r["intent_id"]}
                for r in conn.execute("SELECT intent_id, depends_on_id FROM intent_deps")
            ]
            facts = [
                dict(r)
                for r in conn.execute("SELECT * FROM facts ORDER BY created_at DESC LIMIT 20")
            ]
            runs = [
                dict(r)
                for r in conn.execute(
                    """
                    SELECT id, intent_id, worker_kind, model, status, exit_code,
                           started_at, finished_at, diff_stat
                    FROM worker_runs
                    ORDER BY started_at DESC LIMIT 15
                    """
                )
            ]

        intents: list[dict[str, Any]] = []
        domain_counts: dict[str, dict[str, int]] = {}
        status_totals: dict[str, int] = {k: 0 for k in VALID_INTENT_STATUSES}
        for r in intents_raw:
            item = dict(r)
            item["acceptance"] = json.loads(item.pop("acceptance_json"))
            item["files_touched"] = json.loads(item.pop("files_touched_json"))
            item["depends_on"] = [e["from"] for e in edges if e["to"] == item["id"]]
            status_totals[item["status"]] = status_totals.get(item["status"], 0) + 1
            dc = domain_counts.setdefault(
                item["domain_id"], {"total": 0, "verified": 0, "running": 0, "ready": 0, "blocked": 0}
            )
            dc["total"] += 1
            if item["status"] in dc:
                dc[item["status"]] += 1
            if domain_id and item["domain_id"] != domain_id:
                continue
            if milestone and item["milestone"] != milestone:
                continue
            intents.append(item)

        domains: list[dict[str, Any]] = []
        for d in domains_raw:
            dc = domain_counts.get(d["id"], {"total": 0, "verified": 0, "running": 0, "ready": 0, "blocked": 0})
            pct = int(round((dc["verified"] / dc["total"]) * 100)) if dc["total"] else 0
            domains.append(
                {
                    "id": d["id"],
                    "code": d["code"],
                    "name": d["name"],
                    "milestone_scope": d["milestone_scope"],
                    "owner_paths": json.loads(d["owner_paths_json"]),
                    "summary": d["summary"],
                    "counts": dc,
                    "progress_pct": pct,
                }
            )

        return {
            "generated_at": utc_now_iso(),
            "repo": git_head_info(self.repo_path),
            "summary": {
                "total_intents": len(intents_raw),
                "verified": status_totals.get("verified", 0),
                "running": status_totals.get("running", 0),
                "ready": status_totals.get("ready", 0),
                "verifying": status_totals.get("verifying", 0),
                "blocked": status_totals.get("blocked", 0) + status_totals.get("failed", 0),
                "total_facts": len(facts),
            },
            "filters": {"domain_id": domain_id or "", "milestone": milestone or ""},
            "domains": domains,
            "intents": intents,
            "edges": edges,
            "recent_facts": facts,
            "recent_runs": runs,
        }

    def get_planner_brief(self) -> dict[str, Any]:
        """Ultra-compact view designed to keep Planner context clean and small."""
        snap = self.get_snapshot()
        return {
            "head": snap["repo"]["head_short"],
            "branch": snap["repo"]["branch"],
            "summary": snap["summary"],
            "ready_intents": [
                {"id": i["id"], "domain": i["domain_id"], "milestone": i["milestone"], "title": i["title"], "worker": i["worker_kind"]}
                for i in snap["intents"]
                if i["status"] == "ready"
            ],
            "running_or_verifying": [
                {"id": i["id"], "status": i["status"], "title": i["title"], "worktree": i["worktree_path"]}
                for i in snap["intents"]
                if i["status"] in ("running", "verifying")
            ],
            "blocked_or_failed": [
                {"id": i["id"], "status": i["status"], "title": i["title"], "summary_fact": i["summary_fact"]}
                for i in snap["intents"]
                if i["status"] in ("blocked", "failed")
            ],
            "latest_facts": [
                {"id": f["id"], "intent": f["intent_id"], "type": f["fact_type"], "title": f["title"]}
                for f in snap["recent_facts"][:8]
            ],
        }
