import React from 'react';
import { ShieldAlert } from 'lucide-react';

const REDACTED_RE = /\[REDACTED:([A-Z0-9_.-]+):([a-zA-Z0-9_-]+)\]/g;

/**
 * Renders plain text while turning every [REDACTED:<TYPE>:<HASH>] token
 * into a crisp inline security pill.
 */
export function RedactedInline({ text }: { text: string }): React.ReactElement {
  const nodes: React.ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;
  const re = new RegExp(REDACTED_RE.source, 'g');

  while ((match = re.exec(text)) !== null) {
    if (match.index > lastIndex) {
      nodes.push(text.slice(lastIndex, match.index));
    }
    const [full, secretType, hash] = match;
    nodes.push(
      <span
        key={`${match.index}-${hash}`}
        className="redacted-pill"
        title={`Sensitive secret redacted locally: ${full}`}
      >
        <ShieldAlert size={11} className="redacted-pill-icon" />
        <span className="redacted-pill-label">REDACTED</span>
        <span className="redacted-pill-type">{secretType}</span>
        <span className="redacted-pill-hash">{hash}</span>
      </span>,
    );
    lastIndex = match.index + full.length;
  }

  if (lastIndex < text.length) {
    nodes.push(text.slice(lastIndex));
  }

  return <>{nodes}</>;
}

/**
 * Renders inline markdown formatting (**bold**, `code`) + [REDACTED:...] pills.
 */
function renderInlineMarkdown(text: string): React.ReactNode[] {
  const tokenRe = /(`[^`\n]+`|\*\*[^*\n]+\*\*)/g;
  const parts: React.ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;

  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      parts.push(<RedactedInline key={`t-${lastIndex}`} text={text.slice(lastIndex, match.index)} />);
    }
    const token = match[0];
    if (token.startsWith('`') && token.endsWith('`')) {
      parts.push(
        <code key={`c-${match.index}`} className="inline-code">
          <RedactedInline text={token.slice(1, -1)} />
        </code>,
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      parts.push(
        <strong key={`b-${match.index}`}>
          <RedactedInline text={token.slice(2, -2)} />
        </strong>,
      );
    }
    lastIndex = match.index + token.length;
  }

  if (lastIndex < text.length) {
    parts.push(<RedactedInline key={`t-${lastIndex}`} text={text.slice(lastIndex)} />);
  }
  return parts;
}

/**
 * Renders message text with fenced code blocks (```lang ... ```),
 * inline code, bold text, and automatic [REDACTED:<TYPE>:<HASH>] highlights.
 */
export function FormattedRichText({ text }: { text: string }): React.ReactElement {
  const fenceRe = /```([a-zA-Z0-9_-]*)\n([\s\S]*?)```/g;
  const blocks: React.ReactNode[] = [];
  let lastIndex = 0;
  let match: RegExpExecArray | null;

  while ((match = fenceRe.exec(text)) !== null) {
    if (match.index > lastIndex) {
      const prose = text.slice(lastIndex, match.index);
      blocks.push(
        <div key={`p-${lastIndex}`} className="prose-segment">
          {prose.split('\n').map((line, i) => (
            <React.Fragment key={i}>
              {i > 0 && <br />}
              {renderInlineMarkdown(line)}
            </React.Fragment>
          ))}
        </div>,
      );
    }
    const lang = match[1] || 'code';
    const code = match[2];
    blocks.push(
      <div key={`f-${match.index}`} className="code-block-wrap">
        <div className="code-block-header">
          <span className="code-block-lang">{lang}</span>
        </div>
        <pre className="code-block-pre">
          <code>
            <RedactedInline text={code} />
          </code>
        </pre>
      </div>,
    );
    lastIndex = match.index + match[0].length;
  }

  if (lastIndex < text.length) {
    const tail = text.slice(lastIndex);
    blocks.push(
      <div key={`p-${lastIndex}`} className="prose-segment">
        {tail.split('\n').map((line, i) => (
          <React.Fragment key={i}>
            {i > 0 && <br />}
            {renderInlineMarkdown(line)}
          </React.Fragment>
        ))}
      </div>,
    );
  }

  return <div className="rich-text">{blocks}</div>;
}

export function looksLikeDiff(text: string): boolean {
  return (
    text.includes('@@ ') ||
    text.includes('*** Begin Patch') ||
    (text.includes('\n+++ ') && text.includes('\n--- ')) ||
    (text.startsWith('--- ') && text.includes('\n+++ '))
  );
}

/**
 * Renders preformatted tool output or unified diff with per-line diff coloring
 * and [REDACTED:<TYPE>:<HASH>] inline pills.
 */
export function DiffOrCodeBlock({ text, maxHeight = 360 }: { text: string; maxHeight?: number }): React.ReactElement {
  if (looksLikeDiff(text)) {
    const lines = text.split('\n');
    return (
      <pre className="code-block-pre diff-pre" style={{ maxHeight }}>
        {lines.map((line, idx) => {
          let cls = 'diff-line';
          if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('***')) {
            cls += ' diff-meta';
          } else if (line.startsWith('@@')) {
            cls += ' diff-hunk';
          } else if (line.startsWith('+')) {
            cls += ' diff-add';
          } else if (line.startsWith('-')) {
            cls += ' diff-del';
          }
          return (
            <div key={idx} className={cls}>
              <RedactedInline text={line || ' '} />
            </div>
          );
        })}
      </pre>
    );
  }

  return (
    <pre className="code-block-pre" style={{ maxHeight }}>
      <code>
        <RedactedInline text={text} />
      </code>
    </pre>
  );
}
