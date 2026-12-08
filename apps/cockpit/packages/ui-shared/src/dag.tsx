import dagre from "@dagrejs/dagre";
import { Background, Controls, Handle, Position, ReactFlow } from "@xyflow/react";
import type { Edge, Node, NodeProps } from "@xyflow/react";
import { Box, Workflow } from "lucide-react";
import { useMemo } from "react";
import "@xyflow/react/dist/style.css";
import type { RunNode } from "./models";
import { EmptyState, StateBadge } from "./primitives";

type FlowNode = Node<{ run: RunNode }, "runNode">;
const width = 180;
const height = 64;

function FlowCard({ data, selected }: NodeProps<FlowNode>) {
  const { run } = data;
  const Icon = run.kind === "step" ? Box : Workflow;
  return (
    <div className={`flow-card ${selected ? "flow-card-selected" : ""}`} style={{ width, height }}>
      <Handle type="target" position={Position.Left} isConnectable={false} />
      <span className="flow-label"><Icon size={14} aria-hidden="true" /> <strong title={run.label || run.id}>{run.label || run.id}</strong></span>
      <StateBadge state={run.state} />
      <Handle type="source" position={Position.Right} isConnectable={false} />
    </div>
  );
}

const nodeTypes = { runNode: FlowCard };

function layout(items: readonly RunNode[]) {
  const graph = new dagre.graphlib.Graph().setDefaultEdgeLabel(() => ({}));
  graph.setGraph({ rankdir: "LR", nodesep: 22, ranksep: 48 });
  const edges = new Map<string, Edge>();
  for (const item of items) graph.setNode(item.id, { width, height });
  for (const item of items) {
    for (const source of [item.parent_id, ...(item.depends_on ?? [])]) {
      if (!source || source === item.id || !graph.hasNode(source)) continue;
      const id = JSON.stringify([source, item.id]);
      edges.set(id, { id, source, target: item.id, type: "smoothstep" });
      graph.setEdge(source, item.id);
    }
  }
  dagre.layout(graph);
  return {
    nodes: items.map((item): FlowNode => {
      const { x, y } = graph.node(item.id);
      return {
        id: item.id, data: { run: item }, type: "runNode", draggable: false,
        position: { x: x - width / 2, y: y - height / 2 },
      };
    }),
    edges: [...edges.values()],
  };
}

export function DagMiniGraph({
  items, selected, onSelect,
}: { items: readonly RunNode[]; selected?: string; onSelect: (node: RunNode) => void }) {
  const { nodes, edges } = useMemo(() => layout(items), [items]);
  if (!nodes.length) return <EmptyState title="暂无 Run / Step">创建 Run 后可查看编排节点。</EmptyState>;
  return (
    <div className="dag-canvas">
      <ReactFlow
        key={JSON.stringify(nodes.map(({ id }) => id))}
        nodes={nodes.map((node) => ({ ...node, selected: selected === node.id }))}
        edges={edges}
        nodeTypes={nodeTypes}
        onNodeClick={(_, node) => onSelect(node.data.run)}
        onSelectionChange={({ nodes: active }) => { if (active[0]) onSelect(active[0].data.run); }}
        nodesConnectable={false}
        edgesFocusable={false}
        fitView fitViewOptions={{ padding: 0.22, maxZoom: 1 }}
        minZoom={0.12}
        colorMode="dark"
        aria-label="Run 与 Step 编排图"
      >
        <Background gap={18} size={1} color="#353742" />
        <Controls position="bottom-right" showInteractive={false} />
      </ReactFlow>
    </div>
  );
}
