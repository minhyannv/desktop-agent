package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// fakeSecrets 内存密钥存储桩，可注入 Get 错误并统计 Set 调用。
type fakeSecrets struct {
	data    map[string]string
	getErr  error
	setKeys []string
}

func (s *fakeSecrets) Get(acc string) (string, error) {
	if s.getErr != nil {
		return "", s.getErr
	}
	return s.data[acc], nil
}
func (s *fakeSecrets) Set(acc, secret string) error {
	s.setKeys = append(s.setKeys, acc)
	if s.data == nil {
		s.data = map[string]string{}
	}
	s.data[acc] = secret
	return nil
}
func (s *fakeSecrets) Delete(acc string) error { delete(s.data, acc); return nil }
func (s *fakeSecrets) Available() bool         { return true }

// 写盘失败时所有即时设置必须回滚内存：磁盘未变 = 内存未变，绝不出现 UI 回滚了但后端内存已生效的分裂。
func TestConfigSaveFailureRollsBackAllInstantSettings(t *testing.T) {
	c := testConfig(t)
	c.permissions = PermissionsConfig{Default: PermissionAsk, OutsideWorkspace: PermissionAsk, Tools: map[string]string{}}
	c.theme = "system"
	c.timezone = "UTC"

	// 让 config.json 路径指向一个已存在目录，使原子 rename 必定失败。
	badTarget := filepath.Join(t.TempDir(), "config-dir")
	if err := os.Mkdir(badTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	c.path = badTarget

	if err := c.SetPermission("bash", PermissionAllow); err == nil {
		t.Fatal("权限保存写盘失败应返回 error")
	}
	if got := c.ToolPermission("bash"); got != PermissionAsk {
		t.Fatalf("写盘失败后权限必须仍为 ask（不能残留 allow 放行风险），got %q", got)
	}

	if err := c.SetSensitiveWordEnabled(true); err == nil {
		t.Fatal("敏感词写盘失败应返回 error")
	}
	if c.SensitiveWordEnabled() {
		t.Fatal("敏感词开关写盘失败后内存应保持 false")
	}

	if err := c.SetTheme("dark"); err == nil {
		t.Fatal("主题写盘失败应返回 error")
	}
	if c.UIPreferencesInfo().Theme != "system" {
		t.Fatal("主题写盘失败后内存应保持 system")
	}

	if err := c.SetTimezone("Asia/Shanghai"); err == nil {
		t.Fatal("时区写盘失败应返回 error")
	}
	if c.TimezoneInfo() != "UTC" {
		t.Fatalf("时区写盘失败后内存应回滚为 UTC，got %q", c.TimezoneInfo())
	}

	if err := c.SetToolEnabled("bash", false); err == nil {
		t.Fatal("工具开关写盘失败应返回 error")
	}
	if !c.IsToolEnabled("bash") {
		t.Fatal("工具开关写盘失败后内存应保持启用")
	}
}

// SetModelsAndRouting 原子性：路由非法时密钥与模型均不动；Get 失败中止；写盘失败回滚模型/路由/密钥存储。
func TestSetModelsAndRoutingAtomicityAndSecretRollback(t *testing.T) {
	c := testConfig(t)
	secrets := &fakeSecrets{data: map[string]string{"model:m1": "sk-old-1"}}
	c.SetSecretStore(secrets)
	origUtility := c.ModelRoutingInfo().UtilityModel

	// 1) 非法路由（utility 指向不存在模型）：应在写密钥前拒绝，无密钥副作用、内存不变。
	err := c.SetModelsAndRouting([]ModelConfig{{Name: "m1", BaseURL: "https://m1/v1", APIKey: "sk-new-1"}}, "m1", "ghost-model", "", nil)
	if err == nil {
		t.Fatal("路由指向不存在模型应报错")
	}
	if len(secrets.setKeys) != 0 || secrets.data["model:m1"] != "sk-old-1" || c.LLMInfo().Model != "m1" {
		t.Fatalf("校验失败不应产生密钥写入或内存改动: setKeys=%v model=%v", secrets.setKeys, c.LLMInfo().Model)
	}

	// 2) Get 原有密钥失败：拒绝覆盖写入新密钥，避免回滚时误删/错恢复。
	secrets.getErr = errors.New("keychain locked")
	err = c.SetModels([]ModelConfig{{Name: "m1", BaseURL: "https://m1/v1", APIKey: "sk-new-1"}}, "m1")
	if err == nil {
		t.Fatal("读取原密钥失败应中止保存")
	}
	if len(secrets.setKeys) != 0 || secrets.data["model:m1"] != "sk-old-1" {
		t.Fatal("读取原密钥失败时不得覆盖写入新密钥")
	}
	secrets.getErr = nil

	// 3) 密钥写入成功但 config.json 落盘失败：回滚原密钥（Set 恢复而非 Delete 误删），清理新增密钥并回滚内存路由。
	badTarget := filepath.Join(t.TempDir(), "as-dir")
	if err := os.Mkdir(badTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	c.path = badTarget
	secrets.setKeys = nil
	err = c.SetModelsAndRouting([]ModelConfig{
		{Name: "m1", BaseURL: "https://m1/v1", APIKey: "sk-new-1"},
		{Name: "m2", BaseURL: "https://m2/v1", APIKey: "sk-new-2"},
	}, "m1", "m2", "", nil)
	if err == nil {
		t.Fatal("目标路径是目录时落盘应失败")
	}
	if secrets.data["model:m1"] != "sk-old-1" {
		t.Fatalf("落盘失败回滚后原密钥必须恢复为 sk-old-1，got %q", secrets.data["model:m1"])
	}
	if _, exists := secrets.data["model:m2"]; exists {
		t.Fatal("新增的 model:m2 密钥在回滚时应被 Delete 清理")
	}
	if c.ModelRoutingInfo().UtilityModel != origUtility {
		t.Fatalf("落盘失败后路由应回滚为原值 %q，got %q", origUtility, c.ModelRoutingInfo().UtilityModel)
	}
	if len(c.models) != 2 || c.models[0].APIKey != "sk-1" {
		t.Fatalf("落盘失败后内存模型列表应回滚为初始 m1(sk-1)/m2，got %+v", c.models)
	}
}
