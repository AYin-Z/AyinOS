import { Button, Markdown, envoyTitle } from "@ayinos/ui-shared";
import type { ConversationMessage, EnvoyProfile } from "@ayinos/ui-shared";
import { ArrowUp, Bot, ChevronDown, MessageSquare } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Feedback } from "./ui";

export function EnvoySelect({ envoys, value, onChange, disabled }: {
  envoys: EnvoyProfile[];
  value: string;
  onChange: (id: string) => void;
  disabled: boolean;
}) {
  return (
    <label className="envoy-select">
      <Bot size={16} aria-hidden="true" />
      <select value={value} onChange={(event) => onChange(event.target.value)}
        disabled={disabled} aria-label="选择参谋">
        <option value="">默认</option>
        {envoys.map(({ persona }) => <option key={persona.id} value={persona.id}>{envoyTitle(persona.display_name)}</option>)}
      </select>
      <ChevronDown size={13} aria-hidden="true" />
    </label>
  );
}

function Message({ message }: { message: ConversationMessage }) {
  const user = message.role === "user";
  return (
    <article className={`message message-${message.role}`}>
      <div className="message-byline">
        {user ? <span className="avatar avatar-user">我</span> : <>
          <span className="avatar"><Bot size={16} aria-hidden="true" /></span>
          <strong>{message.role === "system" ? "系统" : envoyTitle(message.envoy)}</strong>
        </>}
      </div>
      <div className="message-body">
        {user ? <p>{message.text}</p> : <Markdown text={message.text} />}
      </div>
    </article>
  );
}

export function Conversation({ messages, disabled, running, submit, error, envoys, value, onChange }: {
  messages: ConversationMessage[];
  disabled: boolean;
  running: boolean;
  submit: (goal: string) => Promise<unknown>;
  error?: unknown;
  envoys: EnvoyProfile[];
  value: string;
  onChange: (id: string) => void;
}) {
  const [draft, setDraft] = useState("");
  const submitting = useRef(false);
  const input = useRef<HTMLTextAreaElement>(null);
  const viewport = useRef<HTMLDivElement>(null);
  const pinned = useRef(true);
  const last = messages.at(-1);

  useLayoutEffect(() => {
    const list = viewport.current;
    if (list && pinned.current) list.scrollTop = list.scrollHeight;
  }, [messages.length, last?.id, last?.text, running]);

  useLayoutEffect(() => {
    const field = input.current;
    if (!field) return;
    field.style.height = "auto";
    field.style.height = `${field.scrollHeight}px`;
  }, [draft]);

  async function send(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const goal = draft.trim();
    if (!goal || disabled || submitting.current) return;
    submitting.current = true;
    try {
      await submit(goal);
      setDraft((current) => current === draft ? "" : current);
      pinned.current = true;
      const list = viewport.current;
      if (list) list.scrollTop = list.scrollHeight;
    } catch {
      // The mutation displays the error and the textarea retains the draft.
      input.current?.focus();
    } finally {
      submitting.current = false;
    }
  }

  return (
    <div className="conversation">
      <div className="conversation-viewport" ref={viewport} tabIndex={0} aria-label="对话记录"
        onScroll={(event) => {
          const list = event.currentTarget;
          pinned.current = list.scrollHeight - list.scrollTop - list.clientHeight < 80;
        }}>
        <div className="thread-content">
          {!messages.length && !running && <div className="conversation-empty">
            <span className="empty-glyph"><MessageSquare size={22} aria-hidden="true" /></span>
            <h2>从一条消息开始</h2>
            <p>提问、整理思路，或交给参谋一项任务。</p>
          </div>}
          {messages.map((message) => <Message key={message.id} message={message} />)}
          {running && <div className="stream-indicator" role="status">
            <span className="stream-dots" aria-hidden="true"><i /><i /><i /></span> 参谋正在处理
          </div>}
        </div>
      </div>
      <div className="composer-zone">
        <Feedback error={error} />
        <form className="composer" onSubmit={(event) => void send(event)}>
          <textarea ref={input} aria-label="消息" className="composer-input" value={draft}
            onChange={(event) => setDraft(event.target.value)} placeholder="发消息给参谋…" rows={1} maxLength={4000}
            onKeyDown={(event) => {
              if (event.key !== "Enter" || event.shiftKey || event.nativeEvent.isComposing || event.keyCode === 229) return;
              event.preventDefault();
              event.currentTarget.form?.requestSubmit();
            }} />
          <div className="composer-actions">
            <EnvoySelect envoys={envoys} value={value} onChange={onChange} disabled={!envoys.length} />
            <Button type="submit" variant="primary" className="icon-button composer-send" aria-label="发送消息"
              title="发送消息" disabled={disabled || !draft.trim()}><ArrowUp size={19} aria-hidden="true" /></Button>
          </div>
        </form>
        <p className="composer-hint">Enter 发送 <span>·</span> Shift + Enter 换行</p>
      </div>
    </div>
  );
}
