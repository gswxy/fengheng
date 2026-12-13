import { useState } from 'react';
import { put } from '../api';
import { Config, Curve, CurvePoint } from '../types';
import { LineChart, Series } from './charts';

// 高级调速面板：内联在“风扇”卡的可折叠区域（曲线、保护线、静音节奏、专业选项）。
export function AdvancedPanel({ cfg, onSaved }: { cfg: Config; onSaved: () => void }) {
  const [draft, setDraft] = useState<Config>(cfg);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const set = <K extends keyof Config>(k: K, v: Config[K]) => setDraft({ ...draft, [k]: v });
  const save = async () => {
    setErr(''); setMsg('');
    try {
      await put('/api/config', draft);
      setMsg('已保存');
      onSaved();
    } catch (e) { setErr((e as Error).message); }
  };
  const applyQuiet = () => {
    // 危险线必须高于曲线最高点（后端校验），取 max(85, 最高点+2)。
    const safeProtect = (pts: CurvePoint[]) => Math.max(85, Math.max(...pts.map((p) => p.temp)) + 2);
    setDraft({
      ...draft,
      cpuCurve: { ...draft.cpuCurve, protectAt: safeProtect(draft.cpuCurve.points) },
      gpuCurve: { ...draft.gpuCurve, protectAt: safeProtect(draft.gpuCurve.points) },
      holdSeconds: 30,
      downStepPct: 8,
      downMinIntervalSec: 20,
      deadbandPct: 3,
    });
    setMsg('已应用静音推荐（记得点「保存」）');
  };
  return (
    <div className="advanced-panel">
      <div className="grid cols-2">
        <CurveEditor title="处理器曲线（两颗取更热的）" curve={draft.cpuCurve}
          onChange={(c) => set('cpuCurve', c)} maxTemp={95} color="#d98324" />
        <CurveEditor title="显卡 P40 曲线" curve={draft.gpuCurve}
          onChange={(c) => set('gpuCurve', c)} maxTemp={90} color="#e8590c" />
      </div>

      <h3 className="section-title sub">保护线</h3>
      <NumRow label="处理器危险线 °C" v={draft.cpuCurve.protectAt} min={75} max={92} hint="默认 85"
        onChange={(v) => set('cpuCurve', { ...draft.cpuCurve, protectAt: v })} />
      <NumRow label="显卡危险线 °C" v={draft.gpuCurve.protectAt} min={70} max={88}
        hint="默认 80 · P40 曾在 93-96°C 崩溃，不建议高于 85"
        onChange={(v) => set('gpuCurve', { ...draft.gpuCurve, protectAt: v })} />

      <h3 className="section-title sub">静音与节奏</h3>
      <div className="form-row">
        <label>最低转速</label>
        <input type="range" min={15} max={40} value={draft.minFanPct}
          onChange={(e) => set('minFanPct', Number(e.target.value))} style={{ flex: 1, minWidth: 140 }} />
        <b style={{ width: 36 }}>{draft.minFanPct}%</b>
      </div>
      <NumRow label="降温等待 秒" v={draft.holdSeconds} min={10} max={300} hint="凉了等多久才降速，调小更快安静"
        onChange={(v) => set('holdSeconds', v)} />
      <NumRow label="每步降幅 %" v={draft.downStepPct} min={1} max={20} hint="调大降得快"
        onChange={(v) => set('downStepPct', v)} />
      <NumRow label="降速间隔 秒" v={draft.downMinIntervalSec} min={10} max={120}
        onChange={(v) => set('downMinIntervalSec', v)} />

      <h3 className="section-title sub">专业选项</h3>
      <NumRow label="调速周期 秒" v={draft.tickSeconds} min={3} max={30}
        onChange={(v) => set('tickSeconds', v)} />
      <NumRow label="无变化阈值 %" v={draft.deadbandPct} min={1} max={10} hint="减少小幅抖动"
        onChange={(v) => set('deadbandPct', v)} />
      <div className="form-row">
        <label>硬件</label>
        <Toggle checked={draft.gpuExpected} onChange={(v) => set('gpuExpected', v)} label="装有独立显卡" />
        <Toggle checked={draft.monitorDisks} onChange={(v) => set('monitorDisks', v)} label="看硬盘温度" />
      </div>

      <div className="advanced-actions">
        <button className="btn ghost sm" onClick={applyQuiet}>🍃 静音推荐</button>
        <span>
          {msg && <span className="ok-text">{msg}</span>}
          {err && <span className="err-text">{err}</span>}
          <button className="btn primary sm" onClick={save}>保存</button>
        </span>
      </div>
    </div>
  );
}

function NumRow({ label, v, min, max, step = 1, hint, onChange }: {
  label: string; v: number; min: number; max: number; step?: number; hint?: string; onChange: (v: number) => void;
}) {
  return (
    <div className="form-row">
      <label>{label}</label>
      <input type="number" value={v} min={min} max={max} step={step}
        onChange={(e) => onChange(Number(e.target.value))} />
      {hint && <span className="muted">{hint}</span>}
    </div>
  );
}

function Toggle({ checked, onChange, label }: { checked: boolean; onChange: (v: boolean) => void; label: string }) {
  return (
    <span style={{ display: 'inline-flex', alignItems: 'center', gap: 7, fontSize: 13.5 }}>
      <span className="switch">
        <input type="checkbox" checked={checked} onChange={(e) => onChange(e.target.checked)} />
        <i />
      </span>
      {label}
    </span>
  );
}

function CurveEditor({ title, curve, onChange, maxTemp, color }: {
  title: string; curve: Curve; onChange: (c: Curve) => void; maxTemp: number; color: string;
}) {
  const upd = (i: number, k: keyof CurvePoint, v: number) => {
    const pts = curve.points.map((p, j) => (j === i ? { ...p, [k]: v } : p));
    pts.sort((a, b) => a.temp - b.temp);
    onChange({ ...curve, points: pts });
  };
  const add = () => {
    const last = curve.points[curve.points.length - 1];
    const t = Math.min(maxTemp - 2, last.temp + 4);
    onChange({ ...curve, points: [...curve.points, { temp: t, pct: Math.min(100, last.pct + 10) }] });
  };
  const del = (i: number) => {
    if (curve.points.length <= 2) return;
    onChange({ ...curve, points: curve.points.filter((_, j) => j !== i) });
  };
  const series: Series[] = [
    { label: '风速%', color, area: true,
      points: [
        { t: 0, v: curve.points[0].pct },
        ...curve.points.map((p) => ({ t: p.temp, v: p.pct })),
        { t: Math.min(maxTemp, curve.protectAt), v: curve.points[curve.points.length - 1].pct },
      ] },
  ];
  return (
    <div className="inner-box">
      <h3 className="section-title" style={{ fontSize: 13.5 }}>{title}</h3>
      <table className="curve-points">
        <thead><tr><th>温度°C</th><th>风速%</th><th /></tr></thead>
        <tbody>
          {curve.points.map((p, i) => (
            <tr key={i}>
              <td><input type="number" value={p.temp} step={1}
                onChange={(e) => upd(i, 'temp', Number(e.target.value))} /></td>
              <td><input type="number" value={p.pct} min={0} max={100} step={1}
                onChange={(e) => upd(i, 'pct', Number(e.target.value))} /></td>
              <td><button className="del" onClick={() => del(i)} disabled={curve.points.length <= 2}>✕</button></td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="form-row">
        <button className="btn sm" onClick={add}>加一个点</button>
        <span className="muted">保护线 {curve.protectAt}°C</span>
      </div>
      <LineChart series={series} height={100} unit="%" yMin={0} yMax={100} fmtTime={(t) => `${t}°`} />
    </div>
  );
}
