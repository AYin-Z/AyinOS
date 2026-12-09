import dagre from "@dagrejs/dagre";
import { Background, Controls, Handle, Position, ReactFlow } from "@xyflow/react";
import type { Edge, Node, NodeProps } from "@xyflow/react";
import { Box, Workflow } from "lucide-react";
import { useMemo } from "react";
import "@xyflow/react/dist/style.css";
import { shortID } from "./display";
import type { RunNode } from "./models";
import { EmptyState, StateBadge } from "./primitives";

type FlowNode = Node<{ run: RunNode }, "runNode">;
const width = 208;
const height = 68;

function FlowCard({ data, selected }: NodeProps<FlowNode>) {
  const { run } = data;
  const Icon = run.kind === "step" ? Box : Workflow;
  const label = run.label && run.label !== run.id ? run.label : run.kind === "step" ? "步骤" : "执行";
  return (
    <div className={`flow-card ${selected ? "flow-card-selected" : ""}`} style={{ width, height }}>
      <Handle type="target" position={Position.Top} isConnectable={false} />
      <span className="flow-label"><Icon size={14} aria-hidden="true" /> <strong title={label}>{label}</strong></span>
      <div className="flow-meta"><StateBadge state={run.state} /><span className="mono muted">{shortID(run.id)}</span></div>
      <Handle type="source" position={Position.Bottom} isConnectable={false} />
    </div>
  );
}

const nodeTypes = { runNode: FlowCard };

function layout(items: readonly RunNode[]) {
  const graph = new dagre.graphlib.Graph().setDefaultEdgeLabel(() => ({}));
  graph.setGraph({ rankdir: "TB", nodesep: 22, ranksep: 32 });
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
        ariaLabel: item.label && item.label !== item.id ? item.label : shortID(item.id),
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
  if (!nodes.length) return <EmptyState title="暂无执行节点" />;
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
