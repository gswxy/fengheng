import { useEffect, useState } from 'react';
import { api, put } from '../api';
import { Config, Sample } from '../types';
import { BarChart, LineChart, Series } from './charts';

// 贵州省居民阶梯电价（不满 1 千伏，元/度）。
// 阶梯按年计：一档 ≤3000 度/年，二档 3000-4700，三档 >4700。
// 每年 1 月 1 日阶梯清零，后端自动把档位切回一档。

interface DayEnergy { day: string; start: number; kwh: number; hours: number; cost: number }

function useEnergy() {
  const [energy, setEnergy] = useState<DayEnergy[]>([]);
  useEffect(() => {
    const load = () =>
      api<{ days: DayEnergy[] }>('/api/energy?days=31')
        .then((d) => setEnergy(d.days || []))
        .catch(() => {});
    load();
    const iv = setInterval(load, 60e3);
    return () => clearInterval(iv);
  }, []);
  return energy;
}

// 用电卡（首页）：统计 + 24h 功率 + 31 天用量。档位设置在「设置」页。
export function EnergyCard({ cfg, powerW }: { cfg: Config | null; powerW: number }) {
  const daily = useEnergy();
  const [samples, setSamples] = useState<Sample[]>([]);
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
  const todayE = daily.find((d) => new Date(d.start).toDateString() === now.toDateString());
  const todayKWh = todayE?.kwh ?? 0;
  const todayHours = todayE?.hours ?? 0;
  const monthDaily = daily.filter((d) => {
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
      <h3 className="section-title">用电与电费</h3>
      <p className="section-sub">每度 {price.toFixed(4)} 元 · 电价档位在「设置」里改</p>
      <div className="grid stat-grid">
        <Stat label="今天已用" value={todayKWh.toFixed(1)} unit="度"
          sub={`约 ${(todayE?.cost ?? todayKWh * price).toFixed(2)} 元${todayHours > 0 && todayHours < 20 ? ` · ${todayHours.toFixed(1)} 小时` : ''}`} />
        <Stat label="本月已用" value={monthKWh.toFixed(1)} unit="度" sub={`约 ${monthCost.toFixed(1)} 元`} />
        <Stat label="本月预计" value={estKWh > 0 ? estKWh.toFixed(0) : '—'} unit={estKWh > 0 ? '度' : ''}
          sub={estKWh > 0 ? `月底约 ${(estKWh * price).toFixed(0)} 元` : '积累几天数据后可预估'} />
        <Stat label="当前功率" value={powerW > 0 ? powerW.toFixed(0) : '—'} unit={powerW > 0 ? '瓦' : ''}
          sub={powerW > 0 ? `约 ${(powerW / 1000 * price).toFixed(2)} 元/小时` : ''} />
      </div>
      <div className="chart-legend" style={{ marginTop: 12 }}>
        <span className="legend-item"><span className="swatch" style={{ background: '#e8590c' }} />整机功率</span>
        <span className="legend-item"><span className="swatch" style={{ background: '#b08968' }} />其中显卡</span>
      </div>
      {samples.length === 0 ? <p className="muted">功率趋势积累中…</p>
        : <LineChart series={powerSeries} height={170} unit="W" />}
      <h3 className="section-title sub">每天用电（近 31 天）</h3>
      <BarChart bars={daily.map((d) => ({
        t: d.start, v: d.kwh,
        hint: `${d.day}：${d.kwh.toFixed(1)} 度（约 ${d.cost.toFixed(2)} 元${d.hours < 20 ? `，已统计 ${d.hours.toFixed(1)} 小时` : ''}）`,
      }))} unit=" 度" />
    </div>
  );
}

// 电价档位卡（设置页）。
export function TierCard({ cfg, onSaved }: { cfg: Config | null; onSaved: () => void }) {
  const [customPrice, setCustomPrice] = useState('');
  const [msg, setMsg] = useState('');
  const now = new Date();
  let tier = cfg?.electricityTier ?? 1;
  if (tier >= 1 && cfg?.electricityTierYear && cfg.electricityTierYear !== now.getFullYear()) tier = 1;
  const isCustom = tier === 0;

  const saveTier = async (t: number, custom?: number) => {
    setMsg('');
    try {
      if (t === 0) {
        const v = custom ?? Number(customPrice);
        if (!(v > 0 && v < 5)) throw new Error('请输入 0-5 之间的电价');
        await put('/api/config', { electricityTier: 0, electricityPrice: v });
      } else {
        await put('/api/config', { electricityTier: t });
      }
      setMsg('已保存');
      onSaved();
    } catch (e) { setMsg((e as Error).message); }
  };

  return (
    <div className="card">
      <h3 className="section-title">电价与档位</h3>
      <p className="section-sub">贵州居民阶梯电价（不满 1 千伏）</p>
      <div className="seg" style={{ flexWrap: 'wrap' }}>
        {[1, 2, 3].map((t) => (
          <button key={t} className={tier === t ? 'active' : ''} onClick={() => saveTier(t)}>
            {['一档', '二档', '三档'][t - 1]} {['0.4556', '0.5056', '0.7556'][t - 1]}
          </button>
        ))}
        <button className={isCustom ? 'active' : ''} onClick={() => saveTier(0, 0.55)}>自定义</button>
      </div>
      <p className="muted" style={{ margin: '10px 0 0' }}>
        单价：一档 0.4556 · 二档 0.5056 · 三档 0.7556 元/度（年阶梯：≤3000 度一档，3000-4700 二档，超出三档）。
        改档只影响之后的电费，历史账单按当时单价计算；每年 1 月 1 日自动回到一档。
      </p>
      {isCustom && (
        <div className="form-row">
          <label>自定义电价 元/度</label>
          <input type="number" step="0.0001" placeholder="0.55" value={customPrice}
            onChange={(e) => setCustomPrice(e.target.value)} style={{ width: 120 }} />
          <button className="btn sm" onClick={() => saveTier(0)}>保存</button>
        </div>
      )}
      {msg && <p className="muted" style={{ margin: '8px 0 0' }}>{msg}</p>}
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
