package config

import (
	"fmt"
	"strings"
)

// SecretStore 是配置域持有的模型密钥存储端口（由 keychain.Store 实现）。
// 定义消费方接口避免 config 反向依赖具体基础设施包。
type SecretStore interface {
	Get(account string) (string, error)
	Set(account, secret string) error
	Delete(account string) error
	Available() bool
}

func modelKeyAccount(name string) string { return "model:" + name }

// SetSecretStore 注入模型密钥存储并立即回填已标记 Keychain 的模型密钥。
// 注入后 SetModels 保证「密钥写 SecretStore、config.json 只落引用标记」这一不变量。
func (c *Config) SetSecretStore(s SecretStore) {
	if c == nil {
		return
	}
	c.secretsMu.Lock()
	defer c.secretsMu.Unlock()
	c.mu.Lock()
	c.secrets = s
	c.mu.Unlock()
	c.hydrateSecrets(s)
}

// hydrateSecrets 从外部存储回填内存中 Keychain=true 且 APIKey 为空的模型 Key：
// 子进程/系统调用放在锁外执行，最后一次性在锁内回填。
func (c *Config) hydrateSecrets(s SecretStore) {
	if s == nil {
		return
	}
	c.mu.RLock()
	accounts := make(map[int]string)
	for i, m := range c.models {
		if m.Keychain && m.APIKey == "" {
			accounts[i] = modelKeyAccount(m.Name)
		}
	}
	c.mu.RUnlock()
	if len(accounts) == 0 {
		return
	}
	values := make(map[int]string, len(accounts))
	for i, acc := range accounts {
		if key, err := s.Get(acc); err == nil && key != "" {
			values[i] = key
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, key := range values {
		if i < len(c.models) && c.models[i].Keychain && c.models[i].APIKey == "" {
			c.models[i].APIKey = key
		}
	}
}

// setModels 在 Config 内部统一完成模型列表校验、密钥写入 SecretStore 与 config.json 落盘：
//   - 先校验模型列表与降级状态，合法后才产生密钥写入副作用；
//   - 写 SecretStore 失败或写 config.json 失败时，回滚已写密钥并把内存恢复为旧配置；
//   - 只有 config.json 落盘成功后才清理已移除模型的 SecretStore 条目。
func (c *Config) setModels(models []ModelConfig, active string) error {
	clean, wantActive, err := normalizeModels(models, active)
	if err != nil {
		return err
	}

	c.secretsMu.Lock()
	defer c.secretsMu.Unlock()

	c.mu.RLock()
	degraded, reason := c.loadDegraded, c.degradedReason
	secrets := c.secrets
	oldModels := make([]ModelConfig, len(c.models))
	for i, m := range c.models {
		oldModels[i] = cloneModelConfig(m)
	}
	oldActive := c.active
	c.mu.RUnlock()

	if degraded {
		return fmt.Errorf("配置加载失败（%s），已阻止写盘以免覆盖原文件；请修复后重启应用", reason)
	}

	type writtenSecret struct{ account, previous string }
	var written []writtenSecret
	rollbackSecrets := func() {
		if secrets == nil {
			return
		}
		for i := len(written) - 1; i >= 0; i-- {
			if written[i].previous == "" {
				_ = secrets.Delete(written[i].account)
			} else {
				_ = secrets.Set(written[i].account, written[i].previous)
			}
		}
	}

	useSecrets := secrets != nil && secrets.Available()
	oldKeyByName := make(map[string]string, len(oldModels))
	for _, m := range oldModels {
		oldKeyByName[m.Name] = m.APIKey
	}
	for i := range clean {
		key := strings.TrimSpace(clean[i].APIKey)
		if !useSecrets {
			// 无可用密钥存储时不能保留 Keychain=true 标记，否则落盘省略 APIKey 会丢密钥。
			clean[i].Keychain = false
			continue
		}
		if key == "" {
			// 已托管模型未提供新 Key：沿用密钥存储与本进程内已有 Key。
			if clean[i].Keychain {
				clean[i].APIKey = oldKeyByName[clean[i].Name]
			}
			continue
		}
		account := modelKeyAccount(clean[i].Name)
		previous, _ := secrets.Get(account)
		if err := secrets.Set(account, key); err != nil {
			rollbackSecrets()
			return fmt.Errorf("保存模型密钥失败：%w", err)
		}
		written = append(written, writtenSecret{account: account, previous: previous})
		clean[i].Keychain = true
		// 内存保留 APIKey 供运行时使用；save() 落盘时会对 Keychain=true 清空 APIKey。
	}

	c.mu.Lock()
	c.models = clean
	c.active = wantActive
	c.cleanupModelRoutingLocked()
	saveErr := c.save()
	if saveErr != nil {
		c.models = oldModels
		c.active = oldActive
		c.cleanupModelRoutingLocked()
	}
	c.mu.Unlock()

	if saveErr != nil {
		rollbackSecrets()
		return saveErr
	}

	// 配置与密钥均已落盘成功后，才清理已移除模型的旧密钥条目。
	if useSecrets {
		keep := make(map[string]bool, len(clean))
		for _, m := range clean {
			keep[m.Name] = true
		}
		for _, m := range oldModels {
			if m.Keychain && !keep[m.Name] {
				_ = secrets.Delete(modelKeyAccount(m.Name))
			}
		}
	}
	return nil
}
