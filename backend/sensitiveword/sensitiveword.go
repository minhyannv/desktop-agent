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
// 并发安全：开关走 atomic，自定义词库热加载在互斥锁内。
type Service struct {
	enabled    atomic.Bool
	engine     *swd.Engine
	customPath string // 自定义词库路径（可不存在；存在则加载并热更新）

	mu          sync.Mutex // 自定义词库热加载互斥
	customMtime time.Time  // 上次加载的 mtime（零值 = 尚未加载过）
	customSize  int64
	customWords []string // 已加载的自定义词（变更时整体替换）
}

// New 创建检测服务。customPath 为用户自定义词库路径，传空表示只用内置词库。
func New(customPath string) (*Service, error) {
	engine, err := swd.New()
	if err != nil {
		return nil, err
	}
	slog.Info("sensitiveword: builtin dict loaded", "words", engine.Len())
	return &Service{engine: engine, customPath: customPath}, nil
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
	return s.engine.Check(text)
}

// reloadCustom 检查自定义词库文件并按 mtime/size 变更热加载：
// 旧词整体移除、新词整体加入（每次 Add/Remove 各重建一次自动机）。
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
	if len(s.customWords) > 0 {
		if err := s.engine.RemoveWords(s.customWords); err != nil {
			slog.Warn("sensitiveword: custom dict remove failed", "err", err)
		}
	}
	if len(words) > 0 {
		add := make(map[string]swd.Label, len(words))
		for _, w := range words {
			add[w] = swd.Customized // 自定义标签：Custom 分类、高风险、置信 100
		}
		if err := s.engine.AddLabeledWords(add); err != nil {
			slog.Warn("sensitiveword: custom dict add failed", "err", err)
		}
	}
	s.customWords, s.customMtime, s.customSize = words, fi.ModTime(), fi.Size()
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
