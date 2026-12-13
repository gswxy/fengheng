package store

import (
	"math"
	"path/filepath"
	"testing"
	"time"

	"fengheng/internal/model"
)

func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开失败: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSampleRoundtrip(t *testing.T) {
	s := openTemp(t)
	now := time.Now().UnixMilli()
	sm := model.Sample{T: now, CPU1: 45.5, CPU2: 44.1, GPU: 52.2, FanTarget: 28, FanAvgRPM: 4900}
	sm.Fans[0] = 4800
	sm.Fans[5] = 4700
	if err := s.InsertSample(sm); err != nil {
		t.Fatal(err)
	}
	got, err := s.QuerySamples(now-1000, now+1000, 100)
	if err != nil || len(got) != 1 {
		t.Fatalf("查询失败: %v len=%d", err, len(got))
	}
	if got[0].CPU1 != 45.5 || got[0].Fans[5] != 4700 || got[0].FanTarget != 28 {
		t.Errorf("回读不一致: %+v", got[0])
	}
}

func TestDecimation(t *testing.T) {
	s := openTemp(t)
	base := time.Now().Add(-time.Hour).UnixMilli()
	for i := 0; i < 360; i++ { // 360 条
		if err := s.InsertSample(model.Sample{T: base + int64(i)*1000, CPU1: float64(i), GPU: 40}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.QuerySamples(base, base+400000, 60) // 请求 ≤60 点
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 61 {
		t.Fatalf("降采样失败: %d 点", len(got))
	}
	// 首桶均值应接近前 6 条均值。
	if got[0].CPU1 > 10 {
		t.Errorf("桶均值错误: %v", got[0].CPU1)
	}
}

func TestEventsAndPrune(t *testing.T) {
	s := openTemp(t)
	for i := 0; i < 50; i++ {
		_, _ = s.InsertEvent(model.Event{T: time.Now().UnixMilli(), Level: model.LevelInfo, Kind: "fan_set", Msg: "x"})
	}
	_, _ = s.InsertEvent(model.Event{T: time.Now().UnixMilli(), Level: model.LevelCritical, Kind: "protection", Msg: "p"})
	if err := s.Prune(400, 10); err != nil {
		t.Fatal(err)
	}
	evs, _ := s.QueryEvents("", "", 1000, 0)
	if len(evs) != 10 { // 最近 10 条（含最新的 critical protection 事件）
		t.Errorf("清理后应剩 10 条，实际 %d", len(evs))
	}
	crit, _ := s.QueryEvents("critical", "", 100, 0)
	if len(crit) != 1 {
		t.Error("critical 事件必须保留")
	}
}

func TestSessions(t *testing.T) {
	s := openTemp(t)
	tok := "abc"
	if err := s.SaveSession(tok, time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.GetSession(tok); !ok {
		t.Error("有效会话应命中")
	}
	if err := s.SaveSession(tok, time.Now().Add(-time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.GetSession(tok); ok {
		t.Error("过期会话应失效")
	}
}

func TestMeta(t *testing.T) {
	s := openTemp(t)
	if _, ok := s.MetaGet("k"); ok {
		t.Fatal("不存在的键")
	}
	_ = s.MetaSet("k", "v")
	if v, ok := s.MetaGet("k"); !ok || v != "v" {
		t.Errorf("meta 回读错误: %s", v)
	}
}

func TestEnergyDaily(t *testing.T) {
	s := openTemp(t)
	// 3 个连续 30s 窗口，400W 恒定 → 0.4*90/3600 = 0.01 kWh。
	base := time.Date(2026, 10, 23, 10, 0, 0, 0, time.Local).UnixMilli()
	for i := 0; i < 3; i++ {
		if err := s.InsertSample(model.Sample{T: base + int64(i)*30000, PowerW: 400}); err != nil {
			t.Fatal(err)
		}
	}
	// 跨一天再放 2 条 500W。
	day2 := time.Date(2026, 10, 24, 8, 0, 0, 0, time.Local).UnixMilli()
	for i := 0; i < 2; i++ {
		_ = s.InsertSample(model.Sample{T: day2 + int64(i)*30000, PowerW: 500})
	}
	ens, err := s.EnergyDaily(base-1, day2+72000)
	if err != nil {
		t.Fatal(err)
	}
	if len(ens) != 2 {
		t.Fatalf("应聚合 2 天: %+v", ens)
	}
	if math.Abs(ens[0].KWh-0.01) > 1e-9 || math.Abs(ens[1].KWh-500.0*60/3.6e6) > 1e-9 {
		t.Errorf("积分错误: %+v", ens)
	}
	if ens[0].Hours < 0.024 || ens[1].Hours > 0.03 {
		t.Errorf("覆盖小时错误: %+v", ens)
	}
}

func TestPriceAt(t *testing.T) {
	log := []PricePoint{{T: 0, P: 0.4556}, {T: 2000, P: 0.7556}}
	if p := PriceAt(log, 1000); p != 0.4556 {
		t.Errorf("1000 时刻应为一档价，实际 %v", p)
	}
	if p := PriceAt(log, 3000); p != 0.7556 {
		t.Errorf("3000 时刻应为三档价，实际 %v", p)
	}
	if p := PriceAt(nil, 1000); p != 0 {
		t.Errorf("空日志应为 0，实际 %v", p)
	}
}
