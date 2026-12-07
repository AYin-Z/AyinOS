import { Handle, Position, type Node, type NodeProps } from '@xyflow/react';
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Compass,
  Flag,
  FlaskConical,
  Layers,
  Lightbulb,
  PackageCheck,
  ShieldCheck,
  Target,
} from 'lucide-react';
import { NODE_PALETTE } from './palette';
import { STATUS_LABELS, type CardKind, type ForgeNodeData } from './types';

function KindIcon({ kind }: { kind: CardKind }) {
  const size = 13;
  switch (kind) {
    case 'root':
      return <Flag size={size} />;
    case 'digest':
      return <PackageCheck size={size} />;
    case 'milestone':
      return <Target size={size} />;
    case 'intent':
      return <Compass size={size} />;
    case 'hint':
      return <Lightbulb size={size} />;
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
  const meta = NODE_PALETTE[data.kind];
  const isRunning = data.status === 'running';
  const statusLabel = data.status ? (STATUS_LABELS[data.status] ?? data.status) : '';

  return (
    <div
      className={`forge-card kind-${data.kind}${selected ? ' is-selected' : ''}${data.dimmed ? ' is-dimmed' : ''}`}
      style={
        {
          '--kind-color': meta.color,
          width: meta.width,
          height: meta.height,
        } as React.CSSProperties
      }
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
          {data.collapsible && (
            <span className="collapse-hint" title={data.expanded ? '点击收起' : '点击展开'}>
              {data.expanded ? <ChevronDown size={12} /> : <ChevronRight size={12} />}
            </span>
          )}
        </div>
        <div className="forge-card-badges">
          {isRunning && <span className="live-dot" title="执行中" />}
          {data.priority && (
            <span className="forge-prio-pill">{data.priority}</span>
          )}
          {data.badge && (
            <span
              className="forge-badge-pill"
              style={{ color: meta.color, background: meta.bg }}
            >
              {data.badge}
            </span>
          )}
        </div>
      </div>

      <div className="forge-card-title">{data.title}</div>
      {data.coverageText ? (
        <div className="forge-card-cov">{data.coverageText}</div>
      ) : data.subtitle ? (
        <div className="forge-card-sub">{data.subtitle}</div>
      ) : null}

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

      {data.kind !== 'fact' &&
        data.kind !== 'hint' &&
        data.kind !== 'proof' &&
        data.kind !== 'blocker' && (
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
  return NODE_PALETTE[kind]?.color ?? '#3b82f6';
}
