// Package guardclient 是主守护进程访问 fh-guard Unix socket 的客户端。
package guardclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"fengheng/internal/guardproto"
)

// ErrUnreachable 表示 guard 不可达（未安装、未启动或 socket 权限问题）。
var ErrUnreachable = errors.New("fh-guard 不可达")

// Client 是 guard 客户端。
type Client struct {
	sock string
}

// New 创建客户端。sock 为空时用默认路径。
func New(sock string) *Client {
	if sock == "" {
		sock = "/var/run/fengheng/guard.sock"
	}
	return &Client{sock: sock}
}

// SockPath 返回 socket 路径。
func (c *Client) SockPath() string { return c.sock }

func (c *Client) call(ctx context.Context, req guardproto.Request, timeout time.Duration) (guardproto.Response, error) {
	var resp guardproto.Response
	d := net.Dialer{Timeout: 3 * time.Second}
	conn, err := d.DialContext(ctx, "unix", c.sock)
	if err != nil {
		return resp, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	enc := json.NewEncoder(conn)
	if err := enc.Encode(req); err != nil {
		return resp, err
	}
	dec := json.NewDecoder(conn)
	if err := dec.Decode(&resp); err != nil {
		return resp, fmt.Errorf("guard 应答解析失败: %w", err)
	}
	return resp, nil
}

// Call 发送任意命令并解析 data 到 out（可传 nil 忽略）。
func (c *Client) Call(ctx context.Context, req guardproto.Request, timeout time.Duration, out any) error {
	resp, err := c.call(ctx, req, timeout)
	if err != nil {
		return err
	}
	if !resp.OK {
		return fmt.Errorf("guard: %s", resp.Err)
	}
	if out != nil && len(resp.Data) > 0 {
		return json.Unmarshal(resp.Data, out)
	}
	return nil
}

// Ping 探活。
func (c *Client) Ping(ctx context.Context) error {
	return c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdPing}, 5*time.Second, nil)
}

// Heartbeat 上报守护状态。guard 以此监控主守护存活。
func (c *Client) Heartbeat(ctx context.Context, mode string) error {
	return c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdHeartbeat, Mode: mode}, 5*time.Second, nil)
}

// Goodbye 正常退出通知；restore 为 true 时请求 guard 先交还原厂控制。
func (c *Client) Goodbye(ctx context.Context, mode string, restore bool) error {
	return c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdGoodbye, Mode: mode, Restore: restore}, 8*time.Second, nil)
}

// SetFan 通过 guard 下发风扇百分比。
func (c *Client) SetFan(ctx context.Context, pct int) error {
	return c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdSetFan, Pct: pct}, 20*time.Second, nil)
}

// RestoreAuto 通过 guard 恢复原厂自动控制。
func (c *Client) RestoreAuto(ctx context.Context) error {
	return c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdRestoreAuto}, 20*time.Second, nil)
}

// SensorsIPMI 经 guard 读取 SDR。
func (c *Client) SensorsIPMI(ctx context.Context) (guardproto.IPMISensorData, error) {
	var d guardproto.IPMISensorData
	err := c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdSensorsIPMI}, 30*time.Second, &d)
	return d, err
}

// SensorsHwmon 经 guard 读取 coretemp。
func (c *Client) SensorsHwmon(ctx context.Context) (guardproto.HwmonData, error) {
	var d guardproto.HwmonData
	err := c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdSensorsHwmon}, 8*time.Second, &d)
	return d, err
}

// SensorsNvidia 经 guard 读取 GPU。
func (c *Client) SensorsNvidia(ctx context.Context) (guardproto.NvidiaData, error) {
	var d guardproto.NvidiaData
	err := c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdSensorsNvidia}, 15*time.Second, &d)
	return d, err
}

// DiskTemps 经 guard 读取硬盘温度。
func (c *Client) DiskTemps(ctx context.Context) (guardproto.DiskTempsData, error) {
	var d guardproto.DiskTempsData
	err := c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdDiskTemps}, 60*time.Second, &d)
	return d, err
}

// SELRecent 经 guard 读取 iDRAC 事件日志。
func (c *Client) SELRecent(ctx context.Context, lastN int) ([]guardproto.SELEntry, error) {
	var d guardproto.SELData
	err := c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdSELRecent, LastN: lastN}, 20*time.Second, &d)
	return d.Entries, err
}

// Status 读取 guard 内部状态。
func (c *Client) Status(ctx context.Context) (guardproto.GuardStatus, error) {
	var d guardproto.GuardStatus
	err := c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdStatus}, 5*time.Second, &d)
	return d, err
}
