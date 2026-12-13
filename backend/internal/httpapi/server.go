// Package httpapi 提供 REST API、SSE 推送、静态资源与鉴权。
package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"fengheng/internal/app"
	"fengheng/internal/cfg"
	"fengheng/internal/model"
	"fengheng/internal/store"
)

// Server 是 HTTP 服务。
type Server struct {
	app     *app.App
	db      *store.Store
	mux     *http.ServeMux
	static  string

	mu       sync.Mutex
	fails    map[string]int
	lockTill map[string]time.Time
}

// New 创建服务。
func New(a *app.App, db *store.Store, staticDir string) *Server {
	s := &Server{
		app: a, db: db, static: staticDir,
		mux: http.NewServeMux(),
		fails: map[string]int{}, lockTill: map[string]time.Time{},
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	s.mux.HandleFunc("POST /api/setup", s.handleSetup)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.auth(s.handleLogout))
	s.mux.HandleFunc("POST /api/auth/clear", s.auth(s.handleAuthClear))

	s.mux.HandleFunc("GET /api/state", s.auth(s.handleState))
	s.mux.HandleFunc("GET /api/stream", s.auth(s.handleStream))
	s.mux.HandleFunc("GET /api/history", s.auth(s.handleHistory))
	s.mux.HandleFunc("GET /api/energy", s.auth(s.handleEnergy))
	s.mux.HandleFunc("GET /api/events", s.auth(s.handleEvents))
	s.mux.HandleFunc("GET /api/config", s.auth(s.handleGetConfig))
	s.mux.HandleFunc("PUT /api/config", s.auth(s.handlePutConfig))
	s.mux.HandleFunc("POST /api/mode", s.auth(s.handleMode))
	s.mux.HandleFunc("POST /api/takeover", s.auth(s.handleTakeover))
	s.mux.HandleFunc("POST /api/manual", s.auth(s.handleManual))
	s.mux.HandleFunc("POST /api/protection/ack", s.auth(s.handleAckProtect))
	s.mux.HandleFunc("POST /api/audit/run", s.auth(s.handleAuditRun))
	s.mux.HandleFunc("POST /api/password", s.auth(s.handlePassword))
	s.mux.HandleFunc("GET /api/sim/scenario", s.auth(s.handleSimGet))
	s.mux.HandleFunc("POST /api/sim/scenario", s.auth(s.handleSimSet))

	s.mux.HandleFunc("/", s.handleStatic)
}

// Handler 返回根 Handler（含安全头）。
func (s *Server) Handler() http.Handler {
	return s.secure(s.mux)
}

func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// 说明：本应用通过 fnOS 桌面 iframe 嵌入（跨端口源），
		// 因此不设置 X-Frame-Options / frame-ancestors。
		// 鉴权依赖自身会话 Cookie，不依赖 fnOS 登录态。
		next.ServeHTTP(w, r)
	})
}

// ---- 工具 ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decode[T any](r *http.Request) (T, error) {
	var v T
	err := json.NewDecoder(r.Body).Decode(&v)
	return v, err
}

// ---- 鉴权 ----

func (s *Server) hasPassword() bool {
	_, ok := s.db.MetaGet("admin_hash")
	return ok
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.hasPassword() {
			// 未设置密码：局域网开放模式（用户明确选择），全部接口直接放行。
			next(w, r)
			return
		}
		token := ""
		if c, err := r.Cookie("fh_token"); err == nil {
			token = c.Value
		}
		if token == "" {
			auth := r.Header.Get("Authorization")
			if strings.HasPrefix(auth, "Bearer ") {
				token = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if token == "" || !s.validSession(token) {
			writeErr(w, http.StatusUnauthorized, "未登录或会话过期")
			return
		}
		next(w, r)
	}
}

func (s *Server) validSession(token string) bool {
	_, ok := s.db.GetSession(token)
	return ok
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) clientKey(r *http.Request) string {
	// 反向代理场景取 X-Forwarded-For 首段。
	xff := r.Header.Get("X-Forwarded-For")
	if xxff := strings.TrimSpace(strings.Split(xff, ",")[0]); xxff != "" {
		return xxff
	}
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

func (s *Server) lockout(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.lockTill[key]; ok && time.Now().Before(t) {
		return true
	}
	return false
}

func (s *Server) loginFailed(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fails[key]++
	if s.fails[key] >= 5 {
		s.lockTill[key] = time.Now().Add(time.Minute)
		s.fails[key] = 0
	}
}

func (s *Server) loginOK(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.fails, key)
	delete(s.lockTill, key)
}

// ---- Handlers ----

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]bool{"needsSetup": !s.hasPassword()})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if s.hasPassword() {
		writeErr(w, http.StatusConflict, "已初始化")
		return
	}
	in, err := decode[struct{ Password string }](r)
	if err != nil || len(in.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "密码至少 8 位")
		return
	}
	h, _ := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	_ = s.db.MetaSet("admin_hash", string(h))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	key := s.clientKey(r)
	if s.lockout(key) {
		writeErr(w, http.StatusTooManyRequests, "尝试过多，请 1 分钟后再试")
		return
	}
	in, err := decode[struct{ Password string }](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	hash, _ := s.db.MetaGet("admin_hash")
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
		s.loginFailed(key)
		writeErr(w, http.StatusUnauthorized, "密码错误")
		return
	}
	s.loginOK(key)
	token := newToken()
	exp := time.Now().Add(30 * 24 * time.Hour).UnixMilli()
	_ = s.db.SaveSession(token, exp)
	http.SetCookie(w, &http.Cookie{
		Name: "fh_token", Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600,
	})
	writeJSON(w, 200, map[string]any{"token": token, "expires": exp})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("fh_token"); err == nil {
		_ = s.db.DeleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: "fh_token", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// handleAuthClear 清除管理密码（需验证当前密码），进入局域网开放模式。
func (s *Server) handleAuthClear(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct{ Password string }](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if s.hasPassword() {
		hash, _ := s.db.MetaGet("admin_hash")
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Password)) != nil {
			writeErr(w, http.StatusForbidden, "当前密码错误")
			return
		}
	}
	_ = s.db.MetaDelete("admin_hash")
	_ = s.db.ClearSessions()
	http.SetCookie(w, &http.Cookie{Name: "fh_token", Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct{ Current, Next string }](r)
	if err != nil || len(in.Next) < 8 {
		writeErr(w, http.StatusBadRequest, "新密码至少 8 位")
		return
	}
	hash, _ := s.db.MetaGet("admin_hash")
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(in.Current)) != nil {
		writeErr(w, http.StatusForbidden, "当前密码错误")
		return
	}
	h, _ := bcrypt.GenerateFromPassword([]byte(in.Next), bcrypt.DefaultCost)
	_ = s.db.MetaSet("admin_hash", string(h))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.app.LiveState())
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "不支持流式响应")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	sub := s.app.Subscribe()
	defer s.app.Unsubscribe(sub)
	// 立即推一帧全量状态。
	fmt.Fprintf(w, "event: state\ndata: %s\n\n", mustJSON(s.app.LiveState()))
	fl.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-sub:
			parts := strings.SplitN(string(msg), "|", 2)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", parts[0], parts[1])
			fl.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	to := time.Now().UnixMilli()
	from := to - 24*3600*1000
	if v := q.Get("to"); v != "" {
		fmt.Sscanf(v, "%d", &to)
	}
	if v := q.Get("from"); v != "" {
		fmt.Sscanf(v, "%d", &from)
	}
	points := 720
	if v := q.Get("points"); v != "" {
		fmt.Sscanf(v, "%d", &points)
	}
	if points < 50 || points > 4000 {
		points = 720
	}
	if from >= to || to-from > 400*24*3600*1000 {
		writeErr(w, http.StatusBadRequest, "时间范围非法")
		return
	}
	sms, err := s.db.QuerySamples(from, to, points)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"samples": sms})
}

func (s *Server) handleEnergy(w http.ResponseWriter, r *http.Request) {
	days := 31
	if v := r.URL.Query().Get("days"); v != "" {
		fmt.Sscanf(v, "%d", &days)
	}
	if days < 1 || days > 400 {
		days = 31
	}
	// 对齐到本地日 0 点。
	tn := time.Now()
	from := time.Date(tn.Year(), tn.Month(), tn.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -days+1).UnixMilli()
	ens, err := s.db.EnergyDaily(from, tn.UnixMilli())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if ens == nil {
		ens = []store.DayEnergy{}
	}
	// 电费按各天生效单价计算：改档/跨年只影响之后的账单。
	priceLog := s.db.PriceLog()
	cur := s.app.Config()
	curPrice := cur.EffectivePrice(tn)
	todayStr := tn.Format("2006-01-02")
	for i := range ens {
		// 进行中的"今天"用当前价；已成历史的整天用当天零点生效价。
		if ens[i].Day == todayStr {
			ens[i].Cost = ens[i].KWh * curPrice
		} else {
			ens[i].Cost = ens[i].KWh * store.PriceAt(priceLog, ens[i].Start)
		}
	}
	tier := cur.ElectricityTier
	if tier >= 1 && cur.ElectricityTierYear != 0 && cur.ElectricityTierYear != tn.Year() {
		tier = 1
	}
	writeJSON(w, 200, map[string]any{
		"days": ens,
		"price": curPrice,
		"tier":  tier,
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		fmt.Sscanf(v, "%d", &limit)
	}
	if limit < 1 || limit > 1000 {
		limit = 100
	}
	evs, err := s.db.QueryEvents(q.Get("level"), q.Get("kind"), limit, 0)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"events": evs})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.app.Config())
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	overlay, err := decode[map[string]any](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	// 以当前配置为底，仅覆盖提交的字段，避免缺字段破坏安全默认值。
	cur := s.app.Config()
	// 档位语义：选择 1-3 档 = 采用档位单价并记录年度；
	// 只改电价数字 = 切回自定义档。
	if tv, ok := overlay["electricityTier"]; ok {
		if tier, ok2 := tv.(float64); ok2 && tier >= 1 && tier <= 3 {
			overlay["electricityPrice"] = cfg.TierPrices[int(tier)]
			overlay["electricityTierYear"] = time.Now().Year()
		} else {
			overlay["electricityTier"] = 0
		}
	}
	if _, ok := overlay["electricityPrice"]; ok {
		if _, ok2 := overlay["electricityTier"]; !ok2 {
			overlay["electricityTier"] = 0
		}
	}
	merged := mergeJSON(mustObj(cur), overlay)
	b, _ := json.Marshal(merged)
	var parsed = cur
	if err := json.Unmarshal(b, &parsed); err != nil {
		writeErr(w, http.StatusBadRequest, "配置格式错误: "+err.Error())
		return
	}
	if err := s.app.UpdateConfig(parsed); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// 电价发生变化：追加价签日志（新价从现在起算，历史不追溯）。
	now := time.Now()
	if newP := parsed.EffectivePrice(now); newP != cur.EffectivePrice(now) {
		if s.db != nil {
			s.db.PriceAppend(now.UnixMilli(), newP)
		}
	}
	writeJSON(w, 200, s.app.Config())
}

func (s *Server) handleMode(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct{ Mode model.Mode }](r)
	if err != nil || !in.Mode.Valid() {
		writeErr(w, http.StatusBadRequest, "模式非法")
		return
	}
	if err := s.app.SetMode(in.Mode); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleTakeover(w http.ResponseWriter, r *http.Request) {
	if err := s.app.ConfirmTakeover(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// manualMinutes 把请求里的 minutes 换算成 cmdManual 的入参：
// 省略 → -1（默认时长）；显式 0 → 0（不限时）。老客户端不传这个字段，行为不变。
func manualMinutes(m *int) int {
	if m == nil {
		return -1
	}
	return *m
}

func (s *Server) handleManual(w http.ResponseWriter, r *http.Request) {
	in, err := decode[struct {
		Pct     int `json:"pct"`
		Minutes *int `json:"minutes"`
	}](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := s.app.SetManual(in.Pct, manualMinutes(in.Minutes)); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAckProtect(w http.ResponseWriter, r *http.Request) {
	if err := s.app.AckProtection(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleAuditRun(w http.ResponseWriter, r *http.Request) {
	if err := s.app.RunAudit(); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, 202, map[string]bool{"started": true})
}

func (s *Server) handleSimGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"demo": true})
}

func (s *Server) handleSimSet(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusBadRequest, "演示场景仅由后端 --demo 参数控制")
}

// ---- 静态资源 ----

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "接口不存在")
		return
	}
	if s.static == "" {
		writeErr(w, http.StatusServiceUnavailable, "未配置静态资源目录")
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p == "" {
		p = "index.html"
	}
	// 缓存策略：入口页必须每次回源（fnOS 桌面 iframe 的 webview
	// 启发式缓存会天级持有旧 index.html，升级后界面不更新）；
	// assets/ 内文件名带内容哈希，可安全长缓存。
	if p == "index.html" || !strings.Contains(p, ".") {
		w.Header().Set("Cache-Control", "no-cache")
	} else if strings.HasPrefix(p, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	full := filepath.Join(s.static, filepath.FromSlash(p))
	if st, err := os.Stat(full); err != nil || st.IsDir() {
		// SPA 回退：非资源路径返回 index.html。
		if !strings.Contains(p, ".") {
			http.ServeFile(w, r, filepath.Join(s.static, "index.html"))
			return
		}
		writeErr(w, http.StatusNotFound, "资源不存在")
		return
	}
	http.ServeFile(w, r, full)
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func mustObj(v any) map[string]any {
	m := map[string]any{}
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, &m)
	return m
}

// mergeJSON 递归合并：base 之上覆盖 overlay 的键。
func mergeJSON(base, overlay map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range overlay {
		if bm, ok := out[k].(map[string]any); ok {
			if om, ok := v.(map[string]any); ok {
				out[k] = mergeJSON(bm, om)
				continue
			}
		}
		out[k] = v
	}
	return out
}

var _ = model.LevelInfo
