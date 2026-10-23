import { useEffect, useState } from 'react';
import { api, post, put } from '../api';
import { Config, Curve, CurvePoint } from '../types';
import { LineChart, Series } from '../components/charts';
import { AuditSection } from './Audit';

// 设置页：常用的放上面，专业的收进「高级设置」。
export function SettingsPage({
  cfg, onSaved, hasPassword, onPasswordChanged, st, refresh,
}: {
  cfg: Config | null;
  onSaved: () => void;
  hasPassword: boolean;
  onPasswordChanged: (has: boolean) => void;
  st: import('../types').LiveState;
  refresh: () => void;
}) {
  const [draft, setDraft] = useState<Config | null>(cfg);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');
  const [showAdvanced, setShowAdvanced] = useState(false);
  useEffect(() => setDraft(cfg), [cfg]);
  if (!draft) return <div className="card"><p className="muted">加载中…</p></div>;

  const set = <K extends keyof Config>(k: K, v: Config[K]) => setDraft({ ...draft, [k]: v });
  const save = async () => {
    setErr(''); setMsg('');
    try {
      await put('/api/config', draft);
      setMsg('已保存');
      onSaved();
    } catch (e) { setErr((e as Error).message); }
  };

  return (
    <>
      {/* ── 常用 ── */}
      <div className="card">
        <h3 className="section-title">常用设置</h3>
        <div className="form-row">
          <label>风扇最低转速</label>
          <input type="range" min={15} max={40} value={draft.minFanPct}
            onChange={(e) => set('minFanPct', Number(e.target.value))} style={{ flex: 1, minWidth: 160 }} />
          <b style={{ width: 40 }}>{draft.minFanPct}%</b>
        </div>
        <p className="muted" style={{ marginTop: -4 }}>
          再低会影响散热，默认 20% 是安全下限。调高 = 更凉快但更吵。
        </p>
        <div className="form-row">
          <label>电价（元/度）</label>
          <input type="number" step="0.01" value={draft.electricityPrice}
            onChange={(e) => set('electricityPrice', Number(e.target.value))} style={{ width: 100 }} />
          <span className="muted">用于「趋势 → 用电」里的电费计算</span>
        </div>
        <button className="btn primary" onClick={save}>保存</button>
        {msg && <span style={{ color: 'var(--ok)', fontSize: 13.5, marginLeft: 10 }}>{msg}</span>}
        {err && <span style={{ color: 'var(--red)', fontSize: 13.5, marginLeft: 10 }}>{err}</span>}
      </div>

      <PasswordCard hasPassword={hasPassword} onChanged={onPasswordChanged} />

      {/* ── 环境检测 ── */}
      <div className="card">
        <h3 className="section-title">环境检测</h3>
        <p className="section-sub">检查服务器硬件状态和其他风扇管理软件（只检查，不改任何东西）</p>
        <AuditSection st={st} refresh={refresh} embedded />
      </div>

      {/* ── 高级设置 ── */}
      <div className="card">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', cursor: 'pointer' }}
          onClick={() => setShowAdvanced(!showAdvanced)}>
          <h3 className="section-title" style={{ margin: 0 }}>高级设置</h3>
          <span className="muted">{showAdvanced ? '收起 ▲' : '展开 ▼'}</span>
        </div>
        {!showAdvanced && (
          <p className="muted" style={{ marginTop: 8 }}>
            温度-风速曲线、保护阈值等专业人士选项。一般不需要动，改错可能影响散热安全。
          </p>
        )}
        {showAdvanced && (
          <>
            <h3 className="section-title" style={{ marginTop: 16, fontSize: 14 }}>温度-风速曲线</h3>
            <p className="section-sub">温度越高风速越高；多部件同时发热时听最热的那个。</p>
            <div className="grid cols-2">
              <CurveEditor title="处理器（两颗取更热的）" curve={draft.cpuCurve}
                onChange={(c) => set('cpuCurve', c)} maxTemp={95} color="#d98324" />
              <CurveEditor title="显卡 P40" curve={draft.gpuCurve}
                onChange={(c) => set('gpuCurve', c)} maxTemp={90} color="#e8590c" />
            </div>

            <h3 className="section-title" style={{ marginTop: 16, fontSize: 14 }}>保护线</h3>
            <NumRow label="处理器多热算危险 °C" v={draft.cpuCurve.protectAt} min={75} max={92}
              hint={`当前 ${draft.cpuCurve.protectAt}°C，默认 85`}
              onChange={(v) => set('cpuCurve', { ...draft.cpuCurve, protectAt: v })} />
            <NumRow label="显卡多热算危险 °C" v={draft.gpuCurve.protectAt} min={70} max={88}
              hint={`当前 ${draft.gpuCurve.protectAt}°C，默认 80`}
              onChange={(v) => set('gpuCurve', { ...draft.gpuCurve, protectAt: v })} />

            <h3 className="section-title" style={{ marginTop: 16, fontSize: 14 }}>其他专业选项</h3>
            <NumRow label="风扇调速周期（秒）" v={draft.tickSeconds} min={3} max={30}
              onChange={(v) => set('tickSeconds', v)} hint="多久看一次温度" />
            <NumRow label="降温等待（秒）" v={draft.holdSeconds} min={10} max={300}
              onChange={(v) => set('holdSeconds', v)} hint="凉下来以后等多久才降速，防止忽快忽慢" />
            <div className="form-row">
              <label>硬件情况</label>
              <Toggle checked={draft.gpuExpected} onChange={(v) => set('gpuExpected', v)} label="装有独立显卡" />
              <Toggle checked={draft.monitorDisks} onChange={(v) => set('monitorDisks', v)} label="看硬盘温度" />
            </div>

            <button className="btn primary" onClick={save} style={{ marginTop: 8 }}>保存高级设置</button>
            {err && <span style={{ color: 'var(--red)', fontSize: 13.5, marginLeft: 10 }}>{err}</span>}
          </>
        )}
      </div>
    </>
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

// 密码管理：未设密码→可设置；已设→修改或清除。
function PasswordCard({ hasPassword, onChanged }: { hasPassword: boolean; onChanged: (has: boolean) => void }) {
  const [pwCur, setPwCur] = useState('');
  const [pwNew, setPwNew] = useState('');
  const [pwNew2, setPwNew2] = useState('');
  const [msg, setMsg] = useState('');
  const doSet = async () => {
    setMsg('');
    try {
      if (pwNew !== pwNew2) throw new Error('两次输入不一致');
      if (!hasPassword) {
        await post('/api/setup', { password: pwNew });
        setMsg('密码已设置，下次打开需登录');
        onChanged(true);
      } else {
        await post('/api/password', { current: pwCur, next: pwNew });
        setMsg('密码已修改');
      }
      setPwCur(''); setPwNew(''); setPwNew2('');
    } catch (e) { setMsg((e as Error).message); }
  };
  const doClear = async () => {
    setMsg('');
    try {
      await post('/api/auth/clear', { password: pwCur });
      setMsg('已清除密码：以后打开不用登录');
      setPwCur('');
      onChanged(false);
    } catch (e) { setMsg((e as Error).message); }
  };
  return (
    <div className="card">
      <h3 className="section-title">{hasPassword ? '管理密码' : '访问密码（当前：不用密码）'}</h3>
      {!hasPassword && (
        <p className="muted" style={{ marginTop: 0 }}>
          现在家里局域网里的任何人打开就能看、能改。想加一道锁就设个密码。
        </p>
      )}
      {hasPassword && (
        <div className="form-row">
          <label>当前密码</label>
          <input type="password" value={pwCur} onChange={(e) => setPwCur(e.target.value)} />
        </div>
      )}
      <div className="form-row">
        <label>{hasPassword ? '新密码（至少8位）' : '设置密码（至少8位）'}</label>
        <input type="password" value={pwNew} onChange={(e) => setPwNew(e.target.value)} />
      </div>
      <div className="form-row">
        <label>再输一遍</label>
        <input type="password" value={pwNew2} onChange={(e) => setPwNew2(e.target.value)} />
      </div>
      <div style={{ display: 'flex', gap: 12, alignItems: 'center', flexWrap: 'wrap' }}>
        <button className="btn" onClick={doSet} disabled={pwNew.length < 8 || pwNew !== pwNew2}>
          {hasPassword ? '修改密码' : '设个密码'}
        </button>
        {hasPassword && (
          <button className="btn ghost" onClick={doClear} disabled={pwCur.length === 0}>
            不要密码了
          </button>
        )}
        {msg && <span style={{ fontSize: 13, color: 'var(--ink-2)' }}>{msg}</span>}
      </div>
    </div>
  );
}

// 曲线编辑器。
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
    <div className="card" style={{ marginTop: 0, boxShadow: 'none', background: 'var(--surface-2)' }}>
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
