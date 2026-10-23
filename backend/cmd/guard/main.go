// guard 是 fh-guard 特权助手入口（root systemd 服务）。
//
// 用法：
//
//	fh-guard serve              前台运行（systemd Type=notify）
//	fh-guard probe              只读探测 IPMI/NVML/hwmon 并打印
//	fh-guard restore-auto       直接交还 iDRAC 原厂控制（卸载兜底，不依赖 socket）
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fengheng/internal/guardcore"
	"fengheng/internal/guardproto"
	"fengheng/internal/provider/hwmon"
	"fengheng/internal/provider/ipmi"
	"fengheng/internal/provider/nvml"
)

func main() {
	conf := flag.String("conf", "/etc/fengheng/guard.conf", "配置文件")
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "serve":
		serve(*conf)
	case "probe":
		probe()
	case "restore-auto":
		restoreAuto()
	default:
		fmt.Fprintf(os.Stderr, "用法: fh-guard serve|probe|restore-auto [-conf 路径]\n")
		os.Exit(2)
	}
}

func serve(confPath string) {
	opts := guardcore.DefaultOptions()
	if b, err := os.ReadFile(confPath); err == nil {
		if err := json.Unmarshal(b, &opts); err != nil {
			fmt.Fprintf(os.Stderr, "配置解析失败: %v\n", err)
			os.Exit(1)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	s := guardcore.New(opts)
	if err := s.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "fh-guard 运行失败: %v\n", err)
		os.Exit(1)
	}
}

func probe() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out := map[string]any{}
	if c, err := ipmi.New(""); err != nil {
		out["ipmitool"] = err.Error()
	} else {
		out["ipmitool"] = c.Path()
		if d, err := c.Sensors(ctx); err != nil {
			out["sdr"] = err.Error()
		} else {
			out["fans"] = ipmi.ExtractFans(&d)
		}
		if mi, err := c.MCInfo(ctx); err == nil {
			out["mc"] = mi
		}
	}
	if pkgs, err := hwmon.ReadPackages(ctx, hwmon.Root); err != nil {
		out["coretemp"] = err.Error()
	} else {
		out["coretemp"] = pkgs
	}
	if err := nvml.Probe("nvidia-smi"); err != nil {
		out["gpu"] = err.Error()
	} else if g, err := nvml.Query(ctx, nvml.ExecRunner("nvidia-smi")); err != nil {
		out["gpu"] = err.Error()
	} else {
		out["gpu"] = g
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

func restoreAuto() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := ipmi.New("")
	if err != nil {
		fmt.Fprintf(os.Stderr, "交还失败: %v\n", err)
		os.Exit(1)
	}
	if err := c.RestoreAuto(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "交还失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("已交还 iDRAC 原厂自动风扇控制")
	_ = guardproto.Version
}
