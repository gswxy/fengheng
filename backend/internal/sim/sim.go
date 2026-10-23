// Package sim 提供热力学模拟的传感器与风扇控制器，用于：
//  1. 全链路闭环测试（引擎+保护+看门狗）——无任何真实硬件；
//  2. 演示模式（--demo）：前端开发与截图。
//
// 模型刻画 R730xd + 2×E5-2690 v4 + P40 的关键热学特征：
// P40 被动散热、热容大、负载温升猛；CPU 热容小、响应快。
// 模型故意保守（偏热），保证被测策略在更恶劣假设下也必须安全。
package sim

import (
	"context"
	"fmt"
	"sync"
	"time"

	"fengheng/internal/guardproto"
	"fengheng/internal/model"
)

// Scenario 是负载与故障脚本。
type Scenario struct {
	Name string
	// Load 在 tick n（每 tick 5s）返回 (cpuLoad, gpuLoad) ∈ [0,1]。
	Load func(tick int) (float64, float64)
	// Fault 在 tick n 注入故障；返回空串表示无故障。
	Fault func(tick int) string
}

// BuiltIn 是内置场景。
func BuiltIn(name string) Scenario {
	switch name {
	case "crash": // 负载突增 + 传感器全部失效（复现历史整机崩溃情形）
		return Scenario{Name: "crash",
			Load: func(t int) (float64, float64) {
				if t < 120 {
					return 0.1, 0.05 // 前期待机
				}
				return 0.3, 1.0 // tick 120 起 GPU 满载
			},
			Fault: func(t int) string {
				if t == 120 {
					return "sensor_all_fail" // 与负载突增同时失去监控
				}
				return ""
			}}
	case "gpu_burst": // GPU 负载瞬时拉满（温升快速上升检测）
		return Scenario{Name: "gpu_burst",
			Load: func(t int) (float64, float64) {
				if t < 24 {
					return 0.1, 0.05
				}
				return 0.2, 1.0
			}}
	case "ipmi_dead":
		return Scenario{Name: "ipmi_dead",
			Load: func(t int) (float64, float64) { return 0.2, 0.4 },
			Fault: func(t int) string {
				if t >= 60 {
					return "ipmi_fail"
				}
				return ""
			}}
	case "fan_stall":
		return Scenario{Name: "fan_stall",
			Load: func(t int) (float64, float64) { return 0.5, 0.5 },
			Fault: func(t int) string {
				if t >= 60 {
					return "fan3_stall"
				}
				return ""
			}}
	case "thirdparty": // 第三方软件周期性把风扇写回 20%
		return Scenario{Name: "thirdparty",
			Load: func(t int) (float64, float64) { return 0.2, 0.8 },
			Fault: func(t int) string {
				if t%12 == 0 && t > 6 {
					return "thirdparty_set20"
				}
				return ""
			}}
	default: // "idle"
		return Scenario{Name: "idle",
			Load: func(t int) (float64, float64) {
				return 0.15, 0.1
			}}
	}
}

// World 是模拟世界状态。
type World struct {
	mu sync.Mutex
	sc Scenario
	tick int

	// 热学状态
	cpu1, cpu2, gpu, inlet float64
	fanPct int // BMC 当前实际生效的百分比（受第三方干扰影响）
	// 故障开关
	cpuFail, gpuFail, sensorFail bool
	ipmiFail                     bool
	fanStalled                   map[string]bool

	AppliedCmds []AppliedCmd // 每次下发的命令记录（测试断言用）
}

// AppliedCmd 记录一次风扇命令。
type AppliedCmd struct {
	Tick int
	Pct  int
	Err  bool
}

// NewWorld 创建模拟世界，初始温度为典型待机值。
func NewWorld(sc Scenario) *World {
	return &World{
		sc: sc, cpu1: 42, cpu2: 41, gpu: 38, inlet: 24,
		fanPct: 20, fanStalled: map[string]bool{},
	}
}

func (w *World) name() string { return w.sc.Name }

// Step 推进一个 tick（dt 秒）。
func (w *World) Step(dt float64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.tick++
	cpuL, gpuL := 0.1, 0.05
	if w.sc.Load != nil {
		cpuL, gpuL = w.sc.Load(w.tick)
	}
	if f := w.sc.Fault; f != nil {
		switch f(w.tick) {
		case "sensor_all_fail":
			w.cpuFail, w.gpuFail, w.sensorFail = true, true, true
		case "gpu_fail":
			w.gpuFail = true
		case "cpu_fail":
			w.cpuFail = true
		case "ipmi_fail":
			w.ipmiFail = true
		case "fan3_stall":
			w.fanStalled["Fan3"] = true
		case "thirdparty_set20":
			// 第三方控制器直接改写 BMC：无论我们上次设了什么，风扇被拉回 20%。
			w.fanPct = 20
		}
	}
	cool := float64(w.fanPct) * 0.42 // 风冷能力：20%→8.4，100%→42
	// CPU：热容小、响应快（τ≈30s）。
	eqC := 34 + cpuL*62 - cool
	w.cpu1 += (eqC - w.cpu1) * dt / 30
	eqC2 := 34 + cpuL*58 - cool
	w.cpu2 += (eqC2 - w.cpu2) * dt / 32
	// GPU：P40 散热片巨大、热容大（τ≈300s），但低风扇下满载净热流入
	// 可达 ~10-13°C/min —— 与真实 P40 在 20% 风扇下烧到 93-96°C 的历史一致。
	eqG := 32 + gpuL*78 - cool
	w.gpu += (eqG - w.gpu) * dt / 300
	// 进/出风口。
	w.inlet += (24 + cpuL*4 + gpuL*3 - w.inlet) * dt / 120
}

// RPM 由百分比推导（R730xd 近似）。停转风扇返回极低非零读数
// （Dell iDRAC 对堵转风扇通常给出数百 RPM 而非 0）。
func (w *World) rpmFor(pct int, fan string) int {
	if w.fanStalled[fan] {
		return 400
	}
	r := 2400 + pct*140
	// 模拟响应延迟与轻微抖动。
	return r
}

// --- 实现 provider 接口 ---

// ReadIPMI 模拟 SDR 读取。
func (w *World) ReadIPMI(ctx context.Context) (guardproto.IPMISensorData, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ipmiFail {
		return guardproto.IPMISensorData{}, fmt.Errorf("模拟: Unable to send RAW command")
	}
	d := guardproto.IPMISensorData{}
	for i := 1; i <= 6; i++ {
		name := fmt.Sprintf("Fan%d", i)
		d.Sensors = append(d.Sensors, guardproto.IPMISensor{
			Name: name, Value: fmt.Sprint(w.rpmFor(w.fanPct, name)), Unit: "RPM", Status: "ok",
		})
	}
	addT := func(name string, v float64) {
		if w.sensorFail {
			d.Sensors = append(d.Sensors, guardproto.IPMISensor{Name: name, Value: "0", Unit: "degrees C", Status: "ns"})
		} else {
			d.Sensors = append(d.Sensors, guardproto.IPMISensor{Name: name, Value: fmt.Sprintf("%.0f", v), Unit: "degrees C", Status: "ok"})
		}
	}
	addT("CPU1 Temp", w.cpu1+2)
	addT("CPU2 Temp", w.cpu2+2)
	addT("Inlet Temp", w.inlet)
	addT("Exhaust Temp", w.inlet+(w.cpu1-w.inlet)*0.7)
	return d, nil
}

// ReadCPU 模拟 coretemp。
func (w *World) ReadCPU(ctx context.Context) (model.Reading, model.Reading) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now().UnixMilli()
	mk := func(v float64, fail bool) model.Reading {
		if fail {
			return model.Reading{State: model.StateFail, Util: -1, UpdatedAt: now, LastErr: "模拟传感器故障"}
		}
		return model.Reading{State: model.StateOK, Value: v, Util: -1, UpdatedAt: now, Source: "sim coretemp"}
	}
	return mk(w.cpu1, w.cpuFail), mk(w.cpu2, w.cpuFail)
}

// ReadGPU 模拟 nvidia-smi。
func (w *World) ReadGPU(ctx context.Context) model.GPUInfo {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gpuFail || w.sensorFail {
		return model.GPUInfo{State: model.StateFail, UpdatedAt: time.Now().UnixMilli(), LastErr: "模拟 GPU 驱动无响应"}
	}
	return model.GPUInfo{
		State: model.StateOK, Name: "Tesla P40", TempC: w.gpu,
		Util: 90, MemUsedMB: 20000, MemTotalMB: 24576, PowerW: 250,
		DriverVersion: "550.00-sim", UpdatedAt: time.Now().UnixMilli(),
	}
}

// SetFan 模拟下发风扇指令。
func (w *World) SetFan(ctx context.Context, pct int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	err := false
	if w.ipmiFail {
		err = true
	}
	w.AppliedCmds = append(w.AppliedCmds, AppliedCmd{Tick: w.tick, Pct: pct, Err: err})
	if err {
		return fmt.Errorf("模拟: SetFan 失败")
	}
	w.fanPct = pct
	return nil
}

// RestoreAuto 模拟交还原厂：BMC 收回控制，风扇回到原厂策略（假定为 30%）。
func (w *World) RestoreAuto(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.AppliedCmds = append(w.AppliedCmds, AppliedCmd{Tick: w.tick, Pct: -1, Err: w.ipmiFail})
	if w.ipmiFail {
		return fmt.Errorf("模拟: RestoreAuto 失败")
	}
	w.fanPct = 30 // 原厂自动在低负载下的档位
	return nil
}

// ExpectedFanPct 返回模拟世界当前生效百分比（测试断言用）。
func (w *World) ExpectedFanPct() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.fanPct
}

// GPUTemp 返回当前 GPU 温度（测试断言用）。
func (w *World) GPUTemp() float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.gpu
}

// CPUTemp 返回当前 CPU1 温度。
func (w *World) CPUTemp() float64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cpu1
}

// ClearFaults 清除全部注入故障（测试：模拟故障恢复）。
func (w *World) ClearFaults() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.cpuFail, w.gpuFail, w.sensorFail, w.ipmiFail = false, false, false, false
	w.fanStalled = map[string]bool{}
}

// Tick 返回当前 tick 数。
func (w *World) Tick() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.tick
}

// ExpectedAt 校验世界当前转速是否符合目标（测试辅助）。
func (w *World) RPMAt(pct int) int { return 2400 + pct*140 }
