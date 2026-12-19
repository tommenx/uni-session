import React from 'react';
import { ExternalLink, FileArchive, ListChecks, Scissors } from 'lucide-react';
import type { Event } from '../types/ir';
import { getAttachmentURL } from '../api/client';
import { formatTimeOnly } from '../utils/format';
import { RedactedInline } from './RedactedText';

interface MetaEventCardProps {
  event: Event;
  bundleId: string;
  attachmentNames: string[];
  isLiveBundle: boolean;
}

export function MetaEventCard({
  event,
  bundleId,
  attachmentNames,
  isLiveBundle,
}: MetaEventCardProps): React.ReactElement {
  if (event.kind === 'compaction_marker') {
    return (
      <div className="compaction-divider">
        <span className="compaction-line" />
        <div className="compaction-pill">
          <Scissors size={12} />
          <span>Compaction Marker</span>
          {event.payload.text && (
            <span className="compaction-text">
              · <RedactedInline text={event.payload.text} />
            </span>
          )}
          <span className="seq-chip">#{event.seq}</span>
        </div>
        <span className="compaction-line" />
      </div>
    );
  }

  if (event.kind === 'plan_update') {
    const lines = (event.payload.text ?? '')
      .split('\n')
      .map((l) => l.trim())
      .filter(Boolean);

    return (
      <article className="timeline-card plan-card">
        <div className="card-header">
          <div className="card-header-left">
            <span className="meta-event-icon plan">
              <ListChecks size={14} />
            </span>
            <span className="card-title-text">Plan Update · 任务计划变更</span>
            {event.model && <span className="model-chip">{event.model}</span>}
          </div>
          <div className="card-header-right">
            <span className="seq-chip">#{event.seq}</span>
            <span className="event-time">{formatTimeOnly(event.timestamp)}</span>
          </div>
        </div>
        <div className="card-body">
          {lines.length > 0 ? (
            <ul className="plan-steps-list">
              {lines.map((line, i) => {
                const isDone = /\[done\]|\[x\]/i.test(line);
                const isInProgress = /\[in_progress\]|\[active\]/i.test(line);
                return (
                  <li
                    key={i}
                    className={`plan-step ${isDone ? 'done' : isInProgress ? 'in-progress' : 'pending'}`}
                  >
                    <RedactedInline text={line} />
                  </li>
                );
              })}
            </ul>
          ) : (
            <p className="muted-empty">(Empty plan update)</p>
          )}
        </div>
      </article>
    );
  }

  // artifact_ref
  const artPath = event.payload.artifact_path ?? '';
  const artName = event.payload.artifact_name || artPath || 'Artifact';
  const hasAttachmentFile = Boolean(artPath) && attachmentNames.includes(artPath);

  return (
    <article className="timeline-card artifact-card">
      <div className="card-header">
        <div className="card-header-left">
          <span className="meta-event-icon artifact">
            <FileArchive size={14} />
          </span>
          <span className="card-title-text">Artifact · 产物快照</span>
          <code className="artifact-name-chip">{artName}</code>
        </div>
        <div className="card-header-right">
          <span className="seq-chip">#{event.seq}</span>
          <span className="event-time">{formatTimeOnly(event.timestamp)}</span>
        </div>
      </div>

      <div className="card-body artifact-body">
        <div className="artifact-info">
          {event.payload.summary && (
            <p className="artifact-summary">
              <RedactedInline text={event.payload.summary} />
            </p>
          )}
          {artPath && <code className="artifact-path">{artPath}</code>}
        </div>
        {hasAttachmentFile && isLiveBundle && (
          <a
            href={getAttachmentURL(bundleId, artPath)}
            target="_blank"
            rel="noreferrer"
            className="action-btn small"
          >
            <ExternalLink size={12} />
            <span>Open Attachment</span>
          </a>
        )}
      </div>
    </article>
  );
}
