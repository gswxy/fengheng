import { useEffect, useState } from 'react';
import { api, put } from '../api';
import { Config, Sample } from '../types';
import { LineChart, Series } from './charts';

// 贵州省居民阶梯电价（不满 1 千伏，元/度）。
// 阶梯按年计：一档 ≤3000 度/年，二档 3000-4700，三档 >4700。
// 每年 1 月 1 日阶梯清零，后端自动把档位切回一档。
interface DayEnergy { day: string; start: number; kwh: number; hours: number; cost: number }

// 用电卡（首页右 2/3）：三个统计 + 24h 功率曲线；电价档位面板由首页
// 在卡片下方整行展开（窄卡内塞表单太挤）。
export function EnergyCard({ cfg, powerW, tierOpen, onToggleTier }: {
  cfg: Config | null; powerW: number; tierOpen: boolean; onToggleTier: () => void;
}) {
  const [energy, setEnergy] = useState<DayEnergy[]>([]);
  const [samples, setSamples] = useState<Sample[]>([]);

  useEffect(() => {
    const load = () =>
      api<{ days: DayEnergy[] }>('/api/energy?days=31')
        .then((d) => setEnergy(d.days || []))
        .catch(() => {});
    load();
    const iv = setInterval(load, 60e3);
    return () => clearInterval(iv);
  }, []);
  useEffect(() => {
    const load = () =>
      api<{ samples: Sample[] }>(`/api/history?from=${Date.now() - 24 * 3600e3}&to=${Date.now()}&points=480`)
        .then((d) => setSamples(d.samples || []))
        .catch(() => {});
    load();
    const iv = setInterval(load, 60e3);
    return () => clearInterval(iv);
  }, []);

  const price = cfg?.electricityPrice ?? 0.55;
  const now = new Date();
  const todayE = energy.find((d) => new Date(d.start).toDateString() === now.toDateString());
  const todayKWh = todayE?.kwh ?? 0;
  const monthDaily = energy.filter((d) => {
    const dt = new Date(d.start);
    return dt.getMonth() === now.getMonth() && dt.getFullYear() === now.getFullYear();
  });
  const monthKWh = monthDaily.reduce((a, d) => a + d.kwh, 0);
  const monthCost = monthDaily.reduce((a, d) => a + d.cost, 0);
  const daysInMonth = new Date(now.getFullYear(), now.getMonth() + 1, 0).getDate();
  const coveredDays = monthDaily.reduce((a, d) => a + Math.min(1, d.hours / 24), 0);
  const estKWh = coveredDays >= 0.2 ? (monthKWh / coveredDays) * daysInMonth : 0;

  const powerSeries: Series[] = [
    { label: '整机功率 W', color: '#e8590c', area: true, points: samples.map((s) => ({ t: s.t, v: s.powerW })) },
    { label: '其中显卡 W', color: '#b08968', points: samples.map((s) => ({ t: s.t, v: s.gpuPower })) },
  ];

  return (
    <div className="card">
      <div className="fan-card-head">
        <div>
          <h3 className="section-title">用电与电费</h3>
          <p className="section-sub" style={{ marginBottom: 0 }}>
            当前 {powerW > 0 ? <b>{powerW.toFixed(0)}W</b> : '—'}
            {powerW > 0 && <> · 约 {(powerW / 1000 * price).toFixed(2)} 元/小时</>}
          </p>
        </div>
        <button className="btn ghost sm" onClick={onToggleTier}>
          电价设置 {tierOpen ? '▲' : '▼'}
        </button>
      </div>

      <div className="grid stat-grid" style={{ marginTop: 12 }}>
        <Stat label="今天已用" value={todayKWh.toFixed(1)} unit="度"
          sub={`约 ${(todayE?.cost ?? todayKWh * price).toFixed(2)} 元`} />
        <Stat label="本月已用" value={monthKWh.toFixed(1)} unit="度" sub={`约 ${monthCost.toFixed(1)} 元`} />
        <Stat label="本月预计" value={estKWh > 0 ? estKWh.toFixed(0) : '—'} unit={estKWh > 0 ? '度' : ''}
          sub={estKWh > 0 ? `月底约 ${(estKWh * price).toFixed(0)} 元` : '积累几天后可预估'} />
      </div>

      <div className="chart-legend" style={{ marginTop: 12 }}>
        <span className="legend-item"><span className="swatch" style={{ background: '#e8590c' }} />整机功率</span>
        <span className="legend-item"><span className="swatch" style={{ background: '#b08968' }} />其中显卡</span>
      </div>
      {samples.length === 0 ? <p className="muted">功率趋势积累中…</p>
        : <LineChart series={powerSeries} height={160} unit="W" />}
    </div>
  );
}

// 电价档位面板（首页整行展开）：先选档再点保存，不点不生效。
export function TierPanel({ cfg, onSaved }: { cfg: Config | null; onSaved: () => void }) {
  const now = new Date();
  let cur = cfg?.electricityTier ?? 1;
  if (cur >= 1 && cfg?.electricityTierYear && cfg.electricityTierYear !== now.getFullYear()) cur = 1;
  const [sel, setSel] = useState<number>(cur);
  const [customPrice, setCustomPrice] = useState('');
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const dirty = sel !== cur || (sel === 0 && customPrice !== '');
  const save = async () => {
    setMsg(''); setErr('');
    try {
      if (sel === 0) {
        const v = Number(customPrice);
        if (!(v > 0 && v < 5)) throw new Error('请输入 0-5 之间的自定义电价');
        await put('/api/config', { electricityTier: 0, electricityPrice: v });
      } else {
        await put('/api/config', { electricityTier: sel });
      }
      setMsg('已保存，从现在起按新档位计费');
      onSaved();
    } catch (e) { setErr((e as Error).message); }
  };
  return (
    <div className="tier-bar">
      <span className="form-label">电价档位</span>
      <div className="seg">
        {[1, 2, 3].map((t) => (
          <button key={t} className={sel === t ? 'active' : ''} onClick={() => setSel(t)}>
            {['一档', '二档', '三档'][t - 1]} {['0.4556', '0.5056', '0.7556'][t - 1]}
          </button>
        ))}
        <button className={sel === 0 ? 'active' : ''} onClick={() => setSel(0)}>自定义</button>
      </div>
      {sel === 0 && (
        <input type="number" step="0.0001" placeholder="元/度" value={customPrice}
          onChange={(e) => setCustomPrice(e.target.value)} style={{ width: 110 }} />
      )}
      <button className="btn sm primary" disabled={!dirty} onClick={save}>保存</button>
      <span className="muted">贵州居民阶梯（年用电 ≤3000 度一档，3000-4700 二档，超出三档）· 改档只影响之后的电费 · 每年 1 月 1 日自动回一档</span>
      {msg && <span className="muted" style={{ color: 'var(--ok)' }}>{msg}</span>}
      {err && <span className="err-text">{err}</span>}
    </div>
  );
}

function Stat({ label, value, unit, sub }: { label: string; value: string; unit: string; sub: string }) {
  return (
    <div className="stat-box">
      <div className="muted" style={{ fontSize: 12.5 }}>{label}</div>
      <div style={{ display: 'flex', alignItems: 'baseline', gap: 4, marginTop: 2 }}>
        <b style={{ fontSize: 28, fontVariantNumeric: 'tabular-nums' }}>{value}</b>
        <span style={{ color: 'var(--ink-3)' }}>{unit}</span>
      </div>
      <div className="muted" style={{ fontSize: 12.5 }}>{sub}</div>
    </div>
  );
}
