import React, { useRef } from 'react';
import {
  Database,
  FolderOpen,
  Layers,
  Moon,
  RefreshCw,
  Search,
  ShieldAlert,
  Sparkles,
  Sun,
  X,
} from 'lucide-react';
import type { BundleSummary } from '../types/ir';
import { formatShortTime, getHarnessMeta } from '../utils/format';

export type HarnessFilter = 'all' | 'codex' | 'agy' | 'workbuddy' | 'claude_code';

interface SidebarProps {
  summaries: BundleSummary[];
  selectedId: string | null;
  searchQuery: string;
  harnessFilter: HarnessFilter;
  dataSourceMode: 'live' | 'demo' | 'local';
  liveBundleCount: number | null;
  loading: boolean;
  theme: 'dark' | 'light';
  onSelect: (id: string) => void;
  onSearchChange: (q: string) => void;
  onHarnessFilterChange: (f: HarnessFilter) => void;
  onLoadDemo: () => void;
  onRefreshLive: () => void;
  onUploadLocalFile: (file: File) => void;
  onToggleTheme: () => void;
}

const BASE_FILTERS: { id: HarnessFilter; label: string }[] = [
  { id: 'all', label: 'All' },
  { id: 'codex', label: 'Codex' },
  { id: 'agy', label: 'AGY' },
  { id: 'workbuddy', label: 'WorkBuddy' },
];

export function Sidebar({
  summaries,
  selectedId,
  searchQuery,
  harnessFilter,
  dataSourceMode,
  liveBundleCount,
  loading,
  theme,
  onSelect,
  onSearchChange,
  onHarnessFilterChange,
  onLoadDemo,
  onRefreshLive,
  onUploadLocalFile,
  onToggleTheme,
}: SidebarProps): React.ReactElement {
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const hasClaudeSessions = summaries.some((s) => s.harness.toLowerCase() === 'claude_code');
  const filterPills = hasClaudeSessions
    ? [...BASE_FILTERS, { id: 'claude_code' as HarnessFilter, label: 'CC' }]
    : BASE_FILTERS;

  const normalizedQuery = searchQuery.trim().toLowerCase();
  const filtered = summaries.filter((item) => {
    if (harnessFilter !== 'all' && item.harness.toLowerCase() !== harnessFilter) {
      return false;
    }
    if (!normalizedQuery) return true;
    const haystack = [
      item.title,
      item.uni_session_id,
      item.native_session_id,
      item.cwd,
      item.harness,
    ]
      .join(' ')
      .toLowerCase();
    return haystack.includes(normalizedQuery);
  });

  const handleFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    if (file) {
      onUploadLocalFile(file);
    }
    e.target.value = '';
  };

  return (
    <aside className="sidebar">
      {/* Brand Header */}
      <div className="sidebar-brand">
        <div className="brand-left">
          <div className="brand-logo">
            <Layers size={18} />
          </div>
          <div>
            <div className="brand-title">Uni-Session Replay</div>
            <div className="brand-subtitle">Dual-Track IR v1.0 · CC Handoff</div>
          </div>
        </div>
        <div className="brand-actions">
          <button
            type="button"
            className="icon-btn"
            onClick={onRefreshLive}
            title="刷新本地 Replay Server 会话列表"
            disabled={loading}
          >
            <RefreshCw size={14} className={loading ? 'spin' : ''} />
          </button>
          <button
            type="button"
            className="icon-btn"
            onClick={onToggleTheme}
            title={theme === 'dark' ? '切换浅色主题' : '切换深色主题'}
          >
            {theme === 'dark' ? <Sun size={14} /> : <Moon size={14} />}
          </button>
        </div>
      </div>

      {/* Mode Status Bar */}
      <div className="sidebar-status-row">
        <span className={`source-dot mode-${dataSourceMode}`} />
        <span className="source-label">
          {dataSourceMode === 'live'
            ? `Live Server · ${liveBundleCount ?? summaries.length} bundles`
            : dataSourceMode === 'local'
              ? `Local JSON · ${summaries.length} loaded`
              : `Demo Mode · ${summaries.length} sample bundles`}
        </span>
      </div>

      {/* Search Input */}
      <div className="sidebar-search">
        <Search size={14} className="search-icon" />
        <input
          type="text"
          value={searchQuery}
          onChange={(e) => onSearchChange(e.target.value)}
          placeholder="搜索标题、Session ID、目录..."
          aria-label="Search sessions"
        />
        {searchQuery && (
          <button
            type="button"
            className="search-clear"
            onClick={() => onSearchChange('')}
            aria-label="Clear search"
          >
            <X size={13} />
          </button>
        )}
      </div>

      {/* Harness Filter Pills */}
      <div className="harness-filters" role="tablist" aria-label="Filter by harness">
        {filterPills.map((pill) => {
          const active = harnessFilter === pill.id;
          return (
            <button
              key={pill.id}
              type="button"
              role="tab"
              aria-selected={active}
              className={`filter-pill ${active ? 'active' : ''}`}
              onClick={() => onHarnessFilterChange(pill.id)}
            >
              {pill.label}
            </button>
          );
        })}
      </div>

      {/* Session Cards List */}
      <div className="session-list">
        {filtered.length === 0 ? (
          <div className="sidebar-empty">
            <Database size={22} />
            <p>未找到匹配的会话记录</p>
            <span className="sidebar-empty-hint">
              点击下方“Load Demo Bundle”体验双轨回放，或导入本地 Bundle JSON。
            </span>
          </div>
        ) : (
          filtered.map((item) => {
            const meta = getHarnessMeta(item.harness);
            const isSelected = item.uni_session_id === selectedId;
            return (
              <button
                key={item.uni_session_id}
                type="button"
                className={`session-card ${isSelected ? 'selected' : ''}`}
                onClick={() => onSelect(item.uni_session_id)}
              >
                <div className="session-card-top">
                  <span className={`harness-badge small tone-${meta.tone}`}>{meta.shortLabel}</span>
                  <span className="session-time">{formatShortTime(item.updated_at)}</span>
                </div>
                <div className="session-card-title">{item.title || '(Untitled Session)'}</div>
                <div className="session-card-meta">
                  <span>
                    {item.stats.turn_count} turns · {item.stats.tool_call_count} tools
                  </span>
                  <div className="session-card-badges">
                    {item.has_handoff && (
                      <span className="mini-badge handoff" title="Track 2 Handoff Ready">
                        T2
                      </span>
                    )}
                    {item.redaction.redacted_count > 0 && (
                      <span
                        className="mini-badge redacted"
                        title={`${item.redaction.redacted_count} secrets redacted locally`}
                      >
                        <ShieldAlert size={10} />
                        {item.redaction.redacted_count}
                      </span>
                    )}
                  </div>
                </div>
              </button>
            );
          })
        )}
      </div>

      {/* Bottom Fallback / Demo Actions */}
      <div className="sidebar-footer">
        <button type="button" className="footer-btn accent" onClick={onLoadDemo}>
          <Sparkles size={14} />
          <span>Load Demo Bundle</span>
        </button>
        <button
          type="button"
          className="footer-btn"
          onClick={() => fileInputRef.current?.click()}
        >
          <FolderOpen size={14} />
          <span>Open Local JSON</span>
        </button>
        <input
          ref={fileInputRef}
          type="file"
          accept=".json,application/json"
          className="sr-only"
          onChange={handleFileChange}
        />
      </div>
    </aside>
  );
}
