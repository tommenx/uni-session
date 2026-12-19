import type { BundleDetail, HarnessName } from '../types/ir';

export interface HarnessMeta {
  id: string;
  label: string;
  shortLabel: string;
  tone: 'codex' | 'agy' | 'workbuddy' | 'claude' | 'other';
}

export function getHarnessMeta(harness: HarnessName | undefined): HarnessMeta {
  const normalized = (harness ?? '').trim().toLowerCase();
  switch (normalized) {
    case 'codex':
      return { id: 'codex', label: 'Codex CLI', shortLabel: 'Codex', tone: 'codex' };
    case 'agy':
    case 'antigravity':
      return { id: 'agy', label: 'Antigravity', shortLabel: 'AGY', tone: 'agy' };
    case 'workbuddy':
      return { id: 'workbuddy', label: 'WorkBuddy', shortLabel: 'WorkBuddy', tone: 'workbuddy' };
    case 'claude_code':
    case 'cc':
      return { id: 'claude_code', label: 'Claude Code', shortLabel: 'CC', tone: 'claude' };
    default:
      return {
        id: normalized || 'unknown',
        label: harness || 'Unknown',
        shortLabel: harness || 'Other',
        tone: 'other',
      };
  }
}

export function formatTimestamp(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function formatShortTime(iso?: string): string {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function formatTimeOnly(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

export function formatTokens(count?: number): string {
  if (!count || count <= 0) return '0';
  if (count >= 1_000_000) return `${(count / 1_000_000).toFixed(2)}M`;
  if (count >= 1_000) return `${(count / 1_000).toFixed(1)}k`;
  return String(count);
}

export function shortSHA(sha?: string): string {
  if (!sha) return '—';
  return sha.length > 8 ? sha.slice(0, 8) : sha;
}

export function buildClaudeResumeCommand(detail: BundleDetail): string {
  const nativeId = detail.manifest.source.native_session_id || detail.manifest.uni_session_id;
  if (detail.manifest.source.harness.toLowerCase() === 'claude_code') {
    return `claude --resume ${nativeId}`;
  }
  return `claude --resume ${detail.manifest.uni_session_id}`;
}

export function buildImportCommand(detail: BundleDetail): string {
  if (detail.resume_command_hint?.trim()) {
    return detail.resume_command_hint.trim();
  }
  const nativeId = detail.manifest.source.native_session_id || detail.manifest.uni_session_id;
  const harness = detail.manifest.source.harness;
  return harness
    ? `uni-session import ${nativeId} --source ${harness} --to cc`
    : `uni-session import ${nativeId} --to cc`;
}

export function parseLocalBundleJSON(raw: unknown): BundleDetail {
  if (!raw || typeof raw !== 'object') {
    throw new Error('JSON 根节点必须是一个对象');
  }
  const obj = raw as Record<string, unknown>;
  if (!obj.manifest || typeof obj.manifest !== 'object') {
    throw new Error('缺少必需的 manifest 字段（请上传导出的 Bundle JSON）');
  }
  const manifest = obj.manifest as BundleDetail['manifest'];
  if (!manifest.uni_session_id) {
    throw new Error('manifest.uni_session_id 不能为空');
  }
  const events = Array.isArray(obj.events) ? (obj.events as BundleDetail['events']) : [];
  const handoff =
    obj.handoff && typeof obj.handoff === 'object'
      ? (obj.handoff as BundleDetail['handoff'])
      : null;
  const attachmentNames = Array.isArray(obj.attachment_names)
    ? (obj.attachment_names as string[])
    : [];
  const resumeHint =
    typeof obj.resume_command_hint === 'string' && obj.resume_command_hint.trim()
      ? obj.resume_command_hint
      : `uni-session import ${manifest.source?.native_session_id || manifest.uni_session_id} --source ${manifest.source?.harness || 'codex'} --to cc`;

  return {
    manifest: {
      ...manifest,
      models_used: Array.isArray(manifest.models_used) ? manifest.models_used : [],
      stats: manifest.stats ?? {
        turn_count: 0,
        tool_call_count: 0,
        input_tokens: 0,
        output_tokens: 0,
      },
      redaction: manifest.redaction ?? {
        applied: false,
        redacted_count: 0,
      },
      workspace: manifest.workspace ?? { cwd: '' },
      owner: manifest.owner ?? {},
      source: manifest.source ?? {
        harness: 'unknown',
        native_session_id: manifest.uni_session_id,
      },
    },
    handoff,
    events,
    attachment_names: attachmentNames,
    resume_command_hint: resumeHint,
  };
}
