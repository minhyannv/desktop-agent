package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// send_email 的契约：必填参数（to/subject/body）逐项校验、空白值报错，
// 成功与底层发信失败分别映射为 success/error，参数不会被实例状态串写。
func TestSendEmailTool(t *testing.T) {
	var gotTo, gotSubject, gotBody string
	tool := NewSendEmailTool(EmailSenderFunc(func(to, subject, body string) error {
		gotTo, gotSubject, gotBody = to, subject, body
		return nil
	}))
	args, _ := json.Marshal(map[string]any{
		"to":      " me@example.com ",
		"subject": " 每日摘要 ",
		"body":    " 内容 ",
	})
	out, st := tool.Execute(string(args))
	if st != ToolStatusSuccess {
		t.Fatalf("合法参数应成功: status=%s out=%q", st, out)
	}
	if gotTo != "me@example.com" || gotSubject != "每日摘要" || gotBody != "内容" {
		t.Errorf("参数未去空白: to=%q subject=%q body=%q", gotTo, gotSubject, gotBody)
	}
	if !strings.Contains(out, "me@example.com") {
		t.Errorf("成功结果应说明收件人: %q", out)
	}

	fail := NewSendEmailTool(EmailSenderFunc(func(string, string, string) error {
		return errors.New("SMTP 认证失败")
	}))
	if out, st := fail.Execute(string(args)); st != ToolStatusError || !strings.Contains(out, "SMTP 认证失败") {
		t.Errorf("底层失败应返回 error 状态与原因: status=%s out=%q", st, out)
	}

	if _, st := NewSendEmailTool(nil).Execute(string(args)); st != ToolStatusError {
		t.Error("未注入发信端口时应返回 error")
	}
}

func TestSendEmailToolEnforcesRequiredFields(t *testing.T) {
	tool := NewSendEmailTool(EmailSenderFunc(func(string, string, string) error { return nil }))
	cases := []string{
		`{}`,
		`{"subject":"s","body":"b"}`,
		`{"to":"a@b","body":"b"}`,
		`{"to":"a@b","subject":"s"}`,
		`{"to":" ","subject":"s","body":"b"}`,
	}
	for _, args := range cases {
		out, st := tool.Execute(args)
		if st != ToolStatusError || !strings.Contains(out, "Error:") {
			t.Errorf("缺参或空白参数应报错: args=%s status=%s out=%q", args, st, out)
		}
	}
}
