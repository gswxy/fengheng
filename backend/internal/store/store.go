// Package store 是 SQLite 持久层（纯 Go 驱动，无需 CGO）。
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fengheng/internal/model"

	_ "modernc.org/sqlite"
)

// Store 包装数据库句柄。
type Store struct {
	db *sql.DB
}

// Open 打开（必要时创建）数据库。
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS samples (
			t INTEGER PRIMARY KEY,
			cpu1 REAL, cpu2 REAL, gpu REAL, gpu_power REAL, gpu_util REAL,
			inlet REAL, exhaust REAL, disk_max REAL,
			fan_target INTEGER, fan_avg INTEGER,
			fan1 INTEGER, fan2 INTEGER, fan3 INTEGER, fan4 INTEGER,
			fan5 INTEGER, fan6 INTEGER, fan7 INTEGER, fan8 INTEGER
		)`,
		// v1.0.4：整机功耗列（旧库补列，已存在则忽略）。
		`ALTER TABLE samples ADD COLUMN power REAL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			t INTEGER NOT NULL, level TEXT NOT NULL, kind TEXT NOT NULL,
			msg TEXT NOT NULL, detail TEXT DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_events_t ON events(t)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token TEXT PRIMARY KEY, expires INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY, value TEXT NOT NULL
		)`,
	}
	for _, q := range stmts {
		if _, err := s.db.Exec(q); err != nil {
			if strings.Contains(err.Error(), "duplicate column") {
				continue
			}
			return fmt.Errorf("migrate: %w", err)
		}
	}
	return nil
}

// InsertSample 写入一条样本。
func (s *Store) InsertSample(sm model.Sample) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO samples
		(t,cpu1,cpu2,gpu,gpu_power,gpu_util,inlet,exhaust,disk_max,power,fan_target,fan_avg,
		 fan1,fan2,fan3,fan4,fan5,fan6,fan7,fan8)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		sm.T, sm.CPU1, sm.CPU2, sm.GPU, sm.GPUPower, sm.GPUUtil,
		sm.Inlet, sm.Exhaust, sm.DiskMax, sm.PowerW, sm.FanTarget, sm.FanAvgRPM,
		sm.Fans[0], sm.Fans[1], sm.Fans[2], sm.Fans[3],
		sm.Fans[4], sm.Fans[5], sm.Fans[6], sm.Fans[7])
	return err
}

// QuerySamples 返回 [from,to] 区间样本，超过 maxPoints 时按桶降采样
// （温度/功耗取均值，目标/转速取桶内末值）。
func (s *Store) QuerySamples(from, to int64, maxPoints int) ([]model.Sample, error) {
	if maxPoints <= 10 {
		maxPoints = 10
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM samples WHERE t>=? AND t<=?`, from, to).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT t,cpu1,cpu2,gpu,gpu_power,gpu_util,inlet,exhaust,disk_max,power,
		fan_target,fan_avg,fan1,fan2,fan3,fan4,fan5,fan6,fan7,fan8
		FROM samples WHERE t>=? AND t<=? ORDER BY t`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all []model.Sample
	for rows.Next() {
		var sm model.Sample
		if err := rows.Scan(&sm.T, &sm.CPU1, &sm.CPU2, &sm.GPU, &sm.GPUPower, &sm.GPUUtil,
			&sm.Inlet, &sm.Exhaust, &sm.DiskMax, &sm.PowerW, &sm.FanTarget, &sm.FanAvgRPM,
			&sm.Fans[0], &sm.Fans[1], &sm.Fans[2], &sm.Fans[3],
			&sm.Fans[4], &sm.Fans[5], &sm.Fans[6], &sm.Fans[7]); err != nil {
			return nil, err
		}
		all = append(all, sm)
	}
	if n <= maxPoints {
		return all, nil
	}
	// 桶降采样。
	bucket := (n + maxPoints - 1) / maxPoints
	var out []model.Sample
	for i := 0; i < len(all); i += bucket {
		end := i + bucket
		if end > len(all) {
			end = len(all)
		}
		b := all[i:end]
		var agg model.Sample
		cnt := float64(len(b))
		agg.T = b[0].T
		agg.CPU1 = avgN(ns(b, func(x model.Sample) float64 { return x.CPU1 }), cnt)
		agg.CPU2 = avgN(ns(b, func(x model.Sample) float64 { return x.CPU2 }), cnt)
		agg.GPU = avgN(ns(b, func(x model.Sample) float64 { return x.GPU }), cnt)
		agg.GPUPower = avgN(ns(b, func(x model.Sample) float64 { return x.GPUPower }), cnt)
		agg.GPUUtil = avgN(ns(b, func(x model.Sample) float64 { return x.GPUUtil }), cnt)
		agg.Inlet = avgN(ns(b, func(x model.Sample) float64 { return x.Inlet }), cnt)
		agg.Exhaust = avgN(ns(b, func(x model.Sample) float64 { return x.Exhaust }), cnt)
		agg.DiskMax = avgN(ns(b, func(x model.Sample) float64 { return x.DiskMax }), cnt)
		agg.PowerW = avgN(ns(b, func(x model.Sample) float64 { return x.PowerW }), cnt)
		last := b[len(b)-1]
		agg.FanTarget = last.FanTarget
		agg.FanAvgRPM = last.FanAvgRPM
		agg.Fans = last.Fans
		out = append(out, agg)
	}
	return out, nil
}

func ns(b []model.Sample, f func(model.Sample) float64) float64 {
	var s float64
	for _, x := range b {
		s += f(x)
	}
	return s
}

func avgN(sum float64, n float64) float64 {
	if n == 0 {
		return 0
	}
	return sum / n
}

// DayEnergy 是一天的精确用电量（按本地日聚合）。
type DayEnergy struct {
	Day   string  `json:"day"`   // YYYY-MM-DD（NAS 本地时区）
	Start int64   `json:"start"` // 当日起点 unix 毫秒
	KWh   float64 `json:"kwh"`   // 精确积分：Σ 功率 × 30s
	Hours float64 `json:"hours"` // 数据覆盖小时数（用于区分整天/半天）
	Cost  float64 `json:"cost"`  // 电费（按当天生效单价计算）
}

// EnergyDaily 按本地日精确积分用电量。每条样本代表 30 秒窗口，
// energy = power(W) × 30s / 3.6e6 = kWh。partial 天不会虚增。
func (s *Store) EnergyDaily(fromMS, toMS int64) ([]DayEnergy, error) {
	rows, err := s.db.Query(`
		SELECT strftime('%Y-%m-%d', t/1000, 'unixepoch', 'localtime') AS day,
		       MIN(t) AS first_t,
		       SUM(power) * 30.0 / 3600000.0 AS kwh,
		       COUNT(*) * 30.0 / 3600.0 AS hrs
		FROM samples
		WHERE t >= ? AND t <= ? AND power > 0
		GROUP BY day ORDER BY day`, fromMS, toMS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayEnergy
	for rows.Next() {
		var e DayEnergy
		if err := rows.Scan(&e.Day, &e.Start, &e.KWh, &e.Hours); err != nil {
			return nil, err
		}
		// 当日 00:00 本地时间的毫秒值。
		d, _ := time.ParseInLocation("2006-01-02", e.Day, time.Local)
		e.Start = d.UnixMilli()
		out = append(out, e)
	}
	return out, nil
}

// InsertEvent 写入事件并返回 ID。
func (s *Store) InsertEvent(e model.Event) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO events(t,level,kind,msg,detail) VALUES(?,?,?,?,?)`,
		e.T, e.Level, e.Kind, e.Msg, e.Detail)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// QueryEvents 查询事件（level/kind 可为空）。
func (s *Store) QueryEvents(level, kind string, limit int, beforeID int64) ([]model.Event, error) {
	q := `SELECT id,t,level,kind,msg,detail FROM events WHERE 1=1`
	var args []any
	if level != "" {
		q += ` AND level=?`
		args = append(args, level)
	}
	if kind != "" {
		q += ` AND kind=?`
		args = append(args, kind)
	}
	if beforeID > 0 {
		q += ` AND id<?`
		args = append(args, beforeID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Event
	for rows.Next() {
		var e model.Event
		if err := rows.Scan(&e.ID, &e.T, &e.Level, &e.Kind, &e.Msg, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

// Prune 清理过期数据。
func (s *Store) Prune(retentionDays, eventKeep int) error {
	cut := time.Now().AddDate(0, 0, -retentionDays).UnixMilli()
	if _, err := s.db.Exec(`DELETE FROM samples WHERE t<?`, cut); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM events WHERE id NOT IN
		(SELECT id FROM events WHERE level='critical' OR kind='protection')
		AND id <= (SELECT COALESCE(MAX(id),0) FROM events) - ?`, eventKeep); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM sessions WHERE expires<?`, time.Now().UnixMilli()); err != nil {
		return err
	}
	return nil
}

// SaveSession / GetSession / DeleteSession 管理登录会话。
func (s *Store) SaveSession(token string, expires int64) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO sessions(token,expires) VALUES(?,?)`, token, expires)
	return err
}

func (s *Store) GetSession(token string) (int64, bool) {
	var exp int64
	err := s.db.QueryRow(`SELECT expires FROM sessions WHERE token=?`, token).Scan(&exp)
	if err != nil || exp < time.Now().UnixMilli() {
		return 0, false
	}
	return exp, true
}

func (s *Store) DeleteSession(token string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token=?`, token)
	return err
}

// MetaGet / MetaSet 元数据键值。
func (s *Store) MetaGet(key string) (string, bool) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&v)
	return v, err == nil
}

func (s *Store) MetaSet(key, value string) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO meta(key,value) VALUES(?,?)`, key, value)
	return err
}

// ---- 电价日志：按生效时间记录电价，保证改档/跨年不追溯历史账单 ----

// PricePoint 是一次电价生效记录（t 为 unix 毫秒）。
type PricePoint struct {
	T int64   `json:"t"`
	P float64 `json:"p"`
}

// PriceLog 返回按时间升序的电价日志。
func (s *Store) PriceLog() []PricePoint {
	v, ok := s.MetaGet("price_log")
	if !ok || v == "" {
		return nil
	}
	var out []PricePoint
	if json.Unmarshal([]byte(v), &out) != nil {
		return nil
	}
	return out
}

// PriceAppend 追加一条电价生效记录（时间升序保持）。
func (s *Store) PriceAppend(t int64, p float64) {
	log := s.PriceLog()
	// 同一毫秒内重复值不追加。
	if n := len(log); n > 0 && log[n-1].P == p && log[n-1].T == t {
		return
	}
	log = append(log, PricePoint{T: t, P: p})
	if b, err := json.Marshal(log); err == nil {
		_ = s.MetaSet("price_log", string(b))
	}
}

// PriceSeed 用当前生效价初始化日志（仅当日志为空时）。
func (s *Store) PriceSeed(p float64) {
	if len(s.PriceLog()) == 0 {
		s.PriceAppend(0, p)
	}
}

// PriceAt 返回 t 时刻生效的电价（取生效时间 ≤t 的最后一条；早于首条用首条）。
func PriceAt(log []PricePoint, t int64) float64 {
	if len(log) == 0 {
		return 0
	}
	p := log[0].P
	for _, x := range log {
		if x.T <= t {
			p = x.P
		} else {
			break
		}
	}
	return p
}

// MetaDelete 删除元数据键。
func (s *Store) MetaDelete(key string) error {
	_, err := s.db.Exec(`DELETE FROM meta WHERE key=?`, key)
	return err
}

// ClearSessions 清空全部登录会话（清除密码时调用）。
func (s *Store) ClearSessions() error {
	_, err := s.db.Exec(`DELETE FROM sessions`)
	return err
}
