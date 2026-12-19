import React from 'react';
import {
  Check,
  Copy,
  Cpu,
  Download,
  FolderGit2,
  GitBranch,
  GitCommitHorizontal,
  ShieldCheck,
  Terminal,
} from 'lucide-react';
import type { BundleDetail } from '../types/ir';
import {
  buildClaudeResumeCommand,
  buildImportCommand,
  formatTimestamp,
  formatTokens,
  getHarnessMeta,
  shortSHA,
} from '../utils/format';
import { HandoffCard } from './HandoffCard';

interface ControlBannerProps {
  bundle: BundleDetail;
  copiedKey: string | null;
  onCopy: (key: string, value: string, label: string) => void;
  onExportJSON: (bundle: BundleDetail) => void;
}

export function ControlBanner({
  bundle,
  copiedKey,
  onCopy,
  onExportJSON,
}: ControlBannerProps): React.ReactElement {
  const { manifest, handoff } = bundle;
  const harness = getHarnessMeta(manifest.source.harness);
  const importCmd = buildImportCommand(bundle);
  const resumeCmd = buildClaudeResumeCommand(bundle);
  const dirtyCount = manifest.workspace.dirty_files?.length ?? 0;

  return (
    <header className="control-banner">
      {/* Row 1: Title + One-click Action Bar */}
      <div className="banner-top-row">
        <div className="banner-title-col">
          <div className="banner-badges-row">
            <span className={`harness-badge tone-${harness.tone}`}>
              {harness.label}
              {manifest.source.harness_version ? ` v${manifest.source.harness_version}` : ''}
            </span>
            <span className="mono-chip" title="Uni-Session IR ID">
              {manifest.uni_session_id}
            </span>
            <span className="mono-chip subtle" title="Native Source Session ID">
              src: {manifest.source.native_session_id}
            </span>
          </div>
          <h1 className="banner-title">{manifest.title || '(Untitled Session)'}</h1>
          <div className="banner-sub-meta">
            <span>Created {formatTimestamp(manifest.created_at)}</span>
            <span className="dot-sep">·</span>
            <span>Updated {formatTimestamp(manifest.updated_at)}</span>
            <span className="dot-sep">·</span>
            <span>
              {manifest.stats.turn_count} turns · {manifest.stats.tool_call_count} tool calls ·{' '}
              {formatTokens(manifest.stats.input_tokens)} in / {formatTokens(manifest.stats.output_tokens)} out tokens
            </span>
          </div>
        </div>

        <div className="action-bar">
          <button
            type="button"
            className="action-btn primary"
            onClick={() => onCopy('import', importCmd, 'uni-session import 命令')}
            title={importCmd}
          >
            {copiedKey === 'import' ? <Check size={14} /> : <Copy size={14} />}
            <span>Copy Import → CC</span>
          </button>

          <button
            type="button"
            className="action-btn"
            onClick={() => onCopy('resume', resumeCmd, 'claude --resume 命令')}
            title={resumeCmd}
          >
            {copiedKey === 'resume' ? <Check size={14} /> : <Terminal size={14} />}
            <span>Copy claude --resume</span>
          </button>

          <button
            type="button"
            className="action-btn"
            onClick={() => onExportJSON(bundle)}
            title="导出完整 .bundle.json（可用于跨人交接演示）"
          >
            <Download size={14} />
            <span>Export JSON</span>
          </button>
        </div>
      </div>

      {/* Row 2: Workspace & Security Metadata Strip */}
      <div className="meta-strip">
        <div className="meta-pill" title={manifest.workspace.cwd || 'N/A'}>
          <FolderGit2 size={13} />
          <span className="meta-key">cwd</span>
          <code className="meta-val truncate-cwd">{manifest.workspace.cwd || '—'}</code>
        </div>

        <div className="meta-pill">
          <GitBranch size={13} />
          <span className="meta-key">branch</span>
          <code className="meta-val">{manifest.workspace.git_branch || '—'}</code>
          {dirtyCount > 0 && (
            <span
              className="dirty-chip"
              title={`Dirty files: ${manifest.workspace.dirty_files?.join(', ')}`}
            >
              {dirtyCount} dirty
            </span>
          )}
        </div>

        <div className="meta-pill" title={manifest.workspace.git_head_sha || 'N/A'}>
          <GitCommitHorizontal size={13} />
          <span className="meta-key">HEAD</span>
          <code className="meta-val">{shortSHA(manifest.workspace.git_head_sha)}</code>
        </div>

        <div className="meta-pill">
          <Cpu size={13} />
          <span className="meta-key">models</span>
          <span className="meta-val">
            {manifest.models_used.length > 0 ? manifest.models_used.join(', ') : '—'}
          </span>
        </div>

        <div
          className={`meta-pill ${manifest.redaction.redacted_count > 0 ? 'meta-pill-redacted' : 'meta-pill-clean'}`}
          title={
            manifest.redaction.rules_version
              ? `Redaction Rules: ${manifest.redaction.rules_version}`
              : 'Local Secret Redactor'
          }
        >
          <ShieldCheck size={13} />
          <span className="meta-key">redacted</span>
          <strong className="meta-val">
            {manifest.redaction.redacted_count} secret{manifest.redaction.redacted_count === 1 ? '' : 's'}
          </strong>
          {manifest.redaction.rules_version && (
            <span className="meta-sub">({manifest.redaction.rules_version})</span>
          )}
        </div>
      </div>

      {/* Row 3: Copyable Command Preview Bar */}
      <div className="command-preview-bar">
        <span className="command-preview-label">CLI Handoff</span>
        <code className="command-preview-code">{importCmd}</code>
      </div>

      {/* Row 4: Track 2 CC Runtime Handoff Card */}
      <HandoffCard handoff={handoff} />
    </header>
  );
}
