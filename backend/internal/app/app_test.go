package app

// 白盒集成测试：以 sim.World 驱动完整控制链路（采集→保护→调速→执行），
// 不启动 HTTP 与定时循环，逐拍手动驱动 tickOnce，结果确定可断言。

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fengheng/internal/auditx"
	"fengheng/internal/cfg"
	"fengheng/internal/guardproto"
	"fengheng/internal/model"
	"fengheng/internal/provider/hwmon"
	"fengheng/internal/sim"
	"fengheng/internal/store"
)

// fakeClock 是可推进的假时钟：让迟滞、超时、温升窗口等时间行为
// 在毫秒级测试中确定可测。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
}

func newTestApp(t *testing.T, scenario string) (*App, *sim.World, *fakeClock) {
	t.Helper()
	dir := t.TempDir()
	c := cfg.DefaultConfig()
	st := cfg.DefaultRuntimeState()
	db, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	logger := log.New(os.Stdout, "test ", log.LstdFlags)
	a := New(c, st, Paths{
		Config: filepath.Join(dir, "config.json"),
		State:  filepath.Join(dir, "state.json"),
		DB:     filepath.Join(dir, "t.db"),
	}, db, logger, true)
	w := sim.NewWorld(sim.BuiltIn(scenario))
	a.world = w // 替换默认 idle 世界
	clk := &fakeClock{t: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)}
	a.now = clk.Now
	return a, w, clk
}

func passAudit(a *App) {
	a.mu.Lock()
	a.auditR = &auditx.Report{Time: time.Now().UnixMilli(), TakeoverReady: true,
		Checks: []auditx.Check{}, Conflicts: []auditx.Conflict{}}
	a.auditAt = time.Now()
	a.mu.Unlock()
}

func drive(a *App, w *sim.World, clk *fakeClock, ticks int) {
	for i := 0; i < ticks; i++ {
		w.Step(5)
		clk.Advance(5 * time.Second)
		a.tickOnce()
	}
}

func modeOf(a *App) model.Mode { return a.Mode() }

// --- 接管门禁 ---

func TestTakeoverGating(t *testing.T) {
	a, _, _ := newTestApp(t, "idle")
	if err := a.cmdTakeover(); err == nil {
		t.Fatal("未审计时不得接管")
	}
	a.mu.Lock()
	a.auditR = &auditx.Report{TakeoverReady: false, Blockers: []string{"ipmitool 不存在"}}
	a.mu.Unlock()
	if err := a.cmdTakeover(); err == nil {
		t.Fatal("审计有阻断项时不得接管")
	}
	passAudit(a)
	if err := a.cmdTakeover(); err != nil {
		t.Fatalf("审计通过后应允许接管: %v", err)
	}
	if modeOf(a) != model.ModeAuto {
		t.Fatalf("接管后应处于 auto: %s", modeOf(a))
	}
	if w := a.world; w.ExpectedFanPct() != 40 {
		t.Errorf("首拍应以 40%% 保守起步，实际 %d%%", w.ExpectedFanPct())
	}
}

// --- 智能模式稳态与命令节流 ---

func TestSmartSteadyAndThrottle(t *testing.T) {
	a, w, clk := newTestApp(t, "idle")
	passAudit(a)
	_ = a.cmdTakeover()
	cmdsBefore := len(w.AppliedCmds)
	drive(a, w, clk, 60) // 5 分钟
	// 命令节流：稳态下几乎不应有新命令（每拍相同目标被去重）。
	newCmds := len(w.AppliedCmds) - cmdsBefore
	if newCmds > 5 {
		t.Errorf("稳态命令过多（%d 条/5min），违反防抖要求", newCmds)
	}
	// 地板不可击穿。
	if pct := w.ExpectedFanPct(); pct < a.cfgPtr.MinFanPct {
		t.Errorf("实际风扇 %d%% 低于地板 %d%%", pct, a.cfgPtr.MinFanPct)
	}
}

// --- GPU 负载激增：曲线及时抬升（历史崩溃场景的正面验证）---

func TestGPULoadRamp(t *testing.T) {
	a, w, clk := newTestApp(t, "gpu_burst")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 40) // 前 2 分钟轻载
	gpuT := w.GPUTemp()
	if gpuT > 60 {
		t.Fatalf("前置条件异常: GPU 已达 %.0f°C", gpuT)
	}
	drive(a, w, clk, 120) // 满载 10 分钟
	gpuT = w.GPUTemp()
	if gpuT >= a.cfgPtr.GPUCurve.ProtectAt {
		t.Errorf("GPU 在智能模式下达到 %.1f°C —— 曲线未能压住温度", gpuT)
	}
	if modeOf(a) != model.ModeAuto {
		t.Fatalf("命令可正常执行时不应进入保护: %s", modeOf(a))
	}
	if pct := w.ExpectedFanPct(); pct < 50 {
		t.Errorf("满载 10 分钟后风扇仅 %d%%，响应不足", pct)
	}
}

// --- 传感器全面失效（历史整机崩溃场景）→ 必须保护 ---

func TestSensorAllFailProtection(t *testing.T) {
	a, w, clk := newTestApp(t, "crash")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 130) // tick 120 时传感器全灭
	if modeOf(a) != model.ModeProtect {
		t.Fatalf("传感器全面失效必须进入保护，当前 %s", modeOf(a))
	}
	if a.state.ProtectCause != "gpu_driver" {
		t.Errorf("保护原因应为 GPU 失明: %s", a.state.ProtectCause)
	}
	// FullHold：风扇必须是 100。
	drive(a, w, clk, 2)
	if pct := w.ExpectedFanPct(); pct != 100 {
		t.Errorf("FullHold 保护要求 100%%，实际 %d%%", pct)
	}
	// 保护中用户直接切模式必须被拒。
	if err := a.cmdSetMode(model.ModeAuto); err == nil {
		t.Error("保护未解除时不得切换模式")
	}
}

// --- IPMI 失联：如实进入未知态，不得伪装安全 ---

func TestIPMIDeadProtection(t *testing.T) {
	a, w, clk := newTestApp(t, "ipmi_dead")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 70) // tick 60 起 ipmi 失效
	if modeOf(a) != model.ModeProtect {
		t.Fatalf("IPMI 持续失败必须保护，当前 %s", modeOf(a))
	}
	evs, _ := a.store.QueryEvents("critical", "", 50, 0)
	foundUnknown := false
	for _, e := range evs {
		if e.Kind == "protection" || e.Kind == "ipmi" {
			if len(e.Msg) > 0 {
				foundUnknown = true
			}
		}
	}
	if !foundUnknown {
		t.Error("必须有 critical 级事件如实记录")
	}
}

// --- 风扇停转 → 交还原厂 ---

func TestFanStallRestoresAuto(t *testing.T) {
	a, w, clk := newTestApp(t, "fan_stall")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 70) // tick 60 起 Fan3 停转
	if modeOf(a) != model.ModeProtect {
		t.Fatalf("风扇停转必须保护: %s", modeOf(a))
	}
	// RestoreAuto 动作：模拟世界回到原厂 30%。
	if pct := w.ExpectedFanPct(); pct != 30 {
		t.Errorf("应交还原厂（模拟原厂 30%%），实际 %d%%", pct)
	}
}

// --- 第三方软件反复写 20%：RPM 失配 + 高温保护，且保护期必须重申 ---

func TestThirdPartyConflict(t *testing.T) {
	a, w, clk := newTestApp(t, "thirdparty")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 150) // 12.5 分钟：GPU 0.8 负载 + 第三方每分钟写 20%
	if modeOf(a) != model.ModeProtect {
		t.Fatalf("第三方冲突场景必须进入保护: %s（GPU %.0f°C）", modeOf(a), w.GPUTemp())
	}
	if w.GPUTemp() >= a.cfgPtr.GPUCurve.ProtectAt+3 {
		t.Errorf("GPU 达 %.1f°C，保护介入过晚", w.GPUTemp())
	}
	// 关键断言：保护期间第三方再写 20%，下一拍必须以 RPM 校验发现并强制回到 100。
	thirdPartyStrike := w.ExpectedFanPct()
	drive(a, w, clk, 13) // 第三方下一次写 20% 后再跑一拍
	_ = thirdPartyStrike
	pct := w.ExpectedFanPct()
	// 在第三方两次写入之间，风扇应回到 100（验证重申机制生效）。
	if pct == 20 {
		t.Error("保护期被第三方压回 20% 且未重申 —— 保护维持失效")
	}
}

// --- 手动模式：地板、超时、保护不可绕过 ---

func TestManualFloorAndTimeout(t *testing.T) {
	a, w, _ := newTestApp(t, "idle")
	passAudit(a)
	_ = a.cmdTakeover()
	if err := a.cmdManual(10, 30); err == nil {
		t.Fatal("手动模式不得越过安全地板")
	}
	if err := a.cmdManual(45, 30); err != nil {
		t.Fatal(err)
	}
	if pct := w.ExpectedFanPct(); pct != 45 {
		t.Errorf("手动 45%% 应立即生效: %d", pct)
	}
	// 手动超时回退（用注入时钟保证与循环一致）。
	a.mu.Lock()
	a.state.ManualUntil = a.now().Add(-time.Second).UnixMilli()
	a.mu.Unlock()
	w.Step(5)
	a.tickOnce()
	if modeOf(a) != model.ModeAuto {
		t.Errorf("手动超时应返回上一模式，当前 %s", modeOf(a))
	}
}

// 不限时手动：minutes=0 → 没有到期时间，过了最长时限也不交回；
// 省略/负数仍是默认时长，超长仍被钳到上限（老调用方的行为不变）。
func TestManualUnlimited(t *testing.T) {
	a, w, clk := newTestApp(t, "idle")
	passAudit(a)
	_ = a.cmdTakeover()
	if err := a.cmdManual(45, 0); err != nil {
		t.Fatal(err)
	}
	if a.state.ManualUntil != 0 {
		t.Errorf("不限时不应有到期时间，实际 %d", a.state.ManualUntil)
	}
	clk.Advance(time.Duration(a.cfgPtr.ManualMaxMin+1) * time.Minute)
	w.Step(5)
	a.tickOnce()
	if modeOf(a) != model.ModeManual {
		t.Errorf("不限时的手动模式不应超时，当前 %s", modeOf(a))
	}
	if pct := w.ExpectedFanPct(); pct != 45 {
		t.Errorf("不限时手动应保持 45%%，实际 %d%%", pct)
	}
	// 记录要让用户看得出这是不限时。
	evs, _ := a.store.QueryEvents(model.LevelWarn, "", 20, 0)
	found := false
	for _, e := range evs {
		if strings.Contains(e.Msg, "不限时") {
			found = true
		}
	}
	if !found {
		t.Error("应有写明“不限时”的事件记录")
	}

	start := a.now()
	_ = a.cmdManual(45, -1)
	if got := time.UnixMilli(a.state.ManualUntil).Sub(start); got != time.Duration(a.cfgPtr.ManualDefaultMin)*time.Minute {
		t.Errorf("未指定时长应用默认 %d 分钟，实际 %s", a.cfgPtr.ManualDefaultMin, got)
	}
	_ = a.cmdManual(45, 100000)
	if got := time.UnixMilli(a.state.ManualUntil).Sub(start); got != time.Duration(a.cfgPtr.ManualMaxMin)*time.Minute {
		t.Errorf("超长时长应钳到上限 %d 分钟，实际 %s", a.cfgPtr.ManualMaxMin, got)
	}
}

func TestManualNotBypassProtection(t *testing.T) {
	a, w, clk := newTestApp(t, "crash")
	passAudit(a)
	_ = a.cmdTakeover()
	_ = a.cmdManual(20, 30) // 与旧第三方软件相同的 20%
	drive(a, w, clk, 130)   // GPU 满载 + 传感器全灭
	if modeOf(a) != model.ModeProtect {
		t.Fatal("手动模式不可绕过高保护")
	}
	if pct := w.ExpectedFanPct(); pct != 100 {
		t.Errorf("保护必须把风扇拉到 100%%，实际 %d%%", pct)
	}
}

// --- 保护退出：需确认 + 温度回落 ---

func TestProtectionExit(t *testing.T) {
	a, w, clk := newTestApp(t, "crash")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 130)
	if modeOf(a) != model.ModeProtect {
		t.Fatal("前置：应处于保护")
	}
	// 传感器仍失败 → 拒绝退出。
	if err := a.cmdAckProtection(); err == nil {
		t.Fatal("故障未恢复时不得退出保护")
	}
	// 恢复传感器（故障开关复位）。
	w.ClearFaults()
	drive(a, w, clk, 10)
	if err := a.cmdAckProtection(); err != nil {
		t.Fatalf("恢复后应允许退出: %v", err)
	}
	if modeOf(a) != model.ModeDell {
		t.Errorf("退出保护后应回到原厂模式由用户重新评估，当前 %s", modeOf(a))
	}
}

// --- 原厂模式：停止下发指令 ---

func TestDellModeNoCommands(t *testing.T) {
	a, w, clk := newTestApp(t, "idle")
	passAudit(a)
	_ = a.cmdTakeover()
	_ = a.cmdSetMode(model.ModeDell)
	drive(a, w, clk, 3) // 切换瞬间的 restore-auto 落定
	cmds := len(w.AppliedCmds)
	drive(a, w, clk, 30)
	if got := len(w.AppliedCmds); got != cmds {
		t.Errorf("原厂模式不应再下发任何指令：新增 %d 条", got-cmds)
	}
}

// --- 优雅退出交还原厂 ---

func TestShutdownRestoresAuto(t *testing.T) {
	a, w, clk := newTestApp(t, "idle")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 3)
	a.Shutdown()
	// demo 模式 Shutdown 不经 guard；模拟世界应被交还原厂。
	if pct := w.ExpectedFanPct(); pct != 30 {
		t.Errorf("接管中退出应交还原厂，实际 %d%%", pct)
	}
}

// --- 状态持久化：重启后仍处于保护 ---

func TestProtectionPersistsAcrossRestart(t *testing.T) {
	a, w, clk := newTestApp(t, "crash")
	passAudit(a)
	_ = a.cmdTakeover()
	drive(a, w, clk, 130)
	if modeOf(a) != model.ModeProtect {
		t.Fatal("前置失败")
	}
	// 读取落盘状态模拟重启。
	st := cfg.LoadRuntimeState(a.paths.State)
	if st.Mode != model.ModeProtect || !st.ProtectActive {
		t.Fatalf("保护状态未持久化: %+v", st)
	}
}

// TestRecordSampleWindowUnits 锁死样本时间戳单位（unix 毫秒）与 30s 窗口翻转：
// 曾因 /30000/1000*30000 把窗口放大到 8.3 小时导致趋势页永远无数据。
func TestRecordSampleWindowUnits(t *testing.T) {
	a, _, clk := newTestApp(t, "idle")
	base := clk.Now()
	snap := model.Snapshot{
		CPU1: model.Reading{State: model.StateOK, Value: 50},
		GPU:  model.GPUInfo{State: model.StateOK, TempC: 40},
	}
	for i := 0; i < 5; i++ {
		a.recordSample(clk.Now(), snap)
	}
	got, err := a.store.QuerySamples(base.UnixMilli()-1000, base.UnixMilli()+3600e3, 10)
	if err != nil || len(got) != 0 {
		t.Fatalf("同一窗口不应落库: n=%d err=%v", len(got), err)
	}
	a.recordSample(clk.Now().Add(31*time.Second), snap)
	got, _ = a.store.QuerySamples(base.UnixMilli()-1000, base.UnixMilli()+3600e3, 10)
	if len(got) != 1 {
		t.Fatalf("跨窗口应落库 1 条，实际 %d", len(got))
	}
	if got[0].T < base.UnixMilli() || got[0].T > base.UnixMilli()+31e3 {
		t.Fatalf("样本 T 应为毫秒级窗口起点: %d (base=%d)", got[0].T, base.UnixMilli())
	}
}

// --- guard 心跳防抖与通道类保护自动恢复 ---
// 复盘 2026-11/12 的多次误报：开机后 1-2 分钟单次心跳超时即触发
// guard_lost，人工点击才能恢复。防抖 + 自动恢复两条都要锁死。

// fakeGuardSock 起一个最小 guard 协议服务：所有命令一律应答 ok。
func fakeGuardSock(t *testing.T, sock string) {
	t.Helper()
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req guardproto.Request
				if json.NewDecoder(c).Decode(&req) != nil {
					return
				}
				_ = json.NewEncoder(c).Encode(guardproto.Response{OK: true})
			}(c)
		}
	}()
}

// newGuardTestApp 构造走真实 guardclient（unix socket）的应用，
// socket 由用例控制存在与否，模拟 guard 不可达/恢复。
func newGuardTestApp(t *testing.T, sock string) *App {
	t.Helper()
	dir := t.TempDir()
	c := cfg.DefaultConfig()
	c.GPUExpected = false // 本用例只关注通道逻辑，不涉 GPU 读数
	// CPU 温度用假 sysfs（不依赖测试机是否有 coretemp）。
	sys := filepath.Join(dir, "hwmon-root")
	for i, temp := range []string{"45000", "47000"} {
		d := filepath.Join(sys, fmt.Sprintf("hwmon%d", i))
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "name"), []byte("coretemp"), 0o644)
		os.WriteFile(filepath.Join(d, "temp1_input"), []byte(temp), 0o644)
		os.WriteFile(filepath.Join(d, "temp1_max"), []byte("100000"), 0o644)
	}
	prev := hwmon.Root
	hwmon.Root = sys
	t.Cleanup(func() { hwmon.Root = prev })
	st := cfg.DefaultRuntimeState()
	st.Mode = model.ModeAuto
	st.TakeoverConfirmed = true
	db, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return New(c, st, Paths{
		Config:   filepath.Join(dir, "config.json"),
		State:    filepath.Join(dir, "state.json"),
		DB:       filepath.Join(dir, "t.db"),
		SockPath: sock,
	}, db, log.New(os.Stdout, "test ", log.LstdFlags), false)
}

func TestGuardLostDebounceAndAutoRecover(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "guard.sock")
	a := newGuardTestApp(t, sock)

	// socket 不存在 = 心跳连续失败。默认阈值 3：前 2 拍不得误报。
	a.tickOnce()
	a.tickOnce()
	if modeOf(a) != model.ModeAuto {
		t.Fatalf("两次心跳失败不得触发保护（防抖），当前 %s cause=%s", modeOf(a), a.state.ProtectCause)
	}
	a.tickOnce()
	if modeOf(a) != model.ModeProtect {
		t.Fatalf("连续 3 拍失败应进入保护，当前 %s", modeOf(a))
	}
	if a.state.ProtectCause != "guard_lost" {
		t.Errorf("保护原因应为 guard_lost: %s", a.state.ProtectCause)
	}

	// guard 恢复（假服务上线）：连续 2 拍正常后自动回到智能模式。
	fakeGuardSock(t, sock)
	a.tickOnce()
	if modeOf(a) != model.ModeProtect {
		t.Fatalf("恢复第 1 拍不得立即退出保护，当前 %s", modeOf(a))
	}
	a.tickOnce()
	if modeOf(a) != model.ModeAuto {
		t.Fatalf("链路恢复 2 拍后应自动回到智能模式，当前 %s", modeOf(a))
	}
	if pct := a.appliedPctView(); pct != 40 {
		t.Errorf("自动恢复应以 40%% 保守起步，实际 %d%%", pct)
	}
}

// TestGuardTransientBlipNoProtection 单次抖动（失败一拍后恢复）
// 不得进入保护 —— 这正是历史上开机期误报的形态。
func TestGuardTransientBlipNoProtection(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "guard.sock")
	a := newGuardTestApp(t, sock)

	a.tickOnce() // 失败 1 拍
	fakeGuardSock(t, sock)
	for i := 0; i < 5; i++ {
		a.tickOnce()
	}
	if modeOf(a) != model.ModeAuto {
		t.Fatalf("单次心跳失败后恢复不得进入保护，当前 %s", modeOf(a))
	}
}

// TestElectricityYearReset 阶梯电价跨年自动回一档（贵州年阶梯 1 月 1 日清零）。
func TestElectricityYearReset(t *testing.T) {
	a, _, clk := newTestApp(t, "idle") // 假时钟 2026-10-01
	a.cfgPtr.ElectricityTier = 3
	a.cfgPtr.ElectricityTierYear = 2025
	a.cfgPtr.ElectricityPrice = 0.7556
	a.tickOnce()
	if a.cfgPtr.ElectricityTier != 1 || a.cfgPtr.ElectricityTierYear != 2026 {
		t.Fatalf("跨年应自动回一档并记录新年份，实际 tier=%d year=%d",
			a.cfgPtr.ElectricityTier, a.cfgPtr.ElectricityTierYear)
	}
	if a.cfgPtr.ElectricityPrice != cfg.TierPrices[1] {
		t.Fatalf("单价应随档位回到一档价，实际 %v", a.cfgPtr.ElectricityPrice)
	}
	found := false
	evs, _ := a.store.QueryEvents("info", "config", 10, 0)
	for _, e := range evs {
		if strings.Contains(e.Msg, "阶梯电价年度重置") {
			found = true
		}
	}
	if !found {
		t.Error("应有电价年度重置事件")
	}
	_ = clk
	// 同日不重复执行。
	a.cfgPtr.ElectricityTier = 2
	a.cfgPtr.ElectricityTierYear = 2025
	a.tickOnce()
	if a.cfgPtr.ElectricityTier != 2 {
		t.Fatal("同一天内不应重复重置")
	}
}
