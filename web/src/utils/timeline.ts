import type { Event } from '../types/ir';

export type TimelineFilter = 'all' | 'messages' | 'tools' | 'reasoning' | 'artifacts';

export type TimelineItem =
  | {
      type: 'message';
      key: string;
      event: Event;
    }
  | {
      type: 'reasoning';
      key: string;
      event: Event;
    }
  | {
      type: 'tool_pair';
      key: string;
      call?: Event;
      result?: Event;
      callId: string;
    }
  | {
      type: 'meta';
      key: string;
      event: Event;
    };

/**
 * Converts a flat events.jsonl stream into renderable TimelineItems,
 * pairing matching tool_call and tool_result events by payload.call_id.
 */
export function buildTimelineItems(events: Event[]): TimelineItem[] {
  const resultByCallId = new Map<string, Event>();
  for (const ev of events) {
    if (ev.kind === 'tool_result' && ev.payload.call_id) {
      resultByCallId.set(ev.payload.call_id, ev);
    }
  }

  const consumedResultIds = new Set<string>();
  const items: TimelineItem[] = [];

  for (const ev of events) {
    switch (ev.kind) {
      case 'user_message':
      case 'assistant_message':
        items.push({ type: 'message', key: ev.event_id, event: ev });
        break;

      case 'reasoning':
        items.push({ type: 'reasoning', key: ev.event_id, event: ev });
        break;

      case 'tool_call': {
        const callId = ev.payload.call_id ?? ev.event_id;
        const matchedResult = ev.payload.call_id ? resultByCallId.get(ev.payload.call_id) : undefined;
        if (matchedResult) {
          consumedResultIds.add(matchedResult.event_id);
        }
        items.push({
          type: 'tool_pair',
          key: `tool-${ev.event_id}`,
          call: ev,
          result: matchedResult,
          callId,
        });
        break;
      }

      case 'tool_result':
        if (consumedResultIds.has(ev.event_id)) {
          break;
        }
        items.push({
          type: 'tool_pair',
          key: `tool-orphan-${ev.event_id}`,
          result: ev,
          callId: ev.payload.call_id ?? ev.event_id,
        });
        break;

      case 'plan_update':
      case 'artifact_ref':
      case 'compaction_marker':
      default:
        items.push({ type: 'meta', key: ev.event_id, event: ev });
        break;
    }
  }

  return items;
}

export function matchesFilter(item: TimelineItem, filter: TimelineFilter): boolean {
  if (filter === 'all') return true;
  if (filter === 'messages') return item.type === 'message';
  if (filter === 'tools') return item.type === 'tool_pair';
  if (filter === 'reasoning') return item.type === 'reasoning';
  if (filter === 'artifacts') return item.type === 'meta';
  return true;
}

export function countByFilter(items: TimelineItem[]): Record<TimelineFilter, number> {
  const counts: Record<TimelineFilter, number> = {
    all: items.length,
    messages: 0,
    tools: 0,
    reasoning: 0,
    artifacts: 0,
  };
  for (const item of items) {
    if (item.type === 'message') counts.messages++;
    else if (item.type === 'tool_pair') counts.tools++;
    else if (item.type === 'reasoning') counts.reasoning++;
    else if (item.type === 'meta') counts.artifacts++;
  }
  return counts;
}
