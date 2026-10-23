package nvml

import (
	"context"
	"errors"
	"strings"
	"testing"

	"fengheng/internal/model"
)

func okRunner(out string) Runner {
	return func(ctx context.Context, args ...string) (string, string, error) {
		return out, "", nil
	}
}

func errRunner(out, errS string) Runner {
	return func(ctx context.Context, args ...string) (string, string, error) {
		return out, errS, errors.New("exit status 1")
	}
}

func TestQueryP40(t *testing.T) {
	out := "Tesla P40, 41, 0, 345, 24576, 63.20, 550.127.08\n"
	g, err := Query(context.Background(), okRunner(out))
	if err != nil {
		t.Fatalf("正常查询不应报错: %v", err)
	}
	if g.State != model.StateOK || g.Name != "Tesla P40" || g.TempC != 41 {
		t.Errorf("解析错误: %+v", g)
	}
	if g.PowerW != 63.2 || g.MemTotalMB != 24576 {
		t.Errorf("功耗/显存解析错误: %+v", g)
	}
}

func TestQueryDriverDown(t *testing.T) {
	out := "NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver."
	g, err := Query(context.Background(), errRunner(out, ""))
	if !errors.Is(err, ErrDriverDown) {
		t.Errorf("驱动无响应应归类 ErrDriverDown: %v", err)
	}
	if g.State != model.StateFail {
		t.Errorf("状态应为 fail 而非伪造 0°C: %+v", g)
	}
}

func TestQueryNoDevice(t *testing.T) {
	g, err := Query(context.Background(), errRunner("No devices were found", ""))
	if !errors.Is(err, ErrNoDevice) {
		t.Errorf("应归类 ErrNoDevice: %v", err)
	}
	if g.State != model.StateAbsent {
		t.Errorf("状态应为 absent: %+v", g)
	}
}

func TestQueryGarbage(t *testing.T) {
	g, err := Query(context.Background(), okRunner("weird output"))
	if err == nil || g.State != model.StateFail {
		t.Errorf("异常输出应 fail: %+v err=%v", g, err)
	}
	if g.TempC != 0 || g.State == model.StateOK {
		t.Error("fail 时不得出现看似有效的 0°C 读数")
	}
}

func TestErrorMessagesChineseFriendly(t *testing.T) {
	if !strings.Contains(ErrToolMissing.Error(), "不存在") {
		t.Error("错误信息应为中文")
	}
}
