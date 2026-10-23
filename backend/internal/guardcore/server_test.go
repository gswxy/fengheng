package guardcore

import (
	"os"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"

	"fengheng/internal/guardclient"
	"fengheng/internal/guardproto"
)

func startServer(t *testing.T) (*Server, *guardclient.Client, string) {
	t.Helper()
	dir := t.TempDir()
	opts := DefaultOptions()
	opts.SockPath = filepath.Join(dir, "guard.sock")
	opts.VarDir = dir
	s := New(opts)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		// 等待服务完全退出（socket 被移除）后再让 TempDir 清理，
		// 否则 Windows 上句柄未释放会判测试失败。
		for i := 0; i < 150; i++ {
			if _, err := os.Stat(opts.SockPath); os.IsNotExist(err) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		time.Sleep(60 * time.Millisecond)
	})
	go func() { _ = s.Run(ctx) }()
	// 等 socket 就绪。
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("unix", opts.SockPath); err == nil {
			c.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	c := guardclient.New(opts.SockPath)
	return s, c, opts.SockPath
}

func TestPingStatus(t *testing.T) {
	_, c, _ := startServer(t)
	ctx := context.Background()
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	st, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Version != guardproto.Version {
		t.Errorf("版本不匹配: %s", st.Version)
	}
}

func TestSetFanValidation(t *testing.T) {
	_, c, _ := startServer(t)
	ctx := context.Background()
	// 101% 在触碰 ipmitool 之前就应被拒绝。
	err := c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdSetFan, Pct: 101}, 5*time.Second, nil)
	if err == nil {
		t.Fatal("101% 必须被拒绝")
	}
	err = c.Call(ctx, guardproto.Request{Cmd: guardproto.CmdSetFan, Pct: -5}, 5*time.Second, nil)
	if err == nil {
		t.Fatal("负值必须被拒绝")
	}
	// 合法值会尝试执行 ipmitool（本机无）→ 报工具缺失而非命令注入。
	err = c.SetFan(ctx, 50)
	if err == nil {
		t.Fatal("无 ipmitool 环境应报错")
	}
}

func TestUnknownCommandRejected(t *testing.T) {
	_, c, _ := startServer(t)
	err := c.Call(context.Background(), guardproto.Request{Cmd: "RUN_SH"}, 5*time.Second, nil)
	if err == nil || err.Error() == "" {
		t.Fatal("任意命令必须被白名单拒绝")
	}
}

func TestHeartbeatAndGoodbye(t *testing.T) {
	_, c, _ := startServer(t)
	ctx := context.Background()
	if err := c.Heartbeat(ctx, "auto"); err != nil {
		t.Fatal(err)
	}
	st, _ := c.Status(ctx)
	if !st.Owned || st.HeartbeatMode != "auto" {
		t.Errorf("auto 心跳后 owned 应为 true: %+v", st)
	}
	if err := c.Goodbye(ctx, "auto", false); err != nil {
		t.Fatal(err)
	}
	st, _ = c.Status(ctx)
	if st.Owned {
		t.Error("GOODBYE 后 owned 必须清零")
	}
}

// TestWatchdogDecisions 直接驱动看门狗判定（不依赖真实定时器）。
func TestWatchdogDecisions(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultOptions()
	opts.VarDir = dir
	opts.SockPath = filepath.Join(dir, "s.sock")
	s := New(opts)
	now := time.Now()

	// 场景 1：从未心跳 + 启动宽限期内 → 不保护。
	if s.evalWatchdog(now) != wdNone {
		t.Error("宽限期内不应保护")
	}
	// 场景 2：宽限期过仍无心跳但从未接管 → 不保护。
	if s.evalWatchdog(now.Add(3*time.Minute)) != wdNone {
		t.Error("未接管时不保护")
	}
	// 场景 3：接管中心跳新鲜 → 不保护。
	s.owned = true
	s.lastHB = now.Add(2 * time.Minute)
	if s.evalWatchdog(now.Add(2*time.Minute + 10*time.Second)) != wdNone {
		t.Error("心跳新鲜不应保护")
	}
	// 场景 4：接管中心跳过期 → 触发保护。
	if got := s.evalWatchdog(now.Add(2*time.Minute + 40*time.Second)); got != wdFire {
		t.Errorf("心跳丢失必须触发保护: %v", got)
	}
	// 场景 5：保护中仍无心跳 → 周期性重申。
	s.protecting = true
	s.lastProtAt = now.Add(2 * time.Minute)
	if got := s.evalWatchdog(now.Add(12 * time.Minute)); got != wdReassert {
		t.Errorf("保护期应重申: %v", got)
	}
	// 场景 6：心跳恢复 → 解除保护态。
	s.lastHB = now.Add(13 * time.Minute)
	if got := s.evalWatchdog(now.Add(13*time.Minute + 5*time.Second)); got != wdNone {
		t.Errorf("心跳恢复应解除: %v", got)
	}
}

// TestStatePersistence 验证 owned/protection 状态跨重启保留。
func TestStatePersistence(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultOptions()
	opts.VarDir = dir
	opts.SockPath = filepath.Join(dir, "s.sock")
	s1 := New(opts)
	s1.owned = true
	s1.protecting = true
	s1.protFires = 3
	s1.persistLocked()

	s2 := New(opts) // 模拟重启
	if !s2.owned || !s2.protecting || s2.protFires != 3 {
		t.Fatalf("状态未持久化: owned=%v protecting=%v fires=%d", s2.owned, s2.protecting, s2.protFires)
	}
	// 重启后（守护此前已保护、主守护未回）：宽限期后应继续重申保护。
	now := time.Now().Add(10 * time.Minute)
	if got := s2.evalWatchdog(now); got != wdReassert {
		t.Errorf("重启后应维持保护重申: %v", got)
	}
}

// TestProtectJSONShape 保证保护动作语义不回归：
// fireProtection 在无 ipmitool 环境下也必须把状态置为 protecting。
func TestProtectState(t *testing.T) {
	dir := t.TempDir()
	opts := DefaultOptions()
	opts.VarDir = dir
	opts.SockPath = filepath.Join(dir, "s.sock")
	s := New(opts)
	s.owned = true
	s.lastHB = time.Now().Add(-time.Minute)
	s.fireProtection("测试：心跳丢失")
	if !s.protecting || s.protFires != 1 {
		t.Fatalf("保护状态未落地: %+v", s.status())
	}
	b, _ := json.Marshal(s.status())
	if len(b) == 0 {
		t.Fatal("status 不应为空")
	}
}
