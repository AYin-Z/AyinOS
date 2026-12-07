import {
  App,
  applyDocumentTheme,
  applyHostStyleVariables,
} from '@modelcontextprotocol/ext-apps';
import { z } from 'zod';

interface DomainSummary {
  id: string;
  code: string;
  name: string;
  milestone_scope: string;
  owner_paths: string[];
  summary: string;
  counts: {
    total: number;
    verified: number;
    running: number;
    ready: number;
    blocked: number;
  };
  progress_pct: number;
}

interface IntentItem {
  id: string;
  domain_id: string;
  milestone: string;
  title: string;
  goal: string;
  acceptance: string[];
  status: string;
  worker_kind: string;
  assigned_model: string;
  worktree_path: string;
  branch_name: string;
  base_commit: string;
  head_commit: string;
  files_touched: string[];
  summary_fact: string;
  depends_on: string[];
  updated_at: string;
}

interface WorkerRun {
  id: string;
  intent_id: string;
  worker_kind: string;
  model: string;
  status: string;
  exit_code: number | null;
  started_at: string;
  finished_at: string;
  diff_stat: string;
  stdout_tail?: string;
  pid_alive?: boolean;
}

interface FactItem {
  id: string;
  intent_id: string;
  domain_id: string;
  fact_type: string;
  title: string;
  body: string;
  evidence_ref: string;
  created_at: string;
}

interface IntentDetail extends IntentItem {
  dependents: string[];
  runs: WorkerRun[];
  facts: FactItem[];
}

interface ForgeSnapshot {
  generated_at: string;
  repo: {
    repo: string;
    branch: string;
    head_short: string;
    dirty: boolean;
    recent_commits: Array<{ hash: string; date: string; subject: string }>;
  };
  summary: {
    total_intents: number;
    verified: number;
    running: number;
    ready: number;
    verifying: number;
    blocked: number;
    total_facts: number;
  };
  domains: DomainSummary[];
  intents: IntentItem[];
  edges: Array<{ from: string; to: string }>;
  recent_facts: FactItem[];
  recent_runs: WorkerRun[];
  selected_intent_id?: string;
}

interface SearchHit {
  kind: string;
  ref_id: string;
  intent_id: string;
  domain_id: string;
  title: string;
  excerpt: string;
}

type ActiveTab = 'graph' | 'activity' | 'search';

const app = new App({ name: 'Ayin Forge', version: '0.1.0' }, {});

let snapshot: ForgeSnapshot | null = null;
let selectedDomain: string | null = null;
let selectedIntentId: string | null = null;
let selectedDetail: IntentDetail | null = null;
let activeTab: ActiveTab = 'graph';
let searchQuery = '';
let searchHits: SearchHit[] = [];
let autoPoll = false;
let pollTimer: number | null = null;
let toastMsg = '';
let toastTimer: number | null = null;

const STATUS_LABEL: Record<string, string> = {
  verified: '已验收',
  running: '施工中',
  verifying: '待验收',
  ready: '就绪',
  queued: '排队',
  blocked: '阻塞',
  failed: '失败',
};

function esc(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;');
}

function statusPillClass(status: string): string {
  if (status === 'verified') return 'pill ok';
  if (status === 'running') return 'pill run';
  if (status === 'verifying' || status === 'ready') return 'pill warn';
  if (status === 'blocked' || status === 'failed') return 'pill err';
  return 'pill';
}

function showToast(msg: string): void {
  toastMsg = msg;
  if (toastTimer !== null) window.clearTimeout(toastTimer);
  toastTimer = window.setTimeout(() => {
    toastMsg = '';
    render();
  }, 2600);
  render();
}

function canSendMessage(): boolean {
  const caps = app.getHostCapabilities();
  return Boolean(caps && 'message' in caps && caps.message);
}

async function openWorkspaceFile(relOrAbsPath: string): Promise<void> {
  if (!snapshot) return;
  const trimmed = relOrAbsPath.replace(/\/$/, '');
  const fullPath = trimmed.startsWith('/') ? trimmed : `${snapshot.repo.repo}/${trimmed}`;
  const uri = `file://${fullPath}`;
  try {
    const req = {
      method: 'com.google.antigravity/toggle-aux-pane',
      params: { tabType: 'fileView', uri },
    } as unknown as Parameters<typeof app.request>[0];
    const res = await app.request(
      req,
      z.object({ isError: z.boolean().optional() }).passthrough(),
    );
    if (res.isError) {
      showToast(`当前视图不支持侧边打开文件: ${trimmed}`);
    }
  } catch {
    showToast(`请在工作区查看: ${trimmed}`);
  }
}

async function fetchSnapshot(): Promise<void> {
  try {
    const result = await app.callServerTool({
      name: 'forge_ui_snapshot',
      arguments: {},
    });
    const sc = result.structuredContent as ForgeSnapshot | undefined;
    if (sc && Array.isArray(sc.domains)) {
      snapshot = sc;
      if (selectedIntentId) {
        await fetchIntentDetail(selectedIntentId, false);
      }
      render();
    }
  } catch (err) {
    showToast(`刷新失败: ${err instanceof Error ? err.message : String(err)}`);
  }
}

async function fetchIntentDetail(intentId: string, doRender = true): Promise<void> {
  selectedIntentId = intentId;
  try {
    const result = await app.callServerTool({
      name: 'forge_ui_intent_detail',
      arguments: { intent_id: intentId },
    });
    const sc = result.structuredContent as IntentDetail | undefined;
    if (sc && sc.id) {
      selectedDetail = sc;
    }
  } catch {
    selectedDetail = null;
  }
  if (doRender) render();
}

async function runSearch(query: string): Promise<void> {
  searchQuery = query;
  if (!query.trim()) {
    searchHits = [];
    render();
    return;
  }
  try {
    const result = await app.callServerTool({
      name: 'forge_ui_search',
      arguments: { query, limit: 24 },
    });
    const sc = result.structuredContent as { hits?: SearchHit[] } | undefined;
    searchHits = sc?.hits ?? [];
    activeTab = 'search';
    render();
  } catch (err) {
    showToast(`检索失败: ${err instanceof Error ? err.message : String(err)}`);
  }
}

async function updateStatus(intentId: string, status: string): Promise<void> {
  try {
    const result = await app.callServerTool({
      name: 'forge_ui_set_status',
      arguments: { intent_id: intentId, status },
    });
    const sc = result.structuredContent as { detail?: IntentDetail; snapshot?: ForgeSnapshot } | undefined;
    if (sc?.snapshot) snapshot = sc.snapshot;
    if (sc?.detail) selectedDetail = sc.detail;
    showToast(`${intentId} 已切换为 ${STATUS_LABEL[status] ?? status}`);
  } catch (err) {
    showToast(`更新失败: ${err instanceof Error ? err.message : String(err)}`);
  }
}

async function askPlannerAdvance(intent: IntentDetail): Promise<void> {
  if (!canSendMessage()) return;
  try {
    await app.sendMessage({
      role: 'user',
      content: [
        {
          type: 'text',
          text: `请在 Ayin Forge 中推进意图 ${intent.id}（${intent.title}，域 ${intent.domain_id}），完成后更新意图状态并刷新看板。`,
        },
      ],
    });
    showToast(`已通知 Planner 推进 ${intent.id}`);
  } catch (err) {
    showToast(`发送失败: ${err instanceof Error ? err.message : String(err)}`);
  }
}

function toggleAutoPoll(): void {
  autoPoll = !autoPoll;
  if (pollTimer !== null) {
    window.clearInterval(pollTimer);
    pollTimer = null;
  }
  if (autoPoll) {
    pollTimer = window.setInterval(() => {
      void fetchSnapshot();
    }, 5000);
  }
  render();
}

function renderSvgDag(snap: ForgeSnapshot): string {
  const milestones = Array.from(new Set(snap.intents.map((i) => i.milestone))).sort();
  const colW = 204;
  const colGap = 36;
  const nodeW = 190;
  const nodeH = 66;
  const rowGap = 16;
  const padX = 16;
  const padTop = 34;

  const byCol = new Map<string, IntentItem[]>();
  for (const m of milestones) byCol.set(m, []);
  for (const item of snap.intents) {
    byCol.get(item.milestone)?.push(item);
  }

  let maxRows = 1;
  for (const list of byCol.values()) {
    if (list.length > maxRows) maxRows = list.length;
  }

  const pos = new Map<string, { x: number; y: number }>();
  milestones.forEach((m, colIdx) => {
    const items = byCol.get(m) ?? [];
    items.forEach((item, rowIdx) => {
      const x = padX + colIdx * (colW + colGap);
      const y = padTop + rowIdx * (nodeH + rowGap);
      pos.set(item.id, { x, y });
    });
  });

  const svgW = Math.max(620, padX * 2 + milestones.length * colW + Math.max(0, milestones.length - 1) * colGap);
  const svgH = Math.max(220, padTop + maxRows * (nodeH + rowGap) + 12);

  const relatedSet = new Set<string>();
  if (selectedIntentId) {
    relatedSet.add(selectedIntentId);
    for (const e of snap.edges) {
      if (e.from === selectedIntentId || e.to === selectedIntentId) {
        relatedSet.add(e.from);
        relatedSet.add(e.to);
      }
    }
  }

  const colHeaders = milestones
    .map((m, idx) => {
      const x = padX + idx * (colW + colGap) + 4;
      return `<text class="dag-col-label" x="${x}" y="18">${esc(m)}</text>`;
    })
    .join('');

  const edgeSvg = snap.edges
    .map((e) => {
      const p1 = pos.get(e.from);
      const p2 = pos.get(e.to);
      if (!p1 || !p2) return '';
      const x1 = p1.x + nodeW;
      const y1 = p1.y + nodeH / 2;
      const x2 = p2.x;
      const y2 = p2.y + nodeH / 2;
      const dx = Math.max(24, (x2 - x1) * 0.5);
      const hi = selectedIntentId && (e.from === selectedIntentId || e.to === selectedIntentId);
      return `<path class="dag-edge${hi ? ' highlight' : ''}" d="M ${x1} ${y1} C ${x1 + dx} ${y1}, ${x2 - dx} ${y2}, ${x2} ${y2}" marker-end="url(#arrow)" />`;
    })
    .join('');

  const nodeSvg = snap.intents
    .map((item) => {
      const p = pos.get(item.id);
      if (!p) return '';
      const isSelected = item.id === selectedIntentId;
      const dimmed =
        (selectedDomain && item.domain_id !== selectedDomain) ||
        (selectedIntentId && !relatedSet.has(item.id) && !selectedDomain);
      const shortTitle = item.title.length > 15 ? `${item.title.slice(0, 14)}…` : item.title;
      const label = STATUS_LABEL[item.status] ?? item.status;
      return `
        <g class="dag-node status-${esc(item.status)}${isSelected ? ' selected' : ''}${dimmed ? ' dimmed' : ''}" data-intent-id="${esc(item.id)}" transform="translate(${p.x}, ${p.y})">
          <rect class="dag-node-rect" width="${nodeW}" height="${nodeH}" />
          <rect class="dag-node-stripe" x="0" y="0" width="5" height="${nodeH}" rx="2" />
          <text class="dag-id" x="12" y="18">${esc(item.id)} · ${esc(item.domain_id)}</text>
          <text class="dag-sub" x="${nodeW - 10}" y="18" text-anchor="end">${esc(label)}</text>
          <text class="dag-title" x="12" y="38">${esc(shortTitle)}</text>
          <text class="dag-sub" x="12" y="55">${esc(item.worker_kind)}${item.head_commit ? ` · ${esc(item.head_commit)}` : ''}</text>
        </g>
      `;
    })
    .join('');

  return `
    <div class="dag-shell">
      <svg class="dag-svg" width="${svgW}" height="${svgH}" viewBox="0 0 ${svgW} ${svgH}">
        <defs>
          <marker id="arrow" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">
            <path d="M 0 1 L 10 5 L 0 9 z" fill="currentColor" opacity="0.55" />
          </marker>
        </defs>
        ${colHeaders}
        ${edgeSvg}
        ${nodeSvg}
      </svg>
    </div>
  `;
}

function renderInspector(detail: IntentDetail): string {
  const filesHtml =
    detail.files_touched.length > 0
      ? detail.files_touched
          .map((f) => `<button class="file-chip" data-open-file="${esc(f)}" title="在工作区打开">${esc(f)}</button>`)
          .join('')
      : '<span class="pill">未绑定文件</span>';

  const accHtml =
    detail.acceptance.length > 0
      ? `<ul class="checklist">${detail.acceptance.map((c) => `<li>${esc(c)}</li>`).join('')}</ul>`
      : '';

  const runsHtml =
    detail.runs.length > 0
      ? detail.runs
          .map(
            (r) => `
          <div class="list-card">
            <div class="list-card-head">
              <span class="list-card-title">${esc(r.id)} · ${esc(r.worker_kind)}${r.model ? ` (${esc(r.model)})` : ''}</span>
              <span class="${statusPillClass(r.status === 'completed' ? 'verified' : r.status)}">${esc(r.status)}${r.pid_alive ? ' · LIVE' : ''}</span>
            </div>
            ${r.diff_stat ? `<div class="list-card-body"><code>${esc(r.diff_stat)}</code></div>` : ''}
            ${r.stdout_tail ? `<pre class="log-pre">${esc(r.stdout_tail)}</pre>` : ''}
          </div>`,
          )
          .join('')
      : '<div class="list-card-body">暂无独立工蜂运行日志。</div>';

  const factsHtml =
    detail.facts.length > 0
      ? detail.facts
          .map(
            (f) => `
          <div class="list-card">
            <div class="list-card-head">
              <span class="list-card-title">${esc(f.title)}</span>
              <span class="pill">${esc(f.fact_type)}</span>
            </div>
            <div class="list-card-body">${esc(f.body)}</div>
          </div>`,
          )
          .join('')
      : '';

  const plannerBtn = canSendMessage()
    ? `<button class="btn primary" data-ask-planner="1">让 Planner 推进此意图</button>`
    : '';

  return `
    <div class="inspector">
      <div class="inspector-head">
        <div>
          <span class="pill mono">${esc(detail.id)}</span>
          <span class="pill">${esc(detail.domain_id)}</span>
          <span class="${statusPillClass(detail.status)}">${esc(STATUS_LABEL[detail.status] ?? detail.status)}</span>
          <div class="inspector-title" style="margin-top:6px">${esc(detail.title)}</div>
        </div>
        <div class="controls">
          ${plannerBtn}
          <button class="btn" data-close-inspector="1">关闭</button>
        </div>
      </div>

      <div class="list-card-body">${esc(detail.goal)}</div>

      <div class="chip-row">
        <span class="pill mono">worker: ${esc(detail.worker_kind)}</span>
        ${detail.base_commit ? `<span class="pill mono">base: ${esc(detail.base_commit)}</span>` : ''}
        ${detail.head_commit ? `<span class="pill mono">head: ${esc(detail.head_commit)}</span>` : ''}
        ${detail.depends_on.length ? `<span class="pill mono">deps: ${esc(detail.depends_on.join(', '))}</span>` : ''}
      </div>

      ${detail.summary_fact ? `<div class="list-card"><div class="list-card-title">压缩结论（Verified Fact）</div><div class="list-card-body">${esc(detail.summary_fact)}</div></div>` : ''}

      <div>
        <div class="section-title" style="margin-bottom:5px">关联文件（点击侧边打开）</div>
        <div class="chip-row">${filesHtml}</div>
      </div>

      ${accHtml ? `<div><div class="section-title" style="margin-bottom:5px">验收标准</div>${accHtml}</div>` : ''}

      <div>
        <div class="section-title" style="margin-bottom:5px">快速状态切换</div>
        <div class="controls">
          ${(['ready', 'running', 'verifying', 'verified', 'blocked'] as const)
            .map(
              (st) =>
                `<button class="btn${detail.status === st ? ' active' : ''}" data-set-status="${st}">${esc(STATUS_LABEL[st])}</button>`,
            )
            .join('')}
        </div>
      </div>

      ${factsHtml ? `<div><div class="section-title" style="margin-bottom:5px">已沉淀事实</div><div class="card-list">${factsHtml}</div></div>` : ''}

      <div>
        <div class="section-title" style="margin-bottom:5px">工蜂执行轨迹</div>
        <div class="card-list">${runsHtml}</div>
      </div>
    </div>
  `;
}

function render(): void {
  const root = document.getElementById('root');
  if (!root) return;

  if (!snapshot) {
    root.innerHTML = '<div class="boot">正在加载 Ayin Forge 双图状态...</div>';
    return;
  }

  const snap = snapshot;
  const s = snap.summary;

  let bodyHtml = '';
  if (activeTab === 'graph') {
    const domainsHtml = snap.domains
      .map(
        (d) => `
        <div class="domain-card${selectedDomain === d.id ? ' selected' : ''}" data-domain-id="${esc(d.id)}">
          <div class="domain-top">
            <span class="domain-code">${esc(d.code)}</span>
            <span class="pill">${d.counts.verified}/${d.counts.total}</span>
          </div>
          <div class="domain-name" title="${esc(d.summary)}">${esc(d.name)}</div>
          <div class="bar-track"><div class="bar-fill" style="width:${d.progress_pct}%"></div></div>
          <div class="domain-meta">
            <span>${esc(d.milestone_scope)}</span>
            <span>${d.counts.running ? `进行中 ${d.counts.running}` : d.counts.ready ? `就绪 ${d.counts.ready}` : `${d.progress_pct}%`}</span>
          </div>
        </div>`,
      )
      .join('');

    bodyHtml = `
      <div>
        <div class="section-header">
          <span class="section-title">图 1 · 施工域覆盖图（点击筛选）</span>
          ${selectedDomain ? `<button class="btn" data-clear-domain="1">清除筛选 (${esc(selectedDomain)})</button>` : ''}
        </div>
        <div class="domain-grid">${domainsHtml}</div>
      </div>
      <div>
        <div class="section-header">
          <span class="section-title">图 2 · ARTEX 意图推进链（点击任意节点查看详情与日志）</span>
          <span class="pill mono">M0 → M5</span>
        </div>
        ${renderSvgDag(snap)}
      </div>
      ${selectedDetail ? renderInspector(selectedDetail) : ''}
    `;
  } else if (activeTab === 'activity') {
    const factsHtml =
      snap.recent_facts.length > 0
        ? snap.recent_facts
            .map(
              (f) => `
            <div class="list-card">
              <div class="list-card-head">
                <span class="list-card-title">${esc(f.title)}</span>
                <div class="controls">
                  ${f.intent_id ? `<span class="pill mono">${esc(f.intent_id)}</span>` : ''}
                  <span class="pill">${esc(f.fact_type)}</span>
                </div>
              </div>
              <div class="list-card-body">${esc(f.body)}</div>
              ${f.evidence_ref ? `<div style="margin-top:6px"><button class="file-chip" data-open-file="${esc(f.evidence_ref)}">${esc(f.evidence_ref)}</button></div>` : ''}
            </div>`,
            )
            .join('')
        : '<div class="empty">暂无已沉淀事实</div>';

    const runsHtml =
      snap.recent_runs.length > 0
        ? snap.recent_runs
            .map(
              (r) => `
            <div class="list-card" data-jump-intent="${esc(r.intent_id)}" style="cursor:pointer">
              <div class="list-card-head">
                <span class="list-card-title">${esc(r.intent_id)} · ${esc(r.id)} (${esc(r.worker_kind)})</span>
                <span class="${statusPillClass(r.status === 'completed' ? 'verified' : r.status)}">${esc(r.status)}</span>
              </div>
              <div class="list-card-body">${esc(r.started_at)}${r.diff_stat ? ` · ${esc(r.diff_stat)}` : ''}</div>
            </div>`,
            )
            .join('')
        : '<div class="empty">尚未派发后台工蜂</div>';

    bodyHtml = `
      <div>
        <div class="section-title" style="margin-bottom:8px">压缩事实账本（Verified Facts · 防 Planner 上下文污染）</div>
        <div class="card-list">${factsHtml}</div>
      </div>
      <div>
        <div class="section-title" style="margin-bottom:8px">近期工蜂运行记录（点击跳转意图）</div>
        <div class="card-list">${runsHtml}</div>
      </div>
    `;
  } else {
    const hitsHtml =
      searchHits.length > 0
        ? searchHits
            .map(
              (h) => `
            <div class="list-card" data-jump-intent="${esc(h.intent_id)}" style="cursor:pointer">
              <div class="list-card-head">
                <span class="list-card-title">${esc(h.title)}</span>
                <div class="controls">
                  <span class="pill">${esc(h.kind)}</span>
                  ${h.intent_id ? `<span class="pill mono">${esc(h.intent_id)}</span>` : ''}
                </div>
              </div>
              <div class="list-card-body">${esc(h.excerpt)}</div>
            </div>`,
            )
            .join('')
        : `<div class="empty">${searchQuery ? '未命中匹配记录' : '输入关键词，在所有工蜂日志与事实账本中执行 FTS5 跨工蜂检索'}</div>`;

    bodyHtml = `
      <div>
        <div class="section-title" style="margin-bottom:8px">FTS5 跨工蜂 Trace & 事实检索（${searchHits.length} 条）</div>
        <div class="card-list">${hitsHtml}</div>
      </div>
    `;
  }

  root.innerHTML = `
    <div class="topbar">
      <div class="brand-group">
        <span class="brand-title">Ayin Forge</span>
        <span class="pill mono">${esc(snap.repo.branch)}@${esc(snap.repo.head_short)}${snap.repo.dirty ? '*' : ''}</span>
        <span class="pill ok">已验 ${s.verified}/${s.total_intents}</span>
        ${s.running ? `<span class="pill run">施工中 ${s.running}</span>` : ''}
        ${s.ready ? `<span class="pill warn">就绪 ${s.ready}</span>` : ''}
        ${s.blocked ? `<span class="pill err">阻塞 ${s.blocked}</span>` : ''}
      </div>
      <div class="controls">
        <button class="btn${autoPoll ? ' active' : ''}" id="btn-autopoll">${autoPoll ? '自动刷新: 开' : '自动刷新'}</button>
        <button class="btn" id="btn-refresh">刷新</button>
      </div>
    </div>

    <div class="subbar">
      <div class="tabs">
        <button class="tab${activeTab === 'graph' ? ' active' : ''}" data-tab="graph">双图全景</button>
        <button class="tab${activeTab === 'activity' ? ' active' : ''}" data-tab="activity">事实与工蜂 (${s.total_facts})</button>
        <button class="tab${activeTab === 'search' ? ' active' : ''}" data-tab="search">跨工蜂检索</button>
      </div>
      <form class="search-box" id="search-form">
        <input id="search-input" type="search" placeholder="FTS5 检索日志 / 事实 / 契约..." value="${esc(searchQuery)}" />
        <button class="btn" type="submit">搜</button>
      </form>
    </div>

    <div class="main">${bodyHtml}</div>
    ${toastMsg ? `<div class="toast">${esc(toastMsg)}</div>` : ''}
  `;

  bindEvents(root);
}

function bindEvents(root: HTMLElement): void {
  root.querySelector('#btn-refresh')?.addEventListener('click', () => {
    void fetchSnapshot();
  });
  root.querySelector('#btn-autopoll')?.addEventListener('click', toggleAutoPoll);

  root.querySelectorAll<HTMLButtonElement>('[data-tab]').forEach((btn) => {
    btn.addEventListener('click', () => {
      activeTab = (btn.dataset.tab as ActiveTab) || 'graph';
      render();
    });
  });

  root.querySelector('#search-form')?.addEventListener('submit', (ev) => {
    ev.preventDefault();
    const input = root.querySelector<HTMLInputElement>('#search-input');
    void runSearch(input?.value ?? '');
  });

  root.querySelectorAll<HTMLElement>('[data-domain-id]').forEach((card) => {
    card.addEventListener('click', () => {
      const id = card.dataset.domainId ?? null;
      selectedDomain = selectedDomain === id ? null : id;
      render();
    });
  });

  root.querySelector('[data-clear-domain]')?.addEventListener('click', () => {
    selectedDomain = null;
    render();
  });

  root.querySelectorAll<SVGGElement>('[data-intent-id]').forEach((node) => {
    node.addEventListener('click', () => {
      const id = node.dataset.intentId;
      if (id) void fetchIntentDetail(id);
    });
  });

  root.querySelectorAll<HTMLElement>('[data-jump-intent]').forEach((card) => {
    card.addEventListener('click', () => {
      const id = card.dataset.jumpIntent;
      if (id) {
        activeTab = 'graph';
        void fetchIntentDetail(id);
      }
    });
  });

  root.querySelector('[data-close-inspector]')?.addEventListener('click', () => {
    selectedIntentId = null;
    selectedDetail = null;
    render();
  });

  root.querySelectorAll<HTMLButtonElement>('[data-open-file]').forEach((chip) => {
    chip.addEventListener('click', () => {
      const target = chip.dataset.openFile;
      if (target) void openWorkspaceFile(target);
    });
  });

  root.querySelectorAll<HTMLButtonElement>('[data-set-status]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const st = btn.dataset.setStatus;
      if (st && selectedDetail) void updateStatus(selectedDetail.id, st);
    });
  });

  root.querySelector('[data-ask-planner]')?.addEventListener('click', () => {
    if (selectedDetail) void askPlannerAdvance(selectedDetail);
  });
}

// Register handlers BEFORE connect() so no initial notification is missed.
app.ontoolinput = () => {
  if (!snapshot) render();
};

app.ontoolresult = (result) => {
  const sc = result.structuredContent as ForgeSnapshot | undefined;
  if (sc && Array.isArray(sc.domains)) {
    snapshot = sc;
    if (sc.selected_intent_id) {
      void fetchIntentDetail(sc.selected_intent_id);
      return;
    }
    render();
  }
};

app.onhostcontextchanged = (ctx) => {
  if (ctx.theme) applyDocumentTheme(ctx.theme);
  if (ctx.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
};

async function boot(): Promise<void> {
  try {
    await app.connect();
    const ctx = app.getHostContext();
    if (ctx?.theme) applyDocumentTheme(ctx.theme);
    if (ctx?.styles?.variables) applyHostStyleVariables(ctx.styles.variables);
    if (!snapshot) {
      await fetchSnapshot();
    } else {
      render();
    }
  } catch (err) {
    const root = document.getElementById('root');
    if (root) {
      root.innerHTML = `<div class="boot" style="flex-direction:column;gap:8px;padding:24px">
        <div style="color:var(--err);font-weight:700">Ayin Forge 连接失败</div>
        <pre class="log-pre">${esc(err instanceof Error ? `${err.message}\n${err.stack ?? ''}` : String(err))}</pre>
      </div>`;
    }
  }
}

void boot();
