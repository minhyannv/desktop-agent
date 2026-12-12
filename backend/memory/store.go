package memory

// SQLite 存储层：纯 Go（modernc.org/sqlite，无 CGO）。
// memories 表存记忆本体，postings 表是自建倒排索引（term → mem_id → tf），
// 检索在 Go 内做 BM25 打分，中文按相邻二元组切分，不依赖 FTS5 的逐字匹配。
// 写入口只有 Save / Delete（最终只被 memory_write 工具调用），
// 读入口 Search 供每回合自动注入 prompt。

import (
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"sort"
	"time"

	"desktop-agent/backend/fileutil"

	_ "modernc.org/sqlite"
)

// store 是记忆的 SQLite 存储：memory 表存定义，memory_fts 虚拟表做全文检索。
// database/sql 连接池本身线程安全；WAL + busy_timeout 让 cron 与主回合
// 并发读写不互相阻塞。
type store struct {
	db *sql.DB
}

// schema：memories 是记忆本体（id 即 slug 名，无 .md 后缀），
// postings 是倒排索引（(term, mem_id) 联合主键，mem_id 侧加索引方便按记忆删除）。
// doc_len 缓存每条记忆的总词项数（Σtf，含重复词条），是 BM25
// 长度归一化要的文档长度 |D|——不是去重后的词条种类数。
const schema = `
CREATE TABLE IF NOT EXISTS memories (
	id          TEXT PRIMARY KEY,
	title       TEXT NOT NULL DEFAULT '',
	body        TEXT NOT NULL DEFAULT '',
	doc_len     INTEGER NOT NULL DEFAULT 0,
	created_at  INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS postings (
	term   TEXT NOT NULL,
	mem_id TEXT NOT NULL,
	tf     INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (term, mem_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS idx_postings_mem ON postings(mem_id);`

// openStore 打开记忆库并建表。目录不存在时先建（数据目录可能首次运行）。
// 旧版库（FTS5 的 memory 表）启动时直接丢弃，不做迁移。
func openStore(dbPath string) (*store, error) {
	if err := mkdirParent(dbPath); err != nil {
		return nil, err
	}
	// WAL 让 cron 后台写与主回合读并发不阻塞；busy_timeout 容忍短暂锁竞争。
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开记忆库失败: %w", err)
	}
	if err := dropLegacy(db); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("初始化记忆库失败: %w", err)
	}
	return &store{db: db}, nil
}

// dropLegacy 丢弃旧版 FTS5 记忆库：memory 表、memory_fts 虚表与三个同步触发器。
// 口径是不兼容任何旧格式——旧数据不做迁移，只保证不残留同名对象。
func dropLegacy(db *sql.DB) error {
	var name string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='memory'`).Scan(&name)
	if err == sql.ErrNoRows {
		return nil // 无旧库
	}
	if err != nil {
		return fmt.Errorf("检查旧记忆库失败: %w", err)
	}
	slog.Warn("memory: 发现旧版记忆库，直接丢弃（不迁移）")
	for _, stmt := range []string{
		`DROP TRIGGER IF EXISTS memory_ai`,
		`DROP TRIGGER IF EXISTS memory_ad`,
		`DROP TRIGGER IF EXISTS memory_au`,
		`DROP TABLE IF EXISTS memory_fts`,
		`DROP TABLE IF EXISTS memory`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("清理旧记忆库失败: %w", err)
		}
	}
	return nil
}

// Save upsert 一条记忆并重建其倒排索引，单事务保证本体与索引一致。
// 同 id 覆盖时保留 created_at。索引文本含 id：模型起的名字（slug）
// 常是这条记忆的主题词，body 不复现它时也要能按名检索到。
func (s *store) Save(id, title, body string) error {
	tokens := Tokenize(id + "\n" + title + "\n" + body)
	docLen := 0
	for _, tf := range tokens {
		docLen += tf
	}
	now := time.Now().Unix()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // 已提交后是空操作
	if _, err := tx.Exec(`INSERT INTO memories(id, title, body, doc_len, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			title = excluded.title,
			body = excluded.body,
			doc_len = excluded.doc_len,
			updated_at = excluded.updated_at`,
		id, title, body, docLen, now, now); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM postings WHERE mem_id = ?`, id); err != nil {
		return err
	}
	for term, tf := range tokens {
		if _, err := tx.Exec(`INSERT INTO postings(term, mem_id, tf) VALUES (?, ?, ?)`,
			term, id, tf); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Delete 按 id 删除一条记忆及其倒排项；不存在也返回 nil（幂等）。
func (s *store) Delete(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback() // 已提交后是空操作
	if _, err := tx.Exec(`DELETE FROM postings WHERE mem_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM memories WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// List 返回全部记忆（最近更新在前）。
func (s *store) List() ([]MemoryFile, error) {
	rows, err := s.db.Query(`SELECT id, title, body FROM memories
		ORDER BY updated_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemoryFile
	for rows.Next() {
		var f MemoryFile
		if err := rows.Scan(&f.Filename, &f.Title, &f.Body); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Get 按 id 读取单条记忆。
func (s *store) Get(id string) (MemoryFile, bool) {
	var f MemoryFile
	err := s.db.QueryRow(`SELECT id, title, body FROM memories WHERE id = ?`, id).
		Scan(&f.Filename, &f.Title, &f.Body)
	if err == sql.ErrNoRows {
		return MemoryFile{}, false
	}
	if err != nil {
		slog.Warn("memory: get failed", "id", id, "error", err)
		return MemoryFile{}, false
	}
	return f, true
}

// BM25 参数：k1 控制词频饱和速度，b 控制文档长度归一化的权重。
const (
	bm25K1 = 1.5
	bm25B  = 0.75
)

// Search 用 BM25 对 terms 检索，按相关性降序返回最多 limit 条；
// 分数相同按 id 升序保证结果稳定。无命中返回空（不注入噪音）。
//
// SQLite 侧只按 term 查倒排项（df、tf）和文档长度（token_count），
// 打分在 Go 内完成：
//
//	idf   = ln(1 + (N - df + 0.5) / (df + 0.5))
//	score = Σ idf · tf·(k1+1) / (tf + k1·(1 - b + b·dl/avgdl))
func (s *store) Search(terms []string, limit int) ([]MemoryFile, error) {
	if len(terms) == 0 || limit <= 0 {
		return nil, nil
	}
	docs, err := s.docLengths()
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

	scores := make(map[string]float64)
	for _, term := range terms {
		type posting struct {
			id string
			tf int
		}
		rows, err := s.db.Query(`SELECT mem_id, tf FROM postings WHERE term = ?`, term)
		if err != nil {
			return nil, err
		}
		var ps []posting
		for rows.Next() {
			var p posting
			if err := rows.Scan(&p.id, &p.tf); err != nil {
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
			dl := float64(docs[p.id])
			scores[p.id] += idf * tf * (bm25K1 + 1) /
				(tf + bm25K1*(1-bm25B+bm25B*dl/avgdl))
		}
	}
	if len(scores) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(scores))
	for id := range scores {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if scores[ids[i]] != scores[ids[j]] {
			return scores[ids[i]] > scores[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > limit {
		ids = ids[:limit]
	}
	out := make([]MemoryFile, 0, len(ids))
	for _, id := range ids {
		if f, ok := s.Get(id); ok {
			out = append(out, f)
		}
	}
	return out, nil
}

// docLengths 返回全部记忆的 id → doc_len，供 BM25 计算 N、avgdl 与文档长度。
func (s *store) docLengths() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT id, doc_len FROM memories`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var id string
		var dl int
		if err := rows.Scan(&id, &dl); err != nil {
			return nil, err
		}
		out[id] = dl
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
