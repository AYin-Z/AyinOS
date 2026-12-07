import {
  BaseEdge,
  EdgeLabelRenderer,
  type Edge,
  type EdgeProps,
} from '@xyflow/react';

export interface CurvedEdgeData extends Record<string, unknown> {
  label?: string;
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
  markerEnd,
  data,
}: EdgeProps<Edge<CurvedEdgeData>>) {
  const color = data?.color ?? '#60a5fa';
  const dimmed = Boolean(data?.dimmed);
  const animated = Boolean(data?.animated);
  const sibIdx = data?.siblingIndex ?? 0;
  const sibCnt = data?.siblingCount ?? 1;

  const dx = Math.max(56, Math.abs(targetX - sourceX));
  const dy = targetY - sourceY;
  // Organic S-curve with gentle per-sibling vertical lane spread so curves fan smoothly without colliding
  const spread = sibCnt > 1 ? (sibIdx - (sibCnt - 1) / 2) * 18 : 0;
  const c1x = sourceX + dx * 0.48;
  const c1y = sourceY + dy * 0.06 + spread * 0.55;
  const c2x = targetX - dx * 0.42;
  const c2y = targetY - dy * 0.04 + spread * 0.25;

  const path = `M ${sourceX} ${sourceY} C ${c1x} ${c1y}, ${c2x} ${c2y}, ${targetX} ${targetY}`;

  // Place labels on the wide, target-separated half of the Bezier curve and alternate t so dense fan-outs never overlap
  const t = sibCnt <= 1 ? 0.52 : sibIdx % 2 === 0 ? 0.62 : 0.76;
  const pt = cubicPoint(t, sourceX, sourceY, c1x, c1y, c2x, c2y, targetX, targetY);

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
          strokeDasharray: animated ? '6 4' : undefined,
        }}
      />
      {data?.label && !dimmed && (
        <EdgeLabelRenderer>
          <div
            className="curved-edge-label"
            style={{
              transform: `translate(-50%, -50%) translate(${pt.x}px, ${pt.y}px)`,
              color,
              borderColor: `color-mix(in srgb, ${color} 32%, transparent)`,
            }}
          >
            {data.label}
          </div>
        </EdgeLabelRenderer>
      )}
    </>
  );
}

export const EDGE_TYPES = {
  curved: CurvedEdge,
};
