import { ReactNode } from 'react';
import { FanReading, Reading, SensorState, STATE_TEXT } from '../types';
import { Spark } from './charts';

export function stateBadge(st: SensorState): ReactNode {
  const cls = st === 'ok' ? 'ok' : st === 'fail' ? 'crit' : st;
  return <span className={`badge ${cls}`}>{STATE_TEXT[st]}</span>;
}

export function tempClass(v: number, warn: number, crit: number): string {
  if (v >= crit) return 'crit';
  if (v >= warn) return 'hot';
  return '';
}

// 温度模块大卡：当前温度、趋势、利用率、迷你曲线。
export function TempCard({
  name, sub, reading, warn, crit, spark, sparkColor, extra,
}: {
  name: string;
  sub?: string;
  reading: Reading;
  warn: number;
  crit: number;
  spark: number[];
  sparkColor: string;
  extra?: ReactNode;
}) {
  const ok = reading.state === 'ok';
  const trend = (() => {
    if (!ok || spark.length < 6) return null;
    const d = reading.value - spark[0];
    if (Math.abs(d) < 0.4) return <span className="trend">→ 平稳</span>;
    if (d > 0) return <span className="trend up">↑ {d.toFixed(1)}°C</span>;
    return <span className="trend down">↓ {Math.abs(d).toFixed(1)}°C</span>;
  })();
  return (
    <div className="card temp-card">
      <div className="temp-head">
        <div>
          <div className="temp-name">{name}</div>
          {sub && <div style={{ fontSize: 12, color: 'var(--ink-3)' }}>{sub}</div>}
        </div>
        {stateBadge(reading.state)}
      </div>
      <div style={{ display: 'flex', alignItems: 'baseline', marginTop: 10 }}>
        {ok ? (
          <div className={`temp-value ${tempClass(reading.value, warn, crit)}`}>
            {reading.value.toFixed(0)}<small>°C</small>
          </div>
        ) : (
          <div className="temp-value na">{reading.state === 'absent' ? '未安装' : '— 无读数'}</div>
        )}
        {trend}
      </div>
      {ok && <Spark points={spark} color={sparkColor} />}
      {ok && reading.util >= 0 && (
        <>
          <div className="util-bar"><div className="util-fill" style={{ width: `${Math.min(100, reading.util)}%` }} /></div>
          <div className="meta-row"><span>利用率</span><span>{reading.util.toFixed(0)}%</span></div>
        </>
      )}
      {!ok && reading.lastErr && (
        <div className="meta-row" style={{ color: 'var(--red)' }}>{reading.lastErr}</div>
      )}
      {extra}
      {ok && reading.source && (
        <div className="meta-row"><span>来源</span><span>{reading.source}</span></div>
      )}
    </div>
  );
}

// 由转速推算百分比（与后端 RPM 模型一致：2400 + pct*140）。
export function fanPctOf(rpm: number): number {
  return Math.max(0, Math.min(100, Math.round((rpm - 2400) / 140)));
}

// 风扇模块。
export function FanPanel({
  fans, appliedPct, expectedRPM,
}: { fans: FanReading[]; appliedPct: number; expectedRPM: number }) {
  fans = fans || [];
  const maxRPM = 18000;
  const okFans = fans.filter((f) => f.state === 'ok' && f.rpm > 0);
  const avg = okFans.length ? Math.round(okFans.reduce((a, f) => a + f.rpm, 0) / okFans.length) : 0;
  const estPct = okFans.length ? fanPctOf(Math.round(okFans.reduce((a, f) => a + f.rpm, 0) / okFans.length)) : -1;
  return (
    <div className="card">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', flexWrap: 'wrap', gap: 8 }}>
        <div>
          <h3 className="section-title">机箱风扇</h3>
          <p className="section-sub" style={{ marginBottom: 6 }}>
            共 {fans.length} 路 ·{' '}
            {appliedPct >= 0
              ? <span>风衡控制中：<b style={{ color: 'var(--accent)' }}>目标 {appliedPct}%</b>（预期约 {expectedRPM} RPM）</span>
              : estPct >= 0
                ? <span>iDRAC 原厂控制中：当前约 <b>{estPct}%</b>（按转速推算）</span>
                : '当前由 iDRAC 原厂自动控制'}
          </p>
        </div>
        <div className="gauge-big">
          {appliedPct >= 0 ? <><b>{appliedPct}%</b><span>目标</span></> : estPct >= 0 ? <><b>≈{estPct}%</b><span>当前</span></> : null}
          <b style={{ marginLeft: 14 }}>{avg ? avg.toLocaleString() : '—'}</b>
          <span>RPM 均值</span>
        </div>
      </div>
      {fans.map((f) => (
        <div className="fan-row" key={f.name}>
          <span className="fan-name">{f.name}</span>
          <div className="fan-bar">
            <div
              className={`fan-fill ${f.state === 'ok' && f.rpm > 0 && f.rpm < 1500 ? 'bad' : ''}`}
              style={{ width: `${Math.min(100, (f.rpm / maxRPM) * 100)}%` }} />
          </div>
          <span className="fan-rpm" style={{ color: f.state === 'ok' ? undefined : 'var(--red)' }}>
            {f.state === 'ok' ? `${f.rpm.toLocaleString()} RPM · ${fanPctOf(f.rpm)}%` : '异常'}
          </span>
        </div>
      ))}
      {fans.length === 0 && <p className="muted">暂无风扇读数（IPMI 读取中或失败）</p>}
    </div>
  );
}

export function Banner({ level, children }: { level: 'crit' | 'warn' | 'info'; children: ReactNode }) {
  return <div className={`banner ${level}`}>{children}</div>;
}

export function fmtTime(ms: number): string {
  const d = new Date(ms);
  return `${d.getMonth() + 1}/${d.getDate()} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

export function fmtAgo(ms: number, now: number): string {
  const s = Math.max(0, Math.floor((now - ms) / 1000));
  if (s < 60) return `${s} 秒前`;
  if (s < 3600) return `${Math.floor(s / 60)} 分钟前`;
  if (s < 86400) return `${Math.floor(s / 3600)} 小时前`;
  return `${Math.floor(s / 86400)} 天前`;
}

export function fmtDur(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} 分 ${s % 60} 秒`;
  return `${Math.floor(m / 60)} 时 ${m % 60} 分`;
}
