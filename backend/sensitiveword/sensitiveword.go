package sensitiveword

import (
	"bufio"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	logkit "desktop-agent/backend/logger"
	swd "github.com/kirklin/go-swd"
)

// Service 是敏感词检测的应用服务。
// 并发安全：开关与引擎指针都走 atomic，引擎懒加载与热加载在 mutex 内
// 构造完整新引擎后一次原子替换，Check 读到的永远是完整词库（旧的或新的），
// 没有中间态。
type Service struct {
	log        *slog.Logger // 注入日志器
	enabled    atomic.Bool
	engine     atomic.Pointer[swd.Engine]
	customPath string // 自定义词库路径（可不存在，存在则加载并热更新）

	mu          sync.Mutex // 串行化懒加载与热加载，避免并发构建互相覆盖
	customMtime time.Time  // 上次加载的 mtime（零值 = 尚未加载过）
	customSize  int64
}

// maxCustomWordRunes 是 go-swd 单条词的最大长度（超出会拒绝整份词库）。
const maxCustomWordRunes = 255

// New 创建检测服务。customPath 为用户自定义词库路径，传空表示只用内置词库。
// 内置与自定义词库都不在构造时加载：首次启用或检测时才构建自动机，
// 关闭状态下不占用内存与启动时间。
func New(customPath string, loggers ...*slog.Logger) *Service {
	return &Service{log: logkit.Or(loggers...), customPath: customPath}
}

// logger 返回注入的日志器；未注入时回退默认日志器。
func (s *Service) logger() *slog.Logger { return logkit.Or(s.log) }

// SetEnabled 切换检测开关（即时生效）。首次启用时按需加载词库；
// 关闭只切开关，不释放已加载的引擎以便再次启用立即生效。
func (s *Service) SetEnabled(on bool) {
	s.enabled.Store(on)
	if on && s.engine.Load() == nil {
		if err := s.ensureEngine(); err != nil {
			s.logger().Warn("sensitiveword: lazy load failed, detection degraded", "err", err)
		}
	}
}

// Check 返回文本的检测结论。关闭时恒不命中。
// 每次检测前检查自定义词库 mtime，变更即热加载。
func (s *Service) Check(text string) swd.Result {
	if !s.enabled.Load() || text == "" {
		return swd.Result{}
	}
	if s.engine.Load() == nil {
		if err := s.ensureEngine(); err != nil {
			s.logger().Warn("sensitiveword: lazy load failed, detection degraded", "err", err)
			return swd.Result{}
		}
	}
	s.reloadCustom()
	if fn := checkProbe.Load(); fn != nil {
		(*fn)()
	}
	engine := s.engine.Load()
	if engine == nil {
		return swd.Result{}
	}
	return engine.Check(text)
}

// ensureEngine 首次启用/检测时构建词库。若自定义词库已存在，一次构建
// 「内置 + 自定义」完整自动机并记录 mtime/size，避免启动后重复 rebuild。
func (s *Service) ensureEngine() error {
	if s.engine.Load() != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engine.Load() != nil {
		return nil
	}
	if s.customPath != "" {
		if fi, err := os.Stat(s.customPath); err == nil {
			words, rerr := readWords(s.customPath)
			if rerr == nil {
				words, dropped := validCustomWords(words)
				if dropped > 0 {
					s.logger().Warn("sensitiveword: skipped overlong custom words",
						"count", dropped, "maxRunes", maxCustomWordRunes, "path", s.customPath)
				}
				next, nerr := buildEngine(words)
				if nerr != nil {
					// 自定义词库导致自动机构建失败时回退纯内置词库：
					// 检测降级为内置词库，而不是完全失效（fail-closed）。
					s.logger().Warn("sensitiveword: builtin+custom dict load failed, falling back to builtin", "err", nerr)
					next, nerr = buildEngine(nil)
				}
				if nerr != nil {
					return nerr
				}
				s.engine.Store(next)
				s.customMtime, s.customSize = fi.ModTime(), fi.Size()
				s.logger().Info("sensitiveword: dict loaded lazily", "words", len(words), "path", s.customPath)
				return nil
			}
			s.logger().Warn("sensitiveword: custom dict load failed", "err", rerr)
		}
	}
	next, err := buildEngine(nil)
	if err != nil {
		return err
	}
	s.engine.Store(next)
	s.logger().Info("sensitiveword: builtin dict loaded lazily", "words", next.Len())
	return nil
}

// reloadCustom 检查自定义词库文件并按 mtime/size 变更热加载。
// 先在临时引擎上构造「内置词库 + 新自定义词」的完整自动机，构造完成后一次原子替换。
// 整体替换让 Check 只可能看到完整的旧词库或新词库，不会读到「旧词已删、新词未加」的残缺快照。
func (s *Service) reloadCustom() {
	if s.customPath == "" {
		return
	}
	fi, err := os.Stat(s.customPath)
	if err != nil {
		return // 文件不存在，保持当前词库。
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.customMtime.IsZero() && fi.ModTime().Equal(s.customMtime) && fi.Size() == s.customSize {
		return
	}
	words, err := readWords(s.customPath)
	if err != nil {
		s.logger().Warn("sensitiveword: custom dict reload failed", "err", err)
		return
	}
	words, dropped := validCustomWords(words)
	if dropped > 0 {
		s.logger().Warn("sensitiveword: skipped overlong custom words",
			"count", dropped, "maxRunes", maxCustomWordRunes, "path", s.customPath)
	}
	// swd.New 内部把内置词库与 labeled 一起构建，只 rebuild 一次，新引擎构造期间对外完全不可见，失败则保留旧引擎。
	next, err := buildEngine(words)
	if err != nil {
		s.logger().Warn("sensitiveword: custom dict rebuild failed", "err", err)
		return
	}
	if fn := swapProbe.Load(); fn != nil {
		(*fn)()
	}
	s.engine.Store(next)
	s.customMtime, s.customSize = fi.ModTime(), fi.Size()
	s.logger().Info("sensitiveword: custom dict loaded", "words", len(words), "path", s.customPath)
}

// buildEngine 构建自动机：words 为空时只加载内置词库。
func buildEngine(words []string) (*swd.Engine, error) {
	if len(words) == 0 {
		return swd.New()
	}
	return swd.New(swd.WithLabeledWords(labelWords(words)))
}

// validCustomWords 过滤超长词（go-swd 单条上限 255 rune，单条超长会拒绝整份词库），
// 返回有效词与丢弃数量。
func validCustomWords(words []string) (valid []string, dropped int) {
	valid = make([]string, 0, len(words))
	for _, w := range words {
		if utf8.RuneCountInString(w) > maxCustomWordRunes {
			dropped++
			continue
		}
		valid = append(valid, w)
	}
	return valid, dropped
}

// labelWords 把自定义词映射为 go-swd 自定义标签（Custom 分类、高风险、置信 100）。
func labelWords(words []string) map[string]swd.Label {
	labeled := make(map[string]swd.Label, len(words))
	for _, w := range words {
		labeled[w] = swd.Customized
	}
	return labeled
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
