import { useState } from 'react';
import { post } from '../api';
import { AuditReport, LiveState } from '../types';
import { Banner } from '../components/widgets';

const ICONS: Record<string, string> = { pass: '✔', warn: '!', fail: '✘', skip: '—' };
const ZH: Record<string, string> = { pass: '通过', warn: '警告', fail: '失败', skip: '跳过' };

export function AuditSection({ st, refresh, embedded }: { st: LiveState; refresh: () => void; embedded?: boolean }) {
  const rep: AuditReport | undefined = st.audit?.report;
  const [showChecks, setShowChecks] = useState(false); // 检查项默认折叠
  return (
    <>
      <div className="card">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
          <div>
            <h3 className="section-title">只读硬件环境审计</h3>
            <p className="section-sub" style={{ marginBottom: 0 }}>
              审计不写入任何 IPMI 命令：检查 ipmitool、iDRAC、传感器、GPU 驱动，
              并扫描是否有其他风扇控制软件正在运行（接管前必须先停用它们）。
            </p>
          </div>
          <button className="btn primary" disabled={st.audit?.running}
            onClick={async () => { await post('/api/audit/run').catch(() => {}); setTimeout(refresh, 1500); }}>
            {st.audit?.running ? <><span className="spin" /> 审计中…</> : '运行审计'}
          </button>
        </div>
        {st.audit?.running && (
          <Banner level="info">审计运行中（约 10-60 秒，含 SDR 读取与进程扫描），完成后自动显示结果。</Banner>
        )}
      </div>

      {rep && (
        <>
          <div className="card" style={{ marginTop: 16 }}>
            <div style={{ display: 'flex', gap: 10, alignItems: 'center', flexWrap: 'wrap' }}>
              {rep.takeoverReady
                ? <span className="badge ok" style={{ fontSize: 14, padding: '5px 14px' }}>✔ 具备接管基础条件</span>
                : <span className="badge crit" style={{ fontSize: 14, padding: '5px 14px' }}>✘ 存在阻断项</span>}
              <span className="muted">
                {new Date(rep.time).toLocaleString()} · 耗时 {rep.durationMs}ms
                {rep.system?.idrac ? ` · ${rep.system.idrac}` : ''}
              </span>
            </div>
            {!rep.takeoverReady && (
              <div style={{ marginTop: 12 }}>
                {rep.blockers?.map((b, i) => (
                  <div key={i} style={{ fontSize: 13.5, color: 'var(--red)', padding: '4px 0' }}>· {b}</div>
                ))}
              </div>
            )}
          </div>

          <div className="card">
            <div className="collapse-head" onClick={() => setShowChecks(!showChecks)}>
              <h3 className="section-title" style={{ margin: 0 }}>
                检查项
                <span className="muted" style={{ fontWeight: 400, marginLeft: 8, fontSize: 13 }}>
                  {rep.checks.filter((c) => c.status === 'pass').length}/{rep.checks.length} 项通过
                </span>
              </h3>
              <span className="muted">{showChecks ? '收起 ▲' : '展开 ▼'}</span>
            </div>
            {showChecks && rep.checks.map((c) => (
              <div className="audit-item" key={c.id}>
                <div className={`audit-icon ${c.status}`}>{ICONS[c.status]}</div>
                <div style={{ flex: 1 }}>
                  <div style={{ fontWeight: 600, fontSize: 13.5 }}>
                    {c.name} <span className="muted">（{ZH[c.status]}）</span>
                  </div>
                  <div style={{ fontSize: 13, color: 'var(--ink-2)' }}>{c.summary}</div>
                  {c.detail && <div style={{ fontSize: 12.5, color: 'var(--ink-3)', marginTop: 2 }}>{c.detail}</div>}
                </div>
              </div>
            ))}
          </div>

          {(rep.conflicts || []).length > 0 && (
            <div className="card">
              <h3 className="section-title" style={{ color: 'var(--accent)' }}>检测到现有风扇控制软件</h3>
              <Banner level="warn">
                风衡不会自动停用或争夺这些程序。请手动处理（systemctl stop / docker stop / 删除 cron），
                然后<b>重新运行审计</b>确认冲突消失后再接管。
              </Banner>
              {rep.conflicts.map((c, i) => (
                <div className="audit-item" key={i}>
                  <div className={`audit-icon ${c.strong ? 'fail' : 'warn'}`}>{c.strong ? '✘' : '!'}</div>
                  <div style={{ flex: 1 }}>
                    <div style={{ fontWeight: 600, fontSize: 13.5 }}>
                      {c.name} <span className="muted">· {c.kind}{c.pid ? ` · PID ${c.pid}` : ''} · {c.strong ? '明确下发 IPMI 指令' : '疑似'}</span>
                    </div>
                    {c.cmdline && <div style={{ fontSize: 12, fontFamily: 'monospace', color: 'var(--ink-3)', wordBreak: 'break-all' }}>{c.cmdline}</div>}
                    <div style={{ fontSize: 12.5, color: 'var(--ink-2)' }}>{c.evidence}</div>
                  </div>
                </div>
              ))}
            </div>
          )}

          {(rep.selWarnings?.length ?? 0) > 0 && (
            <div className="card">
              <h3 className="section-title">iDRAC 事件日志中的硬件告警</h3>
              {rep.selWarnings!.map((s, i) => (
                <div key={i} style={{ fontSize: 12.5, fontFamily: 'monospace', padding: '3px 0', color: 'var(--ink-2)' }}>{s}</div>
              ))}
              <p className="muted" style={{ marginTop: 8 }}>
                历史上的 PCIe Slot Fatal Error 会在此出现；若持续新增请联系硬件检查。
              </p>
            </div>
          )}
        </>
      )}
    </>
  );
}
