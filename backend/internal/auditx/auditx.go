// Package auditx 实现只读硬件环境审计：不写入任何 IPMI 命令、
// 不修改任何系统状态。审计是接管风扇控制的前置条件。
package auditx

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"fengheng/internal/guardproto"
	"fengheng/internal/provider/hwmon"
	"fengheng/internal/provider/ipmi"
	"fengheng/internal/provider/nvml"
	"fengheng/internal/provider/smart"
)

// Check 状态。
const (
	StatusPass = "pass"
	StatusWarn = "warn"
	StatusFail = "fail"
	StatusSkip = "skip"
)

// Check 是单项审计结果。
type Check struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Summary string `json:"summary"`
	Detail  string `json:"detail,omitempty"`
}

// Conflict 是检测到的其他风扇控制软件。
type Conflict struct {
	Kind     string `json:"kind"` // process | systemd | timer | cron | docker
	Name     string `json:"name"`
	PID      int    `json:"pid,omitempty"`
	Cmdline  string `json:"cmdline,omitempty"`
	Evidence string `json:"evidence"`
	Strong   bool   `json:"strong"` // true=明确在下发 IPMI 风扇指令
}

// Report 是完整审计报告。
type Report struct {
	Time         int64               `json:"time"`
	DurationMs   int64               `json:"durationMs"`
	Checks       []Check             `json:"checks"`
	Conflicts    []Conflict          `json:"conflicts"`
	TakeoverReady bool              `json:"takeoverReady"`
	Blockers     []string            `json:"blockers,omitempty"`
	SELWarnings  []string            `json:"selWarnings,omitempty"`
	System       map[string]string   `json:"system"`
}

// RunAsRoot 执行完整审计（由 fh-guard 调用）。
func RunAsRoot(ctx context.Context) (*Report, error) {
	start := time.Now()
	// 空切片显式初始化，保证 JSON 非 null（前端契约）。
	r := &Report{Time: start.UnixMilli(), System: map[string]string{},
		Checks: []Check{}, Conflicts: []Conflict{}, SELWarnings: []string{}}
	r.auditSystem(ctx)
	r.auditIPMITool(ctx)
	r.auditIPMIDevice(ctx)
	r.auditIDRAC(ctx)
	r.auditSDR(ctx)
	r.auditHwmon(ctx)
	r.auditGPU(ctx)
	r.auditSmartctl(ctx)
	r.auditConflicts(ctx)
	r.auditSEL(ctx)
	r.finalize(start)
	return r, nil
}

func (r *Report) add(c Check) { r.Checks = append(r.Checks, c) }

func (r *Report) auditSystem(ctx context.Context) {
	host, _ := os.Hostname()
	r.System["hostname"] = host
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "PRETTY_NAME=") {
				r.System["os"] = strings.Trim(strings.TrimPrefix(l, "PRETTY_NAME="), `"`)
			}
		}
	}
	if b, err := os.ReadFile("/proc/version"); err == nil {
		r.System["kernel"] = strings.TrimSpace(string(b))
	}
	up := ""
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		if f, _, ok := strings.Cut(string(b), " "); ok {
			if sec, perr := strconv.ParseFloat(strings.TrimSpace(f), 64); perr == nil && sec > 0 {
				up = (time.Duration(sec * float64(time.Second))).Truncate(time.Minute).String()
			}
		}
	}
	r.System["uptime"] = up
	r.add(Check{ID: "system", Name: "操作系统", Status: StatusPass,
		Summary: r.System["os"] + " · 已运行 " + up})
}

func (r *Report) auditIPMITool(ctx context.Context) {
	path, err := ipmi.Detect("")
	if err != nil {
		r.add(Check{ID: "ipmitool", Name: "ipmitool", Status: StatusFail,
			Summary: "未安装 ipmitool", Detail: "请以 root 执行: apt-get install -y ipmitool 后重装/重启本应用"})
		return
	}
	ver := ""
	if b, err := exec.CommandContext(ctx, path, "-V").CombinedOutput(); err == nil {
		ver = firstLine(string(b))
	}
	r.System["ipmitool"] = path
	r.add(Check{ID: "ipmitool", Name: "ipmitool", Status: StatusPass,
		Summary: path + " · " + ver})
}

func (r *Report) auditIPMIDevice(ctx context.Context) {
	st, err := os.Stat("/dev/ipmi0")
	if err != nil {
		r.add(Check{ID: "ipmi0", Name: "IPMI 设备", Status: StatusFail,
			Summary: "/dev/ipmi0 不存在",
			Detail: "需要加载 ipmi_si/ipmi_devintf 内核模块：modprobe ipmi_si ipmi_devintf"})
		return
	}
	mode := st.Mode().Perm().String()
	r.add(Check{ID: "ipmi0", Name: "IPMI 设备", Status: StatusPass,
		Summary: "/dev/ipmi0 存在，权限 " + mode})
}

func (r *Report) auditIDRAC(ctx context.Context) {
	c, err := ipmi.New("")
	if err != nil {
		return
	}
	out, err := c.MCInfo(ctx)
	if err != nil {
		r.add(Check{ID: "idrac", Name: "iDRAC", Status: StatusWarn,
			Summary: "mc info 读取失败", Detail: err.Error()})
		return
	}
	fw, board := "", ""
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "Firmware Revision") {
			fw = strings.TrimSpace(strings.SplitN(l, ":", 2)[1])
		}
		if strings.Contains(l, "Product ID") || strings.Contains(l, "Board ID") {
			board += strings.TrimSpace(strings.SplitN(l, ":", 2)[1]) + " "
		}
	}
	r.System["idrac"] = "iDRAC8 " + fw
	r.add(Check{ID: "idrac", Name: "iDRAC", Status: StatusPass,
		Summary: "固件 " + fw,
		Detail: "Dell OEM 风扇命令 (raw 0x30 0x30) 在 13G/14G PowerEdge（含 R730xd）上受支持；" +
			"本审计不写入任何命令验证，实际支持性在首次接管时以短时测试验证并立即回读 RPM 确认。"})
}

func (r *Report) auditSDR(ctx context.Context) {
	c, err := ipmi.New("")
	if err != nil {
		return
	}
	d, err := c.Sensors(ctx)
	if err != nil {
		r.add(Check{ID: "sdr", Name: "iDRAC 传感器", Status: StatusFail,
			Summary: "SDR 读取失败: " + err.Error()})
		return
	}
	fans := ipmi.ExtractFans(&d)
	cpuT := false
	genericTemp := 0
	for _, s := range d.Sensors {
		if strings.HasPrefix(s.Name, "CPU") && s.Unit == "degrees C" {
			cpuT = true
		}
		if s.Name == "Temp" && s.Unit == "degrees C" {
			genericTemp++ // R730xd 的 CPU 温度传感器名为 "Temp"（0Eh/0Fh）
		}
	}
	if !cpuT && genericTemp >= 2 {
		cpuT = true
	}
	_, inlet := ipmi.ExtractTemp(&d, "Inlet Temp")
	_, exhaust := ipmi.ExtractTemp(&d, "Exhaust Temp")
	st, sum := StatusPass, fmt.Sprintf("风扇 %d 路 · CPU 温度传感器 %v · 进风口 %v · 出风口 %v",
		len(fans), cpuT, inlet, exhaust)
	if len(fans) < 2 {
		st, sum = StatusWarn, sum+"（风扇路数异常偏少）"
	}
	if !cpuT {
		st = StatusWarn
	}
	r.add(Check{ID: "sdr", Name: "iDRAC 传感器", Status: st, Summary: sum})
	for _, f := range fans {
		r.System["fan_"+f.Name] = strconv.Itoa(f.RPM)
	}
}

func (r *Report) auditHwmon(ctx context.Context) {
	pkgs, err := hwmon.ReadPackages(ctx, hwmon.Root)
	if err != nil {
		r.add(Check{ID: "hwmon", Name: "CPU Package 温度 (coretemp)", Status: StatusWarn,
			Summary: "coretemp 不可用: " + err.Error(),
			Detail: "智能模式将退回使用 iDRAC CPU 温度传感器（精度较低）"})
		return
	}
	names := make([]string, len(pkgs))
	for i, p := range pkgs {
		names[i] = fmt.Sprintf("%s=%.0f°C(Tjmax %.0f)", p.Label, p.TempC, p.TjMax)
	}
	r.add(Check{ID: "hwmon", Name: "CPU Package 温度 (coretemp)", Status: StatusPass,
		Summary: strings.Join(names, " · ")})
}

func (r *Report) auditGPU(ctx context.Context) {
	if err := nvml.Probe("nvidia-smi"); err != nil {
		r.add(Check{ID: "gpu", Name: "GPU (nvidia-smi)", Status: StatusWarn,
			Summary: "nvidia-smi 不可用", Detail: err.Error()})
		return
	}
	g, _ := nvml.Query(ctx, nvml.ExecRunner("nvidia-smi"))
	switch g.State {
	case "ok":
		r.add(Check{ID: "gpu", Name: "GPU (nvidia-smi)", Status: StatusPass,
			Summary: fmt.Sprintf("%s · %.0f°C · 功耗 %.0fW · 驱动 %s",
				g.Name, g.TempC, g.PowerW, g.DriverVersion)})
	case "absent":
		r.add(Check{ID: "gpu", Name: "GPU (nvidia-smi)", Status: StatusWarn,
			Summary: "驱动可用但未发现 GPU（若确无 GPU 请在设置中关闭 GPU 存在性）"})
	default:
		r.add(Check{ID: "gpu", Name: "GPU (nvidia-smi)", Status: StatusFail,
			Summary: "GPU 状态异常: " + g.LastErr,
			Detail: "GPU 无法读取时，若开启 GPU 存在性则不允许接管风扇控制"})
	}
}

func (r *Report) auditSmartctl(ctx context.Context) {
	bin, err := smart.Probe("")
	if err != nil {
		r.add(Check{ID: "smartctl", Name: "硬盘温度 (smartctl)", Status: StatusSkip,
			Summary: "smartctl 不可用，硬盘温度监控关闭"})
		return
	}
	disks := smart.ListDevices()
	r.add(Check{ID: "smartctl", Name: "硬盘温度 (smartctl)", Status: StatusPass,
		Summary: fmt.Sprintf("%s · 检测到 %d 块盘", bin, len(disks))})
}

// auditConflicts 扫描现有风扇控制软件。只读，绝不自动停用。
func (r *Report) auditConflicts(ctx context.Context) {
	entries, _ := os.ReadDir("/proc")
	var pids []int
	for _, e := range entries {
		if n, err := strconv.Atoi(e.Name()); err == nil {
			pids = append(pids, n)
		}
	}
	self := os.Getpid()
	var ppid = -1
	if b, err := os.ReadFile("/proc/self/stat"); err == nil {
		f := strings.Fields(string(b))
		if len(f) > 4 {
			ppid, _ = strconv.Atoi(f[3])
		}
	}
	for _, pid := range pids {
		if pid == self || pid == ppid {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
		if err != nil {
			continue
		}
		cmdline := strings.ReplaceAll(string(bytes.TrimRight(b, "\x00")), "\x00", " ")
		if cmdline == "" {
			continue
		}
		args := strings.Fields(cmdline)
		base := filepath.Base(args[0])
		// 排除我们自己的组件（守护进程、guard、审计自身）。
		if strings.Contains(cmdline, "fengheng") || strings.Contains(cmdline, "fh-guard") {
			continue
		}
		low := strings.ToLower(cmdline)
		if strings.Contains(low, "ipmitool") && strings.Contains(low, "0x30") {
			r.Conflicts = append(r.Conflicts, Conflict{
				Kind: "process", Name: base, PID: pid, Cmdline: cmdline,
				Evidence: "命令行包含 ipmitool + 0x30 OEM 风扇指令", Strong: true,
			})
			continue
		}
		known := map[string]bool{"fancontrol": true, "thinkfan": true, "dellfan": true, "fan-daemon": true}
		if known[lowBase(base)] || (strings.Contains(lowBase(base), "fan") && strings.Contains(low, "ipmi")) {
			r.Conflicts = append(r.Conflicts, Conflict{
				Kind: "process", Name: base, PID: pid, Cmdline: cmdline,
				Evidence: "进程名与风扇控制工具匹配（疑似）", Strong: false,
			})
		}
	}
	// systemd 服务与定时器。
	for _, args := range [][]string{
		{"systemctl", "list-units", "--type=service", "--no-legend", "--no-pager"},
		{"systemctl", "list-timers", "--no-legend", "--no-pager"},
	} {
		if b, err := exec.CommandContext(ctx, args[0], args[1:]...).Output(); err == nil {
			kind := "systemd"
			if args[1] == "list-timers" {
				kind = "timer"
			}
			for _, l := range strings.Split(string(b), "\n") {
				ll := strings.ToLower(l)
				if l == "" || strings.Contains(ll, "fengheng") {
					continue
				}
				// fnOS 自带单元：依赖 /boot/board.json（仅官方硬件有），
				// 在 Dell 等第三方机型上开机即失败、不执行任何操作，跳过不报。
				if strings.Contains(ll, "pwm-fancontrol") {
					continue
				}
				if strings.Contains(ll, "fan") && (strings.Contains(ll, "ipmi") || strings.Contains(ll, "control") || strings.Contains(ll, "cool")) {
					r.Conflicts = append(r.Conflicts, Conflict{
						Kind: kind, Name: strings.Fields(l)[0],
						Evidence: "systemd 单元名匹配风扇控制（疑似）", Strong: false,
					})
				}
			}
		}
	}
	// cron。
	for _, pat := range []string{"/etc/crontab", "/etc/cron.d/*", "/var/spool/cron/crontabs/*"} {
		if ms, _ := filepath.Glob(pat); ms != nil {
			for _, m := range ms {
				b, err := os.ReadFile(m)
				if err != nil {
					continue
				}
				low := strings.ToLower(string(b))
				if strings.Contains(low, "ipmitool") && (strings.Contains(low, "0x30") || strings.Contains(low, "raw")) {
					r.Conflicts = append(r.Conflicts, Conflict{
						Kind: "cron", Name: m,
						Evidence: "cron 任务包含 ipmitool raw 指令", Strong: true,
					})
				}
			}
		}
	}
	// docker 容器。
	if b, err := exec.CommandContext(ctx, "docker", "ps", "--format", "{{.Names}}\t{{.Command}}").Output(); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if l == "" {
				continue
			}
			ll := strings.ToLower(l)
			if strings.Contains(ll, "fengheng") {
				continue
			}
			if strings.Contains(ll, "fan") || (strings.Contains(ll, "ipmi") && strings.Contains(ll, "0x30")) {
				r.Conflicts = append(r.Conflicts, Conflict{
					Kind: "docker", Name: strings.SplitN(l, "\t", 2)[0],
					Cmdline: l, Evidence: "容器命令行疑似风扇控制（疑似）", Strong: strings.Contains(ll, "0x30"),
				})
			}
		}
	}
	if len(r.Conflicts) == 0 {
		r.add(Check{ID: "conflicts", Name: "现有风扇控制软件", Status: StatusPass,
			Summary: "未发现其他正在运行的风扇控制程序"})
	} else {
		strong := 0
		for _, c := range r.Conflicts {
			if c.Strong {
				strong++
			}
		}
		st := StatusWarn
		if strong > 0 {
			st = StatusFail
		}
		r.add(Check{ID: "conflicts", Name: "现有风扇控制软件", Status: st,
			Summary: fmt.Sprintf("发现 %d 个疑似（其中 %d 个明确下发 IPMI 指令）——接管前必须先停用旧控制程序",
				len(r.Conflicts), strong),
			Detail: "风衡不会自动争夺或停用它们；请手动 systemctl stop / docker stop / 删除 cron 后重新审计"})
	}
}

func (r *Report) auditSEL(ctx context.Context) {
	c, err := ipmi.New("")
	if err != nil {
		return
	}
	ents, err := c.SELRecent(ctx, 30)
	if err != nil {
		return
	}
	keywords := []string{"pcie", "fatal", "bus fatal", "ecc", "critical", "over temp", "thermal"}
	for _, e := range ents {
		low := strings.ToLower(e.Raw)
		for _, k := range keywords {
			if strings.Contains(low, k) {
				r.SELWarnings = append(r.SELWarnings, e.Raw)
				break
			}
		}
	}
	if len(r.SELWarnings) == 0 {
		r.add(Check{ID: "sel", Name: "iDRAC 事件日志", Status: StatusPass,
			Summary: "最近 30 条无 PCIe/高温/严重错误"})
	} else {
		r.add(Check{ID: "sel", Name: "iDRAC 事件日志", Status: StatusWarn,
			Summary: fmt.Sprintf("最近日志中发现 %d 条相关告警（含 PCIe/致命错误历史）", len(r.SELWarnings))})
	}
}

func (r *Report) finalize(start time.Time) {
	r.DurationMs = time.Since(start).Milliseconds()
	strongConflicts := 0
	for _, c := range r.Conflicts {
		if c.Strong {
			strongConflicts++
		}
	}
	for _, c := range r.Checks {
		if c.Status == StatusFail {
			switch c.ID {
			case "ipmitool", "ipmi0", "conflicts":
				r.Blockers = append(r.Blockers, c.Name+": "+c.Summary)
			case "gpu":
				// GPU 读不到仅在其被声明存在时阻断。
				r.Blockers = append(r.Blockers, c.Name+": "+c.Summary+"（或在设置中声明无 GPU）")
			}
		}
	}
	if strongConflicts > 0 {
		r.Blockers = append(r.Blockers, "存在明确下发 IPMI 指令的第三方风扇控制程序")
	}
	// CPU 温度必须至少有一个来源。
	hwOK, sdrCPU := false, false
	for _, c := range r.Checks {
		if c.ID == "hwmon" && c.Status == StatusPass {
			hwOK = true
		}
		if c.ID == "sdr" && c.Status == StatusPass {
			sdrCPU = true
		}
	}
	if !hwOK && !sdrCPU {
		r.Blockers = append(r.Blockers, "CPU 温度无任何可用来源（coretemp 与 iDRAC 均不可用）")
	}
	r.TakeoverReady = len(r.Blockers) == 0
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

func lowBase(s string) string {
	s = strings.ToLower(s)
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			return r
		}
		return -1
	}, s)
}

// IPMISensorData 别名导出，供 daemon 在无 guard 时复用类型。
type IPMISensorData = guardproto.IPMISensorData
