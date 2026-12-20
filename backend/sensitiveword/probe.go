package sensitiveword

import "sync/atomic"

// 并发契约测试的注入点（固定交错点）；生产环境恒为 nil。
// 使用原子指针避免测试注入与检测热路径之间产生数据竞争。
var (
	checkProbe atomic.Pointer[func()] // Check 越过 reloadCustom、读引擎之前
	swapProbe  atomic.Pointer[func()] // 新引擎构造完成、原子替换之前
)
