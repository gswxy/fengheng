import { useEffect, useState } from 'react';
import { api } from '../api';
import { Config, FhEvent, KIND_TEXT, LEVEL_TEXT, LiveState } from '../types';
import { fmtTime } from '../components/widgets';
import { AuditSection } from './Audit';
import { TierCard } from '../components/energy';

export const APP_VERSION = 'v1.0.8';

// 设置页（右上角入口）：环境检测、电价档位、记录、关于。
export function SettingsPage({
  st, cfg, refresh, refreshCfg,
}: { st: LiveState; cfg: Config | null; refresh: () => void; refreshCfg: () => void }) {
  return (
    <>
      <TierCard cfg={cfg} onSaved={refreshCfg} />
      <AuditSection st={st} refresh={refresh} />
      <EventsCard />
      <AboutCard />
    </>
  );
}

// 记录（原独立页面并入）。
function EventsCard() {
  const [onlyImportant, setOnlyImportant] = useState(false);
  const [events, setEvents] = useState<FhEvent[]>([]);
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
  return (
    <div className="card">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
        <h3 className="section-title" style={{ margin: 0 }}>记录</h3>
        <label style={{ display: 'inline-flex', gap: 7, alignItems: 'center', fontSize: 13.5, color: 'var(--ink-2)', cursor: 'pointer' }}>
          <input type="checkbox" checked={onlyImportant} onChange={(e) => setOnlyImportant(e.target.checked)} />
          只看重要的
        </label>
      </div>
      <div style={{ marginTop: 8 }}>
        {shown.length === 0 && <p className="muted">还没有记录</p>}
        {shown.slice(0, 100).map((e) => (
          <div className="event-row" key={e.id} style={{ alignItems: 'flex-start' }}>
            <span className={`event-dot ${e.level}`} style={{ marginTop: 6 }} />
            <span className="event-time">{fmtTime(e.t)}</span>
            <span style={{ flex: 1 }}><div className="event-msg">{e.msg}</div></span>
            <span className="event-kind">{KIND_TEXT[e.kind] || e.kind} · {LEVEL_TEXT[e.level] || e.level}</span>
          </div>
        ))}
      </div>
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
      <div className="meta-row"><span>源码</span>
        <a href="https://github.com/gswxy/fengheng" target="_blank" rel="noreferrer">github.com/gswxy/fengheng</a>
      </div>
      <p className="muted" style={{ marginTop: 10 }}>
        风衡通过最小权限的特权守护（fh-guard）执行 IPMI 操作；异常时自动把风扇置于安全状态。
        仅供个人服务器使用，请保留机箱通风良好。
      </p>
    </div>
  );
}
