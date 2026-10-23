// state.go：LiveState 组装、SSE 订阅与广播、健康度计算。
package app

import (
	"encoding/json"
	"time"

	"fengheng/internal/auditx"
	"fengheng/internal/cfg"
	"fengheng/internal/control"
	"fengheng/internal/model"
)

// ProtectionView 是保护状态视图。
type ProtectionView struct {
	Active bool   `json:"active"`
	Cause  string `json:"cause"`
	Since  int64  `json:"since"`
	Action string `json:"actionHint"`
}

// LiveState 是推送给前端的完整实时状态。
type LiveState struct {
	T                 int64               `json:"t"`
	Mode              model.Mode          `json:"mode"`
	PrevMode          model.Mode          `json:"prevMode,omitempty"`
	ManualPct         int                 `json:"manualPct,omitempty"`
	ManualUntil       int64               `json:"manualUntil,omitempty"`
	TakeoverConfirmed bool                `json:"takeoverConfirmed"`
	Protection        *ProtectionView     `json:"protection"`
	Health            string              `json:"health"`
	Snapshot          model.Snapshot      `json:"snapshot"`
	Decision          control.Decision    `json:"decision"`
	AppliedPct        int                 `json:"appliedPct"`
	AppliedAt         int64               `json:"appliedAt"`
	Guard             *GuardView          `json:"guard,omitempty"`
	Audit             *AuditView          `json:"audit,omitempty"`
	Alarms            []model.Event       `json:"alarms"`
	Demo              bool                `json:"demo"`
}

// GuardView 是 guard 状态视图。
type GuardView struct {
	Reachable       bool   `json:"reachable"`
	LastHeartbeatMS int64  `json:"lastHeartbeatMs"`
	Owned           bool   `json:"owned"`
	ProtectionFires int    `json:"protectionFires"`
	LastAction      string `json:"lastAction,omitempty"`
	LastActionErr   string `json:"lastActionErr,omitempty"`
	IPMIToolPath    string `json:"ipmiToolPath,omitempty"`
}

// AuditView 是审计状态视图。
type AuditView struct {
	Time          int64           `json:"time"`
	Ready         bool            `json:"ready"`
	Running       bool            `json:"running"`
	Blockers      []string        `json:"blockers,omitempty"`
	Conflicts     int             `json:"conflicts"`
	Report        *auditx.Report  `json:"report,omitempty"`
}

// LiveState 组装当前状态（HTTP /api/state 与 SSE 共用）。
func (a *App) LiveState() LiveState {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	ls := LiveState{
		T: model.Ms(now), Mode: a.state.Mode, PrevMode: a.state.PrevMode,
		ManualPct: a.state.ManualPct, ManualUntil: a.state.ManualUntil,
		TakeoverConfirmed: a.state.TakeoverConfirmed,
		Snapshot:          a.latest,
		Decision:          a.decision,
		AppliedPct:        a.appliedPct,
		AppliedAt:         msOf(a.appliedAt),
		Demo:              a.demo,
	}
	if a.state.Mode == model.ModeProtect {
		hint := "按保护动作执行中"
		ls.Protection = &ProtectionView{
			Active: true, Cause: a.state.ProtectCause, Since: a.state.ProtectSince, Action: hint,
		}
	}
	if a.guard != nil || a.demo {
		gv := GuardView{
			Reachable:       a.guardOK,
			LastHeartbeatMS: a.guardStatus.LastHeartbeatMS,
			Owned:           a.guardStatus.Owned,
			ProtectionFires: a.guardStatus.ProtectionFires,
			LastAction:      a.guardStatus.LastAction,
			LastActionErr:   a.guardStatus.LastActionErr,
			IPMIToolPath:    a.guardStatus.IPMIToolPath,
		}
		if a.demo {
			gv = GuardView{Reachable: true}
		}
		ls.Guard = &gv
	}
	if a.auditR != nil || a.auditBusy.Load() {
		av := AuditView{Running: a.auditBusy.Load()}
		if a.auditR != nil {
			av.Time = model.Ms(a.auditAt)
			av.Ready = a.auditR.TakeoverReady
			av.Blockers = a.auditR.Blockers
			av.Conflicts = len(a.auditR.Conflicts)
			av.Report = a.auditR
		}
		ls.Audit = &av
	}
	ls.Health = a.healthLocked(now)
	ls.Alarms = []model.Event{} // 空切片显式非 null，前端契约
	alarms, _ := a.store.QueryEvents("", "", 8, 0)
	for _, e := range alarms {
		if e.Level == model.LevelWarn || e.Level == model.LevelCritical {
			ls.Alarms = append(ls.Alarms, e)
		}
	}
	return ls
}

// healthLocked 计算总体健康度（调用方持有锁；store 查询自身并发安全）。
func (a *App) healthLocked(now time.Time) string {
	if a.state.Mode == model.ModeProtect {
		return "critical"
	}
	if !a.guardOK && !a.demo && a.state.Mode.OwnedControl() {
		return "critical"
	}
	s := a.latest
	if s.CPU1.State != model.StateOK || s.CPU2.State != model.StateOK {
		return "unknown"
	}
	if t, ok := s.MaxCPUTemp(); ok && t >= a.cfgPtr.CPUWarnAt {
		return "warn"
	}
	if s.GPU.State == model.StateOK && s.GPU.TempC >= a.cfgPtr.GPUWarnAt {
		return "warn"
	}
	if s.GPU.State == model.StateFail && a.cfgPtr.GPUExpected {
		return "unknown"
	}
	for _, f := range s.Fans {
		if f.State != model.StateOK {
			return "unknown"
		}
	}
	return "ok"
}

func msOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// ---- SSE ----

// Subscribe 订阅状态推送。
func (a *App) Subscribe() chan []byte {
	ch := make(chan []byte, 16)
	a.mu.Lock()
	a.subs[ch] = struct{}{}
	a.mu.Unlock()
	return ch
}

// Unsubscribe 取消订阅。
func (a *App) Unsubscribe(ch chan []byte) {
	a.mu.Lock()
	delete(a.subs, ch)
	a.mu.Unlock()
}

func (a *App) broadcastState(snap model.Snapshot) {
	a.pushSSE("state", a.LiveState())
}

func (a *App) broadcastEvent(e model.Event) {
	a.pushSSE("event", e)
}

func (a *App) pushSSE(kind string, payload any) {
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	msg := append([]byte(kind+"|"), b...)
	a.mu.Lock()
	for ch := range a.subs {
		select {
		case ch <- msg:
		default: // 慢消费者丢帧，状态是全量推送无损
		}
	}
	a.mu.Unlock()
}

// Config 返回配置副本。
func (a *App) Config() cfg.Config {
	return *a.cfgPtr
}

// State 返回运行状态副本。
func (a *App) State() cfg.RuntimeState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state
}

// LastAudit 返回最近审计报告。
func (a *App) LastAudit() (*auditx.Report, time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.auditR, a.auditAt
}

// RestoreAuditJSON 启动时从数据库恢复上次审计报告。
func (a *App) RestoreAuditJSON(b string) error {
	var r auditx.Report
	if err := json.Unmarshal([]byte(b), &r); err != nil {
		return err
	}
	a.mu.Lock()
	a.auditR = &r
	a.auditAt = time.UnixMilli(r.Time)
	a.mu.Unlock()
	return nil
}
