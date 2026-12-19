import React, { useEffect, useState } from 'react';
import {
  ArrowRight,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  Terminal,
  Wrench,
  XCircle,
} from 'lucide-react';
import type { Event } from '../types/ir';
import { formatTimeOnly } from '../utils/format';
import { DiffOrCodeBlock, RedactedInline, looksLikeDiff } from './RedactedText';

interface ToolExecutionCardProps {
  call?: Event;
  result?: Event;
  callId: string;
  expandSignal: number | null;
}

function summarizeArgs(args?: Record<string, unknown>): string {
  if (!args) return '';
  if (typeof args.command === 'string') return args.command;
  if (typeof args.path === 'string') {
    const summary = typeof args.patch_summary === 'string' ? ` — ${args.patch_summary}` : '';
    return `${args.path}${summary}`;
  }
  if (typeof args.query === 'string') return args.query;
  const entries = Object.entries(args);
  if (entries.length === 0) return '';
  const [k, v] = entries[0];
  const valStr = typeof v === 'string' ? v : JSON.stringify(v);
  return `${k}: ${valStr}`;
}

function extractInlineDiff(args?: Record<string, unknown>): string | null {
  if (!args) return null;
  for (const key of ['patch', 'diff', 'input', 'unified_diff']) {
    const val = args[key];
    if (typeof val === 'string' && looksLikeDiff(val)) {
      return val;
    }
  }
  return null;
}

export function ToolExecutionCard({
  call,
  result,
  callId,
  expandSignal,
}: ToolExecutionCardProps): React.ReactElement {
  const isError =
    result?.payload.status === 'error' ||
    (typeof result?.payload.exit_code === 'number' && result.payload.exit_code !== 0);

  // Auto-expand errored tool calls or patches so demo viewers immediately see rich details.
  const defaultExpanded = isError || Boolean(extractInlineDiff(call?.payload.raw_args));
  const [expanded, setExpanded] = useState(defaultExpanded);

  useEffect(() => {
    if (expandSignal !== null) {
      setExpanded(expandSignal > 0);
    }
  }, [expandSignal]);

  const rawTool = call?.payload.raw_tool_name || 'tool';
  const canonicalTool = call?.payload.canonical_tool || '';
  const summaryText = summarizeArgs(call?.payload.canonical_args ?? call?.payload.raw_args);
  const inlineDiff =
    extractInlineDiff(call?.payload.raw_args) ?? extractInlineDiff(call?.payload.canonical_args);

  const canonicalArgsJSON = call?.payload.canonical_args
    ? JSON.stringify(call.payload.canonical_args, null, 2)
    : null;
  const rawArgsJSON =
    call?.payload.raw_args && !inlineDiff ? JSON.stringify(call.payload.raw_args, null, 2) : null;

  const isShell = canonicalTool === 'shell.exec';
  const primaryEvent = call ?? result;
  const replayableNative = call?.portability.replayable_as_native ?? true;

  return (
    <article className={`timeline-card tool-card ${isError ? 'tool-error' : 'tool-ok'}`}>
      <button
        type="button"
        className="card-header collapsible-header"
        onClick={() => setExpanded((prev) => !prev)}
        aria-expanded={expanded}
      >
        <div className="card-header-left">
          {expanded ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
          <span className={`tool-icon ${isError ? 'error' : 'ok'}`}>
            {isShell ? <Terminal size={13} /> : <Wrench size={13} />}
          </span>

          {/* raw_tool_name -> canonical_tool mapping */}
          <span className="tool-mapping">
            <code className="tool-raw">{rawTool}</code>
            {canonicalTool && (
              <>
                <ArrowRight size={12} className="tool-arrow" />
                <code className="tool-canonical">{canonicalTool}</code>
              </>
            )}
          </span>

          {!replayableNative && (
            <span
              className="fallback-badge"
              title="Non-native tool downgraded to <prior_activity> text block during Track 2 CC hydration"
            >
              Fallback Text
            </span>
          )}

          {summaryText && (
            <span className="tool-summary-preview" title={summaryText}>
              <RedactedInline text={summaryText} />
            </span>
          )}
        </div>

        <div className="card-header-right">
          {result ? (
            <span className={`status-pill ${isError ? 'error' : 'ok'}`}>
              {isError ? <XCircle size={12} /> : <CheckCircle2 size={12} />}
              <span>{isError ? 'ERROR' : 'OK'}</span>
              {typeof result.payload.exit_code === 'number' && (
                <span className="exit-code">exit {result.payload.exit_code}</span>
              )}
            </span>
          ) : (
            <span className="status-pill pending">
              <Clock size={12} />
              <span>PENDING</span>
            </span>
          )}

          {primaryEvent && <span className="seq-chip">#{primaryEvent.seq}</span>}
          {primaryEvent && <span className="event-time">{formatTimeOnly(primaryEvent.timestamp)}</span>}
        </div>
      </button>

      {expanded && (
        <div className="card-body tool-body">
          <div className="tool-meta-line">
            <span>
              call_id: <code>{callId}</code>
            </span>
            {call?.portability.fallback_text && (
              <span className="tool-fallback-note">
                Fallback: <RedactedInline text={call.portability.fallback_text} />
              </span>
            )}
          </div>

          {canonicalArgsJSON && (
            <div className="tool-section">
              <div className="tool-section-title">Canonical Arguments</div>
              <DiffOrCodeBlock text={canonicalArgsJSON} maxHeight={220} />
            </div>
          )}

          {inlineDiff && (
            <div className="tool-section">
              <div className="tool-section-title">Patch / Unified Diff</div>
              <DiffOrCodeBlock text={inlineDiff} maxHeight={340} />
            </div>
          )}

          {rawArgsJSON && (
            <div className="tool-section">
              <div className="tool-section-title">Raw Source Arguments</div>
              <DiffOrCodeBlock text={rawArgsJSON} maxHeight={200} />
            </div>
          )}

          {result && (
            <div className="tool-section">
              <div className="tool-section-title">
                <span>Tool Output</span>
                {result.payload.truncated && <span className="truncated-pill">TRUNCATED</span>}
              </div>
              <DiffOrCodeBlock
                text={result.payload.output_text || '(empty output)'}
                maxHeight={340}
              />
            </div>
          )}
        </div>
      )}
    </article>
  );
}
