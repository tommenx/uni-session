import React, { useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  CircleDot,
  FileCode2,
  Layers,
  Scale,
  Target,
} from 'lucide-react';
import type { Handoff } from '../types/ir';
import { formatTimestamp } from '../utils/format';
import { RedactedInline } from './RedactedText';

interface HandoffCardProps {
  handoff: Handoff | null;
}

export function HandoffCard({ handoff }: HandoffCardProps): React.ReactElement {
  const [expanded, setExpanded] = useState(true);

  if (!handoff) {
    return (
      <section className="handoff-card handoff-empty">
        <div className="handoff-header">
          <div className="handoff-title-group">
            <span className="track-pill track-2">Track 2 · CC Runtime Handoff</span>
            <span className="handoff-subtitle">未检测到 handoff.json（仅展示 Track 1 原始时间线）</span>
          </div>
        </div>
      </section>
    );
  }

  const completed = handoff.completed_work ?? [];
  const pending = handoff.pending_tasks ?? [];
  const decisions = handoff.key_decisions_and_constraints ?? [];
  const touchedFiles = handoff.touched_files ?? [];

  return (
    <section className="handoff-card">
      <button
        type="button"
        className="handoff-header handoff-toggle"
        onClick={() => setExpanded((prev) => !prev)}
        aria-expanded={expanded}
      >
        <div className="handoff-title-group">
          {expanded ? <ChevronDown size={16} /> : <ChevronRight size={16} />}
          <span className="track-pill track-2">
            <Layers size={12} />
            Track 2 · CC Runtime Handoff
          </span>
          <span className="handoff-meta-chip">compact_boundary · isCompactSummary</span>
          <span className="handoff-generator">
            {handoff.generator} · {formatTimestamp(handoff.generated_at)}
          </span>
        </div>
        <div className="handoff-quick-stats">
          <span className="quick-stat ok">{completed.length} 已完成</span>
          <span className="quick-stat warn">{pending.length} 待办</span>
          <span className="quick-stat info">{touchedFiles.length} 文件</span>
        </div>
      </button>

      {expanded && (
        <div className="handoff-body">
          {/* Objective */}
          <div className="handoff-objective">
            <div className="handoff-section-label">
              <Target size={13} />
              <span>Objective · 核心目标</span>
            </div>
            <p className="handoff-objective-text">
              <RedactedInline text={handoff.objective} />
            </p>
          </div>

          {/* Last Known Error */}
          {handoff.last_known_error && handoff.last_known_error.trim() !== '' && (
            <div className="handoff-error-box">
              <div className="handoff-error-header">
                <AlertTriangle size={14} />
                <span>Last Known Error · 最近报错现场</span>
              </div>
              <pre className="handoff-error-text">
                <RedactedInline text={handoff.last_known_error} />
              </pre>
            </div>
          )}

          {/* Completed & Pending */}
          <div className="handoff-grid">
            <div className="handoff-box">
              <div className="handoff-section-label ok">
                <CheckCircle2 size={13} />
                <span>Completed Work · 已完成工作 ({completed.length})</span>
              </div>
              {completed.length === 0 ? (
                <p className="muted-empty">暂无记录</p>
              ) : (
                <ul className="handoff-list">
                  {completed.map((item, idx) => (
                    <li key={idx}>
                      <span className="list-bullet ok">✓</span>
                      <span>
                        <RedactedInline text={item} />
                      </span>
                    </li>
                  ))}
                </ul>
              )}
            </div>

            <div className="handoff-box">
              <div className="handoff-section-label warn">
                <CircleDot size={13} />
                <span>Pending Tasks · 待办任务 ({pending.length})</span>
              </div>
              {pending.length === 0 ? (
                <p className="muted-empty">全部完成</p>
              ) : (
                <ul className="handoff-list">
                  {pending.map((item, idx) => (
                    <li key={idx}>
                      <span className="list-bullet warn">○</span>
                      <span>
                        <RedactedInline text={item} />
                      </span>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          </div>

          {/* Key Decisions & Touched Files */}
          <div className="handoff-grid">
            <div className="handoff-box">
              <div className="handoff-section-label accent">
                <Scale size={13} />
                <span>Key Decisions &amp; Constraints · 关键决策与约束 ({decisions.length})</span>
              </div>
              {decisions.length === 0 ? (
                <p className="muted-empty">暂无约束记录</p>
              ) : (
                <ul className="handoff-list">
                  {decisions.map((item, idx) => (
                    <li key={idx}>
                      <span className="list-bullet accent">▸</span>
                      <span>
                        <RedactedInline text={item} />
                      </span>
                    </li>
                  ))}
                </ul>
              )}
            </div>

            <div className="handoff-box">
              <div className="handoff-section-label info">
                <FileCode2 size={13} />
                <span>Touched Files · 涉及文件 ({touchedFiles.length})</span>
              </div>
              {touchedFiles.length === 0 ? (
                <p className="muted-empty">暂无文件记录</p>
              ) : (
                <div className="touched-files-list">
                  {touchedFiles.map((tf, idx) => (
                    <div key={`${tf.path}-${idx}`} className="touched-file-row">
                      <span className={`file-action-badge action-${tf.action.toLowerCase()}`}>
                        {tf.action}
                      </span>
                      <code className="touched-file-path">{tf.path}</code>
                      {tf.summary && (
                        <span className="touched-file-summary">
                          <RedactedInline text={tf.summary} />
                        </span>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
