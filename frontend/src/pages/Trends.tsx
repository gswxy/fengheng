import { useEffect, useMemo, useState } from 'react';
import { api, put } from '../api';
import { Config, Sample } from '../types';
import { BarChart, LineChart, Series } from '../components/charts';

const RANGES = [
  { key: '24h', ms: 24 * 3600e3, label: '24 小时' },
  { key: '7d', ms: 7 * 24 * 3600e3, label: '7 天' },
  { key: '30d', ms: 30 * 24 * 3600e3, label: '30 天' },
];

type View = 'temp' | 'fan' | 'power';

export function TrendsPage({ cfg, onCfgSaved }: { cfg: Config | null; onCfgSaved: () => void }) {
  const [range, setRange] = useState('24h');
  const [view, setView] = useState<View>('temp');
  const [samples, setSamples] = useState<Sample[]>([]);
  const [loading, setLoading] = useState(true);
  const [price, setPrice] = useState(String(cfg?.electricityPrice ?? 0.55));

  useEffect(() => setPrice(String(cfg?.electricityPrice ?? 0.55)), [cfg]);

  useEffect(() => {
    let alive = true;
    const r = RANGES.find((x) => x.key === range)!;
    setLoading(true);
    api<{ samples: Sample[] }>(`/api/history?from=${Date.now() - r.ms}&to=${Date.now()}&points=720`)
      .then((d) => { if (alive) { setSamples(d.samples || []); setLoading(false); } })
      .catch(() => { if (alive) setLoading(false); });
    const iv = setInterval(() => {
      api<{ samples: Sample[] }>(`/api/history?from=${Date.now() - r.ms}&to=${Date.now()}&points=720`)
        .then((d) => { if (alive) setSamples(d.samples || []); })
        .catch(() => {});
    }, 60e3);
    return () => { alive = false; clearInterval(iv); };
  }, [range]);

  const fmtT = useMemo(() => {
    const r = RANGES.find((x) => x.key === range)!;
    return r.ms > 24 * 3600e3
      ? (t: number) => { const d = new Date(t); return `${d.getMonth() + 1}/${d.getDate()}`; }
      : (t: number) => { const d = new Date(t); return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`; };
  }, [range]);

  const mk = (get: (s: Sample) => number) => samples.map((s) => ({ t: s.t, v: get(s) }));

  const tempSeries: Series[] = [
    { label: 'CPU 1', color: '#d98324', points: mk((s) => s.cpu1) },
    { label: 'CPU 2', color: '#b08968', points: mk((s) => s.cpu2) },
    { label: '显卡', color: '#e8590c', points: mk((s) => s.gpu), area: true },
  ];
  const fanSeries: Series[] = [
    { label: '实际转速', color: '#b08968', points: mk((s) => s.fanAvgRpm) },
    {
      label: '设定风速', color: '#2c2925', dashed: true,
      points: samples.filter((s) => s.fanTarget >= 0).map((s) => ({ t: s.t, v: 2400 + s.fanTarget * 140 })),
    },
  ];
  const powerSeries: Series[] = [
    { label: '整机功率 W', color: '#e8590c', points: mk((s) => s.powerW), area: true },
    { label: '其中显卡 W', color: '#b08968', points: mk((s) => s.gpuPower) },
  ];

  // ── 电费统计：用后端精确积分（每条样本×30 秒），按天聚合 ──
  const [energy, setEnergy] = useState<{ day: string; start: number; kwh: number; hours: number }[]>([]);
  useEffect(() => {
    api<{ days: { day: string; start: number; kwh: number; hours: number }[] }>('/api/energy?days=31')
      .then((d) => setEnergy(d.days || []))
      .catch(() => {});
    const iv = setInterval(() => {
      api<{ days: { day: string; start: number; kwh: number; hours: number }[] }>('/api/energy?days=31')
        .then((d) => setEnergy(d.days || []))
        .catch(() => {});
    }, 60e3);
  }, []);

  const daily = energy.map((e) => ({ t: e.start, v: e.kwh, hours: e.hours }));

  const now = new Date();
  const todayE = daily.find((d) => new Date(d.t).toDateString() === now.toDateString());
  const todayKWh = todayE?.v ?? 0;
  const todayHours = todayE?.hours ?? 0;
  const monthDaily = daily.filter((d) => {
    const dt = new Date(d.t);
    return dt.getMonth() === now.getMonth() && dt.getFullYear() === now.getFullYear();
  });
  const monthKWh = monthDaily.reduce((a, d) => a + d.v, 0);
  const daysInMonth = new Date(now.getFullYear(), now.getMonth() + 1, 0).getDate();
  // 日均速率：只按"实际有数据的时间"折算（整天按 1 天，半天按 hours/24 天），
  // 今天的部分数据按比例折算后一起计入。
  const coveredDays = monthDaily.reduce((a, d) => a + Math.min(1, d.hours / 24), 0);
  const estKWh = coveredDays >= 0.2 ? (monthKWh / coveredDays) * daysInMonth : 0;
  const p = cfg?.electricityPrice ?? 0.55;

  const savePrice = async () => {
    const v = Number(price);
    if (!(v > 0 && v < 5)) { alert('请输入 0-5 之间的电价'); return; }
    try { await put('/api/config', { electricityPrice: v }); onCfgSaved(); } catch (e) { alert((e as Error).message); }
  };

  return (
    <>
      <div className="card">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
          <div className="seg">
            <button className={view === 'temp' ? 'active' : ''} onClick={() => setView('temp')}>🌡 温度</button>
            <button className={view === 'fan' ? 'active' : ''} onClick={() => setView('fan')}>🌀 风扇</button>
            <button className={view === 'power' ? 'active' : ''} onClick={() => setView('power')}>⚡ 用电</button>
          </div>
          <div className="range-tabs">
            {RANGES.map((r) => (
              <button key={r.key} className={range === r.key ? 'active' : ''} onClick={() => setRange(r.key)}>
                {r.label}
              </button>
            ))}
          </div>
        </div>
        {loading ? <p className="muted" style={{ marginTop: 12 }}>加载中…</p>
          : samples.length === 0 ? <p className="muted" style={{ marginTop: 12 }}>数据积累中（每 30 秒记一次，稍等片刻就有图了）</p>
            : view === 'temp' ? (
              <>
                <div className="chart-legend" style={{ marginTop: 12 }}>
                  {tempSeries.map((x) => <span className="legend-item" key={x.label}><span className="swatch" style={{ background: x.color }} />{x.label}</span>)}
                </div>
                <LineChart series={tempSeries} height={230} yMin={0} yMax={95} fmtTime={fmtT} />
              </>
            ) : view === 'fan' ? (
              <>
                <div className="chart-legend" style={{ marginTop: 12 }}>
                  <span className="legend-item"><span className="swatch" style={{ background: '#b08968' }} />实际转速</span>
                  <span className="legend-item"><span className="swatch" style={{ background: '#2c2925' }} />设定风速（换算）</span>
                </div>
                <LineChart series={fanSeries} height={230} fmtTime={fmtT} />
                <p className="muted">虚线断开 = 那段时间不是风衡在管风扇。</p>
              </>
            ) : (
              <>
                <div className="grid cols-2" style={{ marginTop: 12 }}>
                  <Stat label="今天已用" value={todayKWh.toFixed(1)} unit="度"
                    sub={`约 ${(todayKWh * p).toFixed(2)} 元${todayHours > 0 && todayHours < 20 ? `（今天已统计 ${todayHours.toFixed(1)} 小时）` : ''}`} />
                  <Stat label="本月已用" value={monthKWh.toFixed(1)} unit="度" sub={`约 ${(monthKWh * p).toFixed(1)} 元`} />
                  <Stat label="本月预计" value={estKWh > 0 ? estKWh.toFixed(0) : '—'} unit={estKWh > 0 ? '度' : ''}
                    sub={estKWh > 0 ? `月底约 ${(estKWh * p).toFixed(0)} 元` : '积累几天数据后可预估'} />
                  <div className="card" style={{ boxShadow: 'none', background: 'var(--surface-2)', marginTop: 0 }}>
                    <div className="muted" style={{ fontSize: 12.5 }}>电价（元/度）</div>
                    <div className="form-row" style={{ padding: 0 }}>
                      <input type="number" step="0.01" value={price}
                        onChange={(e) => setPrice(e.target.value)} style={{ width: 90 }} />
                      <button className="btn sm" onClick={savePrice}>保存</button>
                    </div>
                  </div>
                </div>
                <div className="chart-legend" style={{ marginTop: 8 }}>
                  <span className="legend-item"><span className="swatch" style={{ background: '#e8590c' }} />整机功率</span>
                  <span className="legend-item"><span className="swatch" style={{ background: '#b08968' }} />其中显卡</span>
                </div>
                <LineChart series={powerSeries} height={190} unit="W" fmtTime={fmtT} />
                <h3 className="section-title" style={{ marginTop: 14, fontSize: 14 }}>每天的用电量（度）</h3>
                <BarChart bars={daily.map((d) => ({
                  t: d.t, v: d.v,
                  hint: `${new Date(d.t).getMonth() + 1}/${new Date(d.t).getDate()}：${d.v.toFixed(1)} 度（约 ${(d.v * p).toFixed(2)} 元${d.hours < 20 ? `，已统计 ${d.hours.toFixed(1)} 小时` : ''}）`,
                }))} unit=" 度" />
              </>
            )}
      </div>
    </>
  );
}

function Stat({ label, value, unit, sub }: { label: string; value: string; unit: string; sub: string }) {
  return (
    <div className="card" style={{ boxShadow: 'none', background: 'var(--surface-2)', marginTop: 0 }}>
      <div className="muted" style={{ fontSize: 12.5 }}>{label}</div>
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 4, marginTop: 2 }}>
        <b style={{ fontSize: 30, fontVariantNumeric: 'tabular-nums' }}>{value}</b>
        <span style={{ color: 'var(--ink-3)' }}>{unit}</span>
      </div>
      <div className="muted" style={{ fontSize: 12.5 }}>{sub}</div>
    </div>
  );
}
