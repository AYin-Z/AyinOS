import {
  AssistantRuntimeProvider, ComposerPrimitive, MessagePrimitive, ThreadPrimitive, useAuiState, useExternalStoreRuntime,
} from "@assistant-ui/react";
import type { ConversationMessage } from "@ayinos/ui-shared";
import { Button, EmptyState } from "@ayinos/ui-shared";
import { ArrowUp, Bot, UserRound } from "lucide-react";

function Message() {
  const role = useAuiState((state) => state.message.role);
  const user = role === "user";
  return (
    <article className={`message ${user ? "message-user" : ""}`}>
      <span className="avatar">{user ? <UserRound size={17} /> : <Bot size={17} />}</span>
      <div>
        <strong>{user ? "你" : role === "system" ? "系统" : "参谋"}</strong>
        <div className="message-body"><MessagePrimitive.Parts /></div>
      </div>
    </article>
  );
}

const messageComponents = { Message };
const convertMessage = (message: ConversationMessage) => ({
  id: message.id, role: message.role, content: message.text,
});

export default function Conversation({ messages, disabled, submit }: {
  messages: ConversationMessage[];
  disabled: boolean;
  submit: (goal: string) => void;
}) {
  const runtime = useExternalStoreRuntime({
    messages,
    convertMessage,
    isDisabled: disabled,
    onNew: async (message) => {
      const goal = message.content.flatMap((part) => part.type === "text" ? [part.text] : []).join("\n").trim();
      if (goal) submit(goal);
    },
  });

  return (
    <AssistantRuntimeProvider runtime={runtime}>
      <ThreadPrimitive.Root className="conversation">
        <ThreadPrimitive.Viewport className="conversation-viewport">
          <ThreadPrimitive.Empty><EmptyState title="暂无对话">输入目标，为当前事项启动一次 Run。</EmptyState></ThreadPrimitive.Empty>
          <ThreadPrimitive.Messages components={messageComponents} />
        </ThreadPrimitive.Viewport>
        <ComposerPrimitive.Root className="composer">
          <ComposerPrimitive.Input aria-label="Run 目标" className="composer-input" placeholder="输入目标，启动新 Run…" rows={1} maxLength={4000} />
          <ComposerPrimitive.Send asChild>
            <Button variant="primary" className="icon-button" aria-label="发送并启动 Run"><ArrowUp size={18} /></Button>
          </ComposerPrimitive.Send>
        </ComposerPrimitive.Root>
      </ThreadPrimitive.Root>
    </AssistantRuntimeProvider>
  );
}
