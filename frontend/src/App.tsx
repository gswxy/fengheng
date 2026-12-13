import { useCallback, useEffect, useRef, useState } from 'react';
import { api, openStream } from './api';
import { Config, LiveState } from './types';
import { HomePage } from './pages/Home';
import { SettingsPage } from './pages/Settings';

// 风衡单页应用：首页即全部（管风扇/看温度/看用电），
// 右上角「设置」进入环境检测、电价档位、记录与关于。
export default function App() {
  const [view, setView] = useState<'home' | 'settings'>('home');
  const [st, setSt] = useState<LiveState | null>(null);
  const [cfg, setCfg] = useState<Config | null>(null);
  const [now, setNow] = useState(Date.now());
  const hist = useRef({ cpu1: [] as number[], cpu2: [] as number[], gpu: [] as number[] });

  const refreshState = useCallback(() => {
    api<LiveState>('/api/state').then(setSt).catch(() => {});
  }, []);
  const refreshCfg = useCallback(() => {
    api<Config>('/api/config').then(setCfg).catch(() => {});
  }, []);

  useEffect(() => {
    refreshCfg();
    const es = openStream(
      (s) => {
        const d = s as LiveState;
        setSt(d);
        const h = hist.current;
        const push = (arr: number[], v: number) => {
          if (v > 0) { arr.push(v); if (arr.length > 360) arr.shift(); }
        };
        if (d.snapshot.cpu1.state === 'ok') push(h.cpu1, d.snapshot.cpu1.value);
        if (d.snapshot.cpu2.state === 'ok') push(h.cpu2, d.snapshot.cpu2.value);
        if (d.snapshot.gpu.state === 'ok') push(h.gpu, d.snapshot.gpu.tempC);
      },
      () => {},
    );
    const iv = setInterval(() => setNow(Date.now()), 5000);
    return () => { es.close(); clearInterval(iv); };
  }, []);

  if (!st) {
    return <div className="auth-wrap"><div style={{ textAlign: 'center', color: 'var(--ink-3)' }}>连接温控服务…</div></div>;
  }

  const health = st.health;
  const healthText = health === 'ok' ? '一切正常' : health === 'warn' ? '温度偏高' : health === 'critical' ? '保护中' : '状态不明';
  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="topbar-inner">
          <div className="brand">
            <span className="brand-name">风衡</span>
            <span className="brand-sub">服务器温控</span>
          </div>
          <div className="topbar-right">
            <span className={`mode-chip ${st.mode}`}>
              {st.mode === 'protection' ? '保护中' : st.mode === 'auto' ? '智能调节中' : st.mode === 'manual' ? '手动' : st.mode === 'dell' ? '原厂管理' : '未接管'}
            </span>
            {st.mode !== 'protection' && (
              <span className="health-chip" style={{ fontVariantNumeric: 'tabular-nums' }}>
                风扇 {st.appliedPct >= 0 ? `${st.appliedPct}%` : '—'}
              </span>
            )}
            <span className="health-chip">
              <span className={`dot ${health === 'ok' ? '' : health}`} />
              {healthText}
            </span>
            <button className="btn ghost sm" onClick={() => setView(view === 'home' ? 'settings' : 'home')}>
              {view === 'home' ? '⚙ 设置' : '← 返回'}
            </button>
          </div>
        </div>
      </header>

      <main>
        <div className="container">
          {view === 'home'
            ? <HomePage st={st} cfg={cfg} hist={hist.current} now={now} refresh={refreshState} refreshCfg={refreshCfg} />
            : <SettingsPage st={st} cfg={cfg} refresh={refreshState} refreshCfg={refreshCfg} />}
        </div>
      </main>
    </div>
  );
}
