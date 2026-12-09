import { Check, Copy } from "lucide-react";
import { marked } from "marked";
import type { MarkedToken, Token, Tokens } from "marked";
import { Fragment, memo, useEffect, useState } from "react";
import type { ReactNode } from "react";

export function CopyButton({ text, className, label, children }: {
  text: string; className?: string; label: string; children?: ReactNode;
}) {
  const [status, setStatus] = useState("");
  useEffect(() => {
    if (!status) return;
    const timer = window.setTimeout(() => setStatus(""), 1700);
    return () => window.clearTimeout(timer);
  }, [status]);

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setStatus("已复制");
    } catch {
      setStatus("复制失败");
    }
  }

  return <button type="button" className={className} title={label} aria-label={label} onClick={() => void copy()}>
    {children && <span>{children}</span>}
    {status === "已复制" ? <Check size={13} aria-hidden="true" /> : <Copy size={13} aria-hidden="true" />}
    {status && <span className={children ? "sr-only" : undefined} role="status">{status}</span>}
  </button>;
}

function renderTokens(tokens: readonly Token[]): ReactNode {
  return tokens.map((token, index) => <Fragment key={index}>{renderToken(token as MarkedToken)}</Fragment>);
}

function renderToken(token: MarkedToken): ReactNode {
  switch (token.type) {
    case "space":
    case "def":
      return null;
    case "heading": {
      const Heading = (["h1", "h2", "h3", "h4"] as const)[Math.min(token.depth, 4) - 1];
      return <Heading>{renderTokens(token.tokens)}</Heading>;
    }
    case "paragraph": return <p>{renderTokens(token.tokens)}</p>;
    case "strong": return <strong>{renderTokens(token.tokens)}</strong>;
    case "em": return <em>{renderTokens(token.tokens)}</em>;
    case "del": return <del>{renderTokens(token.tokens)}</del>;
    case "codespan": return <code>{token.text}</code>;
    case "code": return (
      <div className="code-block">
        <div className="code-bar">
          <span>{token.lang?.split(/\s/, 1)[0].slice(0, 24) || "纯文本"}</span>
          <CopyButton text={token.text} label="复制代码" className="code-copy" />
        </div>
        <pre><code>{token.text}</code></pre>
      </div>
    );
    case "blockquote": return <blockquote>{renderTokens(token.tokens)}</blockquote>;
    case "list": {
      const items = token.items.map((item, index) => <li key={index}>{renderTokens(item.tokens)}</li>);
      return token.ordered ? <ol start={token.start || 1}>{items}</ol> : <ul>{items}</ul>;
    }
    case "table": return (
      <div className="table-scroll" tabIndex={0} role="region" aria-label="表格">
        <table>
          <thead><tr>{token.header.map((cell, index) =>
            <th key={index} scope="col" style={alignment(cell)}>{renderTokens(cell.tokens)}</th>
          )}</tr></thead>
          <tbody>{token.rows.map((row, rowIndex) => <tr key={rowIndex}>{row.map((cell, index) =>
            <td key={index} style={alignment(cell)}>{renderTokens(cell.tokens)}</td>
          )}</tr>)}</tbody>
        </table>
      </div>
    );
    case "br": return <br />;
    case "hr": return <hr />;
    case "checkbox": return <input type="checkbox" checked={token.checked} disabled aria-label="任务状态" />;
    // Treat every destination and raw HTML fragment as inert text.
    case "link":
    case "image": return renderTokens(token.tokens);
    case "text": return token.tokens ? renderTokens(token.tokens) : token.text;
    case "escape":
    case "html": return token.text;
    default: return token.raw;
  }
}

function alignment(cell: Tokens.TableCell) {
  return cell.align ? { textAlign: cell.align } : undefined;
}

export const Markdown = memo(function Markdown({ text }: { text: string }) {
  return <div className="markdown">{renderTokens(marked.lexer(text, { gfm: true, breaks: true }))}</div>;
});
