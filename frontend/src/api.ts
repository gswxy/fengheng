// API 与 SSE 客户端。凭据走 HttpOnly Cookie。
export async function api<T = unknown>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    ...init,
    headers: { 'Content-Type': 'application/json', ...(init?.headers || {}) },
    credentials: 'same-origin',
  });
  if (res.status === 401) {
    window.dispatchEvent(new CustomEvent('fh:unauthorized'));
    throw new Error('未登录或会话过期');
  }
  const body = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error((body as { error?: string }).error || `HTTP ${res.status}`);
  }
  return body as T;
}

export const post = <T = unknown>(path: string, body?: unknown) =>
  api<T>(path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) });

export const put = <T = unknown>(path: string, body: unknown) =>
  api<T>(path, { method: 'PUT', body: JSON.stringify(body) });

export function openStream(onState: (s: unknown) => void, onEvent: (e: unknown) => void) {
  const es = new EventSource('/api/stream');
  es.addEventListener('state', (m) => {
    try { onState(JSON.parse((m as MessageEvent).data)); } catch { /* 忽略坏帧 */ }
  });
  es.addEventListener('event', (m) => {
    try { onEvent(JSON.parse((m as MessageEvent).data)); } catch { /* 忽略坏帧 */ }
  });
  return es;
}
