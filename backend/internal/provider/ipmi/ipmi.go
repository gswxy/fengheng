// Package ipmi 封装 ipmitool：iDRAC 传感器读取与 Dell OEM 风扇控制。
//
// 安全约定：
//   - 所有命令 argv 均为固定数组，唯一可变字节是经过整数校验的风扇百分比；
//     绝不拼接来自用户输入的字符串。
//   - 每条命令带 context 超时。
//   - Dell OEM 命令（0x30 0x30 ...）不保证所有 iDRAC 固件支持，
//     每次执行的 stderr 都被保留用于诊断。
package ipmi

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengheng/internal/guardproto"
	"fengheng/internal/model"
)

// 默认探测路径。
var SearchPaths = []string{
	"/usr/bin/ipmitool",
	"/usr/local/bin/ipmitool",
	"/opt/bin/ipmitool",
	"/sbin/ipmitool",
}

// ErrToolMissing 表示找不到 ipmitool。
var ErrToolMissing = errors.New("ipmitool 不存在")

// Detect 返回可用的 ipmitool 路径。
func Detect(explicit string) (string, error) {
	if explicit != "" {
		if _, err := exec.LookPath(explicit); err == nil {
			return explicit, nil
		}
		return "", ErrToolMissing
	}
	for _, p := range SearchPaths {
		if _, err := exec.LookPath(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath("ipmitool"); err == nil {
		return p, nil
	}
	return "", ErrToolMissing
}

// Client 是 ipmitool 封装。所有方法并发安全。
type Client struct {
	mu     sync.Mutex
	bin    string
	manualAssumed bool // 已发送过进入手动模式的命令
}

// New 创建客户端；bin 为空则自动探测。
func New(bin string) (*Client, error) {
	p, err := Detect(bin)
	if err != nil {
		return nil, err
	}
	return &Client{bin: p}, nil
}

// Path 返回二进制路径。
func (c *Client) Path() string { return c.bin }

func (c *Client) run(ctx context.Context, args ...string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runLocked(ctx, args...)
}

func (c *Client) runLocked(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, c.bin, args...)
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("ipmitool %s: %v: %s",
			strings.Join(args, " "), err, firstLine(errb.String()))
	}
	return out.String(), nil
}

// Sensors 读取完整 SDR（compact 格式）。
func (c *Client) Sensors(ctx context.Context) (guardproto.IPMISensorData, error) {
	start := time.Now()
	out, err := c.run(ctx, "-c", "sdr")
	data := guardproto.IPMISensorData{Elapsed: time.Since(start).Milliseconds()}
	if len(out) > 8000 {
		data.Raw = out[:8000]
	} else {
		data.Raw = out
	}
	if err != nil {
		return data, err
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, ",") == false {
			continue
		}
		f := strings.Split(line, ",")
		if len(f) < 4 {
			continue
		}
		s := guardproto.IPMISensor{
			Name:   strings.TrimSpace(f[0]),
			Value:  strings.TrimSpace(f[1]),
			Unit:   strings.TrimSpace(f[2]),
			Status: strings.TrimSpace(f[3]),
		}
		if s.Name == "" {
			continue
		}
		data.Sensors = append(data.Sensors, s)
	}
	return data, nil
}

// EnableManual 进入 Dell 手动风扇模式（0x30 0x30 0x01 0x00）。
func (c *Client) EnableManual(ctx context.Context) error {
	_, err := c.run(ctx, "raw", "0x30", "0x30", "0x01", "0x00")
	if err == nil {
		c.mu.Lock()
		c.manualAssumed = true
		c.mu.Unlock()
	}
	return err
}

// RestoreAuto 恢复 iDRAC 原厂自动风扇控制（0x30 0x30 0x01 0x01）。
func (c *Client) RestoreAuto(ctx context.Context) error {
	_, err := c.run(ctx, "raw", "0x30", "0x30", "0x01", "0x01")
	if err == nil {
		c.mu.Lock()
		c.manualAssumed = false
		c.mu.Unlock()
	}
	return err
}

// SetFanPct 设置全部风扇百分比（0x30 0x30 0x02 0xff pct）。
// pct 由调用方夹在 [0,100]；此处再做一次硬校验。
func (c *Client) SetFanPct(ctx context.Context, pct int) error {
	if pct < 0 || pct > 100 {
		return fmt.Errorf("非法风扇百分比 %d", pct)
	}
	c.mu.Lock()
	assumed := c.manualAssumed
	c.mu.Unlock()
	if !assumed {
		if err := c.EnableManual(ctx); err != nil {
			return fmt.Errorf("进入手动模式失败: %w", err)
		}
	}
	_, err := c.run(ctx, "raw", "0x30", "0x30", "0x02", "0xff", "0x"+strconv.FormatUint(uint64(pct), 16))
	if err != nil {
		// 写入失败后不再假设仍处于手动模式。
		c.mu.Lock()
		c.manualAssumed = false
		c.mu.Unlock()
		return err
	}
	return nil
}

// ManualAssumed 报告客户端认为 BMC 是否处于手动模式。
func (c *Client) ManualAssumed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.manualAssumed
}

// MCInfo 返回 mc info 原始输出（审计用：iDRAC 固件版本）。
func (c *Client) MCInfo(ctx context.Context) (string, error) {
	return c.run(ctx, "mc", "info")
}

// SELRecent 返回最近 n 条系统事件（raw 文本）。
func (c *Client) SELRecent(ctx context.Context, n int) ([]guardproto.SELEntry, error) {
	out, err := c.run(ctx, "sel", "elist", "last", strconv.Itoa(n))
	if err != nil {
		// SEL 为空时 ipmitool 也可能返回非零。
		if strings.Contains(out, "no entries") || strings.Contains(strings.ToLower(out), "sel has no") {
			return nil, nil
		}
		return nil, err
	}
	var ents []guardproto.SELEntry
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			ents = append(ents, guardproto.SELEntry{Raw: l})
		}
	}
	return ents, nil
}

// ---- SDR 解析辅助 ----

// ExtractFans 从 SDR 结果提取风扇 RPM。
func ExtractFans(d *guardproto.IPMISensorData) []model.FanReading {
	var fans []model.FanReading
	for _, s := range d.Sensors {
		if !strings.HasPrefix(s.Name, "Fan") || s.Unit != "RPM" {
			continue
		}
		r := model.FanReading{Name: s.Name, State: model.StateOK}
		rpm, err := strconv.Atoi(strings.TrimSpace(s.Value))
		if err != nil || rpm <= 0 || s.Status == "ns" || s.Status == "nr" {
			r.State = model.StateFail
			r.RPM = 0
		} else {
			r.RPM = rpm
		}
		fans = append(fans, r)
	}
	return fans
}

// ExtractPower 提取整机功耗（R730xd "Pwr Consumption" 传感器，Watts）。
func ExtractPower(d *guardproto.IPMISensorData) (float64, bool) {
	for _, s := range d.Sensors {
		if s.Name != "Pwr Consumption" {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(s.Value), 64)
		if err != nil || v <= 0 {
			return 0, false
		}
		return v, true
	}
	return 0, false
}

// ExtractTemp 按名称精确提取温度传感器（degrees C）。
func ExtractTemp(d *guardproto.IPMISensorData, name string) (model.Reading, bool) {
	for _, s := range d.Sensors {
		if s.Name != name {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(s.Value), 64)
		if err != nil || s.Unit != "degrees C" || s.Status == "ns" {
			return model.Reading{State: model.StateFail, LastErr: "传感器读数异常"}, true
		}
		return model.Reading{State: model.StateOK, Value: v, UpdatedAt: model.Ms(time.Now()), Source: "ipmi " + name}, true
	}
	return model.Reading{}, false
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}
