package session

import (
	"os"
	"path/filepath"
	"testing"
)

// 会话日志损坏时按空会话继续，但下一次保存不得覆盖原文件。
func TestCorruptSessionRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	path := filepath.Join(dir, "c1", sessionLogName)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Load("c1")
	if err := s.Save("c1", nil, nil); err == nil {
		t.Error("损坏的会话文件应拒绝覆盖")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{broken\n" {
		t.Errorf("原文件被覆盖: %q", data)
	}
	valid := `{"type":"message","data":{"role":"user","content":"hi"}}` + "\n"
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverSession("c1"); err != nil {
		t.Fatalf("修复后应可恢复: %v", err)
	}
	if err := s.Save("c1", nil, nil); err != nil {
		t.Errorf("恢复后应可正常保存: %v", err)
	}
}

// 旧版 session.json 损坏时同样按空会话继续并禁止覆盖。
func TestCorruptLegacySessionRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	path := filepath.Join(dir, "c1", legacySessionName)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Load("c1")
	if err := s.Save("c1", nil, nil); err == nil {
		t.Error("损坏的旧版会话文件应拒绝覆盖")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{broken" {
		t.Errorf("原文件被覆盖: %q", data)
	}
}

// 会话索引损坏时同样禁止写回（首次读取会缓存空索引，此后写索引会覆盖）。
func TestCorruptIndexRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	s := NewStore(dir)
	path := filepath.Join(dir, "index.json")
	if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.LoadIndex()
	s.UpdateIndex("c1", "标题")
	data, _ := os.ReadFile(path)
	if string(data) != "{bad" {
		t.Errorf("损坏索引被覆盖: %q", data)
	}
	if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverIndex(); err != nil {
		t.Fatalf("修复后应可恢复: %v", err)
	}
	s.UpdateIndex("c1", "标题")
	data, _ = os.ReadFile(path)
	if string(data) == "[]" {
		t.Error("恢复后索引写盘应生效")
	}
}
