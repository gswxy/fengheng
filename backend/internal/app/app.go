// Package app 装配传感器、引擎、保护、存储与 guard，实现控制主循环。
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fengheng/internal/auditx"
	"fengheng/internal/cfg"
	"fengheng/internal/control"
	"fengheng/internal/guardclient"
	"fengheng/internal/guardproto"
	"fengheng/internal/model"
	"fengheng/internal/provider/hwmon"
	"fengheng/internal/provider/ipmi"
	"fengheng/internal/provider/nvml"
	"fengheng/internal/safety"
	"fengheng/internal/sim"
	"fengheng/internal/store"
)

// Paths 汇总各文件路径（由入口注入，fpk 环境为 TRIM_* 目录）。
type Paths struct {
	Config    string // etc/config.json
	State     string // var/state.json
	DB        string // var/fengheng.db
	StaticDir string // ui 静态资源目录（可为空）
	SockPath  string // guard socket
}

// App 是应用核心。
type App struct {
	cfgPtr *cfg.Config
	state  cfg.RuntimeState
	paths  Paths
	store  *store.Store
	guard  *guardclient.Client // nil（demo）时使用模拟世界
	world  *sim.World          // demo/测试模式
	engine *control.Engine
	check  *safety.Checker
	now    func() time.Time
	log    *log.Logger
	cpuUtil hwmon.CPUUtilProvider

	mu          sync.Mutex // 保护以下字段
	latest      model.Snapshot
	decision    control.Decision
	appliedPct  int // 最近一次发送成功的百分比
	appliedAt   time.Time
	ipmiFails   int
	guardFails  int // guard 心跳连续失败拍数（防抖）
	guardOK     bool
	guardStatus guardproto.GuardStatus
	recoverStreak int // 通道类保护后链路恢复的连续拍数
	seenProtSeq int
	auditR      *auditx.Report
	auditBusy   atomic.Bool
	auditAt     time.Time
	lastSEL     map[string]bool

	// 采集缓存（读取失败时保留最后有效值，超期转 stale）
	cpu1Last, cpu2Last model.Reading
	gpuLast            model.GPUInfo
	fansLast           []model.FanReading
	disksLast          []model.DiskTemp

	sampleBuf   []model.Sample // 每窗口落 1 条瞬时样本
	subs        map[chan []byte]struct{}
	nvOK        bool // nvidia-smi 探测结果（启动时一次）
	elecDay     string // 电价年度检查已执行到的本地日期（YYYY-MM-DD）

	cmdCh  chan command
	ctx    context.Context
	cancel context.CancelFunc
	demo   bool
}

type command struct {
	kind string
	mode model.Mode
	pct  int
	mins int
	cfg  *cfg.Config
	done chan error
}

// New 创建应用。
func New(c cfg.Config, st cfg.RuntimeState, p Paths, db *store.Store, logger *log.Logger, demo bool) *App {
	ctx, cancel := context.WithCancel(context.Background())
	a := &App{
		cfgPtr: &c, state: st, paths: p, store: db,
		now:  time.Now,
		log:  logger, demo: demo,
		subs: map[chan []byte]struct{}{}, cmdCh: make(chan command, 16),
		ctx: ctx, cancel: cancel, lastSEL: map[string]bool{},
		appliedPct: -1,
	}
	// 引擎与保护器通过闭包读取 a.now，测试可整体注入假时钟。
	clockGet := func() time.Time { return a.now() }
	a.engine = control.New(&c, clockGet)
	a.check = safety.New(&c, clockGet)
	a.nvOK = nvml.Probe("nvidia-smi") == nil
	if demo {
		a.world = sim.NewWorld(sim.BuiltIn("idle"))
	} else {
		a.guard = guardclient.New(p.SockPath)
	}
	// 电价日志兜底初始化：首次运行（或旧版本升级）时用当前生效价
	// 覆盖全部历史，之后改档/跨年只追加、不追溯。
	if a.store != nil {
		a.store.PriceSeed(c.EffectivePrice(time.Now()))
	}
	return a
}

// Start 启动控制循环。
func (a *App) Start() { go a.loop() }

// Stop 停止（不执行交还；交还走 Shutdown）。
func (a *App) Stop() { a.cancel() }

// Shutdown 优雅退出：若接管中且配置要求，交还 iDRAC 原厂控制。
func (a *App) Shutdown() {
	a.cancel()
	mode := a.Mode()
	if !a.cfgPtr.RestoreOnStop || !mode.OwnedControl() {
		if a.guard != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = a.guard.Goodbye(ctx, string(mode), false)
		}
		return
	}
	if a.world != nil { // 演示/测试
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := a.world.RestoreAuto(ctx)
		cancel()
		if err == nil {
			a.log.Printf("退出：已交还（模拟）原厂自动控制")
		}
		return
	}
	if a.guard != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = a.guard.Goodbye(ctx, string(mode), true)
		a.log.Printf("退出：已请求交还 iDRAC 原厂自动控制")
	}
}

// Mode 返回当前模式。
func (a *App) Mode() model.Mode {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.state.Mode
}

// ---- 对外命令 ----

func (a *App) sendCmd(kind string, c command) error {
	c.kind = kind
	c.done = make(chan error, 1)
	select {
	case a.cmdCh <- c:
	case <-time.After(10 * time.Second):
		return fmt.Errorf("控制循环繁忙")
	}
	select {
	case err := <-c.done:
		return err
	case <-time.After(60 * time.Second):
		return fmt.Errorf("控制循环无响应")
	}
}

// SetMode 切换运行模式。
func (a *App) SetMode(m model.Mode) error {
	return a.sendCmd("set_mode", command{mode: m})
}

// ConfirmTakeover 用户在界面明确确认首次接管并进入智能模式。
func (a *App) ConfirmTakeover() error {
	return a.sendCmd("takeover", command{mode: model.ModeAuto})
}

// SetManual 进入手动模式。
func (a *App) SetManual(pct, mins int) error {
	return a.sendCmd("manual", command{pct: pct, mins: mins})
}

// AckProtection 确认并尝试退出保护。
func (a *App) AckProtection() error { return a.sendCmd("ack_protect", command{}) }

// UpdateConfig 更新配置。
func (a *App) UpdateConfig(nc cfg.Config) error {
	return a.sendCmd("config", command{cfg: &nc})
}

// RunAudit 触发审计（异步执行，结果经状态推送）。
func (a *App) RunAudit() error { return a.sendCmd("audit", command{}) }

// ---- 控制循环 ----

func (a *App) loop() {
	tick := time.Duration(a.cfgPtr.TickSeconds) * time.Second
	t := time.NewTicker(tick)
	defer t.Stop()
	a.tickOnce()
	n := 0
	for {
		select {
		case <-a.ctx.Done():
			return
		case c := <-a.cmdCh:
			a.handleCmd(c)
			t.Reset(tick)
		case <-t.C:
			n++
			a.tickOnce()
			if n%600 == 0 {
				_ = a.store.Prune(a.cfgPtr.SampleRetentionDays, a.cfgPtr.EventKeep)
			}
		}
	}
}

func (a *App) handleCmd(c command) {
	var err error
	switch c.kind {
	case "set_mode":
		err = a.cmdSetMode(c.mode)
	case "takeover":
		err = a.cmdTakeover()
	case "manual":
		err = a.cmdManual(c.pct, c.mins)
	case "ack_protect":
		err = a.cmdAckProtection()
	case "config":
		err = a.cmdConfig(c.cfg)
	case "audit":
		err = a.cmdAudit()
	default:
		err = fmt.Errorf("未知命令")
	}
	if c.done != nil {
		c.done <- err
	}
}

func (a *App) event(level, kind, msg, detail string) {
	e := model.Event{T: model.Ms(a.now()), Level: level, Kind: kind, Msg: msg, Detail: detail}
	if id, err := a.store.InsertEvent(e); err == nil {
		e.ID = id
	}
	a.broadcastEvent(e)
}

// tickOnce 是单拍：采集 → 心跳 → 保护 → 调速 → 记录 → 广播。
func (a *App) tickOnce() {
	defer func() {
		if r := recover(); r != nil {
			a.log.Printf("控制循环 panic 已恢复: %v", r)
			a.event(model.LevelCritical, "internal", fmt.Sprintf("控制循环异常: %v", r), "")
		}
	}()
	n := a.now()
	a.checkElectricityYear(n)
	snap := a.collect(n)
	a.mu.Lock()
	a.latest = snap
	a.mu.Unlock()

	// guard 心跳（在控制循环内发送：循环僵死 ⇒ 心跳停止 ⇒ guard 独立保护）。
	// 防抖：单次超时不判定失联 —— 开机高负载、瞬时 IO 卡顿都会让一次
	// 5 秒心跳超时（历史误报全部发生在开机后 1-2 分钟）。连续
	// GuardFailThreshold 拍失败才认定不可达；该阈值按拍数计，
	// 低于 guard 自身的看门狗（hbStaleSec），真失联时 guard 兜底先触发。
	guardOK := a.world != nil
	linkOK := true // 心跳+状态本轮均正常（自动恢复判定用）
	if a.guard != nil {
		hbCtx, cancel := context.WithTimeout(a.ctx, 6*time.Second)
		hbOK := a.guard.Heartbeat(hbCtx, string(a.state.Mode)) == nil
		cancel()
		a.mu.Lock()
		if hbOK {
			a.guardFails = 0
		} else {
			a.guardFails++
		}
		hbFails := a.guardFails
		a.mu.Unlock()
		guardOK = hbFails < a.cfgPtr.GuardFailThreshold

		stCtx, stCancel := context.WithTimeout(a.ctx, 6*time.Second)
		st, stErr := a.guard.Status(stCtx)
		stCancel()
		linkOK = hbOK && stErr == nil
		if stErr == nil {
			a.mu.Lock()
			a.guardStatus = st
			a.guardOK = guardOK
			a.mu.Unlock()
			if st.ProtectionFires > a.seenProtSeq {
				a.event(model.LevelCritical, "guard",
					"独立看门狗曾触发保护（主守护心跳丢失），风扇已置 100%",
					fmt.Sprintf(`{"fires":%d,"lastAt":%d}`, st.ProtectionFires, st.LastProtectionMS))
				a.seenProtSeq = st.ProtectionFires
				if a.state.Mode.OwnedControl() {
					a.enterProtection(safety.Trigger{
						Kind: safety.TrigExternal, Detail: "看门狗保护触发", Action: safety.ActFullHold,
					})
				}
			}
		} else {
			a.mu.Lock()
			a.guardOK = false
			a.mu.Unlock()
		}
	} else {
		a.mu.Lock()
		a.guardOK = true
		a.mu.Unlock()
	}

	// 通道类保护自动恢复：guard_lost/ipmi_fail/external 均为执行通道
	// 或存活链路问题，链路恢复（连续 2 拍心跳+状态正常）且未贴近保护线
	// 时自动回到原模式 —— guard 自身亦以心跳恢复解除独立保护。否则一次
	// 瞬时抖动就要人工点"切回智能控制"，期间 iDRAC 接管（读不到 P40）
	// 风扇满速咆哮。温度类保护仍需人工确认。
	if a.guard != nil && a.state.Mode == model.ModeProtect {
		cause := safety.TriggerKind(a.state.ProtectCause)
		if cause == safety.TrigGuardLost || cause == safety.TrigIPMIFail ||
			cause == safety.TrigExternal {
			if linkOK && !a.nearProtectLine(&snap) {
				a.recoverStreak++
				if a.recoverStreak >= 2 {
					a.exitChannelProtection("链路已恢复")
				}
			} else {
				a.recoverStreak = 0
			}
		}
	} else {
		a.recoverStreak = 0
	}

	// 手动模式超时。
	if a.state.Mode == model.ModeManual && a.state.ManualUntil > 0 && n.UnixMilli() > a.state.ManualUntil {
		back := a.state.PrevMode
		if !back.Valid() || back == model.ModeManual || back == model.ModeProtect {
			back = model.ModeDell
		}
		a.event(model.LevelInfo, "mode_change", "手动模式超时，自动返回上一模式", "")
		_ = a.cmdSetMode(back)
	}

	// 保护评估。
	a.mu.Lock()
	fails := a.ipmiFails
	applied := a.appliedPct
	mode := a.state.Mode
	a.mu.Unlock()
	trigs := a.check.Evaluate(safety.Input{
		Snap: &snap, GuardOK: guardOK, IPMIFailStreak: fails,
		Mode: mode, TargetPct: applied,
	})
	if len(trigs) > 0 && a.state.Mode != model.ModeProtect {
		a.enterProtection(trigs[0])
	}

	// 调速。
	switch a.state.Mode {
	case model.ModeAuto:
		d := a.engine.Decide(&snap)
		a.mu.Lock()
		a.decision = d
		a.mu.Unlock()
		a.applyFan(d.Target, false, "smart")
	case model.ModeManual:
		target := a.engine.ManualTarget(a.state.ManualPct)
		a.mu.Lock()
		a.decision = control.Decision{Target: target}
		a.mu.Unlock()
		a.applyFan(target, false, "manual")
	case model.ModeProtect:
		a.protectMaintain()
	}

	a.recordSample(n, snap)
	if a.tickCount()%12 == 0 {
		go a.pollSEL()
	}
	a.broadcastState(snap)
}

var tickCounter int64

func (a *App) tickCount() int64 { return atomic.AddInt64(&tickCounter, 1) }

// checkElectricityYear 每天（及每次启动后首拍）检查一次电价年度：
// 阶梯电价以自然年为周期，跨年后未跟进改档时自动回到一档，
// 并记入电价日志 —— 新价从当刻起算，历史账单不追溯。
func (a *App) checkElectricityYear(now time.Time) {
	day := now.Format("2006-01-02")
	if day == a.elecDay {
		return
	}
	a.elecDay = day
	if a.cfgPtr.ElectricityTier < 1 || a.cfgPtr.ElectricityTier > 3 {
		return
	}
	if a.cfgPtr.ElectricityTierYear != 0 && a.cfgPtr.ElectricityTierYear == now.Year() {
		return
	}
	from := cfg.TierName(a.cfgPtr.ElectricityTier)
	a.cfgPtr.ApplyTier(1, now.Year())
	if err := a.cfgPtr.Save(a.paths.Config); err != nil {
		a.log.Printf("电价年度重置保存失败: %v", err)
	}
	if a.store != nil {
		a.store.PriceAppend(now.UnixMilli(), cfg.TierPrices[1])
	}
	a.event(model.LevelInfo, "config",
		fmt.Sprintf("阶梯电价年度重置：%s → 一档（%.4f 元/度），历史电费按各自时段单价计算", from, cfg.TierPrices[1]), "")
}

// applyFan 施加风扇目标：去重、限速、失败计数。
func (a *App) applyFan(target int, force bool, why string) {
	if target < 0 {
		target = 0
	}
	a.mu.Lock()
	lastPct := a.appliedPct
	lastAt := a.appliedAt
	a.mu.Unlock()

	if a.world != nil {
		if !force && target == lastPct {
			return
		}
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		err := a.world.SetFan(ctx, target)
		cancel()
		a.applyResult(target, err, why)
		return
	}
	if a.guard == nil {
		return
	}
	if !force {
		if target == lastPct && lastPct >= 0 {
			return // 相同目标不重复发送（避免数秒一条 IPMI 命令）
		}
		if a.now().Sub(lastAt) < time.Duration(a.cfgPtr.IPMICmdMinIntervalSec)*time.Second {
			return // 限速窗口内，下拍再发
		}
	}
	ctx, cancel := context.WithTimeout(a.ctx, 25*time.Second)
	err := a.guard.SetFan(ctx, target)
	cancel()
	a.applyResult(target, err, why)
}

func (a *App) applyResult(target int, err error, why string) {
	var fails int
	a.mu.Lock()
	if err != nil {
		a.ipmiFails++
	} else {
		a.ipmiFails = 0
		a.appliedPct = target
		a.appliedAt = a.now()
	}
	fails = a.ipmiFails
	a.mu.Unlock()
	if err != nil {
		a.event(model.LevelWarn, "ipmi",
			fmt.Sprintf("风扇指令下发失败（连续 %d 次）: %v", fails, err), "")
		if fails >= a.cfgPtr.IPMIFailThreshold && a.state.Mode != model.ModeProtect {
			a.enterProtection(safety.Trigger{
				Kind:   safety.TrigIPMIFail,
				Detail: fmt.Sprintf("IPMI 连续失败 %d 次", fails),
				Action: safety.ActUnknown,
			})
		}
		return
	}
	a.event(model.LevelInfo, "fan_set",
		fmt.Sprintf("风扇目标 → %d%%（%s）", target, why), "")
}

// recordSample：每个 30 秒窗口落 1 条瞬时样本。
// T 为窗口起点的 unix 毫秒（与 /api/history 的 from/to 同单位）。
func (a *App) recordSample(n time.Time, snap model.Snapshot) {
	s := model.Sample{T: n.UnixMilli() / 30000 * 30000, FanTarget: a.appliedPctView()}
	if snap.CPU1.State == model.StateOK {
		s.CPU1 = snap.CPU1.Value
	}
	if snap.CPU2.State == model.StateOK {
		s.CPU2 = snap.CPU2.Value
	}
	if snap.GPU.State == model.StateOK {
		s.GPU = snap.GPU.TempC
		s.GPUPower = snap.GPU.PowerW
		s.GPUUtil = snap.GPU.Util
	}
	if snap.Inlet.State == model.StateOK {
		s.Inlet = snap.Inlet.Value
	}
	if snap.Exhaust.State == model.StateOK {
		s.Exhaust = snap.Exhaust.Value
	}
	s.PowerW = snap.PowerW
	for _, d := range snap.Disks {
		if d.State == model.StateOK && d.TempC > s.DiskMax {
			s.DiskMax = d.TempC
		}
	}
	var rpms []int
	for i, f := range snap.Fans {
		if i < 8 {
			s.Fans[i] = f.RPM
		}
		if f.RPM > 0 {
			rpms = append(rpms, f.RPM)
		}
	}
	if len(rpms) > 0 {
		sum := 0
		for _, r := range rpms {
			sum += r
		}
		s.FanAvgRPM = sum / len(rpms)
	}
	if len(a.sampleBuf) > 0 && a.sampleBuf[0].T != s.T {
		if err := a.store.InsertSample(a.sampleBuf[0]); err != nil {
			a.log.Printf("样本写库失败: %v", err)
		}
		a.sampleBuf = a.sampleBuf[:0]
	}
	if len(a.sampleBuf) == 0 {
		a.sampleBuf = append(a.sampleBuf, s)
	}
}

func (a *App) appliedPctView() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.appliedPct
}

// ---- 模式切换 ----

func (a *App) cmdSetMode(m model.Mode) error {
	if !m.Valid() || m == model.ModeProtect {
		return fmt.Errorf("非法模式")
	}
	if a.state.Mode == model.ModeProtect {
		return fmt.Errorf("保护状态未解除：请先在保护面板确认并等待温度回落")
	}
	switch m {
	case model.ModeAuto:
		if !a.state.TakeoverConfirmed {
			return fmt.Errorf("尚未确认接管：请先阅读审计结果并点击「确认接管」")
		}
		if a.auditBlocked() {
			return fmt.Errorf("最近审计存在阻断项，暂不允许智能模式")
		}
		a.state.Mode = model.ModeAuto
		a.engine.Reset()
		a.persist()
		a.event(model.LevelInfo, "mode_change", "进入智能模式（联合调速）", "")
		a.applyFan(40, true, "smart_warmup") // 保守起步，迟滞自然下降
		a.engine.Seed(40)
	case model.ModeDell:
		if a.state.Mode.OwnedControl() {
			a.restoreAuto("切换原厂模式")
		}
		a.state.Mode = model.ModeDell
		a.persist()
		a.event(model.LevelInfo, "mode_change", "切换到戴尔原厂自动控制（本应用停止下发风扇指令）", "")
	default: // monitor
		if a.state.Mode.OwnedControl() {
			a.restoreAuto("回到只读监控")
		}
		a.state.Mode = model.ModeMonitor
		a.persist()
		a.event(model.LevelInfo, "mode_change", "回到只读监控模式", "")
	}
	return nil
}

func (a *App) auditBlocked() bool {
	a.mu.Lock()
	r := a.auditR
	a.mu.Unlock()
	return r != nil && !r.TakeoverReady
}

func (a *App) cmdTakeover() error {
	if a.state.Mode == model.ModeProtect {
		return fmt.Errorf("保护状态未解除")
	}
	a.mu.Lock()
	rep := a.auditR
	a.mu.Unlock()
	if rep == nil {
		return fmt.Errorf("请先运行环境审计")
	}
	if !rep.TakeoverReady {
		return fmt.Errorf("审计存在阻断项: %s", strings.Join(rep.Blockers, "；"))
	}
	a.state.TakeoverConfirmed = true
	a.state.Mode = model.ModeAuto
	a.engine.Reset()
	a.persist()
	a.event(model.LevelWarn, "mode_change",
		"用户确认首次接管，进入智能模式（以 40% 起步保守运行）", "")
	a.applyFan(40, true, "takeover_first")
	a.engine.Seed(40)
	return nil
}

func (a *App) cmdManual(pct, mins int) error {
	if a.state.Mode == model.ModeProtect {
		return fmt.Errorf("保护状态未解除")
	}
	if !a.state.TakeoverConfirmed {
		return fmt.Errorf("尚未确认接管")
	}
	if pct < a.cfgPtr.MinFanPct || pct > 100 {
		return fmt.Errorf("百分比必须在 %d-100（最低档是安全下限，不可越过）", a.cfgPtr.MinFanPct)
	}
	// mins：>0 定时（不超过 ManualMaxMin）；0 不限时，直到手动切换；<0 未指定，用默认时长。
	// 不限时只是不设到期时间：地板钳制与高温保护照常生效（见 tickOnce 与 safety.Evaluate）。
	if mins < 0 {
		mins = a.cfgPtr.ManualDefaultMin
	}
	if mins > a.cfgPtr.ManualMaxMin {
		mins = a.cfgPtr.ManualMaxMin
	}
	var until int64 // 0 = 没有到期时间
	if mins > 0 {
		until = a.now().Add(time.Duration(mins) * time.Minute).UnixMilli()
	}
	if a.state.Mode != model.ModeManual {
		a.state.PrevMode = a.state.Mode
	}
	a.state.Mode = model.ModeManual
	a.state.ManualPct = pct
	a.state.ManualUntil = until
	a.persist()
	msg := fmt.Sprintf("进入手动模式 %d%%，不限时，直到手动切换（高温保护仍然生效）", pct)
	if mins > 0 {
		msg = fmt.Sprintf("进入手动模式 %d%%，%d 分钟后自动返回（高温保护仍然生效）", pct, mins)
	}
	a.event(model.LevelWarn, "mode_change", msg, "")
	a.applyFan(pct, true, "manual")
	return nil
}

func (a *App) cmdAckProtection() error {
	if a.state.Mode != model.ModeProtect {
		return nil
	}
	latest := a.latestSnapshot()
	cleared, why := a.check.Cleared(safety.TriggerKind(a.state.ProtectCause), &latest)
	if !cleared {
		return fmt.Errorf("暂不能退出保护：%s", why)
	}
	a.state.Mode = model.ModeDell
	a.state.ProtectActive = false
	a.state.ProtectCause = ""
	a.persist()
	a.restoreAuto("退出保护")
	a.event(model.LevelWarn, "protection", "保护已确认解除，回到原厂自动模式", "")
	return nil
}

func (a *App) cmdConfig(nc *cfg.Config) error {
	if nc == nil {
		return fmt.Errorf("空配置")
	}
	if err := nc.Validate(); err != nil {
		return err
	}
	*a.cfgPtr = *nc
	if err := a.cfgPtr.Save(a.paths.Config); err != nil {
		return err
	}
	a.event(model.LevelInfo, "config", "配置已更新", "")
	return nil
}

func (a *App) cmdAudit() error {
	if a.auditBusy.Load() {
		return fmt.Errorf("审计正在进行中")
	}
	a.auditBusy.Store(true)
	go func() {
		defer a.auditBusy.Store(false)
		var rep *auditx.Report
		if a.guard != nil {
			var r auditx.Report
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			if err := a.guard.Call(ctx, guardproto.Request{Cmd: guardproto.CmdAuditRun}, 110*time.Second, &r); err != nil {
				a.event(model.LevelWarn, "audit", "审计失败: "+err.Error(), "")
				return
			}
			rep = &r
		} else {
			rep = a.simAudit()
		}
		if b, err := json.Marshal(rep); err == nil {
			_ = a.store.MetaSet("last_audit", string(b))
		}
		a.mu.Lock()
		a.auditR = rep
		a.auditAt = a.now()
		a.mu.Unlock()
		a.event(model.LevelInfo, "audit",
			fmt.Sprintf("审计完成：%d 项检查，冲突 %d 项，接管就绪=%v",
				len(rep.Checks), len(rep.Conflicts), rep.TakeoverReady), "")
	}()
	return nil
}

// simAudit 构造演示模式的假审计报告（明确标注 demo）。
func (a *App) simAudit() *auditx.Report {
	return &auditx.Report{
		Time: model.Ms(a.now()), TakeoverReady: true,
		System:   map[string]string{"os": "fnOS（演示模式，数据为模拟）", "hostname": "demo"},
		Checks:   []auditx.Check{
			{ID: "system", Name: "操作系统", Status: "pass", Summary: "演示模式 — 数据为模拟"},
			{ID: "ipmitool", Name: "ipmitool", Status: "pass", Summary: "演示模式"},
			{ID: "conflicts", Name: "现有风扇控制软件", Status: "pass", Summary: "演示模式：无冲突"},
		},
		Conflicts: []auditx.Conflict{}, SELWarnings: []string{},
	}
}

// ---- 保护 ----

func (a *App) enterProtection(t safety.Trigger) {
	if a.state.Mode == model.ModeProtect {
		return
	}
	a.state.PrevMode = a.state.Mode
	a.state.Mode = model.ModeProtect
	a.state.ProtectActive = true
	a.state.ProtectCause = string(t.Kind)
	a.state.ProtectSince = model.Ms(a.now())
	a.persist()

	a.event(model.LevelCritical, "protection",
		"触发保护："+t.Detail, fmt.Sprintf(`{"kind":"%s","action":"%s"}`, t.Kind, t.Action))

	switch t.Action {
	case safety.ActFullHold:
		a.applyFan(100, true, "protection") // 不交还原厂：原厂读不到 P40
	case safety.ActRestoreAuto:
		a.applyFan(100, true, "protection")
		a.restoreAuto("protection")
	default:
		a.restoreAuto("protection")
		a.event(model.LevelCritical, "protection",
			"控制通道异常，无法确认风扇动作是否生效 —— 硬件控制状态未知，请人工检查", "")
	}
}

// nearProtectLine 报告当前温度是否已贴近保护线（升级/禁止自动恢复用）。
func (a *App) nearProtectLine(s *model.Snapshot) bool {
	if a.cfgPtr.GPUExpected && s.GPU.State == model.StateOK &&
		s.GPU.TempC >= a.cfgPtr.GPUCurve.ProtectAt-10 {
		return true
	}
	if cpuMax, ok := s.MaxCPUTemp(); ok && cpuMax >= a.cfgPtr.CPUCurve.ProtectAt-10 {
		return true
	}
	return false
}

// exitChannelProtection 自动解除通道类保护（guard_lost/ipmi_fail/external）：
// 链路已恢复时回到原模式。原模式为智能则 40% 保守起步、由曲线与
// 迟滞自然回落；手动/未知来源不自动恢复，回到原厂（用户可再切换）。
func (a *App) exitChannelProtection(reason string) {
	back := a.state.PrevMode
	if back != model.ModeAuto {
		back = model.ModeDell
	}
	a.state.Mode = back
	a.state.ProtectActive = false
	a.state.ProtectCause = ""
	a.recoverStreak = 0
	a.persist()
	if back == model.ModeAuto {
		a.event(model.LevelWarn, "protection",
			"通道恢复（"+reason+"），自动退出保护回到智能模式（40% 保守起步）", "")
		a.engine.Reset()
		a.applyFan(40, true, "channel_recover")
		a.engine.Seed(40)
		return
	}
	a.event(model.LevelWarn, "protection", "通道恢复（"+reason+"），自动退出保护，回到原厂自动模式", "")
}

// protectMaintain 在保护状态维持安全动作。
//  - 原 FullHold 类故障：维持 100%；
//  - 其他保护（如转速失配后交还原厂）：若当前温度仍接近保护线，
//    升级为 100% 满速保持 —— 原厂自动控制读不到 P40，不能指望它。
//  一律以实际 RPM 验证而非内存值：第三方软件可能仍在改写 BMC。
func (a *App) protectMaintain() {
	cause := a.state.ProtectCause
	fullHold := cause == string(safety.TrigGPUOver) || cause == string(safety.TrigGPURise) ||
		cause == string(safety.TrigGPUDriver) || cause == string(safety.TrigExternal) ||
		cause == string(safety.TrigSensorStale)
	snap := a.latestSnapshot()
	escalate := a.nearProtectLine(&snap)
	if !fullHold && !escalate {
		return
	}
	var vals []int
	for _, f := range snap.Fans {
		if f.RPM > 0 {
			vals = append(vals, f.RPM)
		}
	}
	med := 0
	if len(vals) > 0 {
		for i := 1; i < len(vals); i++ {
			for j := i; j > 0 && vals[j] < vals[j-1]; j-- {
				vals[j], vals[j-1] = vals[j-1], vals[j]
			}
		}
		med = vals[len(vals)/2]
	}
	if med < int(0.55*float64(safety.ExpectedRPM(100))) {
		a.applyFan(100, true, "protection-hold-verify") // RPM 与 100% 严重不符 → 强制重发
		return
	}
	a.applyFan(100, false, "protection-hold") // 去重：正常时无需重发
}

func (a *App) restoreAuto(why string) {
	var err error
	if a.world != nil {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		err = a.world.RestoreAuto(ctx)
		cancel()
	} else if a.guard != nil {
		ctx, cancel := context.WithTimeout(a.ctx, 25*time.Second)
		err = a.guard.RestoreAuto(ctx)
		cancel()
	} else {
		return
	}
	if err == nil {
		a.mu.Lock()
		a.appliedPct = -1
		a.mu.Unlock()
		a.event(model.LevelInfo, "ipmi", "已交还 iDRAC 原厂自动控制（"+why+"）", "")
	} else {
		a.event(model.LevelCritical, "ipmi", "交还原厂控制失败: "+err.Error(), "")
	}
}

func (a *App) persist() {
	a.mu.Lock()
	_ = a.state.Save(a.paths.State)
	a.mu.Unlock()
}

func (a *App) latestSnapshot() model.Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.latest
}

// ---- 采集 ----

func (a *App) collect(n time.Time) model.Snapshot {
	snap := model.Snapshot{T: model.Ms(n), GuardOK: true}
	staleSec := a.cfgPtr.SensorStaleSec

	if a.world != nil {
		c1, c2 := a.world.ReadCPU(a.ctx)
		snap.CPU1, snap.CPU2 = a.cacheCPU(c1, c2, n, staleSec)
		snap.GPU = a.cacheGPU(a.world.ReadGPU(a.ctx), n, staleSec)
		if d, err := a.world.ReadIPMI(a.ctx); err == nil {
			a.applyIPMI(&snap, &d, n)
		}
		return snap
	}

	// CPU：hwmon 直读（coretemp 通常全局可读）→ guard 兜底 → IPMI 兜底。
	c1, c2 := hwmon.CPUProvider{}.Read(a.ctx)
	if (c1.State != model.StateOK || c2.State != model.StateOK) && a.guard != nil {
		if hd, err := a.guard.SensorsHwmon(a.ctx); err == nil {
			if c1.State != model.StateOK && len(hd.Packages) >= 1 {
				c1 = model.Reading{State: model.StateOK, Value: hd.Packages[0].TempC, Util: -1, UpdatedAt: model.Ms(n), Source: "guard coretemp"}
			}
			if c2.State != model.StateOK && len(hd.Packages) >= 2 {
				c2 = model.Reading{State: model.StateOK, Value: hd.Packages[1].TempC, Util: -1, UpdatedAt: model.Ms(n), Source: "guard coretemp"}
			}
		}
	}
	snap.CPU1, snap.CPU2 = a.cacheCPU(c1, c2, n, staleSec)
	if u1, u2, ok := a.cpuUtil.Read(); ok {
		snap.CPU1.Util, snap.CPU2.Util = u1, u2
	}

	// GPU：nvml 直读 → guard 兜底。
	var g model.GPUInfo
	if a.nvOK {
		gg, err := nvml.Query(a.ctx, nvml.ExecRunner("nvidia-smi"))
		if err != nil && gg.State == model.StateOK {
			gg.State = model.StateFail
			gg.LastErr = err.Error()
		}
		g = gg
	} else {
		g = model.GPUInfo{State: model.StateUnsupported, LastErr: "nvidia-smi 不存在", UpdatedAt: model.Ms(n)}
	}
	if g.State != model.StateOK && a.guard != nil {
		if gg, err := a.guard.SensorsNvidia(a.ctx); err == nil {
			g = gg
		}
	}
	snap.GPU = a.cacheGPU(g, n, staleSec)

	// IPMI 传感器。
	if a.guard != nil {
		if d, err := a.guard.SensorsIPMI(a.ctx); err == nil {
			a.applyIPMI(&snap, &d, n)
			a.mu.Lock()
			a.fansLast = snap.Fans
			a.mu.Unlock()
		} else {
			snap.Notes = append(snap.Notes, "IPMI 传感器读取失败: "+err.Error())
			a.mu.Lock()
			snap.Fans = staleFans(a.fansLast)
			a.mu.Unlock()
		}
	}

	// 硬盘温度每分钟刷新一次。
	if a.cfgPtr.MonitorDisks && a.tickCount()%12 == 1 && a.guard != nil {
		go func() {
			dd, err := a.guard.DiskTemps(context.Background())
			if err == nil {
				a.mu.Lock()
				a.disksLast = dd.Disks
				a.mu.Unlock()
			}
		}()
	}
	a.mu.Lock()
	snap.Disks = a.disksLast
	a.mu.Unlock()
	return snap
}

// applyIPMI 把 SDR 结果填入快照（含 CPU 兜底与进/出风口、整机功耗）。
func (a *App) applyIPMI(snap *model.Snapshot, d *guardproto.IPMISensorData, n time.Time) {
	snap.Fans = ipmi.ExtractFans(d)
	if r, ok := ipmi.ExtractTemp(d, "Inlet Temp"); ok {
		snap.Inlet = r
	}
	if r, ok := ipmi.ExtractTemp(d, "Exhaust Temp"); ok {
		snap.Exhaust = r
	}
	if p, ok := ipmi.ExtractPower(d); ok {
		snap.PowerW = p
	}
	if snap.CPU1.State != model.StateOK || snap.CPU2.State != model.StateOK {
		// R730xd 的 CPU 温度传感器名为 "Temp"（0Eh/0Fh 两路）。
		var generic []float64
		for _, s := range d.Sensors {
			if s.Name == "Temp" && s.Unit == "degrees C" {
				if v, err := strconv.ParseFloat(strings.TrimSpace(s.Value), 64); err == nil && s.Status == "ok" {
					generic = append(generic, v)
				}
			}
		}
		applyCPUFallback(&snap.CPU1, d, "CPU1 Temp", generic, 0, n)
		applyCPUFallback(&snap.CPU2, d, "CPU2 Temp", generic, 1, n)
	}
}

func applyCPUFallback(r *model.Reading, d *guardproto.IPMISensorData, name string, generic []float64, idx int, n time.Time) {
	if r.State == model.StateOK {
		return
	}
	if t, ok := ipmi.ExtractTemp(d, name); ok && t.State == model.StateOK {
		t.Source = "ipmi " + name
		*r = t
		return
	}
	if idx < len(generic) {
		*r = model.Reading{State: model.StateOK, Value: generic[idx], Util: -1, UpdatedAt: model.Ms(n), Source: fmt.Sprintf("ipmi Temp#%d", idx+1)}
	}
}

// cacheCPU/cacheGPU：读取失败时保留最后有效值，超期转 stale —— 绝不返回伪造 0°C。
func (a *App) cacheCPU(c1, c2 model.Reading, n time.Time, staleSec int) (model.Reading, model.Reading) {
	fix := func(r model.Reading, last *model.Reading) model.Reading {
		if r.State == model.StateOK {
			*last = r
			return r
		}
		if last.State == model.StateOK && n.Sub(time.UnixMilli(last.UpdatedAt)) <= time.Duration(staleSec)*time.Second {
			ret := *last
			ret.State = model.StateFail
			ret.LastErr = r.LastErr
			return ret
		}
		return model.Reading{State: model.StateStale, Value: last.Value, Util: -1, UpdatedAt: last.UpdatedAt, LastErr: "数据过期，不可信"}
	}
	return fix(c1, &a.cpu1Last), fix(c2, &a.cpu2Last)
}

func (a *App) cacheGPU(g model.GPUInfo, n time.Time, staleSec int) model.GPUInfo {
	if g.State == model.StateOK {
		a.gpuLast = g
		return g
	}
	if a.gpuLast.State == model.StateOK && n.Sub(time.UnixMilli(a.gpuLast.UpdatedAt)) <= time.Duration(staleSec)*time.Second {
		ret := a.gpuLast
		ret.State = model.StateFail
		ret.LastErr = g.LastErr
		return ret
	}
	if a.gpuLast.State == model.StateOK {
		ret := a.gpuLast
		ret.State = model.StateStale
		return ret
	}
	return g
}

func staleFans(last []model.FanReading) []model.FanReading {
	if last == nil {
		return nil
	}
	out := make([]model.FanReading, len(last))
	copy(out, last)
	for i := range out {
		out[i].State = model.StateStale
	}
	return out
}

// pollSEL 每分钟读取 iDRAC 事件日志，筛 PCIe/致命/高温错误。
func (a *App) pollSEL() {
	if a.guard == nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
	defer cancel()
	ents, err := a.guard.SELRecent(ctx, 20)
	if err != nil {
		return
	}
	for _, e := range ents {
		if a.lastSEL[e.Raw] {
			continue
		}
		a.lastSEL[e.Raw] = true
		if len(a.lastSEL) > 500 {
			a.lastSEL = map[string]bool{}
		}
		low := strings.ToLower(e.Raw)
		if strings.Contains(low, "pcie") || strings.Contains(low, "fatal") ||
			strings.Contains(low, "over temp") || strings.Contains(low, "thermal") {
			a.event(model.LevelWarn, "sel", "iDRAC 硬件事件: "+e.Raw, "")
		}
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
