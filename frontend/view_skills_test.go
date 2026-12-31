package frontend

import (
	"errors"
	"testing"

	"desktop-agent/backend"
)

// 技能保存：完整内容 + 原技能名一次交给后端（改名收在后端完成）；
// 失败/撞名就地报错、不关弹窗；校验错误（frontmatter 不合规）同样就地展示。
func TestSaveSkillRenameNonDestructive(t *testing.T) {
	app, fake := newTestApp("skills")
	fake.existingSkills = map[string]backend.Skill{"old": {Content: "---\nname: old\ndescription: d\n---\n\nb"}}
	app.openSkillEdit(false, "old")
	app.skillEdit.body = "---\nname: new\ndescription: d\n---\n\nb"
	app.saveSkill()
	if len(fake.skillCalls) != 2 || fake.skillCalls[0] != "write:new" || fake.skillCalls[1] != "delete:old" {
		t.Fatalf("后端改名语义应为写新名后删旧名，calls = %v", fake.skillCalls)
	}
	if app.skillEdit.open {
		t.Error("保存成功应关闭对话框")
	}

	// 写失败：旧技能不删（非破坏），对话框保留并就地报错。
	fake.skillCalls = nil
	fake.existingSkills["old"] = backend.Skill{Content: "---\nname: old\ndescription: d\n---\n\nb"}
	fake.writeSkillErr = errors.New("磁盘已满")
	app.openSkillEdit(false, "old")
	app.skillEdit.body = "---\nname: new2\ndescription: d\n---\n\nb"
	app.saveSkill()
	if len(fake.skillCalls) != 1 || fake.skillCalls[0] != "write:new2" {
		t.Fatalf("写失败不应删旧名，calls = %v", fake.skillCalls)
	}
	if !app.skillEdit.open || app.skillEdit.err == "" {
		t.Error("写失败应保留对话框并就地报错")
	}
	if _, ok := fake.existingSkills["old"]; !ok {
		t.Error("写失败时旧技能必须原样保留")
	}

	// 撞名：就地报错，不写入。
	fake.skillCalls = nil
	fake.writeSkillErr = nil
	fake.existingSkills["taken"] = backend.Skill{}
	app.openSkillEdit(false, "old")
	app.skillEdit.body = "---\nname: taken\ndescription: d\n---\n\nb"
	app.saveSkill()
	if len(fake.skillCalls) != 0 || app.skillEdit.err == "" {
		t.Fatalf("撞名应就地报错且不写入，calls = %v err = %q", fake.skillCalls, app.skillEdit.err)
	}

	// frontmatter 不合规（name 含大写）：后端校验错误就地展示。
	app.skillEdit.body = "---\nname: BadName\ndescription: d\n---\n\nb"
	app.saveSkill()
	if app.skillEdit.open == false || app.skillEdit.err == "" {
		t.Fatalf("校验失败应保留对话框并展示错误, err=%q", app.skillEdit.err)
	}
}

// 新建技能与人格/记忆一致：模板仅作为灰色占位提示，不预填正文；空内容保存本地拦截并提示。
func TestNewSkillUsesTemplateAsPlaceholder(t *testing.T) {
	app, fake := newTestApp("skills")
	app.openSkillEdit(true, "")
	if app.skillEdit.body != "" {
		t.Errorf("新建技能不应预填正文，模板应只作占位: %q", app.skillEdit.body)
	}
	app.saveSkill()
	if len(fake.skillCalls) != 0 || !app.skillEdit.open || app.skillEdit.err == "" {
		t.Fatalf("空内容保存应本地拦截并保留弹窗, calls=%v err=%q", fake.skillCalls, app.skillEdit.err)
	}
	// 输入草稿后取消再重开，仍保留未保存草稿。
	draft := "---\nname: demo\ndescription: d\n---\n\n# 指令"
	app.skillEdit.body = draft
	app.skillEdit.open = false
	app.openSkillEdit(true, "")
	if app.skillEdit.body != draft {
		t.Errorf("重开应恢复草稿: got %q", app.skillEdit.body)
	}
}
