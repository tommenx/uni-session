import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { AlertCircle, CheckCircle2, Layers, Sparkles } from 'lucide-react';
import { fetchBundleDetail, fetchBundles, fetchHealth } from './api/client';
import { ControlBanner } from './components/ControlBanner';
import { Sidebar, type HarnessFilter } from './components/Sidebar';
import { Timeline } from './components/Timeline';
import { DEMO_BUNDLES, detailToSummary } from './data/demoBundle';
import type { BundleDetail, BundleSummary } from './types/ir';
import { parseLocalBundleJSON } from './utils/format';

interface ToastState {
  id: number;
  kind: 'success' | 'error' | 'info';
  message: string;
}

export function App(): React.ReactElement {
  const [theme, setTheme] = useState<'dark' | 'light'>(() => {
    const saved = window.localStorage.getItem('uni-session-theme');
    return saved === 'light' ? 'light' : 'dark';
  });

  const [dataSourceMode, setDataSourceMode] = useState<'live' | 'demo' | 'local'>('demo');
  const [liveBundleCount, setLiveBundleCount] = useState<number | null>(null);
  const [summaries, setSummaries] = useState<BundleSummary[]>(() =>
    DEMO_BUNDLES.map(detailToSummary),
  );
  const [cachedDetails, setCachedDetails] = useState<Record<string, BundleDetail>>(() => {
    const map: Record<string, BundleDetail> = {};
    for (const b of DEMO_BUNDLES) {
      map[b.manifest.uni_session_id] = b;
    }
    return map;
  });

  const [selectedId, setSelectedId] = useState<string | null>(
    DEMO_BUNDLES[0]?.manifest.uni_session_id ?? null,
  );
  const [searchQuery, setSearchQuery] = useState('');
  const [harnessFilter, setHarnessFilter] = useState<HarnessFilter>('all');

  const [loadingList, setLoadingList] = useState(false);
  const [loadingDetail, setLoadingDetail] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [toast, setToast] = useState<ToastState | null>(null);

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    window.localStorage.setItem('uni-session-theme', theme);
  }, [theme]);

  const showToast = useCallback((message: string, kind: ToastState['kind'] = 'success') => {
    const id = Date.now();
    setToast({ id, kind, message });
    window.setTimeout(() => {
      setToast((curr) => (curr?.id === id ? null : curr));
    }, 2800);
  }, []);

  const loadLiveBundles = useCallback(
    async (silentFallback = false) => {
      setLoadingList(true);
      try {
        const [health, list] = await Promise.all([fetchHealth(), fetchBundles()]);
        setLiveBundleCount(health.bundle_count);

        if (list.length > 0) {
          setDataSourceMode('live');
          setSummaries(list);
          setSelectedId((prev) =>
            prev && list.some((s) => s.uni_session_id === prev) ? prev : list[0].uni_session_id,
          );
          if (!silentFallback) {
            showToast(`已从 Replay Server 加载 ${list.length} 条会话`, 'success');
          }
        } else {
          setDataSourceMode('demo');
          const demoSummaries = DEMO_BUNDLES.map(detailToSummary);
          setSummaries(demoSummaries);
          setSelectedId(demoSummaries[0]?.uni_session_id ?? null);
          if (!silentFallback) {
            showToast('Replay Server 暂无 .usession 文件，已展示内置演示会话', 'info');
          }
        }
      } catch {
        setLiveBundleCount(null);
        setDataSourceMode('demo');
        const demoSummaries = DEMO_BUNDLES.map(detailToSummary);
        setSummaries(demoSummaries);
        setSelectedId((prev) =>
          prev && demoSummaries.some((s) => s.uni_session_id === prev)
            ? prev
            : demoSummaries[0]?.uni_session_id ?? null,
        );
        if (!silentFallback) {
          showToast('未检测到运行中的 Replay Server，已切换到内置演示数据', 'info');
        }
      } finally {
        setLoadingList(false);
      }
    },
    [showToast],
  );

  useEffect(() => {
    void loadLiveBundles(true);
  }, [loadLiveBundles]);

  // Fetch live bundle detail whenever a live session is selected.
  useEffect(() => {
    if (dataSourceMode !== 'live' || !selectedId) return;
    const controller = new AbortController();
    setLoadingDetail(true);
    fetchBundleDetail(selectedId, controller.signal)
      .then((detail) => {
        setCachedDetails((prev) => ({ ...prev, [selectedId]: detail }));
      })
      .catch((err: unknown) => {
        if (controller.signal.aborted) return;
        const msg = err instanceof Error ? err.message : '未知错误';
        showToast(`加载会话详情失败：${msg}`, 'error');
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setLoadingDetail(false);
        }
      });

    return () => controller.abort();
  }, [dataSourceMode, selectedId, showToast]);

  const activeBundle: BundleDetail | null = useMemo(() => {
    if (!selectedId) return null;
    return cachedDetails[selectedId] ?? null;
  }, [selectedId, cachedDetails]);

  const handleLoadDemo = useCallback(() => {
    const demoMap: Record<string, BundleDetail> = {};
    for (const b of DEMO_BUNDLES) {
      demoMap[b.manifest.uni_session_id] = b;
    }
    setCachedDetails((prev) => ({ ...prev, ...demoMap }));
    const demoSummaries = DEMO_BUNDLES.map(detailToSummary);
    setSummaries(demoSummaries);
    setDataSourceMode('demo');
    setHarnessFilter('all');
    setSearchQuery('');
    setSelectedId(demoSummaries[0]?.uni_session_id ?? null);
    showToast('已加载内置 Dual-Track 演示会话（Codex / WorkBuddy / AGY）', 'success');
  }, [showToast]);

  const handleUploadLocalFile = useCallback(
    async (file: File) => {
      try {
        const text = await file.text();
        const parsed = parseLocalBundleJSON(JSON.parse(text));
        const id = parsed.manifest.uni_session_id;
        const summary = detailToSummary(parsed);

        setCachedDetails((prev) => ({ ...prev, [id]: parsed }));
        setSummaries((prev) => {
          const rest = prev.filter((item) => item.uni_session_id !== id);
          return [summary, ...rest];
        });
        setDataSourceMode('local');
        setHarnessFilter('all');
        setSelectedId(id);
        showToast(`已导入本地 Bundle JSON：${parsed.manifest.title || id}`, 'success');
      } catch (err: unknown) {
        const msg = err instanceof Error ? err.message : 'JSON 解析失败';
        showToast(`导入失败：${msg}`, 'error');
      }
    },
    [showToast],
  );

  const handleCopy = useCallback(
    async (key: string, value: string, label: string) => {
      try {
        if (navigator.clipboard?.writeText) {
          await navigator.clipboard.writeText(value);
        } else {
          const ta = document.createElement('textarea');
          ta.value = value;
          ta.style.position = 'fixed';
          ta.style.opacity = '0';
          document.body.appendChild(ta);
          ta.select();
          document.execCommand('copy');
          document.body.removeChild(ta);
        }
        setCopiedKey(key);
        showToast(`已复制 ${label}`, 'success');
        window.setTimeout(() => {
          setCopiedKey((curr) => (curr === key ? null : curr));
        }, 1800);
      } catch {
        showToast('复制失败，请手动选中命令复制', 'error');
      }
    },
    [showToast],
  );

  const handleExportJSON = useCallback(
    (bundle: BundleDetail) => {
      const json = JSON.stringify(bundle, null, 2);
      const blob = new Blob([json + '\n'], { type: 'application/json;charset=utf-8' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `${bundle.manifest.uni_session_id}.bundle.json`;
      document.body.appendChild(a);
      a.click();
      document.body.removeChild(a);
      URL.revokeObjectURL(url);
      showToast(`已导出 ${bundle.manifest.uni_session_id}.bundle.json`, 'success');
    },
    [showToast],
  );

  return (
    <div className="app-shell">
      <Sidebar
        summaries={summaries}
        selectedId={selectedId}
        searchQuery={searchQuery}
        harnessFilter={harnessFilter}
        dataSourceMode={dataSourceMode}
        liveBundleCount={liveBundleCount}
        loading={loadingList}
        theme={theme}
        onSelect={setSelectedId}
        onSearchChange={setSearchQuery}
        onHarnessFilterChange={setHarnessFilter}
        onLoadDemo={handleLoadDemo}
        onRefreshLive={() => void loadLiveBundles(false)}
        onUploadLocalFile={(f) => void handleUploadLocalFile(f)}
        onToggleTheme={() => setTheme((prev) => (prev === 'dark' ? 'light' : 'dark'))}
      />

      <main className="main-panel">
        {loadingDetail && !activeBundle ? (
          <div className="main-empty">
            <Layers size={28} />
            <p>正在加载会话完整轨迹...</p>
          </div>
        ) : activeBundle ? (
          <div className="main-content-scroll">
            <ControlBanner
              bundle={activeBundle}
              copiedKey={copiedKey}
              onCopy={(k, v, l) => void handleCopy(k, v, l)}
              onExportJSON={handleExportJSON}
            />
            <Timeline bundle={activeBundle} isLiveBundle={dataSourceMode === 'live'} />
          </div>
        ) : (
          <div className="main-empty">
            <Layers size={32} />
            <h2>欢迎使用 Uni-Session Dual-Track Replay</h2>
            <p>请在左侧选择一条会话，或点击下方加载内置演示数据。</p>
            <button type="button" className="action-btn primary" onClick={handleLoadDemo}>
              <Sparkles size={14} />
              <span>Load Demo Bundle</span>
            </button>
          </div>
        )}
      </main>

      {toast && (
        <div className={`toast toast-${toast.kind}`} role="status" aria-live="polite">
          {toast.kind === 'error' ? <AlertCircle size={15} /> : <CheckCircle2 size={15} />}
          <span>{toast.message}</span>
        </div>
      )}
    </div>
  );
}

export default App;
