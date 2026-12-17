package frontend

import (
	"reflect"
	"testing"
)

// TestParseMCPEnv 覆盖环境变量草稿的解析：空行/首尾空白、只切第一个等号
// （值里允许再出现 "="）、缺等号或 KEY 为空报错。
func TestParseMCPEnv(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    []string
		wantErr bool
	}{
		{name: "空输入", in: "", want: nil},
		{name: "空行与空白", in: "\n  \n", want: nil},
		{name: "单条", in: "GITHUB_TOKEN=ghp_xxx", want: []string{"GITHUB_TOKEN=ghp_xxx"}},
		{
			name: "多条含空行与前后空白",
			in:   " A=1 \n\n  B=2\n",
			want: []string{"A=1", "B=2"},
		},
		{name: "值里含等号", in: "URL=a=1&b=2", want: []string{"URL=a=1&b=2"}},
		{name: "空值", in: "EMPTY=", want: []string{"EMPTY="}},
		{name: "缺等号", in: "NOVALUE", wantErr: true},
		{name: "KEY 为空", in: "=v", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMCPEnv(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseMCPEnv(%q) 应返回错误，实际得到 %v", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMCPEnv(%q) 意外报错：%v", tc.in, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseMCPEnv(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
