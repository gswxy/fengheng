import { useCallback, useEffect, useRef, useState } from 'react';
import { api, openStream, post } from './api';
import { Config, LiveState } from './types';
import { HomePage } from './pages/Home';
import { TrendsPage } from './pages/Trends';
import { EventsPage } from './pages/Events';
import { SettingsPage } from './pages/Settings';

type Tab = 'home' | 'trends' | 'events' | 'settings';
const TABS: { key: Tab; label: string; icon: string }[] = [
  { key: 'home', label: '首页', icon: '⌂' },
  { key: 'trends', label: '趋势', icon: '∿' },
  { key: 'events', label: '记录', icon: '≡' },
  { key: 'settings', label: '设置', icon: '⚙' },
];

export default function App() {
  const [tab, setTab] = useState<Tab>('home');
  const [st, setSt] = useState<LiveState | null>(null);
  const [cfg, setCfg] = useState<Config | null>(null);
  const [authState, setAuthState] = useState<'loading' | 'login' | 'ok'>('loading');
  const [noPw, setNoPw] = useState(false);
  const [showPwBanner, setShowPwBanner] = useState(true);
  const [now, setNow] = useState(Date.now());
  const hist = useRef({ cpu1: [] as number[], cpu2: [] as number[], gpu: [] as number[] });

  const refreshState = useCallback(() => {
    api<LiveState>('/api/state').then(setSt).catch(() => {});
  }, []);
  const refreshCfg = useCallback(() => {
    api<Config>('/api/config').then(setCfg).catch(() => {});
  }, []);

  // 密码可选：未设密码直接进入（局域网开放模式），已设密码才要求登录。
  useEffect(() => {
    api<{ needsSetup: boolean }>('/api/setup/status')
      .then((d) => {
        if (d.needsSetup) {
          setNoPw(true);
          setAuthState('ok');
        } else {
          setNoPw(false);
          setAuthState('login');
        }
      })
      .catch(() => setAuthState('login'));
  }, []);

  // 已有会话 Cookie 时直接试 /api/state：成功则免登录进入。
  useEffect(() => {
    if (authState !== 'login') return;
    api<LiveState>('/api/state')
      .then((s) => { setSt(s); setAuthState('ok'); })
      .catch(() => {});
  }, [authState]);

  // SSE 实时流（登录后）。
  useEffect(() => {
    if (authState !== 'ok') return;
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
  }, [authState]);

  useEffect(() => {
    const onUnauth = () => {
      // 会话失效：重新探测是否仍有密码（可能已被清除）。
      api<{ needsSetup: boolean }>('/api/setup/status')
        .then((d) => {
          if (d.needsSetup) { setNoPw(true); setAuthState('ok'); }
          else { setNoPw(false); setAuthState('login'); }
        })
        .catch(() => setAuthState('login'));
    };
    window.addEventListener('fh:unauthorized', onUnauth);
    return () => window.removeEventListener('fh:unauthorized', onUnauth);
  }, []);

  if (authState === 'loading') {
    return <div className="auth-wrap"><div style={{ textAlign: 'center', color: 'var(--ink-3)' }}>加载中…</div></div>;
  }
  if (authState === 'login') {
    return <AuthGate onDone={() => { setAuthState('ok'); refreshState(); }} />;
  }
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
            {!noPw && (
              <button className="btn ghost sm" onClick={async () => { await post('/api/auth/logout').catch(() => {}); setAuthState('login'); }}>
                退出
              </button>
            )}
          </div>
        </div>
        <nav className="nav">
          {TABS.map((t) => (
            <button key={t.key} className={tab === t.key ? 'active' : ''} onClick={() => setTab(t.key)}>
              {t.label}
            </button>
          ))}
        </nav>
      </header>

      <main>
        <div className="container">
          {noPw && showPwBanner && (
            <div className="banner info" style={{ cursor: 'pointer' }} onClick={() => setShowPwBanner(false)}>
              <div style={{ flex: 1 }}>
                <b>免密开放模式</b> — 未设置密码，家里局域网内任何设备都能打开管理。
                想加锁请到「设置」页（点此关闭提示）。
              </div>
            </div>
          )}
          {tab === 'home' && <HomePage st={st} cfg={cfg} hist={hist.current} now={now} refresh={refreshState} />}
          {tab === 'trends' && <TrendsPage cfg={cfg} onCfgSaved={refreshCfg} />}
          {tab === 'events' && <EventsPage />}
          {tab === 'settings' && (
            <SettingsPage cfg={cfg} onSaved={refreshCfg} hasPassword={!noPw} st={st} refresh={refreshState}
              onPasswordChanged={(has: boolean) => { setNoPw(!has); refreshState(); }} />
          )}
        </div>
      </main>

      <nav className="mobile-nav">
        {TABS.map((t) => (
          <button key={t.key} className={tab === t.key ? 'active' : ''} onClick={() => setTab(t.key)}>
            <span>{t.icon}</span>
            {t.label}
          </button>
        ))}
      </nav>
    </div>
  );
}

function AuthGate({ onDone }: { onDone: () => void }) {
  const [pw, setPw] = useState('');
  const [err, setErr] = useState('');
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    setErr(''); setBusy(true);
    try {
      await post('/api/auth/login', { password: pw });
      onDone();
    } catch (e) {
      setErr((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="auth-wrap">
      <div className="card auth-card">
        <h1>风衡</h1>
        <p className="sub">R730xd CPU+GPU 联合智能温控</p>
        <input type="password" placeholder="管理密码"
          value={pw} onChange={(e) => setPw(e.target.value)}
          onKeyDown={(e) => e.key === 'Enter' && submit()} />
        {err && <p style={{ color: 'var(--red)', fontSize: 13 }}>{err}</p>}
        <button className="btn primary" style={{ width: '100%' }} disabled={busy || pw.length < 8} onClick={submit}>
          登录
        </button>
      </div>
    </div>
  );
}
