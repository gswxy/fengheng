// Package smart 通过 smartctl 读取硬盘温度（仅 guard 以 root 执行）。
package smart

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"fengheng/internal/model"
)

// Probe 检查 smartctl 是否可用。
func Probe(bin string) (string, error) {
	if bin == "" {
		bin = "smartctl"
	}
	if p, err := exec.LookPath(bin); err == nil {
		return p, nil
	}
	for _, p := range []string{"/usr/sbin/smartctl", "/usr/bin/smartctl", "/sbin/smartctl"} {
		if _, err := exec.LookPath(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("smartctl 不存在")
}

// ListDevices 枚举硬盘设备（sd* 与 nvme*n*，排除分区）。
func ListDevices() []string {
	var devs []string
	for _, pat := range []string{"/dev/sd[a-z]", "/dev/sd[a-z][a-z]", "/dev/nvme[0-9]n[0-9]"} {
		if m, _ := filepath.Glob(pat); m != nil {
			devs = append(devs, m...)
		}
	}
	return devs
}

var (
	reATA = regexp.MustCompile(`^\s*(194|190)\s+\S*[Tt]emperature\S*\s+\S+\s+\S+\s+\S+\s+\S+\s+\S+\s+(\d+)`)
	reNVMe = regexp.MustCompile(`^Temperature:\s+(\d+)`)
)

// ReadDisk 读取单块硬盘温度。
func ReadDisk(ctx context.Context, bin, dev string) model.DiskTemp {
	d := model.DiskTemp{Device: dev, State: model.StateFail}
	out, err := exec.CommandContext(ctx, bin, "-A", dev).Output()
	if err != nil {
		d.State = model.StateUnsupported
		return d
	}
	for _, line := range strings.Split(string(out), "\n") {
		if m := reATA.FindStringSubmatch(line); m != nil {
			t, _ := strconv.ParseFloat(m[2], 64)
			d.TempC, d.State = t, model.StateOK
			return d
		}
		if m := reNVMe.FindStringSubmatch(line); m != nil {
			t, _ := strconv.ParseFloat(m[1], 64)
			d.TempC, d.State = t, model.StateOK
			return d
		}
	}
	return d
}

// ReadAll 读取全部硬盘。
func ReadAll(ctx context.Context, bin string) []model.DiskTemp {
	var out []model.DiskTemp
	for _, dev := range ListDevices() {
		if _, err := os.Stat(dev); err != nil {
			continue
		}
		out = append(out, ReadDisk(ctx, bin, dev))
	}
	return out
}
