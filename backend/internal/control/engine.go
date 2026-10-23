// Package control 实现联合调速引擎：分别计算 CPU1/CPU2/GPU/进风口/硬盘
// 的散热需求，取最大者作为风扇目标，并施加迟滞、平滑与限速。
package control

import (
	"sort"
	"time"

	"fengheng/internal/cfg"
	"fengheng/internal/model"
)

// Demand 是单个部件提出的散热需求。
type Demand struct {
	Source string  `json:"source"` // cpu1 / cpu2 / gpu / inlet / disk / manual / floor
	Label  string  `json:"label"`  // 人类可读名称
	TempC  float64 `json:"tempC"`
	Base   int     `json:"base"`   // 曲线直接结果
	Boost  int     `json:"boost"`  // 温升预估附加
	Final  int     `json:"final"`  // 参与联合决策的值
	Note   string  `json:"note,omitempty"`
}

// Decision 是一次决策结果。
type Decision struct {
	Demands  []Demand `json:"demands"`
	Target   int      `json:"target"`   // 本周期目标（含地板钳制）
	SendTime int64    `json:"sendTime"` // 决策时间 unix 毫秒
}

// tempPoint 是温升历史采样点。
type tempPoint struct {
	t   time.Time
	cpu float64
	gpu float64
}

// Engine 是调速引擎。非并发安全：由控制循环单线程调用。
type Engine struct {
	cfg *cfg.Config
	now func() time.Time

	curTarget      int       // 当前已生效目标
	candidate      int       // 降速候选
	candidateSince time.Time // 候选开始时刻
	lastDownAt     time.Time // 上次实际降速
	firstDecide    bool

	history []tempPoint // 最近若干分钟温升历史
}

// New 创建引擎。
func New(c *cfg.Config, now func() time.Time) *Engine {
	if now == nil {
		now = time.Now
	}
	return &Engine{cfg: c, now: now, curTarget: -1, firstDecide: true}
}

// CurrentTarget 返回当前目标（-1 表示尚未决策）。
func (e *Engine) CurrentTarget() int { return e.curTarget }

// Reset 在模式切换后重置迟滞状态（首次决策将强制下发）。
func (e *Engine) Reset() {
	e.curTarget = -1
	e.firstDecide = true
	e.candidate = 0
	e.lastDownAt = time.Time{}
}

// Seed 把当前生效目标注入引擎作为迟滞基准（用于接管时 40% 保守起步：
// 引擎将从此值缓慢向下探索，而不是直接跳到低温目标）。
func (e *Engine) Seed(target int) {
	e.curTarget = clamp(target, e.cfg.MinFanPct, e.cfg.MaxFanPct)
	e.candidate = 0
	e.firstDecide = false
}

// ratePerMinute 计算 (now-window, now] 内每分钟温升。无足够历史返回 0。
func ratePerMinute(hist []tempPoint, now time.Time, window time.Duration, pick func(tempPoint) float64) float64 {
	var start tempPoint
	found := false
	for _, p := range hist {
		if now.Sub(p.t) >= window {
			start = p // 取窗口外最早一点作基准
			found = true
		}
	}
	if !found || len(hist) == 0 {
		return 0
	}
	last := hist[len(hist)-1]
	mins := last.t.Sub(start.t).Minutes()
	if mins < 0.5 {
		return 0
	}
	return (pick(last) - pick(start)) / mins
}

func pickCPU(p tempPoint) float64 { return p.cpu }
func pickGPU(p tempPoint) float64 { return p.gpu }

// ComputeDemands 根据快照计算各部件需求（纯函数部分）。
func (e *Engine) ComputeDemands(s *model.Snapshot) []Demand {
	var ds []Demand
	now := e.now()

	// 温升历史（只在数据有效时累积）。
	cpuMax, cpuOK := s.MaxCPUTemp()
	if cpuOK {
		e.history = append(e.history, tempPoint{t: now, cpu: cpuMax, gpu: -1})
	}
	if s.GPU.State == model.StateOK {
		e.history = append(e.history, tempPoint{t: now, cpu: -1, gpu: s.GPU.TempC})
	}
	// 保留 10 分钟。
	cut := now.Add(-10 * time.Minute)
	for len(e.history) > 0 && e.history[0].t.Before(cut) {
		e.history = e.history[1:]
	}

	addCurve := func(source, label string, temp float64, c cfg.Curve) *Demand {
		d := Demand{Source: source, Label: label, TempC: temp, Base: c.Eval(temp), Final: c.Eval(temp)}
		ds = append(ds, d)
		return &ds[len(ds)-1]
	}

	if s.CPU1.State == model.StateOK {
		addCurve("cpu1", "CPU 1", s.CPU1.Value, e.cfg.CPUCurve)
	}
	if s.CPU2.State == model.StateOK {
		addCurve("cpu2", "CPU 2", s.CPU2.Value, e.cfg.CPUCurve)
	}
	if s.GPU.State == model.StateOK {
		d := addCurve("gpu", "Tesla P40", s.GPU.TempC, e.cfg.GPUCurve)
		// 温升预估：快速上升时提前加风（不等到温度落位）。
		rise := ratePerMinute(e.history, now, 2*time.Minute, pickGPU)
		if rise >= e.cfg.GPURiseFastPerMin {
			d.Boost = 20
			d.Note = "GPU 快速升温"
		} else if rise >= e.cfg.GPURiseAdvisoryPerMin {
			d.Boost = 12
			d.Note = "GPU 升温偏快"
		}
		d.Final = d.Base + d.Boost
	}
	// CPU 温升预警（较弱，因 CPU 热容小属正常波动）。
	if cpuOK {
		rise := ratePerMinute(e.history, now, 2*time.Minute, pickCPU)
		for i := range ds {
			if (ds[i].Source == "cpu1" || ds[i].Source == "cpu2") && rise >= 2.5 {
				ds[i].Boost = 10
				ds[i].Final = ds[i].Base + ds[i].Boost
				ds[i].Note = "CPU 快速升温"
			}
		}
	}
	if s.Inlet.State == model.StateOK && s.Inlet.Value >= e.cfg.InletCurve.Points[0].Temp {
		addCurve("inlet", "进风口", s.Inlet.Value, e.cfg.InletCurve)
	}
	if e.cfg.MonitorDisks {
		maxDisk := -1.0
		for _, d := range s.Disks {
			if d.State == model.StateOK && d.TempC > maxDisk {
				maxDisk = d.TempC
			}
		}
		if maxDisk >= e.cfg.DiskCurve.Points[0].Temp {
			addCurve("disk", "硬盘", maxDisk, e.cfg.DiskCurve)
		}
	}
	return ds
}

// Decide 在智能模式下决策。返回应下发目标与依据。
// floor 由调用方钳制后的需求共同决定；引擎内部亦强制地板。
func (e *Engine) Decide(s *model.Snapshot) Decision {
	now := e.now()
	ds := e.ComputeDemands(s)

	joint := e.cfg.MinFanPct
	for _, d := range ds {
		if d.Final > joint {
			joint = d.Final
		}
	}
	ds = append(ds, Demand{
		Source: "floor", Label: "最低档位", TempC: -1,
		Base: e.cfg.MinFanPct, Final: e.cfg.MinFanPct,
	})

	if joint > e.cfg.MaxFanPct {
		joint = e.cfg.MaxFanPct
	}

	// 迟滞：
	//  - 需求 >= 当前目标：立即上调；
	//  - 需求 < 当前目标：候选需持续 HoldSeconds 且距上次降速 DownMinIntervalSec，
	//    单次最多下调 DownStepPct，逐步逼近。
	target := joint
	switch {
	case e.firstDecide || e.curTarget < 0:
		target = joint
	case joint >= e.curTarget:
		target = joint
	default:
		if e.candidate != joint {
			e.candidate = joint
			e.candidateSince = now
		}
		elapsed := now.Sub(e.candidateSince)
		sinceDown := now.Sub(e.lastDownAt)
		if elapsed >= time.Duration(e.cfg.HoldSeconds)*time.Second &&
			(e.lastDownAt.IsZero() || sinceDown >= time.Duration(e.cfg.DownMinIntervalSec)*time.Second) {
			target = e.curTarget - e.cfg.DownStepPct
			if target < joint {
				target = joint
			}
			e.lastDownAt = now
		} else {
			target = e.curTarget // 维持
		}
	}

	target = clamp(target, e.cfg.MinFanPct, e.cfg.MaxFanPct)
	e.curTarget = target
	e.firstDecide = false

	// 依据按 Final 降序展示。
	sort.SliceStable(ds, func(i, j int) bool { return ds[i].Final > ds[j].Final })
	return Decision{Demands: ds, Target: target, SendTime: model.Ms(now)}
}

// ManualTarget 计算手动模式目标：仍受地板与上限钳制（地板是安全线，手动也不可越过）。
func (e *Engine) ManualTarget(pct int) int {
	return clamp(pct, e.cfg.MinFanPct, e.cfg.MaxFanPct)
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
