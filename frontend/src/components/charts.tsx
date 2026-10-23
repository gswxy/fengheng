import { useMemo, useRef, useState } from 'react';

export interface Series {
  label: string;
  color: string;
  points: { t: number; v: number }[];
  dashed?: boolean;
  area?: boolean;
}

// 通用 SVG 折线图：自适应宽度、悬停十字线与数值提示。
export function LineChart({
  series, height = 220, unit = '°C', yMin, yMax, fmtTime,
}: {
  series: Series[];
  height?: number;
  unit?: string;
  yMin?: number;
  yMax?: number;
  fmtTime?: (t: number) => string;
}) {
  const boxRef = useRef<HTMLDivElement>(null);
  const [hoverX, setHoverX] = useState<number | null>(null);
  const W = 1000; // viewBox 宽度，等比缩放
  const H = height;
  const padL = 44, padR = 10, padT = 10, padB = 22;

  const { xs, lo, hi } = useMemo(() => {
    let t0 = Infinity, t1 = -Infinity, v0 = Infinity, v1 = -Infinity;
    for (const s of series) {
      for (const p of s.points) {
        if (p.t < t0) t0 = p.t;
        if (p.t > t1) t1 = p.t;
        if (p.v < v0) v0 = p.v;
        if (p.v > v1) v1 = p.v;
      }
    }
    if (!isFinite(t0)) { t0 = 0; t1 = 1; v0 = 0; v1 = 1; }
    if (t1 === t0) t1 = t0 + 1;
    let vlo = yMin !== undefined ? yMin : Math.min(v0, 0);
    let vhi = yMax !== undefined ? yMax : v1 * 1.08 + 1;
    if (vhi === vlo) vhi = vlo + 1;
    return { xs: { t0, t1 }, lo: vlo, hi: vhi };
  }, [series, yMin, yMax]);

  const X = (t: number) => padL + ((t - xs.t0) / (xs.t1 - xs.t0)) * (W - padL - padR);
  const Y = (v: number) => padT + (1 - (v - lo) / (hi - lo)) * (H - padT - padB);

  const yTicks = useMemo(() => {
    const n = 4;
    const out: number[] = [];
    for (let i = 0; i <= n; i++) out.push(lo + ((hi - lo) * i) / n);
    return out;
  }, [lo, hi]);

  const xTicks = useMemo(() => {
    const n = 5;
    const out: number[] = [];
    for (let i = 0; i <= n; i++) out.push(xs.t0 + ((xs.t1 - xs.t0) * i) / n);
    return out;
  }, [xs]);

  const hover = useMemo(() => {
    if (hoverX === null || !boxRef.current) return null;
    const rect = boxRef.current.getBoundingClientRect();
    const frac = (hoverX - rect.left) / rect.width;
    const t = xs.t0 + frac * (xs.t1 - xs.t0);
    const snaps = series.map((s) => {
      let best: { t: number; v: number } | null = null;
      for (const p of s.points) {
        if (!best || Math.abs(p.t - t) < Math.abs(best.t - t)) best = p;
      }
      return { s, p: best };
    });
    return { t, snaps };
  }, [hoverX, series, xs]);

  const fmtT = fmtTime || ((t: number) => {
    const d = new Date(t);
    return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  });

  return (
    <div className="chart-box" ref={boxRef}
      onMouseMove={(e) => setHoverX(e.clientX)}
      onMouseLeave={() => setHoverX(null)}>
      <svg viewBox={`0 0 ${W} ${H}`} width="100%" height={H} preserveAspectRatio="none">
        {yTicks.map((v, i) => (
          <g key={i}>
            <line x1={padL} x2={W - padR} y1={Y(v)} y2={Y(v)} stroke="var(--line)" strokeWidth="1" />
            <text x={padL - 6} y={Y(v) + 3.5} textAnchor="end" fontSize="10.5" fill="var(--ink-3)">
              {Math.round(v * 10) / 10}
            </text>
          </g>
        ))}
        {xTicks.map((t, i) => (
          <text key={i} x={X(t)} y={H - 6} textAnchor="middle" fontSize="10.5" fill="var(--ink-3)">
            {fmtT(t)}
          </text>
        ))}
        {series.map((s) => {
          if (s.points.length < 2) return null;
          const d = s.points.map((p, i) => `${i === 0 ? 'M' : 'L'}${X(p.t).toFixed(1)},${Y(p.v).toFixed(1)}`).join(' ');
          return (
            <g key={s.label}>
              {s.area && (
                <path
                  d={`${d} L${X(s.points[s.points.length - 1].t)},${Y(lo)} L${X(s.points[0].t)},${Y(lo)} Z`}
                  fill={s.color} opacity="0.07" />
              )}
              <path d={d} fill="none" stroke={s.color} strokeWidth="2"
                strokeDasharray={s.dashed ? '5 4' : undefined} strokeLinejoin="round" strokeLinecap="round" />
            </g>
          );
        })}
        {hover && (
          <g>
            <line x1={X(hover.t)} x2={X(hover.t)} y1={padT} y2={H - padB} stroke="var(--line-strong)" strokeWidth="1" />
            {hover.snaps.map(({ s, p }) =>
              p ? <circle key={s.label} cx={X(p.t)} cy={Y(p.v)} r="3.2" fill={s.color} /> : null
            )}
          </g>
        )}
      </svg>
      {hover && (
        <div style={{
          position: 'absolute', left: '50%', transform: 'translateX(-50%)', top: 0,
          background: 'var(--surface)', border: '1px solid var(--line-strong)', borderRadius: 8,
          padding: '5px 10px', fontSize: 12, boxShadow: 'var(--shadow)', pointerEvents: 'none',
          display: 'flex', gap: 12, whiteSpace: 'nowrap',
        }}>
          <span style={{ color: 'var(--ink-3)' }}>{fmtT(hover.t)}</span>
          {hover.snaps.filter((x) => x.p).map(({ s, p }) => (
            <span key={s.label}>
              <span style={{ color: s.color, fontWeight: 600 }}>{s.label}</span>{' '}
              {Math.round((p as { v: number }).v * 10) / 10}{unit}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

// 迷你趋势线（温度卡内嵌）。
export function Spark({ points, color, height = 34 }: { points: number[]; color: string; height?: number }) {
  if (points.length < 2) return <div style={{ height }} />;
  const W = 200, H = height;
  const lo = Math.min(...points), hi = Math.max(...points);
  const span = hi - lo || 1;
  const d = points.map((v, i) => {
    const x = (i / (points.length - 1)) * W;
    const y = 3 + (1 - (v - lo) / span) * (H - 6);
    return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`;
  }).join(' ');
  return (
    <svg viewBox={`0 0 ${W} ${H}`} width="100%" height={H} preserveAspectRatio="none">
      <path d={`${d} L${W},${H} L0,${H} Z`} fill={color} opacity="0.08" />
      <path d={d} fill="none" stroke={color} strokeWidth="1.8" strokeLinecap="round" />
    </svg>
  );
}

// 柱状图（每日用电等）。
export function BarChart({
  bars, height = 170, unit = '', fmtLabel,
}: {
  bars: { t: number; v: number; hint?: string }[];
  height?: number;
  unit?: string;
  fmtLabel?: (t: number) => string;
}) {
  if (bars.length === 0) return <div style={{ height, display: 'flex', alignItems: 'center', justifyContent: 'center', color: 'var(--ink-3)', fontSize: 13 }}>暂无数据</div>;
  const W = 1000, H = height, padB = 20, padT = 14;
  const max = Math.max(...bars.map((b) => b.v)) * 1.15 || 1;
  const bw = (W / bars.length) * 0.62;
  const fmtT = fmtLabel || ((t: number) => {
    const d = new Date(t);
    return `${d.getMonth() + 1}/${d.getDate()}`;
  });
  return (
    <svg viewBox={`0 0 ${W} ${H}`} width="100%" height={H} preserveAspectRatio="none">
      {bars.map((b, i) => {
        const x = (i + 0.5) * (W / bars.length) - bw / 2;
        const h = Math.max(1, (b.v / max) * (H - padT - padB));
        const isToday = new Date(b.t).toDateString() === new Date().toDateString();
        return (
          <g key={b.t}>
            <rect x={x} y={H - padB - h} width={bw} height={h} rx="2.5"
              fill={isToday ? 'var(--accent)' : '#d9b08c'} opacity={isToday ? 0.9 : 0.75}>
              <title>{(b.hint || `${fmtT(b.t)}：${Math.round(b.v * 10) / 10}${unit}`)}</title>
            </rect>
            {bars.length <= 16 && i % Math.ceil(bars.length / 10) === 0 && (
              <text x={x + bw / 2} y={H - 5} textAnchor="middle" fontSize="10.5" fill="var(--ink-3)">{fmtT(b.t)}</text>
            )}
          </g>
        );
      })}
    </svg>
  );
}
