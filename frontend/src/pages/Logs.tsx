import { useEffect, useState } from 'react';
import { api } from '../api';
import { FhEvent, KIND_TEXT, LEVEL_TEXT, LiveState } from '../types';
import { fmtTime } from '../components/widgets';
import { AuditSection } from './Audit';

export const APP_VERSION = 'v1.0.12';

const PAGE_SIZE = 10;

// 日志页（右上角入口）：环境检测、记录、关于。
export function LogsPage({ st, refresh }: { st: LiveState; refresh: () => void }) {
  return (
    <>
      <AuditSection st={st} refresh={refresh} />
      <EventsCard />
      <AboutCard />
    </>
  );
}

// 记录：分页浏览，每页 10 条。
function EventsCard() {
  const [onlyImportant, setOnlyImportant] = useState(false);
  const [events, setEvents] = useState<FhEvent[]>([]);
  const [page, setPage] = useState(1);
  useEffect(() => {
    const load = () =>
      api<{ events: FhEvent[] }>(`/api/events?limit=200`)
        .then((d) => setEvents(d.events || []))
        .catch(() => {});
    load();
    const iv = setInterval(load, 20e3);
    return () => clearInterval(iv);
  }, []);

  const shown = onlyImportant ? events.filter((e) => e.level !== 'info') : events;
  const pages = Math.max(1, Math.ceil(shown.length / PAGE_SIZE));
  const cur = Math.min(page, pages);
  const slice = shown.slice((cur - 1) * PAGE_SIZE, cur * PAGE_SIZE);

  return (
    <div className="card">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
        <h3 className="section-title" style={{ margin: 0 }}>记录</h3>
        <label style={{ display: 'inline-flex', gap: 7, alignItems: 'center', fontSize: 13.5, color: 'var(--ink-2)', cursor: 'pointer' }}>
          <input type="checkbox" checked={onlyImportant}
            onChange={(e) => { setOnlyImportant(e.target.checked); setPage(1); }} />
          只看重要的
        </label>
      </div>
      <div style={{ marginTop: 8 }}>
        {slice.length === 0 && <p className="muted">还没有记录</p>}
        {slice.map((e) => (
          <div className="event-row" key={e.id} style={{ alignItems: 'flex-start' }}>
            <span className={`event-dot ${e.level}`} style={{ marginTop: 6 }} />
            <span className="event-time">{fmtTime(e.t)}</span>
            <span style={{ flex: 1 }}><div className="event-msg">{e.msg}</div></span>
            <span className="event-kind">{KIND_TEXT[e.kind] || e.kind} · {LEVEL_TEXT[e.level] || e.level}</span>
          </div>
        ))}
      </div>
      {pages > 1 && (
        <div className="pager">
          <button className="btn sm ghost" disabled={cur <= 1} onClick={() => setPage(cur - 1)}>‹ 上一页</button>
          <span className="muted" style={{ fontVariantNumeric: 'tabular-nums' }}>第 {cur} / {pages} 页 · 共 {shown.length} 条</span>
          <button className="btn sm ghost" disabled={cur >= pages} onClick={() => setPage(cur + 1)}>下一页 ›</button>
        </div>
      )}
    </div>
  );
}

function AboutCard() {
  return (
    <div className="card">
      <h3 className="section-title">关于风衡</h3>
      <p className="section-sub">R730xd CPU + Tesla P40 联合智能温控 · 飞牛 fnOS 应用</p>
      <div className="meta-row"><span>版本</span><span>{APP_VERSION}</span></div>
      <div className="meta-row"><span>开发者</span><span>gswxy</span></div>
      <div className="meta-row"><span>网站</span>
        <a href="https://gswxy.com/" target="_blank" rel="noreferrer">https://gswxy.com/</a>
      </div>
      <div className="meta-row"><span>GitHub</span>
        <a href="https://github.com/gswxy/fengheng" target="_blank" rel="noreferrer">https://github.com/gswxy/fengheng</a>
      </div>
    </div>
  );
}
