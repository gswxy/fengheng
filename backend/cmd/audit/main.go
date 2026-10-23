// audit 是独立只读审计 CLI（fh-audit）。可在安装应用前通过 SSH 以 root
// 直接运行，输出与界面「环境审计」页一致的报告。
//
//	fh-audit            人类可读输出
//	fh-audit -json      机器可读 JSON
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"fengheng/internal/auditx"
)

func main() {
	asJSON := flag.Bool("json", false, "输出 JSON")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	rep, err := auditx.RunAsRoot(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "审计执行失败:", err)
		os.Exit(1)
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rep)
		return
	}
	fmt.Println("════════ 风衡 · 只读硬件环境审计 ════════")
	fmt.Printf("时间: %s   耗时: %d ms\n\n", time.UnixMilli(rep.Time).Format("2006-01-02 15:04:05"), rep.DurationMs)
	icons := map[string]string{"pass": "✔", "warn": "▲", "fail": "✘", "skip": "—"}
	for _, c := range rep.Checks {
		fmt.Printf(" %s [%s] %s\n     %s\n", icons[c.Status], zhStatus(c.Status), c.Name, c.Summary)
		if c.Detail != "" {
			fmt.Printf("     └ %s\n", c.Detail)
		}
	}
	if len(rep.Conflicts) > 0 {
		fmt.Println("\n── 检测到现有风扇控制软件 ──")
		for _, c := range rep.Conflicts {
			mark := "疑似"
			if c.Strong {
				mark = "明确下发 IPMI 指令"
			}
			fmt.Printf(" · [%s/%s] %s %s\n     %s (PID %d)\n", c.Kind, mark, c.Name, c.Cmdline, c.Evidence, c.PID)
		}
	}
	if len(rep.SELWarnings) > 0 {
		fmt.Println("\n── iDRAC 事件日志中的相关告警 ──")
		for _, s := range rep.SELWarnings {
			fmt.Println(" · " + s)
		}
	}
	fmt.Println("\n── 结论 ──")
	if rep.TakeoverReady {
		fmt.Println(" ✔ 未发现阻断项，具备接管风扇控制的基础条件。")
		fmt.Println("   首次接管仍需在「风衡」界面中由管理员明确确认。")
	} else {
		fmt.Println(" ✘ 存在阻断项，暂不可接管：")
		for _, b := range rep.Blockers {
			fmt.Println("   - " + b)
		}
	}
}

func zhStatus(s string) string {
	switch s {
	case "pass":
		return "通过"
	case "warn":
		return "警告"
	case "fail":
		return "失败"
	}
	return "跳过"
}
