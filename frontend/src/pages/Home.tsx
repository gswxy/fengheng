import { useEffect, useState } from 'react';
import { api, post } from '../api';
import { CAUSE_TEXT, Config, KIND_TEXT, LiveState, Sample } from '../types';
import { fanSummary, fmtAgo, fmtDur, TempCard } from '../components/widgets';
import { AdvancedPanel } from '../components/advanced';
import { EnergyCard } from '../components/energy';
import { LineChart, Series } from '../components/charts';

// 首页：单页即全部 —— 管风扇、看温度（点卡展开趋势）、看用电。
export function HomePage({
  st, cfg, hist, now, refresh, refreshCfg,
}: {
  st: LiveState; cfg: Config | null; hist: { cpu1: number[]; cpu2: number[]; gpu: number[] };
  now: number; refresh: () => void; refreshCfg: () => void;
}) {
  const s = st.snapshot;
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [manualPct, setManualPct] = useState(30);
  const [manualMin, setManualMin] = useState(cfg?.manualDefaultMin ?? 30);
  const [confirmTakeover, setConfirmTakeover] = useState(false);
  const [ackRisk, setAckRisk] = useState(false);
  const [showAdvanced, setShowAdvanced] = useState(false);
  const [trend, setTrend] = useState<'cpu1' | 'cpu2' | 'gpu' | null>(null);
  const floor = cfg?.minFanPct ?? 20;
  const fans = fanSummary(s.fans);

  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true); setErr('');
    try { await fn(); refresh(); } catch (e) { setErr((e as Error).message); } finally { setBusy(false); }
  };

  return (
    <>
      {/* ── 保护横幅 ── */}
      {st.protection?.active && (
        <div className="card" style={{ borderColor: '#f2c4c4', background: 'var(--red-soft)', marginBottom: 16 }}>
          <h3 className="section-title" style={{ color: 'var(--red)', marginBottom: 6 }}>
            ⚠ 已启动安全保护：{CAUSE_TEXT[st.protection.cause] || st.protection.cause}
          </h3>
          <p style={{ fontSize: 13.5, color: '#8f2020', margin: '0 0 10px' }}>
            风扇已被调到最快保护硬件（{new Date(st.protection.since).toLocaleString()} 起，已持续 {fmtDur(now - st.protection.since)}）。
            通道类故障恢复后会自动回到智能模式；温度类请等降下来再点恢复。
          </p>
          <button className="btn danger" disabled={busy} onClick={() => run(() => post('/api/protection/ack'))}>
            温度已降下来，恢复正常
          </button>
          {err && <p style={{ color: 'var(--red)', fontSize: 13, marginTop: 8 }}>{err}</p>}
        </div>
      )}
      {st.mode === 'dell' && !st.protection?.active && (
        <Banner kind="info"><b>现在由戴尔原厂程序控制风扇</b>。原厂程序看不到显卡温度，显卡干活时建议切回智能。</Banner>
      )}
      {st.demo && <Banner kind="warn"><b>演示模式</b> — 数据是模拟的。</Banner>}

      {/* ── 风扇：模式 + 现状 + 原因 + 高级设置（一整块）── */}
      {!st.protection?.active && (
        <div className="card">
          <div className="fan-card-head">
            <div>
              <h3 className="section-title">风扇</h3>
              <p className="section-sub" style={{ marginBottom: 0 }}>
                {st.appliedPct >= 0
                  ? <>目标 <b style={{ color: 'var(--accent)' }}>{st.appliedPct}%</b>
                    {fans.avg > 0 && <> · 实测 {fans.avg.toLocaleString()} RPM</>}
                    {st.mode === 'auto' && <> · 智能调节中</>}</>
                  : fans.avg > 0
                    ? <>iDRAC 原厂控制中 · 实测 {fans.avg.toLocaleString()} RPM</>
                    : '等待风扇数据…'}
              </p>
            </div>
            <button className="btn ghost sm" onClick={() => setShowAdvanced(!showAdvanced)}>
              调速设置 {showAdvanced ? '▲' : '▼'}
            </button>
          </div>

          <div className="seg fan-mode-seg">
            <button className={st.mode === 'auto' ? 'active' : ''} disabled={!st.takeoverConfirmed || busy}
              onClick={() => run(() => post('/api/mode', { mode: 'auto' }))}>
              🌿 智能{st.mode === 'auto' ? ' · 使用中' : ''}
            </button>
            <button className={st.mode === 'manual' ? 'active' : ''} disabled={!st.takeoverConfirmed || busy}
              onClick={() => run(() => post('/api/manual', { pct: manualPct, minutes: manualMin }))}>
              ✋ 手动
            </button>
            <button className={st.mode === 'dell' || st.mode === 'monitor' ? 'active' : ''} disabled={st.mode === 'dell' || busy}
              onClick={() => run(() => post('/api/mode', { mode: 'dell' }))}>
              🏭 交给戴尔
            </button>
          </div>

          {st.mode === 'manual' && (
            <div style={{ marginTop: 12 }}>
              <div className="gauge-big" style={{ marginBottom: 6 }}>
                <b>{st.manualPct ?? 0}%</b>
                <span>
                  {st.manualUntil === undefined
                    ? '· 不限时，直到手动切换'
                    : st.manualUntil > now ? `· ${fmtDur(st.manualUntil - now)}后自动交回智能` : ''}
                </span>
              </div>
              <div className="form-row">
                <input type="range" min={floor} max={100} value={manualPct}
                  onChange={(e) => setManualPct(Number(e.target.value))} style={{ flex: 1 }} />
                <b style={{ width: 48 }}>{manualPct}%</b>
                <select value={manualMin} onChange={(e) => setManualMin(Number(e.target.value))}>
                  {[10, 30, 60, 120].map((m) => <option key={m} value={m}>{m}分钟</option>)}
                  <option value={0}>不限时</option>
                </select>
                <button className="btn sm primary" disabled={busy}
                  onClick={() => run(() => post('/api/manual', { pct: manualPct, minutes: manualMin }))}>应用</button>
              </div>
              <p className="muted">高温保护不会因手动模式关闭。</p>
            </div>
          )}
          {err && <p style={{ color: 'var(--red)', fontSize: 13, marginTop: 8 }}>{err}</p>}

          {/* 为什么是这个风速 */}
          {st.mode === 'auto' && (st.decision.demands?.length ?? 0) > 0 && (
            <div className="why-speed">
              {(st.decision.demands || []).slice(0, 4).map((d) => (
                <div className="event-row" key={d.source}>
                  <span className="event-time" style={{ width: 84 }}>{d.label}</span>
                  <span style={{ flex: 1 }}>
                    {d.tempC >= 0 ? `${d.tempC.toFixed(0)}°C` : '—'}
                    {d.note ? `（${d.note}）` : ''}
                  </span>
                  <span className="muted">需要</span>
                  <b style={{ width: 52, textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>{d.final}%</b>
                </div>
              ))}
            </div>
          )}

          {/* 高级设置（内联折叠区） */}
          {showAdvanced && cfg && (
            <div className="collapse-area">
              <AdvancedPanel cfg={cfg} onSaved={refreshCfg} />
            </div>
          )}
        </div>
      )}

      {/* ── 首次接管引导 ── */}
      {!st.takeoverConfirmed && !st.protection?.active && (
        <div className="card">
          <h3 className="section-title">开始使用（只需一次）</h3>
          <ol style={{ fontSize: 13.5, color: 'var(--ink-2)', paddingLeft: 20, lineHeight: 2, margin: '6px 0' }}>
            <li>第一步：安全检查 —
              {' '}
              <button className="btn sm" disabled={st.audit?.running || busy}
                onClick={() => run(() => post('/api/audit/run'))}>
                {st.audit?.running ? '检查中…' : '开始检查'}
              </button>
              {st.audit && !st.audit.running && (
                st.audit.ready
                  ? <span style={{ color: 'var(--ok)' }}> ✅ 检查通过</span>
                  : <span style={{ color: 'var(--red)' }}> ⚠ 有问题（详情见右上角「设置 → 环境检测」）</span>
              )}
            </li>
            <li>第二步：勾选确认，把风扇交给本应用</li>
          </ol>
          <label style={{ display: 'flex', gap: 9, fontSize: 13.5, margin: '10px 0', alignItems: 'flex-start' }}>
            <input type="checkbox" checked={ackRisk} onChange={(e) => setAckRisk(e.target.checked)} style={{ marginTop: 3 }} />
            <span>我知道：接管后由本应用直接控制风扇；温度异常时会自动拉满保护硬件。
              显卡温度超过危险线会立即保护。</span>
          </label>
          <button className="btn primary" disabled={!ackRisk || busy || !st.audit?.ready}
            onClick={() => setConfirmTakeover(true)}>
            交给我管（进入智能模式）
          </button>
        </div>
      )}

      {/* ── 三个温度卡（点卡在内联区展开趋势）── */}
      <div className="grid cols-3" style={{ marginTop: 16 }}>
        <TempCard
          name="CPU 1" sub="处理器 · 2 颗之一" onClick={() => setTrend(trend === 'cpu1' ? null : 'cpu1')}
          reading={s.cpu1} warn={cfg?.cpuWarnAt ?? 75} crit={cfg?.cpuCurve.protectAt ?? 85}
          spark={hist.cpu1} sparkColor="#d98324" />
        <TempCard
          name="CPU 2" sub="处理器 · 2 颗之一" onClick={() => setTrend(trend === 'cpu2' ? null : 'cpu2')}
          reading={s.cpu2} warn={cfg?.cpuWarnAt ?? 75} crit={cfg?.cpuCurve.protectAt ?? 85}
          spark={hist.cpu2} sparkColor="#b08968" />
        <TempCard
          name="Tesla P40" sub="显卡 · 最怕热的部件" onClick={() => setTrend(trend === 'gpu' ? null : 'gpu')}
          reading={{ state: s.gpu.state, value: s.gpu.tempC, util: s.gpu.util, updatedAt: s.gpu.updatedAt, lastErr: s.gpu.lastErr, source: undefined }}
          warn={cfg?.gpuWarnAt ?? 72} crit={cfg?.gpuCurve.protectAt ?? 80}
          spark={hist.gpu} sparkColor="#e8590c"
          extra={s.gpu.state === 'ok' && (
            <div className="meta-row"><span>用电 {s.gpu.powerW.toFixed(0)}W</span></div>
          )} />
      </div>

      {trend && (
        <div className="card trend-inline">
          <div className="fan-card-head">
            <h3 className="section-title">{trend === 'gpu' ? 'Tesla P40' : trend === 'cpu1' ? 'CPU 1' : 'CPU 2'} · 温度趋势</h3>
            <button className="btn ghost sm" onClick={() => setTrend(null)}>收起 ✕</button>
          </div>
          <InlineTrend sensor={trend} />
        </div>
      )}

      {/* ── 用电 ── */}
      <EnergyCard cfg={cfg} powerW={s.powerW} />

      {/* ── 最近动态 ── */}
      <div className="card">
        <h3 className="section-title">最近动态</h3>
        {(st.alarms || []).slice(0, 3).map((e) => (
          <div className="event-row" key={e.id}>
            <span className={`event-dot ${e.level}`} />
            <span className="event-time">{fmtAgo(e.t, now)}</span>
            <span className="event-msg">{e.msg}</span>
            <span className="event-kind">[{KIND_TEXT[e.kind] || e.kind}]</span>
          </div>
        ))}
        {(st.alarms || []).length === 0 && <p className="muted">一切正常。完整记录在「设置 → 记录」。</p>}
      </div>

      {/* ── 接管确认 ── */}
      {confirmTakeover && (
        <div className="banner info" style={{ cursor: 'pointer' }} onClick={() => setConfirmTakeover(false)}>
          <div style={{ flex: 1 }}>
            <b>把风扇交给风衡？</b> 先调到 40% 试运行，再按温度自动调；随时可换回原厂。
            <div style={{ marginTop: 10, display: 'flex', gap: 10 }}>
              <button className="btn ghost sm" onClick={(e) => { e.stopPropagation(); setConfirmTakeover(false); }}>再想想</button>
              <button className="btn primary sm" disabled={busy}
                onClick={(e) => { e.stopPropagation(); setConfirmTakeover(false); run(() => post('/api/takeover')); }}>
                确认，开始智能温控
              </button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

// 内联温度趋势（点击温度卡展开）。数据缓存在组件内，随开随取。
const TREND_RANGES = [
  { key: '24h', ms: 24 * 3600e3, label: '24 小时' },
  { key: '7d', ms: 7 * 24 * 3600e3, label: '7 天' },
  { key: '30d', ms: 30 * 24 * 3600e3, label: '30 天' },
];

function InlineTrend({ sensor }: { sensor: 'cpu1' | 'cpu2' | 'gpu' }) {
  const [range, setRange] = useState('24h');
  const [samples, setSamples] = useState<Sample[] | null>(null);
  useEffect(() => {
    let alive = true;
    setSamples(null);
    const r = TREND_RANGES.find((x) => x.key === range)!;
    const load = () =>
      api<{ samples: Sample[] }>(`/api/history?from=${Date.now() - r.ms}&to=${Date.now()}&points=720`)
        .then((d) => { if (alive) setSamples(d.samples || []); })
        .catch(() => { if (alive) setSamples([]); });
    load();
    const iv = setInterval(load, 60e3);
    return () => { alive = false; clearInterval(iv); };
  }, [range, sensor]);

  const r = TREND_RANGES.find((x) => x.key === range)!;
  const fmtT = r.ms > 24 * 3600e3
    ? (t: number) => { const d = new Date(t); return `${d.getMonth() + 1}/${d.getDate()}`; }
    : (t: number) => { const d = new Date(t); return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`; };
  const colors = { cpu1: '#d98324', cpu2: '#b08968', gpu: '#e8590c' };
  const series: Series[] = [{
    label: '温度', color: colors[sensor], area: true,
    points: (samples || []).map((x) => ({ t: x.t, v: sensor === 'gpu' ? x.gpu : sensor === 'cpu1' ? x.cpu1 : x.cpu2 })),
  }];
  return (
    <>
      <div className="range-tabs" style={{ marginBottom: 8 }}>
        {TREND_RANGES.map((x) => (
          <button key={x.key} className={range === x.key ? 'active' : ''} onClick={() => setRange(x.key)}>{x.label}</button>
        ))}
      </div>
      {samples === null ? <p className="muted">加载中…</p>
        : samples.length === 0 ? <p className="muted">数据积累中（每 30 秒记一次）</p>
          : <LineChart series={series} height={200} yMin={0} yMax={95} fmtTime={fmtT} />}
    </>
  );
}

function Banner({ kind, children }: { kind: 'info' | 'warn'; children: React.ReactNode }) {
  return <div className={`banner ${kind}`} style={{ marginBottom: 16 }}>{children}</div>;
}
