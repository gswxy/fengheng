// Package nvml 通过 nvidia-smi 读取 GPU 状态。
// 状态分类必须严格：未安装 / 工具缺失 / 驱动异常 / 读取失败 / 在线，
// 绝不把异常显示为 0°C。
package nvml

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"fengheng/internal/model"
)

// ErrToolMissing 表示 nvidia-smi 二进制不存在。
var ErrToolMissing = errors.New("nvidia-smi 不存在")

// ErrDriverDown 表示驱动无响应（常见于驱动崩溃或模块未加载）。
var ErrDriverDown = errors.New("NVIDIA 驱动无响应")

// ErrNoDevice 表示工具可用但没有发现 GPU。
var ErrNoDevice = errors.New("未发现 NVIDIA GPU")

// Runner 抽象命令执行，便于测试注入。
type Runner func(ctx context.Context, args ...string) (string, string, error)

// ExecRunner 直接执行 nvidia-smi。
func ExecRunner(bin string) Runner {
	return func(ctx context.Context, args ...string) (string, string, error) {
		c := exec.CommandContext(ctx, bin, args...)
		var out, errb strings.Builder
		c.Stdout = &out
		c.Stderr = &errb
		err := c.Run()
		return out.String(), errb.String(), err
	}
}

// Probe 检查二进制是否存在。
func Probe(bin string) error {
	if _, err := exec.LookPath(bin); err != nil {
		return ErrToolMissing
	}
	return nil
}

// Query 调用 nvidia-smi 查询并解析。ok 的结果至少包含一块 GPU 的数据。
func Query(ctx context.Context, run Runner) (model.GPUInfo, error) {
	info := model.GPUInfo{UpdatedAt: model.Ms(time.Now())}
	out, errS, err := run(ctx,
		"--query-gpu=name,temperature.gpu,utilization.gpu,memory.used,memory.total,power.draw,driver_version",
		"--format=csv,noheader,nounits")
	if err != nil {
		low := strings.ToLower(out + " " + errS + " " + err.Error())
		switch {
		case strings.Contains(low, "no devices were found"):
			info.State = model.StateAbsent
			return info, ErrNoDevice
		case strings.Contains(low, "couldn't communicate with the nvidia driver"),
			strings.Contains(low, "couldn't communicate with the driver"):
			info.State = model.StateFail
			info.LastErr = ErrDriverDown.Error()
			return info, ErrDriverDown
		}
		info.State = model.StateFail
		info.LastErr = firstLine(strings.TrimSpace(errS + " " + out))
		if info.LastErr == "" {
			info.LastErr = err.Error()
		}
		return info, err
	}
	lines := nonEmpty(out)
	if len(lines) == 0 {
		info.State = model.StateAbsent
		return info, ErrNoDevice
	}
	// 只取第一块 GPU（本机为单 P40）。
	f := strings.Split(lines[0], ",")
	if len(f) < 7 {
		info.State = model.StateFail
		info.LastErr = "nvidia-smi 输出格式异常: " + lines[0]
		return info, errors.New(info.LastErr)
	}
	g := func(i int) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
		return v
	}
	info.State = model.StateOK
	info.Name = strings.TrimSpace(f[0])
	info.TempC = g(1)
	info.Util = g(2)
	info.MemUsedMB = int(g(3))
	info.MemTotalMB = int(g(4))
	info.PowerW = g(5)
	info.DriverVersion = strings.TrimSpace(f[6])
	return info, nil
}

func nonEmpty(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}
