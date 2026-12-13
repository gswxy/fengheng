// Package guardcore 实现 fh-guard：以 root 运行的最小特权控制服务。
//
// 职责（刻意保持极窄）：
//  1. 通过 Unix socket 向主守护暴露白名单硬件操作（IPMI 读写、NVML、
//     hwmon、smartctl、审计），绝不执行任意命令；
//  2. 独立看门狗：主守护在接管风扇期间失去心跳时，guard 自行将风扇
//     置于 100% 手动并保持 —— 不交还原厂，因为 iDRAC 自动控制
//     读不到 P40 温度，而 guard 自身不读温度，100% 是唯一无需
//     温度知识即可保证安全的风扇状态；
//  3. sd_notify 心跳，让 systemd 在 guard 自身僵死时重启它。
package guardcore

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"fengheng/internal/auditx"
	"fengheng/internal/guardproto"
	"fengheng/internal/model"
	"fengheng/internal/provider/hwmon"
	"fengheng/internal/provider/ipmi"
	"fengheng/internal/provider/nvml"
	"fengheng/internal/provider/smart"
)

// Options 是 guard 运行参数（安装脚本生成 /etc/fengheng/guard.conf）。
type Options struct {
	SockPath string `json:"sockPath"`
	VarDir   string `json:"varDir"`   // 应用数据目录（guard-state.json、guard.log）
	SockUser string `json:"sockUser"` // socket 属主（应用包用户）
	SockGroup string `json:"sockGroup"`
	HBStaleSec int  `json:"hbStaleSec"` // 心跳过期阈值，默认 25
	BootGraceSec int `json:"bootGraceSec"` // 启动等待主守护的宽限期，默认 120
}

// DefaultOptions 返回默认参数。
func DefaultOptions() Options {
	return Options{
		SockPath: "/var/run/fengheng/guard.sock",
		VarDir:   "/var/apps/fengheng/var",
		HBStaleSec: 25,
		BootGraceSec: 120,
	}
}

// Server 是 guard 服务。
type Server struct {
	opts Options
	mu   sync.Mutex

	ipmi *ipmi.Client

	lastHB     time.Time
	hbMode     string
	owned      bool
	protecting bool
	protFires  int
	lastProtAt time.Time

	lastAction    string
	lastActionAt  time.Time
	lastActionErr string
	ipmiLastOK    time.Time
	startedAt     time.Time

	ln net.Listener
	conns map[net.Conn]struct{} // 活动连接，退出时统一关闭
	wg   sync.WaitGroup
}

// New 创建服务。
func New(opts Options) *Server {
	if opts.SockPath == "" {
		opts = DefaultOptions()
	}
	if opts.HBStaleSec <= 0 {
		opts.HBStaleSec = 25
	}
	if opts.BootGraceSec <= 0 {
		opts.BootGraceSec = 120
	}
	s := &Server{opts: opts, startedAt: time.Now(), conns: map[net.Conn]struct{}{}}
	s.loadState()
	return s
}

// stateFile 是持久化状态路径。
func (s *Server) stateFile() string { return filepath.Join(s.opts.VarDir, "guard-state.json") }

// LogFile 是 guard 日志路径。
func (s *Server) LogFile() string { return filepath.Join(s.opts.VarDir, "guard.log") }

func (s *Server) log(format string, args ...any) {
	msg := time.Now().Format("2006-01-02 15:04:05") + " " + fmt.Sprintf(format, args...)
	f, err := os.OpenFile(s.LogFile(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err == nil {
		defer f.Close()
		_, _ = f.WriteString(msg + "\n")
	}
	// 同时输出到 stderr 供 journal 收集。
	fmt.Fprintln(os.Stderr, msg)
}

type persistedState struct {
	Owned      bool `json:"owned"`
	Protecting bool `json:"protecting"`
	ProtFires  int  `json:"protFires"`
}

func (s *Server) loadState() {
	b, err := os.ReadFile(s.stateFile())
	if err != nil {
		return
	}
	var p persistedState
	if json.Unmarshal(b, &p) == nil {
		s.owned = p.Owned
		s.protecting = p.Protecting
		s.protFires = p.ProtFires
	}
}

func (s *Server) persistLocked() {
	_ = os.MkdirAll(s.opts.VarDir, 0o750)
	p := persistedState{Owned: s.owned, Protecting: s.protecting, ProtFires: s.protFires}
	b, _ := json.Marshal(p)
	tmp := s.stateFile() + ".tmp"
	if os.WriteFile(tmp, b, 0o640) == nil {
		_ = os.Rename(tmp, s.stateFile())
	}
}

func (s *Server) ipmiClient(ctx context.Context) (*ipmi.Client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ipmi != nil {
		return s.ipmi, nil
	}
	c, err := ipmi.New("")
	if err != nil {
		return nil, err
	}
	s.ipmi = c
	return c, nil
}

// Run 启动 socket 服务与看门狗，直到 ctx 结束。
func (s *Server) Run(ctx context.Context) error {
	_ = os.MkdirAll(filepath.Dir(s.opts.VarDir), 0o750)
	if err := os.MkdirAll(filepath.Dir(s.opts.SockPath), 0o755); err != nil {
		return fmt.Errorf("创建 socket 目录失败: %w", err)
	}
	_ = os.Remove(s.opts.SockPath)
	ln, err := net.Listen("unix", s.opts.SockPath)
	if err != nil {
		return fmt.Errorf("监听 %s 失败: %w", s.opts.SockPath, err)
	}
	s.ln = ln
	s.chownSocket()
	notifyReady()
	s.log("fh-guard 启动 (协议 %s)，socket=%s owned=%v protecting=%v",
		guardproto.Version, s.opts.SockPath, s.owned, s.protecting)

	go s.watchdogLoop(ctx)

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		s.closeAllConns()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				s.wg.Wait() // 等待在途请求处理完成
				_ = os.Remove(s.opts.SockPath)
				s.log("fh-guard 退出")
				return nil
			default:
				s.log("accept 错误: %v", err)
				time.Sleep(500 * time.Millisecond)
				continue
			}
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() {
				s.mu.Lock()
				delete(s.conns, conn)
				s.mu.Unlock()
				conn.Close()
			}()
			s.handleConn(ctx, conn)
		}()
	}
}

func (s *Server) closeAllConns() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		_ = c.Close()
	}
}

func (s *Server) chownSocket() {
	if s.opts.SockUser == "" {
		return
	}
	uid := lookupUID(s.opts.SockUser)
	gid := lookupGID(s.opts.SockGroup)
	if uid < 0 && gid < 0 {
		return
	}
	if uid < 0 {
		uid = os.Getuid()
	}
	if gid < 0 {
		gid = os.Getgid()
	}
	_ = os.Chown(s.opts.SockPath, uid, gid)
	_ = os.Chmod(s.opts.SockPath, 0o660)
}

func lookupUID(name string) int {
	u, err := user.Lookup(name)
	if err != nil {
		return -1
	}
	n, _ := strconv.Atoi(u.Uid)
	return n
}

func lookupGID(name string) int {
	g, err := user.LookupGroup(name)
	if err != nil {
		return -1
	}
	n, _ := strconv.Atoi(g.Gid)
	return n
}

func (s *Server) handleConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(120 * time.Second))
	// 每请求独立超时：ipmi.Client 以互斥锁串行化全部 ipmitool 调用，
	// 单个失控命令（BMC 忙时 -c sdr 可挂分钟级）若不受限会占住锁，
	// 让后续所有请求（含风扇写入）排队等死。90s 必须放锁。
	rctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var req guardproto.Request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		s.reply(conn, guardproto.Response{OK: false, Err: "请求解析失败: " + err.Error()})
		return
	}
	resp := s.dispatch(rctx, req)
	s.reply(conn, resp)
}

func (s *Server) reply(conn net.Conn, resp guardproto.Response) {
	_ = json.NewEncoder(conn).Encode(resp)
}

func data(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// dispatch 是唯一的命令入口：严格白名单。
func (s *Server) dispatch(ctx context.Context, req guardproto.Request) guardproto.Response {
	switch req.Cmd {
	case guardproto.CmdPing:
		return guardproto.Response{OK: true, Data: data(map[string]string{"version": guardproto.Version})}

	case guardproto.CmdHeartbeat:
		s.mu.Lock()
		s.lastHB = time.Now()
		prevProtecting := s.protecting
		s.hbMode = req.Mode
		s.owned = s.hbModeOwned(req.Mode)
		if prevProtecting && !s.protecting {
			// 主守护恢复心跳即接管责任；保护触发计数保留供告警对账。
			s.log("主守护心跳恢复，guard 结束独立保护（历史触发 %d 次）", s.protFires)
		}
		s.protecting = false
		s.persistLocked()
		s.mu.Unlock()
		return guardproto.Response{OK: true}

	case guardproto.CmdGoodbye:
		s.mu.Lock()
		mode := req.Mode
		s.mu.Unlock()
		if s.hbModeOwned(mode) && req.Restore {
			s.recordAction("goodbye_restore", func() error {
				c, err := s.ipmiClient(ctx)
				if err != nil {
					return err
				}
				return c.RestoreAuto(ctx)
			})
		}
		s.mu.Lock()
		s.lastHB = time.Time{}
		s.owned = false
		s.protecting = false
		s.hbMode = ""
		s.persistLocked()
		s.mu.Unlock()
		s.log("主守护正常退出 (mode=%s restore=%v)", mode, req.Restore)
		return guardproto.Response{OK: true}

	case guardproto.CmdSetFan:
		if req.Pct < 0 || req.Pct > 100 {
			return guardproto.Response{OK: false, Err: fmt.Sprintf("非法百分比 %d", req.Pct)}
		}
		err := s.recordAction(fmt.Sprintf("set_fan_%d", req.Pct), func() error {
			c, e := s.ipmiClient(ctx)
			if e != nil {
				return e
			}
			return c.SetFanPct(ctx, req.Pct)
		})
		if err != nil {
			return guardproto.Response{OK: false, Err: err.Error()}
		}
		return guardproto.Response{OK: true}

	case guardproto.CmdRestoreAuto:
		var err error
		s.recordAction("restore_auto", func() error {
			c, e := s.ipmiClient(ctx)
			if e != nil {
				return e
			}
			return c.RestoreAuto(ctx)
		})
		if err != nil {
			return guardproto.Response{OK: false, Err: err.Error()}
		}
		return guardproto.Response{OK: true}

	case guardproto.CmdSensorsIPMI:
		c, err := s.ipmiClient(ctx)
		if err != nil {
			return guardproto.Response{OK: false, Err: err.Error()}
		}
		d, err := c.Sensors(ctx)
		if err == nil {
			s.mu.Lock()
			s.ipmiLastOK = time.Now()
			s.mu.Unlock()
			return guardproto.Response{OK: true, Data: data(d)}
		}
		return guardproto.Response{OK: false, Err: err.Error()}

	case guardproto.CmdSensorsHwmon:
		pkgs, err := hwmon.ReadPackages(ctx, hwmon.Root)
		if err != nil {
			return guardproto.Response{OK: false, Err: err.Error()}
		}
		return guardproto.Response{OK: true, Data: data(guardproto.HwmonData{Packages: pkgs})}

	case guardproto.CmdSensorsNvidia:
		if err := nvml.Probe("nvidia-smi"); err != nil {
			g := guardproto.NvidiaData{State: model.StateUnsupported, LastErr: err.Error()}
			return guardproto.Response{OK: true, Data: data(g)}
		}
		g, err := nvml.Query(ctx, nvml.ExecRunner("nvidia-smi"))
		if err != nil && g.State == model.StateOK {
			g.State = model.StateFail
			g.LastErr = err.Error()
		}
		g.UpdatedAt = time.Now().UnixMilli()
		return guardproto.Response{OK: true, Data: data(g)}

	case guardproto.CmdDiskTemps:
		bin, err := smart.Probe("")
		if err != nil {
			return guardproto.Response{OK: true, Data: data(guardproto.DiskTempsData{Skipped: []string{err.Error()}})}
		}
		disks := smart.ReadAll(ctx, bin)
		return guardproto.Response{OK: true, Data: data(guardproto.DiskTempsData{Disks: disks})}

	case guardproto.CmdSELRecent:
		n := req.LastN
		if n <= 0 || n > 100 {
			n = 20
		}
		c, err := s.ipmiClient(ctx)
		if err != nil {
			return guardproto.Response{OK: false, Err: err.Error()}
		}
		ents, err := c.SELRecent(ctx, n)
		if err != nil {
			return guardproto.Response{OK: false, Err: err.Error()}
		}
		return guardproto.Response{OK: true, Data: data(guardproto.SELData{Entries: ents, Count: len(ents)})}

	case guardproto.CmdAuditRun:
		rep, err := auditx.RunAsRoot(ctx)
		if err != nil {
			return guardproto.Response{OK: false, Err: err.Error()}
		}
		return guardproto.Response{OK: true, Data: data(rep)}

	case guardproto.CmdStatus:
		return guardproto.Response{OK: true, Data: data(s.status())}

	default:
		return guardproto.Response{OK: false, Err: "未知命令: " + req.Cmd}
	}
}

func (s *Server) hbModeOwned(mode string) bool {
	return mode == "auto" || mode == "manual"
}

func (s *Server) status() guardproto.GuardStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := guardproto.GuardStatus{
		Version:         guardproto.Version,
		LastHeartbeatMS: msOrZero(s.lastHB),
		HeartbeatMode:   s.hbMode,
		Owned:           s.owned,
		ProtectionFires: s.protFires,
		LastProtectionMS: msOrZero(s.lastProtAt),
		LastAction:      s.lastAction,
		LastActionMS:    msOrZero(s.lastActionAt),
		LastActionErr:   s.lastActionErr,
		StartedMS:       s.startedAt.UnixMilli(),
	}
	if s.ipmi != nil {
		st.IPMIToolPath = s.ipmi.Path()
	}
	st.IPMILastOKMS = msOrZero(s.ipmiLastOK)
	return st
}

func msOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func (s *Server) recordAction(name string, fn func() error) error {
	err := fn()
	s.mu.Lock()
	s.lastAction = name
	s.lastActionAt = time.Now()
	if err != nil {
		s.lastActionErr = err.Error()
	} else {
		s.lastActionErr = ""
		s.ipmiLastOK = s.lastActionAt
	}
	s.mu.Unlock()
	if err != nil {
		s.log("动作 %s 失败: %v", name, err)
	} else {
		s.log("动作 %s 成功", name)
	}
	return err
}

// watchdogAction 是看门狗一拍的判定结果。
type watchdogAction int

const (
	wdNone watchdogAction = iota
	wdFire               // 触发独立保护
	wdReassert           // 保护期重申 100%
)

// evalWatchdog 评估一拍看门狗判定。
// 规则：
//   - 从未见心跳但在启动宽限期内：等待主守护；
//   - 未接管（owned=false）：无需保护；
//   - 接管中心跳新鲜（≤ HBStaleSec）：正常；
//   - 接管中心跳过期：首次触发保护，之后周期性重申。
func (s *Server) evalWatchdog(now time.Time) watchdogAction {
	s.mu.Lock()
	owned := s.owned
	protecting := s.protecting
	hbAge := time.Duration(1 << 60)
	if !s.lastHB.IsZero() {
		hbAge = now.Sub(s.lastHB)
	} else if s.startedAt.Add(time.Duration(s.opts.BootGraceSec) * time.Second).After(now) {
		s.mu.Unlock()
		return wdNone // 宽限期内
	}
	s.mu.Unlock()

	if !owned {
		return wdNone
	}
	if hbAge <= time.Duration(s.opts.HBStaleSec)*time.Second {
		return wdNone
	}
	if !protecting {
		return wdFire
	}
	return wdReassert
}

// watchdogLoop 是独立看门狗。
func (s *Server) watchdogLoop(ctx context.Context) {
	tk := time.NewTicker(5 * time.Second)
	defer tk.Stop()
	var lastReassert time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tk.C:
			notifyWatchdog()
			switch s.evalWatchdog(now) {
			case wdFire:
				age := "未知时长"
				s.mu.Lock()
				if !s.lastHB.IsZero() {
					age = now.Sub(s.lastHB).Truncate(time.Second).String()
				}
				s.mu.Unlock()
				s.fireProtection("主守护心跳丢失 " + age)
			case wdReassert:
				if now.Sub(lastReassert) > 10*time.Minute {
					s.reassertProtection()
					lastReassert = now
				}
			}
		}
	}
}

// fireProtection 执行独立保护：手动 100% 并保持。
func (s *Server) fireProtection(reason string) {
	s.log("【独立保护触发】%s —— 将风扇置 100%% 手动并保持（不交还原厂：原厂读不到 P40）", reason)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := s.ipmiClient(ctx)
	if err != nil {
		s.log("独立保护失败：%v（控制状态未知）", err)
	}
	if err == nil {
		if e := c.SetFanPct(ctx, 100); e != nil {
			s.log("独立保护 set 100%% 失败: %v", e)
		}
	}
	s.mu.Lock()
	s.protecting = true
	s.protFires++
	s.lastProtAt = time.Now()
	s.persistLocked()
	s.mu.Unlock()
}

func (s *Server) reassertProtection() {
	s.log("独立保护持续：无心跳，重申 100%%")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if c, err := s.ipmiClient(ctx); err == nil {
		if e := c.SetFanPct(ctx, 100); e != nil {
			s.log("重申失败: %v", e)
		}
	}
}

// ---- 最小 sd_notify 实现（无需 libsystemd）----

func notifySend(s string) {
	sock := os.Getenv("NOTIFY_SOCKET")
	if sock == "" {
		return
	}
	if !strings.HasPrefix(sock, "@") && !filepath.IsAbs(sock) {
		return
	}
	addr := sock
	if strings.HasPrefix(sock, "@") {
		addr = "\x00" + sock[1:] // abstract namespace
	}
	c, err := net.DialTimeout("unixgram", addr, time.Second)
	if err != nil {
		return
	}
	defer c.Close()
	_, _ = c.Write([]byte(s))
}

func notifyReady() { notifySend("READY=1") }

func notifyWatchdog() { notifySend("WATCHDOG=1") }
