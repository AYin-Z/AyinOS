import type { CardKind, EdgeSemantic } from './types';

/** Single source of truth for Node, Edge, Legend, and MiniMap colors (1:1 semantic parity). */
export const NODE_PALETTE: Record<
  CardKind,
  { label: string; color: string; bg: string; width: number; height: number }
> = {
  root: { label: '起点', color: '#64748b', bg: 'rgba(100,116,139,0.20)', width: 224, height: 112 },
  digest: { label: '阶段摘要', color: '#10b981', bg: 'rgba(16,185,129,0.18)', width: 236, height: 118 },
  milestone: { label: '目标', color: '#06b6d4', bg: 'rgba(6,182,212,0.18)', width: 232, height: 112 },
  intent: { label: '意图', color: '#3b82f6', bg: 'rgba(59,130,246,0.18)', width: 264, height: 124 },
  hint: { label: '提示', color: '#a855f7', bg: 'rgba(168,85,247,0.18)', width: 244, height: 108 },
  fact: { label: '事实', color: '#f59e0b', bg: 'rgba(245,158,11,0.18)', width: 244, height: 108 },
  proof: { label: '证明', color: '#14b8a6', bg: 'rgba(20,184,166,0.18)', width: 244, height: 108 },
  blocker: { label: '阻塞', color: '#f43f5e', bg: 'rgba(244,63,94,0.18)', width: 244, height: 108 },
  domain: { label: '施工域', color: '#6366f1', bg: 'rgba(99,102,241,0.18)', width: 264, height: 136 },
};

export const EDGE_PALETTE: Record<EdgeSemantic, { label: string; color: string }> = {
  goal: { label: '阶段推进', color: '#06b6d4' },
  spawn: { label: '派生', color: '#3b82f6' },
  depends: { label: '依赖', color: '#818cf8' },
  produces: { label: '产出', color: '#f59e0b' },
  proves: { label: '证明', color: '#14b8a6' },
  blocks: { label: '阻塞', color: '#f43f5e' },
  domain: { label: '域依赖', color: '#38bdf8' },
};
