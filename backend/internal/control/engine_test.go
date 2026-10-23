package control

import (
	"testing"
	"time"

	"fengheng/internal/cfg"
	"fengheng/internal/model"
)

func fakeClock(start time.Time) func() time.Time {
	t := start
	return func() time.Time {
		t = t.Add(5 * time.Second) // 每次调用前进 5s，模拟逐拍
		return t
	}
}

func snap(cpu1, cpu2, gpu, inlet float64) *model.Snapshot {
	s := &model.Snapshot{
		CPU1: model.Reading{State: model.StateOK, Value: cpu1},
		CPU2: model.Reading{State: model.StateOK, Value: cpu2},
		GPU:  model.GPUInfo{State: model.StateOK, TempC: gpu},
		Inlet: model.Reading{State: model.StateOK, Value: inlet},
	}
	return s
}

func TestCurveEval(t *testing.T) {
	c := cfg.DefaultConfig().GPUCurve
	cases := []struct {
		temp float64
		want int
	}{
		{30, 22},  // 低于首点 → 首点值（GPU 曲线最低 22%，高于 20% 地板：20% 档未经安全验证不默认启用）
		{45, 22},  // 恰好首点
		{50, 28},
		{52.5, 29}, // 线性插值中点
		{78, 84},
		{95, 88},  // 超过末点 → 末点值
	}
	for _, c0 := range cases {
		if got := c.Eval(c0.temp); got != c0.want {
			t.Errorf("Eval(%v)=%d want %d", c0.temp, got, c0.want)
		}
	}
}

func TestCurveValidate(t *testing.T) {
	bad := []cfg.Curve{
		{Points: []cfg.CurvePoint{{Temp: 50, Pct: 30}}},
		{Points: []cfg.CurvePoint{{Temp: 50, Pct: 30}, {Temp: 40, Pct: 40}}},                    // 乱序
		{Points: []cfg.CurvePoint{{Temp: 50, Pct: 30}, {Temp: 60, Pct: 101}}},                   // 越界
		{Points: []cfg.CurvePoint{{Temp: 50, Pct: 30}, {Temp: 60, Pct: 40}}, ProtectAt: 55},     // 保护线低于曲线
	}
	for i, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("bad curve %d 应被拒绝", i)
		}
	}
	if err := (cfg.Curve{Points: []cfg.CurvePoint{{Temp: 50, Pct: 30}, {Temp: 60, Pct: 40}}, ProtectAt: 80}).Validate(); err != nil {
		t.Errorf("合法曲线被拒: %v", err)
	}
}

func TestJointMax(t *testing.T) {
	c := cfg.DefaultConfig()
	e := New(&c, fakeClock(time.Now()))
	d := e.Decide(snap(45, 48, 55, 25))
	// CPU 曲线 48°C→~25%，GPU 55°C→30%，进风口 25 无需求 → 联合最大应为 GPU 30
	if d.Target < 30 {
		t.Errorf("联合目标 %d 应 ≥ GPU 需求 30", d.Target)
	}
	found := false
	for _, dm := range d.Demands {
		if dm.Source == "gpu" && dm.Final == 30 {
			found = true
		}
	}
	if !found {
		t.Errorf("需求列表应包含 gpu=30: %+v", d.Demands)
	}
}

func TestFloorEnforced(t *testing.T) {
	c := cfg.DefaultConfig()
	e := New(&c, fakeClock(time.Now()))
	d := e.Decide(snap(30, 31, 30, 20)) // 全部很凉
	// GPU 曲线最低档 22% 高于地板 20%（保守默认），联合目标应为 22。
	if d.Target != 22 {
		t.Errorf("低温时目标应为 GPU 曲线最低档 22，实际 %d", d.Target)
	}
	// 无论如何不得低于地板。
	if d.Target < c.MinFanPct {
		t.Errorf("目标 %d 低于安全地板 %d", d.Target, c.MinFanPct)
	}
}

func TestImmediateRise(t *testing.T) {
	c := cfg.DefaultConfig()
	e := New(&c, fakeClock(time.Now()))
	e.Decide(snap(40, 40, 40, 24))          // 冷 → 地板
	d := e.Decide(snap(75, 74, 74, 24))     // 突然变热
	if d.Target < 50 {                       // 74°C GPU → 50%，72°C CPU → 50%
		t.Errorf("升温必须立即上调: %d", d.Target)
	}
}

func TestHysteresisDown(t *testing.T) {
	c := cfg.DefaultConfig()
	c.HoldSeconds = 10        // 2 拍
	c.DownMinIntervalSec = 0  // 测试加速
	c.DownStepPct = 5
	now := fakeClock(time.Now())
	e := New(&c, now)
	// 拉高到 70
	e.Decide(snap(72, 72, 70, 24))
	high := e.CurrentTarget()
	// 温度骤降
	d1 := e.Decide(snap(40, 40, 40, 24))
	if d1.Target != high {
		t.Errorf("刚降温第一拍必须维持（迟滞）: %d vs %d", d1.Target, high)
	}
	d2 := e.Decide(snap(40, 40, 40, 24)) // 已过 HoldSeconds
	if d2.Target != high-c.DownStepPct {
		t.Errorf("保持期后应单步下调 %d: 实际 %d", high-c.DownStepPct, d2.Target)
	}
	d3 := e.Decide(snap(40, 40, 40, 24))
	if d3.Target != high-2*c.DownStepPct {
		t.Errorf("继续逐步下调: %d", d3.Target)
	}
	// 逐步降到曲线最低后稳定
	for i := 0; i < 30; i++ {
		e.Decide(snap(40, 40, 40, 24))
	}
	if e.CurrentTarget() != 22 { // GPU 曲线最低档
		t.Errorf("最终应收敛到 22（GPU 曲线最低档）: %d", e.CurrentTarget())
	}
}

func TestDownNotBelowJoint(t *testing.T) {
	c := cfg.DefaultConfig()
	c.HoldSeconds = 0
	c.DownMinIntervalSec = 0
	now := fakeClock(time.Now())
	e := New(&c, now)
	e.Decide(snap(75, 75, 75, 24)) // 高位
	// 降到中等温度（需求 40 左右），下调不得击穿当前需求
	for i := 0; i < 20; i++ {
		d := e.Decide(snap(58, 58, 58, 24))
		joint := c.MinFanPct
		for _, dm := range d.Demands {
			if dm.Source != "floor" && dm.Final > joint {
				joint = dm.Final
			}
		}
		if d.Target < joint {
			t.Fatalf("目标 %d 击穿当前联合需求 %d", d.Target, joint)
		}
	}
}

func TestGPURiseBoost(t *testing.T) {
	c := cfg.DefaultConfig()
	now := fakeClock(time.Now())
	e := New(&c, now)
	// 制造 2 分钟历史：从 40 升到 60（10°C/2min = 5°C/min > advisory 1.2）
	for i := 0; i < 24; i++ { // 24 拍 = 120s
		e.Decide(snap(40, 40, 40+float64(i)*0.85, 24))
	}
	d := e.Decide(snap(40, 40, 60, 24))
	boosted := false
	for _, dm := range d.Demands {
		if dm.Source == "gpu" && dm.Boost > 0 {
			boosted = true
		}
	}
	if !boosted {
		t.Errorf("GPU 快速升温应附加 boost: %+v", d.Demands)
	}
}

func TestManualTargetClamp(t *testing.T) {
	c := cfg.DefaultConfig()
	e := New(&c, time.Now)
	if got := e.ManualTarget(10); got != c.MinFanPct {
		t.Errorf("手动模式不可越过安全地板: %d", got)
	}
	if got := e.ManualTarget(120); got != 100 {
		t.Errorf("手动上限 100: %d", got)
	}
}
