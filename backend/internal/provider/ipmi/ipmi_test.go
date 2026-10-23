package ipmi

import (
	"testing"

	"fengheng/internal/guardproto"
	"fengheng/internal/model"
)

// 真实 R730xd `ipmitool -c sdr` 输出样例（节选，含异常行）。
const sdrSample = `Fan1                   , 4800,  RPM,         ok
Fan2                   , 4800,  RPM,         ok
Fan3                   , 4704,  RPM,         ok
Fan4                   , 4800,  RPM,         ok
Fan5                   , 4800,  RPM,         ok
Fan6                   , 4800,  RPM,         ok
Inlet Temp             , 24,    degrees C,   ok
CPU1 Temp              , 45,    degrees C,   ok
CPU2 Temp              , 44,    degrees C,   ok
Exhaust Temp           , 38,    degrees C,   ok
System Level           , 0,     discrete,    ok
Fan7                   , 0,     RPM,         ns
PS1 Status             , 0x01,  discrete,    ok
Pwr Consumption        , 231,  Watts,       ok
`

func parseSDR(t *testing.T, raw string) *guardproto.IPMISensorData {
	t.Helper()
	d := &guardproto.IPMISensorData{Sensors: nil, Raw: raw}
	for _, line := range splitLines(raw) {
		f := splitCSV(line)
		if len(f) < 4 {
			continue
		}
		d.Sensors = append(d.Sensors, guardproto.IPMISensor{
			Name: trim(f[0]), Value: trim(f[1]), Unit: trim(f[2]), Status: trim(f[3]),
		})
	}
	return d
}

func TestExtractFans(t *testing.T) {
	d := parseSDR(t, sdrSample)
	fans := ExtractFans(d)
	if len(fans) != 7 { // Fan1-6 + Fan7(ns)
		t.Fatalf("应提取 7 路风扇，实际 %d", len(fans))
	}
	okCount := 0
	for _, f := range fans {
		if f.State == model.StateOK && f.RPM >= 4700 {
			okCount++
		}
	}
	if okCount != 6 {
		t.Fatalf("6 路正常风扇，实际 %d", okCount)
	}
	nsFound := false
	for _, f := range fans {
		if f.Name == "Fan7" && f.State == model.StateFail {
			nsFound = true
		}
	}
	if !nsFound {
		t.Error("ns 状态风扇应标记为 fail 而非 0 RPM 正常")
	}
}

func TestExtractTemp(t *testing.T) {
	d := parseSDR(t, sdrSample)
	if r, ok := ExtractTemp(d, "Inlet Temp"); !ok || r.State != model.StateOK || r.Value != 24 {
		t.Errorf("Inlet Temp 提取错误: %+v ok=%v", r, ok)
	}
	if r, ok := ExtractTemp(d, "CPU1 Temp"); !ok || r.Value != 45 {
		t.Errorf("CPU1 Temp: %+v", r)
	}
	if _, ok := ExtractTemp(d, "Nonexist"); ok {
		t.Error("不存在的传感器应返回 false")
	}
}

func TestClientSetFanValidation(t *testing.T) {
	c := &Client{bin: "/nonexistent/ipmitool"}
	if err := c.SetFanPct(nil, 101); err == nil {
		t.Error("101% 必须被拒绝")
	}
	if err := c.SetFanPct(nil, -1); err == nil {
		t.Error("-1 必须被拒绝")
	}
}

// 以下辅助函数与实现保持同一解析约定。
func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func splitCSV(line string) []string {
	var out []string
	start := 0
	for i := 0; i < len(line); i++ {
		if line[i] == ',' {
			out = append(out, line[start:i])
			start = i + 1
		}
	}
	out = append(out, line[start:])
	return out
}

func trim(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\r') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func TestExtractPower(t *testing.T) {
	d := parseSDR(t, sdrSample)
	if p, ok := ExtractPower(d); !ok || p != 231 {
		t.Errorf("Pwr Consumption 提取错误: %v %v", p, ok)
	}
	if _, ok := ExtractPower(&guardproto.IPMISensorData{}); ok {
		t.Error("无功率传感器应返回 false")
	}
}
