package safety

import (
	"testing"
	"time"

	"fengheng/internal/cfg"
	"fengheng/internal/model"
)

func newChecker() *Checker {
	return New(ptrCfg(), stepClock())
}

func ptrCfg() *cfg.Config {
	c := cfg.DefaultConfig()
	return &c
}

func stepClock() func() time.Time {
	t := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	return func() time.Time {
		t = t.Add(5 * time.Second)
		return t
	}
}

func mkSnap(cpu1, cpu2, gpu float64, gpuState model.SensorState) *model.Snapshot {
	return &model.Snapshot{
		CPU1: model.Reading{State: model.StateOK, Value: cpu1},
		CPU2: model.Reading{State: model.StateOK, Value: cpu2},
		GPU:  model.GPUInfo{State: gpuState, TempC: gpu},
	}
}

func fans(all int) []model.FanReading {
	var out []model.FanReading
	for i := 1; i <= 6; i++ {
		out = append(out, model.FanReading{Name: "Fan", RPM: all, State: model.StateOK})
	}
	return out
}

func firstKind(ts []Trigger) TriggerKind {
	if len(ts) == 0 {
		return ""
	}
	return ts[0].Kind
}

func hasKind(ts []Trigger, k TriggerKind) bool {
	for _, t := range ts {
		if t.Kind == k {
			return true
		}
	}
	return false
}

func TestCPUOver(t *testing.T) {
	ch := newChecker()
	ts := ch.Evaluate(Input{Snap: mkSnap(86, 70, 50, model.StateOK), Mode: model.ModeAuto, TargetPct: 30})
	if !hasKind(ts, TrigCPUOver) {
		t.Fatalf("CPU 86°C 必须触发: %+v", ts)
	}
	for _, tr := range ts {
		if tr.Kind == TrigCPUOver && tr.Action != ActRestoreAuto {
			t.Errorf("CPU 超温应交还原厂（iDRAC 看得见 CPU）: %v", tr.Action)
		}
	}
}

func TestCPUOverNotBypassableInManual(t *testing.T) {
	ch := newChecker()
	ts := ch.Evaluate(Input{Snap: mkSnap(90, 70, 50, model.StateOK), Mode: model.ModeManual, TargetPct: 20})
	if !hasKind(ts, TrigCPUOver) {
		t.Fatal("手动模式不可绕过高保护")
	}
}

func TestGPUOverFullHold(t *testing.T) {
	ch := newChecker()
	ts := ch.Evaluate(Input{Snap: mkSnap(50, 50, 81, model.StateOK), Mode: model.ModeAuto, TargetPct: 82})
	if !hasKind(ts, TrigGPUOver) {
		t.Fatalf("GPU 81°C 必须触发: %+v", ts)
	}
	for _, tr := range ts {
		if tr.Kind == TrigGPUOver && tr.Action != ActFullHold {
			t.Errorf("GPU 超温必须满速保持而非交还原厂: %v", tr.Action)
		}
	}
}

func TestGPURiseProtection(t *testing.T) {
	ch := newChecker()
	// 需要连续两个周期：≥65°C、≥3°C/min 且冷却已接近极限（目标 ≥85%）。
	var ts []Trigger
	for i := 0; i < 40; i++ {
		gpu := 60 + float64(i)*0.35 // 0.35°C/5s = 4.2°C/min
		ts = ch.Evaluate(Input{Snap: mkSnap(45, 45, gpu, model.StateOK), Mode: model.ModeAuto, TargetPct: 90})
	}
	if !hasKind(ts, TrigGPURise) {
		t.Fatalf("冷却接近极限时 GPU 持续快速上升必须触发保护: %+v", ts)
	}
}

func TestGPURiseLowFanNotProtect(t *testing.T) {
	ch := newChecker()
	// 风扇仍在爬坡（目标低）时不保护 —— 交给曲线与 boost。
	var ts []Trigger
	for i := 0; i < 40; i++ {
		gpu := 60 + float64(i)*0.35
		ts = ch.Evaluate(Input{Snap: mkSnap(45, 45, gpu, model.StateOK), Mode: model.ModeAuto, TargetPct: 30})
	}
	if hasKind(ts, TrigGPURise) {
		t.Fatal("风扇尚在爬坡时的上升不应触发满速保护")
	}
}

func TestGPURiseRequiresHighTemp(t *testing.T) {
	ch := newChecker()
	var ts []Trigger
	for i := 0; i < 40; i++ {
		gpu := 40 + float64(i)*0.35 // 上升快但温度 <65（启动初期正常）
		ts = ch.Evaluate(Input{Snap: mkSnap(45, 45, gpu, model.StateOK), Mode: model.ModeAuto, TargetPct: 90})
	}
	if hasKind(ts, TrigGPURise) {
		t.Fatal("低温段快速上升不应触发保护（由 boost 处理）")
	}
}

func TestGPUDriverFail(t *testing.T) {
	ch := newChecker()
	ts := ch.Evaluate(Input{Snap: mkSnap(50, 50, 0, model.StateFail), Mode: model.ModeAuto, TargetPct: 30})
	if !hasKind(ts, TrigGPUDriver) {
		t.Fatalf("GPU 失明必须触发: %+v", ts)
	}
	if ts[0].Action != ActFullHold {
		t.Errorf("GPU 失明应满速保持: %v", ts[0].Action)
	}
}

func TestGPUAbsentNotFault(t *testing.T) {
	ch := newChecker()
	ts := ch.Evaluate(Input{Snap: mkSnap(50, 50, 0, model.StateAbsent), Mode: model.ModeAuto, TargetPct: 30})
	if hasKind(ts, TrigGPUDriver) {
		t.Fatal("GPU 不存在不是故障")
	}
}

func TestCPUStaleCoolGPU(t *testing.T) {
	ch := newChecker()
	s := mkSnap(0, 0, 50, model.StateOK)
	s.CPU1.State = model.StateStale
	ts := ch.Evaluate(Input{Snap: s, Mode: model.ModeAuto, TargetPct: 30})
	if !hasKind(ts, TrigSensorStale) {
		t.Fatalf("CPU 失明必须触发: %+v", ts)
	}
	if ts[0].Action != ActRestoreAuto {
		t.Errorf("GPU 凉时 CPU 失明应交还原厂: %v", ts[0].Action)
	}
}

func TestCPUStaleHotGPU(t *testing.T) {
	ch := newChecker()
	s := mkSnap(0, 0, 74, model.StateOK)
	s.CPU2.State = model.StateFail
	ts := ch.Evaluate(Input{Snap: s, Mode: model.ModeAuto, TargetPct: 60})
	if !hasKind(ts, TrigSensorStale) {
		t.Fatalf("应触发 sensor_stale: %+v", ts)
	}
	full := false
	for _, tr := range ts {
		if tr.Kind == TrigSensorStale && tr.Action == ActFullHold {
			full = true
		}
	}
	if !full {
		t.Error("GPU 偏热时 CPU 失明应满速保持")
	}
}

func TestIPMIFailStreak(t *testing.T) {
	ch := newChecker()
	ts := ch.Evaluate(Input{Snap: mkSnap(50, 50, 50, model.StateOK), Mode: model.ModeAuto,
		GuardOK: true, IPMIFailStreak: 3})
	if !hasKind(ts, TrigIPMIFail) {
		t.Fatalf("IPMI 连续失败必须触发: %+v", ts)
	}
}

func TestGuardLost(t *testing.T) {
	ch := newChecker()
	ts := ch.Evaluate(Input{Snap: mkSnap(50, 50, 50, model.StateOK), Mode: model.ModeAuto, GuardOK: false})
	if !hasKind(ts, TrigGuardLost) {
		t.Fatal("guard 不可达必须触发")
	}
}

func TestFanStall(t *testing.T) {
	ch := newChecker()
	s := mkSnap(50, 50, 50, model.StateOK)
	fs := fans(5000)
	fs[2].RPM = 0
	s.Fans = fs
	ts := ch.Evaluate(Input{Snap: s, Mode: model.ModeAuto, GuardOK: true, TargetPct: 40})
	if !hasKind(ts, TrigFanStall) {
		t.Fatalf("风扇停转必须触发: %+v", ts)
	}
}

func TestRPMMismatch(t *testing.T) {
	ch := newChecker()
	s := mkSnap(50, 50, 50, model.StateOK)
	s.Fans = fans(5000) // 目标 50% 应有 ~9400 RPM
	ts := ch.Evaluate(Input{Snap: s, Mode: model.ModeAuto, GuardOK: true, TargetPct: 50})
	if !hasKind(ts, TrigRPMismatch) {
		t.Fatalf("转速与目标严重不符必须触发: %+v", ts)
	}
}

func TestRPMMatchOK(t *testing.T) {
	ch := newChecker()
	s := mkSnap(50, 50, 50, model.StateOK)
	s.Fans = fans(9200)
	ts := ch.Evaluate(Input{Snap: s, Mode: model.ModeAuto, GuardOK: true, TargetPct: 50})
	if hasKind(ts, TrigRPMismatch) {
		t.Fatal("转速正常不应误报")
	}
}

func TestNoTriggersWhenNotOwned(t *testing.T) {
	ch := newChecker()
	s := mkSnap(90, 90, 95, model.StateOK)
	s.Fans = fans(1000)
	if ts := ch.Evaluate(Input{Snap: s, Mode: model.ModeDell}); len(ts) != 0 {
		t.Fatalf("原厂/监控模式下不下发指令，也不应触发接管类保护: %+v", ts)
	}
}

func TestCleared(t *testing.T) {
	ch := newChecker()
	if ok, _ := ch.Cleared(TrigGPUOver, mkSnap(50, 50, 70, model.StateOK)); !ok {
		t.Error("GPU 70°C 应视为已回落")
	}
	if ok, _ := ch.Cleared(TrigGPUOver, mkSnap(50, 50, 79, model.StateOK)); ok {
		t.Error("GPU 79°C 仍未安全（需低于保护线 8°C）")
	}
	if ok, _ := ch.Cleared(TrigCPUOver, mkSnap(70, 68, 50, model.StateOK)); !ok {
		t.Error("CPU 70°C 应视为已回落")
	}
}

func TestExpectedRPM(t *testing.T) {
	if ExpectedRPM(20) < 4000 || ExpectedRPM(20) > 6000 {
		t.Errorf("20%% 预期 RPM 应接近 4800-5200（用户实测 20%%≈4800）: %d", ExpectedRPM(20))
	}
	if ExpectedRPM(100) < 14000 {
		t.Errorf("100%% 预期应 ≥14000: %d", ExpectedRPM(100))
	}
}
