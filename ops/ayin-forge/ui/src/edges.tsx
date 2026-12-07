import type { EdgeSemantic } from './types';
import {
  BaseEdge,
  Position,
  EdgeLabelRenderer,
  type Edge,
  type EdgeProps,
} from '@xyflow/react';

export interface CurvedEdgeData extends Record<string, unknown> {
  label: string;
  kind: EdgeSemantic;
  count: number;
  targetOffset?: number;
  color: string;
  dimmed?: boolean;
  animated?: boolean;
  siblingIndex?: number;
  siblingCount?: number;
}

/** Evaluate point on cubic Bezier B(t) for exact on-curve label placement. */
function cubicPoint(
  t: number,
  x0: number,
  y0: number,
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  x3: number,
  y3: number,
): { x: number; y: number } {
  const u = 1 - t;
  const tt = t * t;
  const uu = u * u;
  const uuu = uu * u;
  const ttt = tt * t;
  return {
    x: uuu * x0 + 3 * uu * t * x1 + 3 * u * tt * x2 + ttt * x3,
    y: uuu * y0 + 3 * uu * t * y1 + 3 * u * tt * y2 + ttt * y3,
  };
}

export function CurvedEdge({
  id,
  sourceX,
  sourceY,
  targetX,
  targetY,
  sourcePosition,
  targetPosition,
  markerEnd,
  data,
}: EdgeProps<Edge<CurvedEdgeData>>) {
  const color = data?.color ?? '#60a5fa';
  const dimmed = Boolean(data?.dimmed);
  const animated = Boolean(data?.animated);
  const sibIdx = data?.siblingIndex ?? 0;
  const sibCnt = data?.siblingCount ?? 1;

  const isVertical =
    sourcePosition === Position.Top ||
    sourcePosition === Position.Bottom ||
    targetPosition === Position.Top ||
    targetPosition === Position.Bottom;

  const dx = Math.abs(targetX - sourceX);
  const dy = targetY - sourceY;
  const spread = (sibIdx - (sibCnt - 1) / 2) * 18;
  const targetOff = data?.targetOffset ?? 0;

  let c1x: number;
  let c1y: number;
  let c2x: number;
  let c2y: number;
  let labelX: number;
  let labelY: number;

  if (isVertical) {
    const syDir = sourcePosition === Position.Top ? -1 : 1;
    const tyDir = targetPosition === Position.Top ? -1 : 1;
    const vBend = Math.max(36, Math.abs(dy) * 0.45, Math.min(96, dx * 0.25));
    c1x = sourceX + spread * 0.65;
    c1y = sourceY + syDir * vBend;
    c2x = targetX + targetOff * 0.75;
    c2y = targetY + tyDir * vBend;
    const t = sibCnt > 1 ? (sibIdx % 2 === 0 ? 0.42 : 0.58) : 0.5;
    const pt = cubicPoint(t, sourceX, sourceY, c1x, c1y, c2x, c2y, targetX, targetY);
    labelX = pt.x;
    labelY = pt.y;
  } else {
    const sourceDirection = sourcePosition === Position.Left ? -1 : 1;
    const targetDirection = targetPosition === Position.Left ? -1 : 1;
    const bend = Math.max(32, dx * 0.48, Math.min(100, Math.abs(dy) * 0.2));
    c1x = sourceX + sourceDirection * bend;
    c1y = sourceY + spread * 0.55;
    c2x = targetX + targetDirection * bend;
    c2y = targetY + targetOff * 0.85;
    const t = sibCnt <= 1 ? 0.52 : sibIdx % 2 === 0 ? 0.62 : 0.76;
    const pt = cubicPoint(t, sourceX, sourceY, c1x, c1y, c2x, c2y, targetX, targetY);
    labelX = pt.x;
    labelY = pt.y + targetOff * 0.18;
  }

  const path = `M ${sourceX} ${sourceY} C ${c1x} ${c1y}, ${c2x} ${c2y}, ${targetX} ${targetY}`;

  return (
    <>
      <BaseEdge
        id={id}
        path={path}
        markerEnd={markerEnd}
        style={{
          stroke: color,
          strokeWidth: animated ? 2.1 : data?.kind === 'contains' ? 1.2 : 1.65,
          opacity: dimmed ? 0.12 : data?.kind === 'contains' ? 0.34 : 0.84,
          strokeDasharray: animated ? '6 4' : data?.kind === 'contains' ? '3 4' : undefined,
        }}
      />
      {data?.label && !dimmed && data.kind !== 'contains' && (
        <EdgeLabelRenderer>
          <div
            className="curved-edge-label"
            style={{
              transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)`,
              color: `color-mix(in srgb, ${color} 72%, var(--fg-1))`,
              borderColor: `color-mix(in srgb, ${color} 32%, transparent)`,
            }}
          >
            {data.label}{data.count > 1 && ` ×${data.count}`}
          </div>
        </EdgeLabelRenderer>
      )}
    </>
  );
}

export const EDGE_TYPES = {
  curved: CurvedEdge,
};
