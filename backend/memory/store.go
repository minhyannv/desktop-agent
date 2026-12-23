package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"desktop-agent/backend/fileutil"
	logkit "desktop-agent/backend/logger"

	_ "modernc.org/sqlite"
)

// queryer 是 *sql.DB 与 *sql.Tx 共有的只读查询面，供单事务内复用查询逻辑。
type queryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// store 是记忆的 SQLite 存储：memories 表存记忆本体，postings 表是自建倒排索引。
// database/sql 连接池本身线程安全，WAL + busy_timeout 让并发读写不互相阻塞。
type store struct {
	db  *sql.DB
	log *slog.Logger
	// writeMu 串行化进程内写事务：SQLite 的读事务升级为写事务时不会等待
	// busy_timeout，并发 Save 先读后写会直接报 SQLITE_BUSY；串行化同时保证
	// 条数上限判定与插入原子。读操作走 WAL 快照，不受此锁阻塞。
	writeMu sync.Mutex
}

func (s *store) logger() *slog.Logger { return logkit.Or(s.log) }

// schema：memories 是记忆本体，标题即主键（NOCASE：ASCII 字母大小写不敏感，
// "My Pref" 与 "my pref" 是同一条记忆），postings 是倒排索引
// （(term, title) 联合主键，title 侧加索引方便按记忆删除）。
// doc_len 缓存每条记忆的总词项数（Σtf，含重复词条），是 BM25
// 长度归一化要的文档长度 |D|——不是去重后的词条种类数。
const schema = `
CREATE TABLE IF NOT EXISTS memories (
	title       TEXT PRIMARY KEY COLLATE NOCASE,
	body        TEXT NOT NULL DEFAULT '',
	doc_len     INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS postings (
	term  TEXT NOT NULL,
	title TEXT NOT NULL COLLATE NOCASE,
	tf    INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (term, title)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_postings_mem ON postings(title);`

// openStore 打开记忆库并建表。目录不存在时先建（数据目录可能首次运行）。
func openStore(dbPath string, loggers ...*slog.Logger) (*store, error) {
	if err := mkdirParent(dbPath); err != nil {
		return nil, err
	}
	// WAL 让后台写与主回合读并发不阻塞，busy_timeout 容忍短暂锁竞争。
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开记忆库失败: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化记忆库失败: %w", err)
	}
	return &store{db: db, log: logkit.Or(loggers...)}, nil
}

// save upsert 一条记忆并重建其倒排索引，单事务保证本体与索引一致。
// 同标题覆盖时保留 created_at，标题写法取最新一次（大小写差异也覆盖），保证本体与索引中的标题文本一致。
// updatedAt<=0 时使用当前时间；maxEntries>0 时新建达到总条数上限返回 ErrLimitReached（覆盖不受限）。
func (s *store) save(title, body string, updatedAt int64, maxEntries int) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tokens := Tokenize(title + "\n" + body)
	docLen := 0
	for _, tf := range tokens {
		docLen += tf
	}
	now := time.Now().Unix()
	if updatedAt <= 0 {
		updatedAt = now
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // 已提交后是空操作。
	if maxEntries > 0 {
		// 在事务内判定是否新建：并发写不会一起越过上限。
		var exists int
		serr := tx.QueryRow(`SELECT 1 FROM memories WHERE title = ?`, title).Scan(&exists)
		switch {
		case errors.Is(serr, sql.ErrNoRows):
			var count int
			if cerr := tx.QueryRow(`SELECT COUNT(*) FROM memories`).Scan(&count); cerr != nil {
				return cerr
			}
			if count >= maxEntries {
				return ErrLimitReached
			}
		case serr != nil:
			return serr
		}
	}
	if _, err := tx.Exec(`INSERT INTO memories(title, body, doc_len, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(title) DO UPDATE SET
			title = excluded.title,
			body = excluded.body,
			doc_len = excluded.doc_len,
			updated_at = excluded.updated_at`,
		title, body, docLen, now, updatedAt); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM postings WHERE title = ?`, title); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO postings(term, title, tf) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for term, tf := range tokens {
		if _, err := stmt.Exec(term, title, tf); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Delete 按标题删除一条记忆及其倒排项，返回是否确实删掉了条目。
func (s *store) Delete(title string) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() // 已提交后是空操作。
	if _, err := tx.Exec(`DELETE FROM postings WHERE title = ?`, title); err != nil {
		return false, err
	}
	res, err := tx.Exec(`DELETE FROM memories WHERE title = ?`, title)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return n > 0, nil
}

// List 返回全部记忆（最近更新在前）。
func (s *store) List() ([]MemoryEntry, error) {
	rows, err := s.db.Query(`SELECT title, body, updated_at FROM memories
		ORDER BY updated_at DESC, title`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemoryEntry
	for rows.Next() {
		var e MemoryEntry
		if err := rows.Scan(&e.Title, &e.Body, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// summaryChars 是列表摘要截取的字符数上限（SQLite substr 按字符计）。
const summaryChars = 200

// ListSummaries 返回全部记忆的轻量摘要（最近更新在前）：SQL 侧截取正文开头，
// 不把完整正文读进内存。
func (s *store) ListSummaries() ([]MemorySummary, error) {
	rows, err := s.db.Query(`SELECT title, substr(body, 1, ?), updated_at FROM memories
		ORDER BY updated_at DESC, title`, summaryChars)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemorySummary
	for rows.Next() {
		var e MemorySummary
		if err := rows.Scan(&e.Title, &e.Preview, &e.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Titles 返回最近更新的记忆标题（limit<=0 不限条数）。
func (s *store) Titles(limit int) ([]string, error) {
	query := `SELECT title FROM memories ORDER BY updated_at DESC, title`
	args := []any{}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var title string
		if err := rows.Scan(&title); err != nil {
			return nil, err
		}
		out = append(out, title)
	}
	return out, rows.Err()
}

// Get 按标题读取单条记忆。
func (s *store) Get(title string) (MemoryEntry, bool) { return s.get(s.db, title) }

// get 在给定查询面（DB 或事务）上按标题读取单条记忆。
func (s *store) get(q queryer, title string) (MemoryEntry, bool) {
	var e MemoryEntry
	err := q.QueryRow(`SELECT title, body, updated_at FROM memories WHERE title = ?`, title).
		Scan(&e.Title, &e.Body, &e.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MemoryEntry{}, false
	}
	if err != nil {
		s.logger().Warn("memory: get failed", "title", title, "error", err)
		return MemoryEntry{}, false
	}
	return e, true
}

// BM25 参数：k1 控制词频饱和速度，b 控制文档长度归一化的权重。
const (
	bm25K1 = 1.5
	bm25B  = 0.75
)

// 相关性下限：自动注入只求准不求全，命中不足的记忆不注入。
// 单词命中时该词须为完整 ASCII 词（如 zanzibar、nginx）或出现在标题里，
// 中文按二元组切分，正文偶然重合的虚词片段不算相关，主题词通常在标题。
// minRelScore 丢弃得分低于最高分该倍数的记忆，只保留同档次结果。
// 被挡掉的记忆仍列在系统提示索引中，模型可按标题读取。
const minRelScore = 0.5

// rankedTitles 在只读事务内用 BM25 对 terms 检索并排序，返回最多 limit 个标题。
// strict=true 时应用自动注入的相关性过滤（仅供 LoadMemories 使用）；
// strict=false 用于显式搜索，不做门槛过滤，只按相关性降序返回。
// SQLite 侧只按 term 查倒排项（df、tf）与文档长度 doc_len，打分在 Go 内完成：
// idf = ln(1 + (N - df + 0.5) / (df + 0.5))，score = Σ idf · tf·(k1+1) / (tf + k1·(1 - b + b·dl/avgdl))。
func (s *store) rankedTitles(tx *sql.Tx, terms []string, limit int, strict bool) ([]string, error) {
	docs, err := s.docLengths(tx)
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, nil
	}
	N := len(docs)
	var sum int
	for _, dl := range docs {
		sum += dl
	}
	avgdl := float64(sum) / float64(N)
	if avgdl == 0 {
		avgdl = 1 // 全是空文档时防除零
	}

	postingsStmt, err := tx.Prepare(`SELECT title, tf FROM postings WHERE term = ?`)
	if err != nil {
		return nil, err
	}
	defer postingsStmt.Close()
	scores := make(map[string]float64)
	matched := make(map[string]int)       // 每条记忆命中的不同检索词数
	singleTerm := make(map[string]string) // 每条记忆最近命中的检索词
	for _, term := range terms {
		type posting struct {
			title string
			tf    int
		}
		rows, err := postingsStmt.Query(term)
		if err != nil {
			return nil, err
		}
		var ps []posting
		for rows.Next() {
			var p posting
			if err := rows.Scan(&p.title, &p.tf); err != nil {
				rows.Close()
				return nil, err
			}
			ps = append(ps, p)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		if len(ps) == 0 {
			continue
		}
		idf := math.Log(1 + (float64(N-len(ps))+0.5)/(float64(len(ps))+0.5))
		for _, p := range ps {
			tf := float64(p.tf)
			dl := float64(docs[p.title])
			scores[p.title] += idf * tf * (bm25K1 + 1) /
				(tf + bm25K1*(1-bm25B+bm25B*dl/avgdl))
			matched[p.title]++
			singleTerm[p.title] = term // 命中数最终为 1 时，留下的是那唯一的词。
		}
	}
	if strict {
		// 相关性下限过滤。
		var maxScore float64
		for _, sc := range scores {
			if sc > maxScore {
				maxScore = sc
			}
		}
		for title, sc := range scores {
			if sc < minRelScore*maxScore || !singleMatchRelevant(s, tx, title, matched[title], singleTerm[title]) {
				delete(scores, title)
			}
		}
	}
	if len(scores) == 0 {
		return nil, nil
	}
	titles := make([]string, 0, len(scores))
	for title := range scores {
		titles = append(titles, title)
	}
	sort.Slice(titles, func(i, j int) bool {
		if scores[titles[i]] != scores[titles[j]] {
			return scores[titles[i]] > scores[titles[j]]
		}
		return titles[i] < titles[j]
	})
	if len(titles) > limit {
		titles = titles[:limit]
	}
	return titles, nil
}

// Search 用 BM25 对 terms 检索，按相关性降序返回最多 limit 条，低于下限的结果不返回。
// 分数相同按标题升序保证稳定，无命中返回空。供每回合自动注入使用（严格模式）。
func (s *store) Search(terms []string, limit int) ([]MemoryEntry, error) {
	if len(terms) == 0 || limit <= 0 {
		return nil, nil
	}
	// 整个检索包在同一只读事务内：doc_len、postings 与最终正文读取共享同一快照，
	// 并发 Save/Delete 不会让 BM25 打分与返回内容来自不同版本。
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() // 只读事务：回滚即释放快照。
	titles, err := s.rankedTitles(tx, terms, limit, true)
	if err != nil || len(titles) == 0 {
		return nil, err
	}
	out := make([]MemoryEntry, 0, len(titles))
	for _, title := range titles {
		if e, ok := s.get(tx, title); ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// SearchSummaries 用宽松模式（不做相关性门槛过滤）检索，返回按相关性降序的
// 标题、正文摘要与更新时间，供 memory_search 工具与 UI 搜索使用。
func (s *store) SearchSummaries(terms []string, limit int) ([]MemorySummary, error) {
	if len(terms) == 0 || limit <= 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	titles, err := s.rankedTitles(tx, terms, limit, false)
	if err != nil || len(titles) == 0 {
		return nil, err
	}
	out := make([]MemorySummary, 0, len(titles))
	for _, title := range titles {
		var m MemorySummary
		err := tx.QueryRow(`SELECT title, substr(body, 1, ?), updated_at FROM memories WHERE title = ?`,
			summaryChars, title).Scan(&m.Title, &m.Preview, &m.UpdatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// singleMatchRelevant 判定只命中一个检索词的记忆是否相关（规则见 minRelScore 注释）。
func singleMatchRelevant(s *store, q queryer, title string, matched int, term string) bool {
	if matched != 1 {
		return matched > 1
	}
	if isWordToken(term) {
		return true
	}
	e, ok := s.get(q, title)
	return ok && Tokenize(e.Title)[term] > 0
}

// isWordToken 判断检索词是否为完整的 ASCII 字母数字词。
func isWordToken(term string) bool {
	for _, r := range term {
		if !isWordRune(r) {
			return false
		}
	}
	return term != ""
}

// docLengths 返回全部记忆的 标题 → doc_len，供 BM25 计算 N、avgdl 与文档长度。
func (s *store) docLengths(q queryer) (map[string]int, error) {
	rows, err := q.Query(`SELECT title, doc_len FROM memories`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var title string
		var dl int
		if err := rows.Scan(&title, &dl); err != nil {
			return nil, err
		}
		out[title] = dl
	}
	return out, rows.Err()
}

// Close 关闭连接（进程退出时调用）。
func (s *store) Close() error { return s.db.Close() }

// mkdirParent 建父目录（filepath 路径不存在时）。
func mkdirParent(path string) error {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	return fileutil.MkdirAll(dir)
}
