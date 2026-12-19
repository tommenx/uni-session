import React, { useEffect, useState } from 'react';
import { Brain, ChevronDown, ChevronRight, Lock } from 'lucide-react';
import type { Event } from '../types/ir';
import { formatTimeOnly } from '../utils/format';
import { RedactedInline } from './RedactedText';

interface ReasoningCardProps {
  event: Event;
  expandSignal: number | null;
}

export function ReasoningCard({ event, expandSignal }: ReasoningCardProps): React.ReactElement {
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    if (expandSignal !== null) {
      setExpanded(expandSignal > 0);
    }
  }, [expandSignal]);

  const previewText = (event.payload.text ?? '').replace(/\s+/g, ' ').trim();

  return (
    <article className="timeline-card reasoning-card">
      <button
        type="button"
        className="card-header collapsible-header"
        onClick={() => setExpanded((prev) => !prev)}
        aria-expanded={expanded}
      >
        <div className="card-header-left">
          {expanded ? <ChevronDown size={15} /> : <ChevronRight size={15} />}
          <span className="reasoning-icon">
            <Brain size={14} />
          </span>
          <span className="card-title-text">Model Reasoning</span>
          <span
            className="ui-only-badge"
            title="RFC-001 Security Guarantee: portable_to_api=false. Foreign reasoning blocks are preserved for UI audit only and NEVER forged as Claude thinking blocks."
          >
            <Lock size={11} />
            UI Only · Not Sent to CC API
          </span>
          {event.model && <span className="model-chip">{event.model}</span>}
        </div>
        <div className="card-header-right">
          <span className="seq-chip">#{event.seq}</span>
          <span className="event-time">{formatTimeOnly(event.timestamp)}</span>
        </div>
      </button>

      {!expanded && previewText && (
        <div className="reasoning-preview" onClick={() => setExpanded(true)}>
          <RedactedInline text={previewText} />
        </div>
      )}

      {expanded && (
        <div className="card-body reasoning-body">
          <div className="reasoning-text">
            <RedactedInline text={event.payload.text ?? ''} />
          </div>
        </div>
      )}
    </article>
  );
}
