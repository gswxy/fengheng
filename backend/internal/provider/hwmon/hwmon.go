// Package hwmon 读取 Linux hwmon（coretemp）CPU Package 温度。
// 双路 E5-2690 v4 会暴露两个 coretemp 实例，temp1 即各插槽 Package 温度。
package hwmon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"fengheng/internal/guardproto"
	"fengheng/internal/model"
)

// Root 默认 sysfs 根，测试时可替换。
var Root = "/sys/class/hwmon"

// ReadPackages 扫描 hwmon，返回全部 coretemp 实例的 Package 温度。
// 返回的切片按 hwmon 编号排序（通常对应 CPU1、CPU2）。
func ReadPackages(ctx context.Context, root string) ([]guardproto.HwmonPackage, error) {
	entries, err := filepath.Glob(filepath.Join(root, "hwmon*"))
	if err != nil {
		return nil, err
	}
	sort.Strings(entries)
	var pkgs []guardproto.HwmonPackage
	for _, dir := range entries {
		nameB, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil || strings.TrimSpace(string(nameB)) != "coretemp" {
			continue
		}
		p := guardproto.HwmonPackage{Source: filepath.Base(dir)}
		// temp1 是 Package 温度；同目录 tempN_max 即 Tjmax。
		if v, err := readMilli(filepath.Join(dir, "temp1_input")); err == nil {
			p.TempC = v
		} else {
			continue
		}
		if v, err := readMilli(filepath.Join(dir, "temp1_max")); err == nil {
			p.TjMax = v
		}
		if b, err := os.ReadFile(filepath.Join(dir, "temp1_label")); err == nil {
			p.Label = strings.TrimSpace(string(b))
		} else {
			p.Label = "Package"
		}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("未发现 coretemp hwmon 实例")
	}
	return pkgs, nil
}

func readMilli(path string) (float64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return 0, err
	}
	return float64(n) / 1000.0, nil
}

// CPUProvider 以直接 sysfs 读取 CPU 温度。
type CPUProvider struct{}

// Read 返回 CPU1/CPU2 读数。
func (CPUProvider) Read(ctx context.Context) (model.Reading, model.Reading) {
	now := model.Ms(time.Now())
	pkgs, err := ReadPackages(ctx, Root)
	if err != nil {
		r := model.Reading{State: model.StateFail, Util: -1, UpdatedAt: now, LastErr: err.Error()}
		return r, r
	}
	mk := func(i int) model.Reading {
		if i >= len(pkgs) {
			return model.Reading{State: model.StateAbsent, Util: -1, UpdatedAt: now}
		}
		return model.Reading{
			State: model.StateOK, Value: pkgs[i].TempC, Util: -1,
			UpdatedAt: now, Source: "coretemp " + pkgs[i].Source,
		}
	}
	return mk(0), mk(1)
}

// CPUUtilProvider 从 /proc/stat 读取各 CPU 平均利用率。
type CPUUtilProvider struct {
	prev [][2]uint64 // idle, total
}

// Read 返回 (cpu1Util, cpu2Util, ok)。基于 per-core /proc/stat 行推导
// 全部核心平均占用（无 per-socket 细分时使用整体均值，显式近似而非伪造）。
func (u *CPUUtilProvider) Read() (float64, float64, bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return -1, -1, false
	}
	var cur [][2]uint64
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 || !strings.HasPrefix(fields[0], "cpu") || fields[0] == "cpu" {
			continue // 只取 cpu0、cpu1... 核心行
		}
		var vals []uint64
		for _, f := range fields[1:] {
			n, _ := strconv.ParseUint(f, 10, 64)
			vals = append(vals, n)
		}
		idle := vals[3] + vals[4] // idle + iowait
		var total uint64
		for _, v := range vals {
			total += v
		}
		cur = append(cur, [2]uint64{idle, total})
	}
	if len(cur) == 0 {
		return -1, -1, false
	}
	if u.prev == nil {
		u.prev = cur
		return -1, -1, false
	}
	var util float64
	for i := range cur {
		if i >= len(u.prev) {
			break
		}
		dIdle := cur[i][0] - u.prev[i][0]
		dTotal := cur[i][1] - u.prev[i][1]
		if dTotal > 0 {
			util += (1 - float64(dIdle)/float64(dTotal)) * 100
		}
	}
	util /= float64(len(cur))
	u.prev = cur
	return util, util, true
}
