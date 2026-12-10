package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// POST /api/manual 的 minutes：省略 → 默认时长（-1），显式 0 → 不限时（0）。
// 老客户端不传这个字段，行为必须和以前一样。
func TestManualMinutes(t *testing.T) {
	if got := manualMinutes(nil); got != -1 {
		t.Errorf("省略 minutes 应为默认时长(-1)，实际 %d", got)
	}
	for _, c := range []struct{ in, want int }{{0, 0}, {120, 120}, {-5, -5}} {
		v := c.in
		if got := manualMinutes(&v); got != c.want {
			t.Errorf("minutes=%d 应原样传下去(%d)，实际 %d", c.in, c.want, got)
		}
	}

	// 解码层面也分得清“没传”和“传了 0”。
	for _, c := range []struct {
		body string
		want int
	}{{`{"pct":45}`, -1}, {`{"pct":45,"minutes":0}`, 0}, {`{"pct":45,"minutes":120}`, 120}} {
		in, err := decode[struct {
			Pct     int `json:"pct"`
			Minutes *int `json:"minutes"`
		}](httptest.NewRequest("POST", "/api/manual", strings.NewReader(c.body)))
		if err != nil {
			t.Fatalf("%s: %v", c.body, err)
		}
		if got := manualMinutes(in.Minutes); got != c.want {
			t.Errorf("%s 应得到 %d，实际 %d", c.body, c.want, got)
		}
	}
}
