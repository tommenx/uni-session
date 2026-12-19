import React from 'react';
import { Bot, Paperclip, User } from 'lucide-react';
import type { Event } from '../types/ir';
import { getAttachmentURL } from '../api/client';
import { formatTimeOnly } from '../utils/format';
import { FormattedRichText } from './RedactedText';

interface MessageCardProps {
  event: Event;
  bundleId: string;
  isLiveBundle: boolean;
}

export function MessageCard({
  event,
  bundleId,
  isLiveBundle,
}: MessageCardProps): React.ReactElement {
  const isUser = event.kind === 'user_message';
  const attachments = event.payload.attachments ?? [];

  return (
    <article className={`timeline-card message-card ${isUser ? 'role-user' : 'role-assistant'}`}>
      <div className="card-header">
        <div className="card-header-left">
          <span className={`role-avatar ${isUser ? 'user' : 'assistant'}`}>
            {isUser ? <User size={13} /> : <Bot size={13} />}
          </span>
          <span className="role-name">{isUser ? 'User' : 'Assistant'}</span>
          {event.model && <span className="model-chip">{event.model}</span>}
          {event.turn_id && <span className="seq-chip">{event.turn_id}</span>}
        </div>
        <div className="card-header-right">
          <span className="seq-chip">#{event.seq}</span>
          <span className="event-time">{formatTimeOnly(event.timestamp)}</span>
        </div>
      </div>

      <div className="card-body">
        <FormattedRichText text={event.payload.text ?? ''} />

        {attachments.length > 0 && (
          <div className="attachment-chips">
            {attachments.map((att) =>
              isLiveBundle ? (
                <a
                  key={att}
                  href={getAttachmentURL(bundleId, att)}
                  target="_blank"
                  rel="noreferrer"
                  className="attachment-chip"
                >
                  <Paperclip size={12} />
                  <span>{att}</span>
                </a>
              ) : (
                <span key={att} className="attachment-chip static">
                  <Paperclip size={12} />
                  <span>{att}</span>
                </span>
              ),
            )}
          </div>
        )}
      </div>
    </article>
  );
}
