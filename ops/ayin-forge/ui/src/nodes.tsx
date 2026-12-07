import { Handle, Position, type Node, type NodeProps } from '@xyflow/react';
import {
  AlertTriangle,
  Compass,
  Flag,
  FlaskConical,
  Layers,
  ShieldCheck,
  Target,
} from 'lucide-react';
import { STATUS_LABELS, type CardKind, type ForgeNodeData } from './types';

const KIND_META: Record<
  CardKind,
  { label: string; color: string; bg: string }
> = {
  root: { label: '起点', color: '#64748b', bg: 'rgba(100,116,139,0.18)' },
  milestone: { label: '目标', color: '#10b981', bg: 'rgba(16,185,129,0.16)' },
  intent: { label: '意图', color: '#3b82f6', bg: 'rgba(59,130,246,0.16)' },
  fact: { label: '事实', color: '#f59e0b', bg: 'rgba(245,158,11,0.16)' },
  proof: { label: '验收证明', color: '#14b8a6', bg: 'rgba(20,184,166,0.16)' },
  blocker: { label: '阻塞', color: '#f43f5e', bg: 'rgba(244,63,94,0.16)' },
  domain: { label: '施工域', color: '#6366f1', bg: 'rgba(99,102,241,0.16)' },
};

function KindIcon({ kind }: { kind: CardKind }) {
  const size = 13;
  switch (kind) {
    case 'root':
      return <Flag size={size} />;
    case 'milestone':
      return <Target size={size} />;
    case 'intent':
      return <Compass size={size} />;
    case 'fact':
      return <FlaskConical size={size} />;
    case 'proof':
      return <ShieldCheck size={size} />;
    case 'blocker':
      return <AlertTriangle size={size} />;
    case 'domain':
      return <Layers size={size} />;
  }
}

export function ForgeCardNode({ data, selected }: NodeProps<Node<ForgeNodeData>>) {
  const meta = KIND_META[data.kind];
  const isRunning = data.status === 'running';
  const statusLabel = data.status ? (STATUS_LABELS[data.status] ?? data.status) : '';

  return (
    <div
      className={`forge-card kind-${data.kind}${selected ? ' is-selected' : ''}${data.dimmed ? ' is-dimmed' : ''}`}
      style={{ '--kind-color': meta.color } as React.CSSProperties}
    >
      {data.kind !== 'root' && (
        <Handle type="target" position={Position.Left} className="forge-handle" />
      )}

      <div className="forge-card-head">
        <div className="forge-card-kind">
          <span
            className="forge-kind-icon"
            style={{ background: meta.color, color: '#fff' }}
          >
            <KindIcon kind={data.kind} />
          </span>
          <span className="forge-kind-label">{meta.label}</span>
        </div>
        <div className="forge-card-badges">
          {isRunning && <span className="live-dot" title="执行中" />}
          {data.badge && (
            <span
              className="forge-priority-pill"
              style={{ color: meta.color, background: meta.bg }}
            >
              {data.badge}
            </span>
          )}
        </div>
      </div>

      <div className="forge-card-title">{data.title}</div>
      {data.subtitle && <div className="forge-card-sub">{data.subtitle}</div>}

      {typeof data.progressPct === 'number' && (
        <div className="forge-progress-track">
          <div className="forge-progress-fill" style={{ width: `${data.progressPct}%` }} />
        </div>
      )}

      <div className="forge-card-foot">
        {statusLabel ? (
          <span className={`status-chip st-${data.status ?? 'queued'}`}>
            <span className="status-chip-dot" />
            {statusLabel}
          </span>
        ) : (
          <span className="forge-meta-left">{data.metaRight ?? ''}</span>
        )}
        <span className="forge-card-code">{data.code}</span>
      </div>

      {data.kind !== 'fact' && data.kind !== 'proof' && data.kind !== 'blocker' && (
        <Handle type="source" position={Position.Right} className="forge-handle" />
      )}
    </div>
  );
}

export const NODE_TYPES = {
  forgeCard: ForgeCardNode,
};

export function minimapNodeColor(node: Node<ForgeNodeData>): string {
  const kind = node.data?.kind ?? 'intent';
  return KIND_META[kind]?.color ?? '#3b82f6';
}
