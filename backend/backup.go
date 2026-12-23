package backend

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"desktop-agent/backend/fileutil"
	"desktop-agent/backend/skill"
)

const (
	backupMaxFiles     = 2000
	backupMaxTotalSize = 50 << 20
	backupMaxFileSize  = 10 << 20
)

type backupManifest struct {
	Version   int    `json:"version"`
	CreatedAt string `json:"createdAt"`
	App       string `json:"app"`
	VersionID string `json:"appVersion"`
}

// sanitizedConfigBytes 读取当前 config.json 并剔除密钥字段（模型 Key、SMTP 密码、
// 联网搜索 Key、插件 userConfig 与 MCP headers/env 值）。
func (s *System) sanitizedConfigBytes() ([]byte, error) {
	raw, err := os.ReadFile(s.cfg.Path())
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	if m, ok := root["model"].(map[string]any); ok {
		if models, ok := m["models"].([]any); ok {
			for _, item := range models {
				if mm, ok := item.(map[string]any); ok {
					mm["apiKey"] = ""
					// 备份不携带钥匙串引用：恢复时无密钥的新模型应被识别并跳过。
					mm["keychain"] = false
					// 自定义请求头常含 Authorization/API Token，导出只保留键名、
					// 清空值；恢复时按同名 Key 继承本机现有值。
					if headers, ok := mm["headers"].(map[string]any); ok {
						for k := range headers {
							headers[k] = ""
						}
					}
				}
			}
		}
	}
	if smtp, ok := root["smtp"].(map[string]any); ok {
		smtp["password"] = ""
	}
	if ws, ok := root["webSearch"].(map[string]any); ok {
		ws["braveApiKey"] = ""
		ws["tavilyApiKey"] = ""
	}
	delete(root, "pluginUserConfig")
	if servers, ok := root["mcpServers"].(map[string]any); ok {
		for _, item := range servers {
			sc, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if headers, ok := sc["headers"].(map[string]any); ok {
				for k := range headers {
					headers[k] = ""
				}
			}
			// env 落盘形态是 []string（KEY=VALUE），仅清空值、保留键名。
			if env, ok := sc["env"].([]any); ok {
				for i, raw := range env {
					str, ok := raw.(string)
					if !ok {
						continue
					}
					if idx := strings.Index(str, "="); idx >= 0 {
						env[i] = str[:idx] + "="
					} else {
						env[i] = str + "="
					}
				}
			}
		}
	}
	return json.MarshalIndent(root, "", "  ")
}

// ExportBackup 把配置（剔除密钥）、技能、自定义命令、记忆与定时任务打包为 zip。
func (s *System) ExportBackup(path string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("未指定备份路径")
	}
	cfgBytes, err := s.sanitizedConfigBytes()
	if err != nil {
		return fmt.Errorf("读取配置失败：%w", err)
	}
	dir := filepath.Dir(path)
	if err := fileutil.MkdirAll(dir); err != nil {
		return fmt.Errorf("创建备份目录失败：%w", err)
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建备份文件失败：%w", err)
	}
	tmpPath := f.Name()
	defer func() {
		_ = f.Close()
		_ = os.Remove(tmpPath)
	}()
	zw := zip.NewWriter(f)
	add := func(name string, data []byte) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	manifest, _ := json.MarshalIndent(backupManifest{
		Version: 1, CreatedAt: time.Now().Format(time.RFC3339), App: "desktop-agent", VersionID: Version,
	}, "", "  ")
	if err := add("manifest.json", manifest); err != nil {
		return err
	}
	if err := add("config.json", cfgBytes); err != nil {
		return err
	}
	// 记忆
	type backupMemoryEntry struct {
		Title     string `json:"title"`
		Body      string `json:"body"`
		UpdatedAt int64  `json:"updatedAt,omitempty"`
	}
	entries := s.memory.ListEntries()
	memEntries := make([]backupMemoryEntry, 0, len(entries))
	for _, e := range entries {
		memEntries = append(memEntries, backupMemoryEntry{Title: e.Title, Body: e.Body, UpdatedAt: e.UpdatedAt})
	}
	memBytes, _ := json.MarshalIndent(memEntries, "", "  ")
	if err := add("memory.json", memBytes); err != nil {
		return err
	}
	// 技能与命令目录
	addDir := func(root, prefix string) error {
		if root == "" {
			return nil
		}
		return filepath.Walk(root, func(p string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			if info.IsDir() || !info.Mode().IsRegular() {
				return nil
			}
			if info.Size() > backupMaxFileSize {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return nil
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			return add(prefix+"/"+filepath.ToSlash(rel), data)
		})
	}
	if err := addDir(filepath.Join(s.dataDir, "skills"), "skills"); err != nil {
		return err
	}
	if err := addDir(filepath.Join(s.dataDir, "commands"), "commands"); err != nil {
		return err
	}
	// 定时任务定义
	if data, err := os.ReadFile(filepath.Join(s.dataDir, ".scheduled_tasks.json")); err == nil {
		if err := add("scheduled_tasks.json", data); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(fileutil.FilePerm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("写入备份文件失败：%w", err)
	}
	s.logger().Info("backup exported", "path", path)
	return nil
}

// readBackupZip 校验并读取备份包（限制文件数、单文件与总大小，拒绝越界路径）。
func readBackupZip(path string) (map[string][]byte, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("打开备份失败：%w", err)
	}
	defer zr.Close()
	if len(zr.File) > backupMaxFiles {
		return nil, fmt.Errorf("备份文件数超过上限 %d", backupMaxFiles)
	}
	out := make(map[string][]byte, len(zr.File))
	var total int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := filepath.ToSlash(f.Name)
		if strings.HasPrefix(name, "/") || strings.Contains(name, "../") || name == ".." ||
			strings.Contains(name, "\\") || filepath.VolumeName(name) != "" {
			return nil, fmt.Errorf("备份包含非法路径：%s", f.Name)
		}
		if f.UncompressedSize64 > backupMaxFileSize {
			return nil, fmt.Errorf("备份内文件过大：%s", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, backupMaxFileSize+1))
		rc.Close()
		if err != nil {
			return nil, err
		}
		if len(data) > backupMaxFileSize {
			return nil, fmt.Errorf("备份内文件过大：%s", name)
		}
		total += int64(len(data))
		if total > backupMaxTotalSize {
			return nil, fmt.Errorf("备份总大小超过上限")
		}
		out[name] = data
	}
	return out, nil
}

// ImportBackup 导入备份：合并配置（保留本机密钥）、导入记忆/命令/技能并重载定时任务。
func (s *System) ImportBackup(path string) error {
	files, err := readBackupZip(path)
	if err != nil {
		return err
	}
	manifestRaw, ok := files["manifest.json"]
	if !ok {
		return fmt.Errorf("不是有效的 desktop-agent 备份：缺少 manifest.json")
	}
	var manifest backupManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil || manifest.App != "desktop-agent" {
		return fmt.Errorf("备份清单无效")
	}
	// 1. 配置
	if cfgRaw, ok := files["config.json"]; ok {
		if err := s.cfg.ApplyBackup(cfgRaw); err != nil {
			return err
		}
		if s.agent != nil {
			s.agent.ApplyConfig()
		}
	}
	// 2. 记忆（合并语义：逐条覆盖同标题，不删除库中已有但备份里没有的记忆；
	// 保留备份中的更新时间，旧格式缺该字段时按当前时间写入）
	if memRaw, ok := files["memory.json"]; ok {
		var entries []struct {
			Title     string `json:"title"`
			Body      string `json:"body"`
			UpdatedAt int64  `json:"updatedAt"`
		}
		if err := json.Unmarshal(memRaw, &entries); err != nil {
			return fmt.Errorf("备份中的记忆数据无效：%w", err)
		}
		for _, e := range entries {
			if strings.TrimSpace(e.Title) == "" {
				continue
			}
			var err error
			if e.UpdatedAt > 0 {
				err = s.memory.SaveMemoryAt(e.Title, e.Body, e.UpdatedAt)
			} else {
				err = s.memory.SaveMemory(e.Title, e.Body)
			}
			if err != nil {
				s.logger().Warn("backup: import memory failed", "title", e.Title, "error", err)
			}
		}
	}
	// 3. 命令
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !strings.HasPrefix(name, "commands/") || !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
		srcName := ""
		if s.commands != nil {
			if _, exists := s.commands.Get(base); exists {
				srcName = base
			}
			if err := s.commands.Save(srcName, string(files[name])); err != nil {
				s.logger().Warn("backup: import command failed", "name", name, "error", err)
			}
		}
	}
	// 4. 技能：按目录聚合，先写 SKILL.md（经技能校验），再写资源文件。
	skillFiles := make(map[string]map[string][]byte)
	for _, name := range names {
		if !strings.HasPrefix(name, "skills/") {
			continue
		}
		rest := strings.TrimPrefix(name, "skills/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			continue
		}
		if skillFiles[parts[0]] == nil {
			skillFiles[parts[0]] = make(map[string][]byte)
		}
		skillFiles[parts[0]][parts[1]] = files[name]
	}
	for dirName, entries := range skillFiles {
		md, ok := entries["SKILL.md"]
		if !ok {
			continue
		}
		fm, _, err := skill.ParseSKILLMD(md)
		if err != nil {
			s.logger().Warn("backup: skip invalid skill", "dir", dirName, "error", err)
			continue
		}
		srcName := ""
		if s.skills != nil {
			if _, exists := s.skills.Get(fm.Name); exists {
				srcName = fm.Name
			}
			if err := s.skills.WriteSkill(srcName, string(md)); err != nil {
				s.logger().Warn("backup: import skill failed", "name", fm.Name, "error", err)
				continue
			}
		}
		baseDir := filepath.Join(s.dataDir, "skills", fm.Name)
		for rel, data := range entries {
			if rel == "SKILL.md" {
				continue
			}
			target := filepath.Join(baseDir, filepath.FromSlash(rel))
			relCheck, err := filepath.Rel(baseDir, target)
			if err != nil || strings.HasPrefix(relCheck, "..") {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				continue
			}
			if err := fileutil.WriteFile(target, data); err != nil {
				s.logger().Warn("backup: write skill resource failed", "path", rel, "error", err)
			}
		}
	}
	// 5. 定时任务
	if cronRaw, ok := files["scheduled_tasks.json"]; ok {
		if err := fileutil.WriteFile(filepath.Join(s.dataDir, ".scheduled_tasks.json"), cronRaw); err != nil {
			return fmt.Errorf("写入定时任务失败：%w", err)
		}
		if s.cron != nil {
			if err := s.cron.Reload(); err != nil {
				return fmt.Errorf("重载定时任务失败：%w", err)
			}
		}
	}
	if s.agent != nil {
		s.agent.RefreshContext()
	}
	s.logger().Info("backup imported", "path", path)
	return nil
}
