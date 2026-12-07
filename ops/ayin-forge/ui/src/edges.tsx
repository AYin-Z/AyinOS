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

  const sourceDirection = sourcePosition === Position.Left ? -1 : 1;
  const targetDirection = targetPosition === Position.Left ? -1 : 1;
  const dx = Math.abs(targetX - sourceX);
  const dy = targetY - sourceY;
  const bend = Math.max(32, dx * 0.48, Math.min(100, Math.abs(dy) * 0.20));
  const spread = (sibIdx - (sibCnt - 1) / 2) * 18;
  const c1x = sourceX + sourceDirection * bend;
  const c1y = sourceY + spread * 0.55;
  const c2x = targetX + targetDirection * bend;
  const c2y = targetY + (data?.targetOffset ?? 0) * 0.85;

  const path = `M ${sourceX} ${sourceY} C ${c1x} ${c1y}, ${c2x} ${c2y}, ${targetX} ${targetY}`;
  const pt = cubicPoint(0.72, sourceX, sourceY, c1x, c1y, c2x, c2y, targetX, targetY);
  const stagger = sibCnt > 1 && sibIdx % 2 === 0 ? 14 : 0;
  const labelX = targetX + targetDirection * Math.max(44, (pt.x - targetX) * targetDirection + stagger);
  const labelY = targetY + (pt.y - targetY) * 0.32 + (data?.targetOffset ?? 0);

  return (
    <>
      <BaseEdge
        id={id}
        path={path}
        markerEnd={markerEnd}
        style={{
          stroke: color,
          strokeWidth: animated ? 2.1 : 1.65,
          opacity: dimmed ? 0.14 : 0.82,
          strokeDasharray: animated ? '6 4' : data?.kind === 'contains' ? '3 4' : undefined,
        }}
      />
      {data?.label && !dimmed && (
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
