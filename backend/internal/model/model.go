// Package model 定义风衡全链路共享的数据结构。
// 传感器状态显式建模：绝不允许用 0°C 冒充真实温度。
package model

import "time"

// Mode 是温控运行模式。
type Mode string

const (
	// ModeMonitor 只读监控：安装后的初始状态，不下发任何风扇指令。
	ModeMonitor Mode = "monitor"
	// ModeAuto 智能模式：CPU/GPU/辅入温度联合调速。
	ModeAuto Mode = "auto"
	// ModeManual 手动模式：管理员临时指定百分比，带超时，或选不限时（到期时间为 0）。
	ModeManual Mode = "manual"
	// ModeDell 戴尔原厂模式：恢复 iDRAC 自动控制，本应用只读监控。
	ModeDell Mode = "dell"
	// ModeProtect 保护模式：故障保护流程激活后的状态，优先级最高。
	ModeProtect Mode = "protection"
)

// OwnedControl 报告该模式是否意味着本应用正在接管风扇控制。
// monitor / dell 模式下绝不写入 IPMI 风扇指令。
func (m Mode) OwnedControl() bool { return m == ModeAuto || m == ModeManual }

func (m Mode) Valid() bool {
	switch m {
	case ModeMonitor, ModeAuto, ModeManual, ModeDell, ModeProtect:
		return true
	}
	return false
}

// SensorState 是单个传感器的可用性状态。
type SensorState string

const (
	// StateOK 读数正常。
	StateOK SensorState = "ok"
	// StateAbsent 硬件不存在（例如 GPU 未安装）。
	StateAbsent SensorState = "absent"
	// StateFail 本次读取失败。
	StateFail SensorState = "fail"
	// StateUnsupported 依赖工具缺失或不支持该平台。
	StateUnsupported SensorState = "unsupported"
	// StateStale 数据超过有效期，不再可信。
	StateStale SensorState = "stale"
)

// Reading 是一路温度（及可选利用率）读数。
type Reading struct {
	State    SensorState `json:"state"`
	Value    float64     `json:"value"` // °C；state != ok 时无意义
	Util     float64     `json:"util"`  // %；-1 表示未知
	UpdatedAt int64      `json:"updatedAt"` // unix 毫秒
	Source   string      `json:"source"`    // 采集来源描述，例如 coretemp hwmon2 / ipmi CPU1 Temp
	LastErr  string      `json:"lastErr,omitempty"`
}

// GPUInfo 是 GPU 完整状态。
type GPUInfo struct {
	State         SensorState `json:"state"`
	Name          string      `json:"name,omitempty"`
	TempC         float64     `json:"tempC"`
	Util          float64     `json:"util"` // %
	MemUsedMB     int         `json:"memUsedMB"`
	MemTotalMB    int         `json:"memTotalMB"`
	PowerW        float64     `json:"powerW"`
	DriverVersion string      `json:"driverVersion,omitempty"`
	UpdatedAt     int64       `json:"updatedAt"`
	LastErr       string      `json:"lastErr,omitempty"`
}

// FanReading 是一路风扇 RPM。
type FanReading struct {
	Name  string      `json:"name"`
	RPM   int         `json:"rpm"`
	State SensorState `json:"state"`
}

// DiskTemp 是一块硬盘的温度。
type DiskTemp struct {
	Device string      `json:"device"`
	Model  string      `json:"model,omitempty"`
	TempC  float64     `json:"tempC"`
	State  SensorState `json:"state"`
}

// Snapshot 是一次采集周期的完整硬件状态。
type Snapshot struct {
	T        int64         `json:"t"` // unix 毫秒
	CPU1     Reading       `json:"cpu1"`
	CPU2     Reading       `json:"cpu2"`
	GPU      GPUInfo       `json:"gpu"`
	Inlet    Reading       `json:"inlet"`
	Exhaust  Reading       `json:"exhaust"`
	PowerW   float64       `json:"powerW"` // 整机功耗（iDRAC Pwr Consumption），0 = 读取不到
	Fans     []FanReading  `json:"fans"`
	Disks    []DiskTemp    `json:"disks,omitempty"`
	GuardOK  bool          `json:"guardOk"`
	Notes    []string      `json:"notes,omitempty"` // 采集期非致命警告
}

// CPUReadings 返回两颗 CPU 温度（可能为 stale/fail）。
func (s *Snapshot) CPUReadings() []Reading { return []Reading{s.CPU1, s.CPU2} }

// MaxCPUTemp 返回两颗 CPU 中较高的有效温度。
// 任一 CPU 状态非 ok 时返回 (0,false)，调用方必须处理。
func (s *Snapshot) MaxCPUTemp() (float64, bool) {
	if s.CPU1.State != StateOK || s.CPU2.State != StateOK {
		return 0, false
	}
	t := s.CPU1.Value
	if s.CPU2.Value > t {
		t = s.CPU2.Value
	}
	return t, true
}

// Event 是一条审计/告警/操作日志。
type Event struct {
	ID     int64  `json:"id"`
	T      int64  `json:"t"` // unix 毫秒
	Level  string `json:"level"` // info | warn | critical
	Kind   string `json:"kind"`  // mode_change | fan_set | protection | sensor | audit | guard | auth | ipmi | sel
	Msg    string `json:"msg"`
	Detail string `json:"detail,omitempty"` // 附加 JSON 文本
}

// Event levels.
const (
	LevelInfo     = "info"
	LevelWarn     = "warn"
	LevelCritical = "critical"
)

// Sample 是落库的一条 30 秒聚合样本。
type Sample struct {
	T         int64   `json:"t"` // unix 毫秒（聚合窗口起点）
	CPU1      float64 `json:"cpu1"`
	CPU2      float64 `json:"cpu2"`
	GPU       float64 `json:"gpu"`
	GPUPower  float64 `json:"gpuPower"`
	GPUUtil   float64 `json:"gpuUtil"`
	Inlet     float64 `json:"inlet"`
	Exhaust   float64 `json:"exhaust"`
	DiskMax   float64 `json:"diskMax"`
	PowerW    float64 `json:"powerW"` // 整机功耗
	FanTarget int     `json:"fanTarget"` // 当期目标 %，-1 未知（原厂/监控模式）
	FanAvgRPM int     `json:"fanAvgRpm"`
	Fans      [8]int  `json:"fans"` // RPM，超出部分丢弃
}

func Ms(t time.Time) int64 { return t.UnixMilli() }
