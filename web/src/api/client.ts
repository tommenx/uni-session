import type { BundleDetail, BundleSummary, HealthResponse } from '../types/ir';

async function fetchJSON<T>(url: string, signal?: AbortSignal): Promise<T> {
  const res = await fetch(url, {
    headers: { Accept: 'application/json' },
    signal,
  });
  if (!res.ok) {
    let message = `HTTP ${res.status}`;
    try {
      const errBody = (await res.json()) as { error?: string };
      if (errBody.error) {
        message = `${res.status}: ${errBody.error}`;
      }
    } catch {
      // Ignore non-JSON error bodies.
    }
    throw new Error(message);
  }
  return (await res.json()) as T;
}

export async function fetchHealth(signal?: AbortSignal): Promise<HealthResponse> {
  return fetchJSON<HealthResponse>('/api/health', signal);
}

export async function fetchBundles(signal?: AbortSignal): Promise<BundleSummary[]> {
  return fetchJSON<BundleSummary[]>('/api/bundles', signal);
}

export async function fetchBundleDetail(id: string, signal?: AbortSignal): Promise<BundleDetail> {
  return fetchJSON<BundleDetail>(`/api/bundles/${encodeURIComponent(id)}`, signal);
}

export function getAttachmentURL(bundleId: string, attachmentPath: string): string {
  const encodedSegments = attachmentPath
    .split('/')
    .filter(Boolean)
    .map((seg) => encodeURIComponent(seg))
    .join('/');
  return `/api/bundles/${encodeURIComponent(bundleId)}/attachments/${encodedSegments}`;
}
