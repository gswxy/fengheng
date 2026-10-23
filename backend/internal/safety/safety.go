// Package safety 是故障保护判定：把异常归类为触发器并决定保护动作。
//
// 两类保护动作（这是本应用最重要的设计决策）：
//
//	ActFullHold    手动 100% 并持续保持 —— 用于 P40 相关故障。
//	              iDRAC 原厂自动控制读不到 P40 温度，交还原厂后
//	              CPU 不热时风扇会回落，P40 可能继续过热（用户机器
//	              93-96°C 崩溃的根因）。看门狗场景同理。
//	ActRestoreAuto 交还 iDRAC 原厂自动 —— 用于 iDRAC 自身能看见并
//	              管理的部件（CPU/进风口）以及它做得更好的场景
//	              （单风扇停转后的冗余管理）。
//	ActUnknown     控制通道本身失效，无法确认任何动作是否生效，
//	              必须如实上报"控制状态未知"，绝不报告为安全。
package safety

import (
	"fmt"
	"time"

	"fengheng/internal/cfg"
	"fengheng/internal/model"
)

// TriggerKind 是保护触发类型。
type TriggerKind string

const (
	TrigCPUOver      TriggerKind = "cpu_over"       // CPU 超保护线
	TrigGPUOver      TriggerKind = "gpu_over"       // GPU 超保护线
	TrigGPURise      TriggerKind = "gpu_rise"       // GPU 异常快速上升
	TrigSensorStale  TriggerKind = "sensor_stale"   // 关键传感器数据过期/失败
	TrigGPUDriver    TriggerKind = "gpu_driver"     // GPU 驱动异常
	TrigIPMIFail     TriggerKind = "ipmi_fail"      // IPMI 连续失败
	TrigFanStall     TriggerKind = "fan_stall"      // 风扇停转
	TrigRPMismatch   TriggerKind = "rpm_mismatch"   // 实际转速与目标严重不符
	TrigGuardLost    TriggerKind = "guard_lost"     // 特权助手不可达
	TrigExternal     TriggerKind = "external"       // 看门狗已触发保护
)

// Action 是保护动作策略。
type Action string

const (
	ActFullHold    Action = "full_hold"
	ActRestoreAuto Action = "restore_auto"
	ActUnknown     Action = "unknown"
)

// String 中文描述。
func (a Action) String() string {
	switch a {
	case ActFullHold:
		return "风扇满速保持（不交还原厂：原厂自动控制读不到 P40）"
	case ActRestoreAuto:
		return "交还 iDRAC 原厂自动控制"
	}
	return "控制状态未知"
}

// Trigger 是一次保护触发。
type Trigger struct {
	Kind   TriggerKind `json:"kind"`
	Detail string      `json:"detail"`
	Action Action      `json:"action"`
}

// Input 是评估输入。
type Input struct {
	Snap          *model.Snapshot
	GuardOK       bool
	IPMIFailStreak int // IPMI 读/写连续失败次数
	Mode          model.Mode
	TargetPct     int // 最近一次已确认下发的目标（-1 未知）
	ExternalProtect bool // guard 看门狗已自行触发保护
}

// ExpectedRPM 返回 pct 对应的预期 RPM（R730xd 近似模型：
// 20% ≈ 4800-5200，100% ≈ 16000-18000）。
func ExpectedRPM(pct int) int {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return 2400 + pct*140
}

// Checker 持有跨周期状态。
type Checker struct {
	cfg  *cfg.Config
	now  func() time.Time

	gpuRiseHot int // GPU "高温且快速上升"连续命中次数
	gpuHist    []gpuPoint
}

type gpuPoint struct {
	t time.Time
	c float64
}

// New 创建检查器。
func New(c *cfg.Config, now func() time.Time) *Checker {
	if now == nil {
		now = time.Now
	}
	return &Checker{cfg: c, now: now}
}

// Evaluate 评估当前输入，返回应触发的保护（可为多条，全部执行）。
// 仅在 owned 模式（auto/manual）下评估"控制类"故障；
// 温度类触发在任何 owned 模式下都不可绕过（含手动模式）。
func (ch *Checker) Evaluate(in Input) []Trigger {
	var out []Trigger
	s := in.Snap
	if s == nil {
		return nil
	}
	owned := in.Mode.OwnedControl()
	now := ch.now()

	// GPU 温度历史（用于快速上升判定）。
	if s.GPU.State == model.StateOK {
		ch.gpuHist = append(ch.gpuHist, gpuPoint{t: now, c: s.GPU.TempC})
	}
	cut := now.Add(-4 * time.Minute)
	for len(ch.gpuHist) > 0 && ch.gpuHist[0].t.Before(cut) {
		ch.gpuHist = ch.gpuHist[1:]
	}

	gpuRise := ch.gpuRisePerMin(now)
	// "异常快速上升"的判定必须同时满足：
	//  a) 温度 ≥65°C 且上升速率 ≥ 快速线；
	//  b) 冷却已接近极限（目标 ≥85%）或温度已贴保护线 ——
	//     普通负载突增（风扇仍在爬坡）交给曲线与温升 boost 处理，
	//     不应触发满速保护。
	gpuRiseHot := s.GPU.State == model.StateOK && gpuRise >= ch.cfg.GPURiseFastPerMin &&
		s.GPU.TempC >= 65 &&
		(in.TargetPct >= 85 || s.GPU.TempC >= ch.cfg.GPUCurve.ProtectAt-2)
	if gpuRiseHot {
		ch.gpuRiseHot++
	} else {
		ch.gpuRiseHot = 0
	}

	if !owned {
		return out
	}

	// --- 温度类（不可绕过） ---
	cpuMax, cpuOK := s.MaxCPUTemp()
	if cpuOK && cpuMax >= ch.cfg.CPUCurve.ProtectAt {
		out = append(out, Trigger{
			Kind:   TrigCPUOver,
			Detail: fmt.Sprintf("CPU %.0f°C 达到保护线 %.0f°C", cpuMax, ch.cfg.CPUCurve.ProtectAt),
			Action: ActRestoreAuto,
		})
	}
	if s.GPU.State == model.StateOK && s.GPU.TempC >= ch.cfg.GPUCurve.ProtectAt {
		out = append(out, Trigger{
			Kind:   TrigGPUOver,
			Detail: fmt.Sprintf("GPU %.0f°C 达到保护线 %.0f°C", s.GPU.TempC, ch.cfg.GPUCurve.ProtectAt),
			Action: ActFullHold,
		})
	}
	if ch.gpuRiseHot >= 2 { // 连续两个周期（默认 10s）异常快速上升
		out = append(out, Trigger{
			Kind:   TrigGPURise,
			Detail: fmt.Sprintf("GPU 温度快速上升（约 %.1f°C/min 且已 ≥65°C）", gpuRise),
			Action: ActFullHold,
		})
	}

	// --- 传感器可信类 ---
	cpuStale := s.CPU1.State != model.StateOK || s.CPU2.State != model.StateOK
	gpuBlind := ch.cfg.GPUExpected && s.GPU.State != model.StateOK && s.GPU.State != model.StateAbsent
	if gpuBlind {
		// GPU 应在却读不到（fail/unsupported/stale）：对最热部件失明。
		out = append(out, Trigger{
			Kind:   TrigGPUDriver,
			Detail: "GPU 状态异常: " + string(s.GPU.State) + " " + s.GPU.LastErr,
			Action: ActFullHold,
		})
	}
	if cpuStale && !gpuBlind && s.GPU.State == model.StateOK && s.GPU.TempC < ch.cfg.GPUWarnAt {
		// CPU 失明但 GPU 可见且不热：交还原厂（iDRAC 自己读得到 CPU）。
		out = append(out, Trigger{
			Kind:   TrigSensorStale,
			Detail: "CPU 温度读取失败/过期，无法继续安全地手动控制",
			Action: ActRestoreAuto,
		})
	} else if cpuStale && !gpuBlind {
		// CPU 失明且 GPU 偏热：满速保持。
		out = append(out, Trigger{
			Kind:   TrigSensorStale,
			Detail: "CPU 温度读取失败/过期，且 GPU 温度偏高",
			Action: ActFullHold,
		})
	}

	// --- 控制通道类 ---
	if !in.GuardOK {
		out = append(out, Trigger{
			Kind:   TrigGuardLost,
			Detail: "特权助手 fh-guard 不可达，无法下发或验证任何风扇指令",
			Action: ActUnknown,
		})
	} else if in.IPMIFailStreak >= ch.cfg.IPMIFailThreshold {
		out = append(out, Trigger{
			Kind:   TrigIPMIFail,
			Detail: fmt.Sprintf("IPMI 命令连续失败 %d 次", in.IPMIFailStreak),
			Action: ActUnknown,
		})
	}

	// --- 执行器反馈类 ---
	fansOK := 0
	for _, f := range s.Fans {
		if f.State == model.StateOK {
			fansOK++
			if f.RPM < ch.cfg.FanStallRPM && in.TargetPct >= 25 {
				out = append(out, Trigger{
					Kind:   TrigFanStall,
					Detail: fmt.Sprintf("%s 转速 %d RPM 低于停转阈值（目标 %d%%）", f.Name, f.RPM, in.TargetPct),
					Action: ActRestoreAuto, // iDRAC 冗余逻辑对单扇失效的处理更可靠
				})
			}
		}
	}
	if in.TargetPct >= 20 && fansOK >= 3 {
		exp := ExpectedRPM(in.TargetPct)
		med := medianRPM(s.Fans)
		if med > 0 && med < int(0.55*float64(exp)) {
			out = append(out, Trigger{
				Kind:   TrigRPMismatch,
				Detail: fmt.Sprintf("风扇实际中位转速 %d RPM 远低于目标 %d%% 对应的预期 %d RPM（可能存在第三方软件争夺控制权或指令未生效）", med, in.TargetPct, exp),
				Action: ActRestoreAuto,
			})
		}
	}

	if in.ExternalProtect {
		out = append(out, Trigger{
			Kind:   TrigExternal,
			Detail: "独立看门狗已触发保护（主守护曾失去心跳）",
			Action: ActFullHold,
		})
	}
	return out
}

func (ch *Checker) gpuRisePerMin(now time.Time) float64 {
	var start gpuPoint
	found := false
	for _, p := range ch.gpuHist {
		if now.Sub(p.t) >= 90*time.Second {
			start = p
			found = true
		}
	}
	if !found || len(ch.gpuHist) == 0 {
		return 0
	}
	last := ch.gpuHist[len(ch.gpuHist)-1]
	mins := last.t.Sub(start.t).Minutes()
	if mins < 0.5 {
		return 0
	}
	return (last.c - start.c) / mins
}

func medianRPM(fans []model.FanReading) int {
	var vals []int
	for _, f := range fans {
		if f.State == model.StateOK && f.RPM > 0 {
			vals = append(vals, f.RPM)
		}
	}
	if len(vals) == 0 {
		return 0
	}
	// 简单中位数（≤8 个元素，插入排序足够）。
	for i := 1; i < len(vals); i++ {
		for j := i; j > 0 && vals[j] < vals[j-1]; j-- {
			vals[j], vals[j-1] = vals[j-1], vals[j]
		}
	}
	return vals[len(vals)/2]
}

// Cleared 判断保护是否已解除（退出保护的前置条件之一）。
// reason: 触发原因 kind；返回 (是否解除, 人类可读说明)。
func (ch *Checker) Cleared(kind TriggerKind, s *model.Snapshot) (bool, string) {
	switch kind {
	case TrigCPUOver:
		if cpuMax, ok := s.MaxCPUTemp(); ok && cpuMax < ch.cfg.CPUCurve.ProtectAt-8 {
			return true, "CPU 已回落至安全区间"
		}
		return false, "等待 CPU 温度回落"
	case TrigGPUOver, TrigGPURise:
		if s.GPU.State == model.StateOK && s.GPU.TempC < ch.cfg.GPUCurve.ProtectAt-8 {
			return true, "GPU 已回落至安全区间"
		}
		if s.GPU.State == model.StateAbsent {
			return true, "GPU 已离线（如为正常拔除，请在设置中关闭 GPU 存在性）"
		}
		return false, "等待 GPU 温度回落"
	case TrigGPUDriver, TrigSensorStale:
		cpuOK := s.CPU1.State == model.StateOK && s.CPU2.State == model.StateOK
		gpuOK := !ch.cfg.GPUExpected || s.GPU.State == model.StateOK || s.GPU.State == model.StateAbsent
		if cpuOK && gpuOK {
			return true, "传感器已恢复正常"
		}
		return false, "等待传感器恢复"
	default:
		// 通道类故障的解除由执行器在连通性恢复时判定。
		return true, "需人工确认"
	}
}
