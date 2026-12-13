// Package cfg 管理风衡的持久化配置与安全默认值。
// 默认值整体偏保守：宁可短暂更吵，不可更热。
package cfg

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"fengheng/internal/model"
)

// CurvePoint 是温控曲线上一点：温度到达 Temp 后目标不低于 Pct。
type CurvePoint struct {
	Temp float64 `json:"temp"`
	Pct  int     `json:"pct"`
}

// Curve 是分段线性曲线 + 保护温度。
type Curve struct {
	Points    []CurvePoint `json:"points"`    // 按 Temp 升序
	ProtectAt float64      `json:"protectAt"` // 达到即触发保护流程
}

// Eval 返回 temp 对应的目标百分比（分段线性插值，夹在曲线端点之间）。
func (c Curve) Eval(temp float64) int {
	if len(c.Points) == 0 {
		return 0
	}
	if temp <= c.Points[0].Temp {
		return c.Points[0].Pct
	}
	last := c.Points[len(c.Points)-1]
	if temp >= last.Temp {
		return last.Pct
	}
	for i := 1; i < len(c.Points); i++ {
		a, b := c.Points[i-1], c.Points[i]
		if temp <= b.Temp {
			if b.Temp == a.Temp {
				return b.Pct
			}
			f := (temp - a.Temp) / (b.Temp - a.Temp)
			return a.Pct + int(f*float64(b.Pct-a.Pct)+0.5)
		}
	}
	return last.Pct
}

// Validate 检查曲线合法性：至少 2 点、温度升序、pct ∈ [0,100]。
func (c Curve) Validate() error {
	if len(c.Points) < 2 {
		return fmt.Errorf("曲线至少需要 2 个点")
	}
	for i, p := range c.Points {
		if p.Pct < 0 || p.Pct > 100 {
			return fmt.Errorf("第 %d 点百分比 %d 超出 0-100", i+1, p.Pct)
		}
		if i > 0 && p.Temp <= c.Points[i-1].Temp {
			return fmt.Errorf("第 %d 点温度必须严格大于前一点", i+1)
		}
	}
	if c.ProtectAt <= c.Points[len(c.Points)-1].Temp {
		return fmt.Errorf("保护温度 %.0f°C 必须高于曲线最高点", c.ProtectAt)
	}
	return nil
}

// Config 是完整配置。数值字段均带保守默认值。
type Config struct {
	Version int `json:"version"`

	// --- 采集 ---
	TickSeconds        int  `json:"tickSeconds"`        // 控制周期，默认 5
	SensorStaleSec     int  `json:"sensorStaleSec"`     // 关键传感器数据过期阈值，默认 15
	GPUExpected        bool `json:"gpuExpected"`        // 机器上是否装有 GPU（P40 = true）
	MonitorDisks       bool `json:"monitorDisks"`       // 是否采集硬盘温度（需 smartctl）

	// --- IPMI ---
	IPMIToolPath         string `json:"ipmiToolPath,omitempty"` // 留空自动探测
	IPMICmdMinIntervalSec int   `json:"ipmiCmdMinIntervalSec"`  // 两次风扇写入最小间隔，默认 8
	IPMIFailThreshold    int    `json:"ipmiFailThreshold"`     // 连续失败进入保护，默认 3
	IPMIExecTimeoutSec   int    `json:"ipmiExecTimeoutSec"`    // 单条命令超时，默认 10
	GuardFailThreshold   int    `json:"guardFailThreshold"`    // guard 心跳连续失败进入保护，默认 3

	// --- 风扇 ---
	MinFanPct    int `json:"minFanPct"`    // 用户可设最低档（地板），默认 20，范围 15-40
	MaxFanPct    int `json:"maxFanPct"`    // 默认 100
	DeadbandPct  int `json:"deadbandPct"`  // 低于该差值不重复下发，默认 2

	// --- 曲线 ---
	CPUCurve  Curve `json:"cpuCurve"`
	GPUCurve  Curve `json:"gpuCurve"`
	InletCurve Curve `json:"inletCurve"`
	DiskCurve  Curve `json:"diskCurve"`

	// --- 阈值 ---
	CPUWarnAt          float64 `json:"cpuWarnAt"`          // 默认 75
	GPUWarnAt          float64 `json:"gpuWarnAt"`          // 默认 72
	GPURiseFastPerMin  float64 `json:"gpuRiseFastPerMin"`  // 异常快速上升（保护），默认 3.0 °C/min
	GPURiseAdvisoryPerMin float64 `json:"gpuRiseAdvisoryPerMin"` // 预警提前加风，默认 1.2 °C/min
	FanStallRPM        int     `json:"fanStallRpm"`        // 单风扇低于此转速视为停转，默认 1500

	// --- 迟滞与平滑 ---
	HoldSeconds        int `json:"holdSeconds"`        // 降速前需持续低于候选值的时间，默认 45
	DownStepPct        int `json:"downStepPct"`        // 单次最多下调，默认 5
	DownMinIntervalSec int `json:"downMinIntervalSec"` // 两次降速最小间隔，默认 30

	// --- 手动模式 ---
	ManualDefaultMin int `json:"manualDefaultMin"` // 默认 30 分钟
	ManualMaxMin     int `json:"manualMaxMin"`     // 上限 480 分钟

	// --- 行为 ---
	RestoreOnStop     bool `json:"restoreOnStop"`     // 应用停止时交还原厂控制，默认 true
	SampleRetentionDays int `json:"sampleRetentionDays"` // 样本保留，默认 400 天
	EventKeep         int  `json:"eventKeep"`         // 事件保留条数，默认 3000

	// --- 电费 ---
	ElectricityPrice float64 `json:"electricityPrice"` // 电价 元/kWh（档位模式下为档位单价）
	ElectricityTier  int     `json:"electricityTier"`  // 阶梯档位：0 自定义，1/2/3 档（贵州居民阶梯）
	ElectricityTierYear int  `json:"electricityTierYear"` // 档位所处年度（跨年自动回一档）
}

// 贵州省居民阶梯电价（不满 1 千伏，元/kWh）。
// 阶梯按年计：一档 ≤3000 度/年，二档 3000-4700，三档 >4700。
var TierPrices = map[int]float64{1: 0.4556, 2: 0.5056, 3: 0.7556}

// TierName 返回档位中文名。
func TierName(tier int) string {
	switch tier {
	case 1:
		return "一档"
	case 2:
		return "二档"
	case 3:
		return "三档"
	}
	return "自定义"
}

// ApplyTier 把档位写入配置（设置年度并同步单价）。
func (c *Config) ApplyTier(tier int, year int) {
	c.ElectricityTier = tier
	c.ElectricityTierYear = year
	if p, ok := TierPrices[tier]; ok {
		c.ElectricityPrice = p
	}
}

// EffectivePrice 返回 now 时刻生效的电价：阶梯以自然年为单位，
// 跨年（1 月 1 日）未跟进改档时按一档计。
func (c *Config) EffectivePrice(now time.Time) float64 {
	if c.ElectricityTier >= 1 && c.ElectricityTier <= 3 {
		tier := c.ElectricityTier
		if c.ElectricityTierYear != 0 && c.ElectricityTierYear != now.Year() {
			tier = 1
		}
		return TierPrices[tier]
	}
	return c.ElectricityPrice
}

// RuntimeState 是与配置分离的运行状态（mode 等），单独落盘。
type RuntimeState struct {
	Mode              model.Mode `json:"mode"`
	TakeoverConfirmed bool       `json:"takeoverConfirmed"`
	ManualPct         int        `json:"manualPct"`
	ManualUntil       int64      `json:"manualUntil"`
	PrevMode          model.Mode `json:"prevMode"`
	ProtectActive     bool       `json:"protectActive"`
	ProtectCause      string     `json:"protectCause"`
	ProtectSince      int64      `json:"protectSince"`
}

// DefaultRuntimeState 返回初始运行状态：只读监控，绝不自动接管。
func DefaultRuntimeState() RuntimeState {
	return RuntimeState{Mode: model.ModeMonitor}
}

// LoadRuntimeState 读取运行状态文件；缺失则返回默认（monitor 模式）。
func LoadRuntimeState(path string) RuntimeState {
	var s RuntimeState
	data, err := os.ReadFile(path)
	if err != nil {
		return DefaultRuntimeState()
	}
	if json.Unmarshal(data, &s) != nil || !s.Mode.Valid() {
		return DefaultRuntimeState()
	}
	if s.Mode == model.ModeProtect && s.ProtectCause == "" {
		s.ProtectCause = "unknown"
	}
	return s
}

// Save 原子写入运行状态。
func (s RuntimeState) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// DefaultConfig 返回保守默认配置。
//
// 曲线依据：
//   - E5-2690 v4 Tjmax = 96°C，Dell 自身控制在 ~80°C 量级触发高速；
//     CPU 保护线取 85°C，留 11°C 裕量。
//   - P40 为被动散热 + 曾在 93-96°C 崩溃，保护线按用户要求取 80°C，
//     曲线在 70-78°C 段显著抬升，避免贴近保护线。
//   - 用户给出的 GPU 参考曲线中 "<50°C → 20%" 被上移到 22-28%：
//     20% 档位用户自己标注了"仅在验证安全后使用"，默认不采用。
func DefaultConfig() Config {
	return Config{
		Version: 1,
		TickSeconds:    5,
		SensorStaleSec: 15,
		GPUExpected:    true,
		MonitorDisks:   true,

		IPMICmdMinIntervalSec: 8,
		IPMIFailThreshold:     3,
		IPMIExecTimeoutSec:    10,
		GuardFailThreshold:    3,

		MinFanPct:   20,
		MaxFanPct:   100,
		DeadbandPct: 2,

		CPUCurve: Curve{
			Points: []CurvePoint{
				{40, 20}, {50, 26}, {58, 32}, {65, 40},
				{72, 50}, {78, 65}, {82, 82},
			},
			ProtectAt: 85,
		},
		GPUCurve: Curve{
			Points: []CurvePoint{
				{45, 22}, {50, 28}, {55, 30}, {60, 34},
				{65, 40}, {70, 50}, {73, 60}, {76, 75}, {79, 88},
			},
			ProtectAt: 80,
		},
		InletCurve: Curve{
			Points:    []CurvePoint{{36, 20}, {38, 30}, {42, 45}, {46, 60}},
			ProtectAt: 1000, // 进风口不单独触发保护
		},
		DiskCurve: Curve{
			Points:    []CurvePoint{{42, 20}, {45, 35}, {50, 50}, {55, 70}},
			ProtectAt: 1000,
		},

		CPUWarnAt:             75,
		GPUWarnAt:             72,
		GPURiseFastPerMin:     3.0,
		GPURiseAdvisoryPerMin: 1.2,
		FanStallRPM:           1500,

		HoldSeconds:        45,
		DownStepPct:        5,
		DownMinIntervalSec: 30,

		ManualDefaultMin: 30,
		ManualMaxMin:     480,

		RestoreOnStop:       true,
		SampleRetentionDays: 400,
		EventKeep:           3000,

		ElectricityPrice: 0.55,
		ElectricityTier:  1,
		ElectricityTierYear: 0, // 未落盘前按当前年理解
	}
}

// Validate 校验整体配置。
func (c *Config) Validate() error {
	if c.TickSeconds < 3 || c.TickSeconds > 30 {
		return fmt.Errorf("控制周期必须在 3-30 秒")
	}
	if c.MinFanPct < 15 || c.MinFanPct > 40 {
		return fmt.Errorf("最低风扇档位必须在 15-40%%")
	}
	if c.MaxFanPct < c.MinFanPct || c.MaxFanPct > 100 {
		return fmt.Errorf("最大档位非法")
	}
	if c.IPMICmdMinIntervalSec < 3 {
		return fmt.Errorf("IPMI 写入间隔至少 3 秒")
	}
	if c.IPMIFailThreshold < 2 {
		return fmt.Errorf("IPMI 失败阈值至少 2 次")
	}
	if c.GuardFailThreshold < 2 || c.GuardFailThreshold > 10 {
		return fmt.Errorf("guard 心跳失败阈值必须在 2-10 次")
	}
	if c.SensorStaleSec < 3*c.TickSeconds {
		return fmt.Errorf("传感器过期阈值过短")
	}
	for name, cv := range map[string]Curve{"cpu": c.CPUCurve, "gpu": c.GPUCurve, "inlet": c.InletCurve, "disk": c.DiskCurve} {
		if err := cv.Validate(); err != nil {
			return fmt.Errorf("%s 曲线: %w", name, err)
		}
	}
	if c.GPUCurve.ProtectAt > 90 || c.CPUCurve.ProtectAt > 92 {
		return fmt.Errorf("保护温度设置得过高（GPU≤90，CPU≤92）")
	}
	if c.FanStallRPM < 500 {
		return fmt.Errorf("风扇停转阈值过低")
	}
	if c.ElectricityPrice <= 0 || c.ElectricityPrice > 5 {
		return fmt.Errorf("电价必须在 0-5 元/度")
	}
	if c.ElectricityTier < 0 || c.ElectricityTier > 3 {
		return fmt.Errorf("电价档位必须是 0（自定义）或 1-3 档")
	}
	return nil
}

// Load 读取配置文件；缺失时写入默认配置。文件本身保持原子写。
func Load(path string) (Config, error) {
	c := DefaultConfig()
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &c); err != nil {
			return DefaultConfig(), fmt.Errorf("配置文件损坏，已回退默认: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return c, err
	}
	if err := c.Validate(); err != nil {
		return DefaultConfig(), fmt.Errorf("配置非法，已回退默认: %w", err)
	}
	_ = c.Save(path)
	return c, nil
}

// Save 原子写入配置。
func (c Config) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
