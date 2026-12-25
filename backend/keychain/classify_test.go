package keychain

import (
	"testing"
)

func TestClassifyDarwinLookup(t *testing.T) {
	notFound, err := classifyDarwinLookup(44, "")
	if err != nil || !notFound {
		t.Fatalf("exit 44 应判定为条目不存在: notFound=%v err=%v", notFound, err)
	}
	for _, code := range []int{1, 36, 128, -25300} {
		nf, err := classifyDarwinLookup(code, "User interaction is not allowed.")
		if err == nil || nf {
			t.Errorf("exit %d（锁定/拒绝访问）必须返回错误而非空值: nf=%v err=%v", code, nf, err)
		}
	}
}

func TestClassifyLinuxLookup(t *testing.T) {
	nf, err := classifyLinuxLookup(1, "")
	if err != nil || !nf {
		t.Fatalf("无 stderr 的 exit 1 应视为未找到: nf=%v err=%v", nf, err)
	}
	nf, err = classifyLinuxLookup(1, "secret-tool: Cannot autolaunch D-Bus without X11 $DISPLAY")
	if err == nil || nf {
		t.Fatalf("带错误输出的 exit 1 必须报错: nf=%v err=%v", nf, err)
	}
	if nf, err = classifyLinuxLookup(2, "boom"); err == nil || nf {
		t.Fatal("其他非零退出必须报错")
	}
}
