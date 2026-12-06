// Package sensitiveword 敏感词检测：用户输入命中即拦截。
//
// 底座是 kirklin/go-swd（AC 自动机 + 内置 1.6 万条分类词库），
// 本包是领域适配层：开关（enabled 经配置中心持久化，运行时切换即时生效）
// 与自定义词库（sensitive-words.txt 一行一词，# 注释，mtime 变更热加载）。
package sensitiveword

import (
	"bufio"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	swd "github.com/kirklin/go-swd"
)

// Service 是敏感词检测的应用服务。
// 并发安全：开关与引擎指针都走 atomic；热加载在 mutex 内构造完整新引擎后
// 一次原子替换，Check 读到的永远是完整词库（旧的或新的），没有中间态。
type Service struct {
	enabled    atomic.Bool
	engine     atomic.Pointer[swd.Engine]
	customPath string // 自定义词库路径（可不存在；存在则加载并热更新）

	mu          sync.Mutex // 串行化热加载，避免并发 reload 互相覆盖
	customMtime time.Time  // 上次加载的 mtime（零值 = 尚未加载过）
	customSize  int64

	// 下面两个探针只供并发契约测试注入交错点，生产恒为 nil。
	// 赋值必须发生在相关 goroutine 启动之前。
	checkProbe func() // Check 越过 reloadCustom、读引擎之前
	swapProbe  func() // 新引擎构造完成、原子替换之前
}

// New 创建检测服务。customPath 为用户自定义词库路径，传空表示只用内置词库。
// 自定义词在首次 Check 时加载（mtime 判定），不阻塞构造。
func New(customPath string) (*Service, error) {
	engine, err := swd.New()
	if err != nil {
		return nil, err
	}
	slog.Info("sensitiveword: builtin dict loaded", "words", engine.Len())
	s := &Service{customPath: customPath}
	s.engine.Store(engine)
	return s, nil
}

// SetEnabled 切换检测开关（即时生效，不重建自动机）。
func (s *Service) SetEnabled(on bool) { s.enabled.Store(on) }

// Enabled 返回当前开关状态。
func (s *Service) Enabled() bool { return s.enabled.Load() }

// Check 返回文本的检测结论。关闭时恒不命中。
// 每次检测前检查自定义词库 mtime，变更即热加载。
func (s *Service) Check(text string) swd.Result {
	if !s.enabled.Load() || text == "" {
		return swd.Result{}
	}
	s.reloadCustom()
	if s.checkProbe != nil {
		s.checkProbe()
	}
	return s.engine.Load().Check(text)
}

// reloadCustom 检查自定义词库文件并按 mtime/size 变更热加载。
//
// 关键：先在临时引擎上构造「内置词库 + 新自定义词」的完整自动机，
// 构造完成后一次原子替换。旧方案是先 RemoveWords 再 AddLabeledWords，
// 两次 rebuild 之间会暴露「旧词已删、新词未加」的残缺快照，并发 Check
// 会读到它并漏检；整体替换让 Check 只可能看到完整的旧词库或新词库。
func (s *Service) reloadCustom() {
	if s.customPath == "" {
		return
	}
	fi, err := os.Stat(s.customPath)
	if err != nil {
		return // 文件不存在：保持当前词库
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.customMtime.IsZero() && fi.ModTime().Equal(s.customMtime) && fi.Size() == s.customSize {
		return
	}
	words, err := readWords(s.customPath)
	if err != nil {
		slog.Warn("sensitiveword: custom dict reload failed", "err", err)
		return
	}
	labeled := make(map[string]swd.Label, len(words))
	for _, w := range words {
		labeled[w] = swd.Customized // 自定义标签：Custom 分类、高风险、置信 100
	}
	// swd.New 内部把内置词库与 labeled 一起构建，只 rebuild 一次；
	// 新引擎构造期间对外完全不可见，失败则保留旧引擎。
	next, err := swd.New(swd.WithLabeledWords(labeled))
	if err != nil {
		slog.Warn("sensitiveword: custom dict rebuild failed", "err", err)
		return
	}
	if s.swapProbe != nil {
		s.swapProbe()
	}
	s.engine.Store(next)
	s.customMtime, s.customSize = fi.ModTime(), fi.Size()
	slog.Info("sensitiveword: custom dict loaded", "words", len(words), "path", s.customPath)
}

// readWords 读取自定义词库：一行一词，# 注释与空行跳过。
func readWords(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var words []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		words = append(words, line)
	}
	return words, scanner.Err()
}
