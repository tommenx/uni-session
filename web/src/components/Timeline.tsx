import React, { useMemo, useState } from 'react';
import { ChevronsDownUp, ChevronsUpDown, History } from 'lucide-react';
import type { BundleDetail } from '../types/ir';
import {
  buildTimelineItems,
  countByFilter,
  matchesFilter,
  type TimelineFilter,
} from '../utils/timeline';
import { MessageCard } from './MessageCard';
import { MetaEventCard } from './MetaEventCard';
import { ReasoningCard } from './ReasoningCard';
import { ToolExecutionCard } from './ToolExecutionCard';

interface TimelineProps {
  bundle: BundleDetail;
  isLiveBundle: boolean;
}

const FILTER_TABS: { id: TimelineFilter; label: string; zh: string }[] = [
  { id: 'all', label: 'All', zh: '全部' },
  { id: 'messages', label: 'Messages', zh: '对话' },
  { id: 'tools', label: 'Tools', zh: '工具' },
  { id: 'reasoning', label: 'Reasoning', zh: '思考' },
  { id: 'artifacts', label: 'Artifacts', zh: '计划/产物' },
];

export function Timeline({ bundle, isLiveBundle }: TimelineProps): React.ReactElement {
  const [filter, setFilter] = useState<TimelineFilter>('all');
  // Positive number = expand all; negative number = collapse all; null = default per card.
  const [expandSignal, setExpandSignal] = useState<number | null>(null);

  const items = useMemo(() => buildTimelineItems(bundle.events), [bundle.events]);
  const counts = useMemo(() => countByFilter(items), [items]);
  const visibleItems = useMemo(
    () => items.filter((item) => matchesFilter(item, filter)),
    [items, filter],
  );

  const triggerExpandAll = () => {
    setExpandSignal((prev) => (prev !== null && prev > 0 ? prev + 1 : 1));
  };

  const triggerCollapseAll = () => {
    setExpandSignal((prev) => (prev !== null && prev < 0 ? prev - 1 : -1));
  };

  return (
    <section className="timeline-section">
      <div className="timeline-toolbar">
        <div className="timeline-toolbar-left">
          <span className="track-pill track-1">
            <History size={12} />
            Track 1 · Full Lossless Event Timeline
          </span>
          <span className="timeline-count-note">
            {bundle.events.length} raw events → {items.length} timeline items
          </span>
        </div>

        <div className="timeline-toolbar-right">
          <div className="timeline-filter-tabs" role="tablist" aria-label="Filter timeline events">
            {FILTER_TABS.map((tab) => {
              const active = filter === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  className={`timeline-tab ${active ? 'active' : ''}`}
                  onClick={() => setFilter(tab.id)}
                >
                  <span>{tab.label}</span>
                  <span className="tab-count">{counts[tab.id]}</span>
                </button>
              );
            })}
          </div>

          <div className="expand-controls">
            <button
              type="button"
              className="icon-text-btn"
              onClick={triggerExpandAll}
              title="展开所有折叠卡片"
            >
              <ChevronsUpDown size={13} />
              <span>Expand</span>
            </button>
            <button
              type="button"
              className="icon-text-btn"
              onClick={triggerCollapseAll}
              title="折叠所有卡片"
            >
              <ChevronsDownUp size={13} />
              <span>Collapse</span>
            </button>
          </div>
        </div>
      </div>

      {visibleItems.length === 0 ? (
        <div className="timeline-empty">
          <p>当前筛选条件下暂无事件。</p>
        </div>
      ) : (
        <div className="timeline-list">
          {visibleItems.map((item) => {
            switch (item.type) {
              case 'message':
                return (
                  <MessageCard
                    key={item.key}
                    event={item.event}
                    bundleId={bundle.manifest.uni_session_id}
                    isLiveBundle={isLiveBundle}
                  />
                );
              case 'reasoning':
                return (
                  <ReasoningCard
                    key={item.key}
                    event={item.event}
                    expandSignal={expandSignal}
                  />
                );
              case 'tool_pair':
                return (
                  <ToolExecutionCard
                    key={item.key}
                    call={item.call}
                    result={item.result}
                    callId={item.callId}
                    expandSignal={expandSignal}
                  />
                );
              case 'meta':
                return (
                  <MetaEventCard
                    key={item.key}
                    event={item.event}
                    bundleId={bundle.manifest.uni_session_id}
                    attachmentNames={bundle.attachment_names}
                    isLiveBundle={isLiveBundle}
                  />
                );
            }
          })}
        </div>
      )}
    </section>
  );
}
