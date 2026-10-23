// Package guardproto 定义主守护进程 (fengheng) 与特权助手 (fh-guard) 之间的
// Unix socket 协议。协议刻意保持极窄：只有固定的白名单命令，
// guard 绝不执行任意 shell 命令；SET_FAN 的 pct 字段被严格校验。
package guardproto

import (
	"encoding/json"

	"fengheng/internal/model"
)

// 命令常量。
const (
	CmdPing           = "PING"
	CmdHeartbeat      = "HEARTBEAT" // 主守护每周期上报；guard 以此判断其存活
	CmdGoodbye        = "GOODBYE"   // 主守护正常退出，可按需交还控制权
	CmdSensorsIPMI    = "SENSORS_IPMI"
	CmdSensorsHwmon   = "SENSORS_HWMON"
	CmdSensorsNvidia  = "SENSORS_NVIDIA"
	CmdDiskTemps      = "DISK_TEMPS"
	CmdSetFan         = "SET_FAN" // pct 0-100，全部风扇
	CmdRestoreAuto    = "RESTORE_AUTO"
	CmdSELRecent      = "SEL_RECENT" // iDRAC 系统事件日志
	CmdAuditRun       = "AUDIT_RUN"
	CmdStatus         = "STATUS"
)

// Request 是 guard socket 上的一帧请求（JSON，单连接单请求）。
type Request struct {
	Cmd   string `json:"cmd"`
	Pct   int    `json:"pct,omitempty"`
	Mode  string `json:"mode,omitempty"`  // HEARTBEAT/GOODBYE 携带的守护模式
	Restore bool `json:"restore,omitempty"` // GOODBYE 时是否需要交还原厂控制
	LastN int    `json:"lastN,omitempty"`
}

// Response 是 guard 的应答。
type Response struct {
	OK   bool            `json:"ok"`
	Err  string          `json:"err,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// IPMISensor 是解析后的一个 IPMI SDR 条目。
type IPMISensor struct {
	Name   string `json:"name"`
	Value  string `json:"value"` // 原始读数字符串
	Unit   string `json:"unit"`  // RPM / degrees C / ...
	Status string `json:"status"` // ok / ns / cr / nr / ...
}

// IPMISensorData 是 SENSORS_IPMI 的 data 载荷。
type IPMISensorData struct {
	Sensors []IPMISensor `json:"sensors"`
	Raw     string       `json:"raw,omitempty"` // 截断的原始输出，供诊断
	Elapsed int64        `json:"elapsedMs"`
}

// NvidiaData 是 SENSORS_NVIDIA 的 data 载荷。
type NvidiaData = model.GPUInfo

// HwmonData 是 SENSORS_HWMON 的 data 载荷。
type HwmonData struct {
	Packages []HwmonPackage `json:"packages"`
}

// HwmonPackage 是一个 CPU 插槽的 coretemp 读数。
type HwmonPackage struct {
	Label  string  `json:"label"` // 例如 Package id 0
	TempC  float64 `json:"tempC"`
	TjMax  float64 `json:"tjMax,omitempty"`
	Source string  `json:"source"` // hwmon 目录
}


// DiskTempsData 是 DISK_TEMPS 的 data 载荷。
type DiskTempsData struct {
	Disks  []model.DiskTemp `json:"disks"`
	Skipped []string        `json:"skipped,omitempty"`
}

// SELEntry 是一条 iDRAC 系统事件。
type SELEntry struct {
	Raw string `json:"raw"`
}

// SELData 是 SEL_RECENT 的 data 载荷。
type SELData struct {
	Entries []SELEntry `json:"entries"`
	Count   int        `json:"count"`
}

// GuardStatus 是 STATUS 的 data 载荷。
type GuardStatus struct {
	Version          string `json:"version"`
	LastHeartbeatMS  int64  `json:"lastHeartbeatMs"` // 0 = 从未收到
	HeartbeatMode    string `json:"heartbeatMode"`
	Owned            bool   `json:"owned"`      // 最近心跳表明守护在接管风扇
	ProtectionFires  int    `json:"protectionFires"`
	LastProtectionMS int64  `json:"lastProtectionMs"`
	LastAction       string `json:"lastAction,omitempty"`
	LastActionMS     int64  `json:"lastActionMs"`
	LastActionErr    string `json:"lastActionErr,omitempty"`
	IPMIToolPath     string `json:"ipmiToolPath"`
	IPMILastOKMS     int64  `json:"ipmiLastOkMs"`
	StartedMS        int64  `json:"startedMs"`
}

// Version 是 guard 协议/实现版本。
const Version = "1.0.0"
