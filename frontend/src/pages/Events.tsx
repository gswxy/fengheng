import { useEffect, useState } from 'react';
import { api } from '../api';
import { FhEvent, KIND_TEXT, LEVEL_TEXT } from '../types';
import { fmtTime } from '../components/widgets';

// 记录页：发生过的事，说人话。
export function EventsPage() {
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
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10, flexWrap: 'wrap', gap: 10 }}>
        <h3 className="section-title" style={{ margin: 0 }}>做了什么、发生过什么</h3>
        <label style={{ display: 'inline-flex', gap: 7, alignItems: 'center', fontSize: 13.5, color: 'var(--ink-2)', cursor: 'pointer' }}>
          <input type="checkbox" checked={onlyImportant} onChange={(e) => setOnlyImportant(e.target.checked)} />
          只看重要的
        </label>
      </div>
      {shown.length === 0 && <p className="muted">还没有记录</p>}
      {shown.map((e) => (
        <div className="event-row" key={e.id} style={{ alignItems: 'flex-start' }}>
          <span className={`event-dot ${e.level}`} style={{ marginTop: 6 }} />
          <span className="event-time">{fmtTime(e.t)}</span>
          <span style={{ flex: 1 }}>
            <div className="event-msg">{e.msg}</div>
          </span>
          <span className="event-kind">{KIND_TEXT[e.kind] || e.kind} · {LEVEL_TEXT[e.level] || e.level}</span>
        </div>
      ))}
    </div>
  );
}
