import { useState } from 'react';
import { post } from '../api';
import { CAUSE_TEXT, Config, KIND_TEXT, LEVEL_TEXT, LiveState } from '../types';
import { FanPanel, TempCard, fmtAgo, fmtDur } from '../components/widgets';

// 首页：一切日常操作都在这里 —— 看状态、换模式、调风速、看记录。
export function HomePage({
  st, cfg, hist, now, refresh,
}: { st: LiveState; cfg: Config | null; hist: { cpu1: number[]; cpu2: number[]; gpu: number[] }; now: number; refresh: () => void }) {
  const s = st.snapshot;
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const [manualPct, setManualPct] = useState(30);
  const [manualMin, setManualMin] = useState(cfg?.manualDefaultMin ?? 30);
  const [confirmTakeover, setConfirmTakeover] = useState(false);
  const [ackRisk, setAckRisk] = useState(false);
  const floor = cfg?.minFanPct ?? 20;
  const expectedRPM = 2400 + Math.max(0, st.appliedPct) * 140;

  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true); setErr('');
    try { await fn(); refresh(); } catch (e) { setErr((e as Error).message); } finally { setBusy(false); }
  };

  return (
    <>
      {/* ── 横幅提示 ── */}
      {st.protection?.active && (
        <div className="card" style={{ borderColor: '#f2c4c4', background: 'var(--red-soft)', marginBottom: 16 }}>
          <h3 className="section-title" style={{ color: 'var(--red)', marginBottom: 6 }}>⚠ 已启动安全保护：{CAUSE_TEXT[st.protection.cause] || st.protection.cause}</h3>
          <p style={{ fontSize: 13.5, color: '#8f2020', margin: '0 0 10px' }}>
            风扇已被调到最快保护硬件（{(new Date(st.protection.since).toLocaleString())} 起，已持续 {fmtDur(now - st.protection.since)}）。
            请检查是不是有东西挡住风口、房间太热，或 GPU 任务太重。等温度降下来、问题排查后，点下面按钮恢复。
          </p>
          <button className="btn danger" disabled={busy} onClick={() => run(() => post('/api/protection/ack'))}>
            温度已降下来，恢复正常
          </button>
          {err && <p style={{ color: 'var(--red)', fontSize: 13, marginTop: 8 }}>{err}</p>}
        </div>
      )}
      {st.mode === 'dell' && !st.protection?.active && (
        <Banner kind="info"><b>现在由戴尔原厂程序控制风扇</b>（本应用只看不动手）。注意：原厂程序<b>看不到显卡温度</b>，显卡干活时请切回智能模式。</Banner>
      )}
      {st.mode === 'monitor' && !st.takeoverConfirmed && (
        <Banner kind="info"><b>风扇还没交给本应用管</b>。先在下方点「开始使用」，应用会先做一次安全检查。</Banner>
      )}
      {st.demo && <Banner kind="warn"><b>演示模式</b> — 数据是模拟的，不代表你的服务器。</Banner>}

      {/* ── 运行模式 ── */}
      {!st.protection?.active && (
        <div className="card">
          <h3 className="section-title">风扇怎么管？</h3>
          <p className="section-sub">智能 = 应用根据温度自动调，凉快时安静、发热时及时加速（推荐）</p>
          <div className="seg" style={{ flexWrap: 'wrap' }}>
            <button className={st.mode === 'auto' ? 'active' : ''} disabled={!st.takeoverConfirmed || busy}
              onClick={() => run(() => post('/api/mode', { mode: 'auto' }))}>
              🌿 智能（推荐）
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
          {err && <p style={{ color: 'var(--red)', fontSize: 13, marginTop: 10 }}>{err}</p>}
          {st.mode === 'manual' && (
            <div style={{ marginTop: 14 }}>
              <div className="gauge-big" style={{ marginBottom: 6 }}>
                <b>{st.manualPct ?? 0}%</b>
                {/* manualUntil 在不限时为 0，后端 omitempty 后这里是 undefined */}
                <span>
                  {st.manualUntil === undefined
                    ? '· 不限时，直到你手动切换'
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
              <p className="muted">手动也不会关掉高温保护：温度过高时应用会自动接管并把风扇拉满。选「不限时」会一直保持，记得用完切回智能。</p>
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
                  : <span style={{ color: 'var(--red)' }}> ⚠ 有问题需要处理（详情见「设置 → 环境检测」）</span>
              )}
            </li>
            <li>第二步：勾选确认，把风扇交给本应用管理</li>
          </ol>
          <label style={{ display: 'flex', gap: 9, fontSize: 13.5, margin: '10px 0', alignItems: 'flex-start' }}>
            <input type="checkbox" checked={ackRisk} onChange={(e) => setAckRisk(e.target.checked)} style={{ marginTop: 3 }} />
            <span>我知道：接管后由本应用直接控制服务器风扇；温度异常时会自动拉满风扇保护硬件。
              显卡（P40）温度超过 80°C 会立即保护。</span>
          </label>
          <button className="btn primary" disabled={!ackRisk || busy || !st.audit?.ready}
            onClick={() => setConfirmTakeover(true)}>
            交给我管（进入智能模式）
          </button>
        </div>
      )}

      {/* ── 三个温度 + 功耗 ── */}
      <div className="grid cols-3" style={{ marginTop: 16 }}>
        <TempCard
          name="CPU 1" sub="处理器 · 2 颗之一"
          reading={s.cpu1} warn={cfg?.cpuWarnAt ?? 75} crit={cfg?.cpuCurve.protectAt ?? 85}
          spark={hist.cpu1} sparkColor="#d98324" />
        <TempCard
          name="CPU 2" sub="处理器 · 2 颗之一"
          reading={s.cpu2} warn={cfg?.cpuWarnAt ?? 75} crit={cfg?.cpuCurve.protectAt ?? 85}
          spark={hist.cpu2} sparkColor="#b08968" />
        <TempCard
          name="Tesla P40" sub="显卡 · 最怕热的部件"
          reading={{ state: s.gpu.state, value: s.gpu.tempC, util: s.gpu.util, updatedAt: s.gpu.updatedAt, lastErr: s.gpu.lastErr, source: undefined }}
          warn={cfg?.gpuWarnAt ?? 72} crit={cfg?.gpuCurve.protectAt ?? 80}
          spark={hist.gpu} sparkColor="#e8590c"
          extra={s.gpu.state === 'ok' && (
            <div className="meta-row"><span>用电 {s.gpu.powerW.toFixed(0)}W</span></div>
          )} />
      </div>

      {/* ── 功耗 ── */}
      <div className="card" style={{ marginTop: 16 }}>
        <h3 className="section-title">这台服务器现在用了多少电？</h3>
        {s.powerW > 0 ? (
          <div style={{ display: 'flex', alignItems: 'baseline', gap: 10, flexWrap: 'wrap' }}>
            <span className="temp-value">{s.powerW.toFixed(0)}<small>瓦</small></span>
            <span className="muted">
              大约每小时 {((s.powerW / 1000) * (cfg?.electricityPrice ?? 0.55)).toFixed(2)} 元电费
              （电价 {cfg?.electricityPrice ?? 0.55} 元/度，可在设置里改）
            </span>
          </div>
        ) : (
          <p className="muted">整机功率读取中…</p>
        )}
        <p className="muted" style={{ marginTop: 6 }}>每天的用电量和电费在「趋势」页看。</p>
      </div>

      {/* ── 风扇 ── */}
      <div style={{ marginTop: 16 }} />
      <FanPanel fans={s.fans} appliedPct={st.appliedPct} expectedRPM={expectedRPM} />

      {/* ── 为什么是这个风速 ── */}
      {st.mode === 'auto' && (st.decision.demands?.length ?? 0) > 0 && (
        <div className="card">
          <h3 className="section-title">现在为什么是这个风速？</h3>
          <p className="section-sub">哪个部件更热，就听哪个的 —— 按需要风量最大的那个调</p>
          {(st.decision.demands || []).slice(0, 4).map((d) => (
            <div className="event-row" key={d.source}>
              <span className="event-time" style={{ width: 84 }}>{d.label}</span>
              <span style={{ flex: 1 }}>
                {d.tempC >= 0 ? `${d.tempC.toFixed(0)}°C` : '—'}
                {d.source === 'gpu' ? '（显卡）' : d.source.startsWith('cpu') ? '（处理器）' : ''}
              </span>
              <span className="muted">需要</span>
              <b style={{ width: 52, textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>{d.final}%</b>
            </div>
          ))}
          <p className="muted" style={{ marginTop: 8 }}>
            当前风速 <b style={{ color: 'var(--accent)' }}>{st.decision.target}%</b>
            {st.appliedPct >= 0 && <> · 已下发 {st.appliedPct}%</>}
          </p>
        </div>
      )}

      {/* ── 最近记录 ── */}
      <div className="card">
        <h3 className="section-title">最近发生了什么</h3>
        {(st.alarms || []).slice(0, 5).map((e) => (
          <div className="event-row" key={e.id}>
            <span className={`event-dot ${e.level}`} />
            <span className="event-time">{fmtAgo(e.t, now)}</span>
            <span className="event-msg">{e.msg}</span>
            <span className="event-kind">[{KIND_TEXT[e.kind] || e.kind}]</span>
          </div>
        ))}
        {(st.alarms || []).length === 0 && <p className="muted">一切正常，暂无需要关注的事。</p>}
      </div>

      {/* ── 接管确认对话框 ── */}
      {confirmTakeover && (
        <div className="dialog-backdrop" onClick={() => setConfirmTakeover(false)}>
          <div className="dialog" onClick={(e) => e.stopPropagation()}>
            <h3>确认把风扇交给风衡管理？</h3>
            <p>
              接管后风衡会把风扇先调到 40% 试运行，再根据处理器和显卡的温度自动调节：
              凉快时安静省电，变热时几十秒内加速，显卡到 80°C 立即拉满保护。
              随时可以点「交给戴尔」换回原厂控制。
            </p>
            <div className="dialog-actions">
              <button className="btn ghost" onClick={() => setConfirmTakeover(false)}>再想想</button>
              <button className="btn primary" disabled={busy}
                onClick={() => { setConfirmTakeover(false); run(() => post('/api/takeover')); }}>
                确认，开始智能温控
              </button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

function Banner({ kind, children }: { kind: 'info' | 'warn'; children: React.ReactNode }) {
  return <div className={`banner ${kind}`} style={{ marginBottom: 16 }}>{children}</div>;
}
