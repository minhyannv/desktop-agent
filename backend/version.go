package backend

import (
	"strings"

	"github.com/egoist/mygo"
)

// Version 是应用版本号，来自 MyGo 打包时写入的 mygo.json version
// （mygo build 链接进 mygo.App.Version()）；开发运行（go run .）缺省为 dev。
var Version = resolveVersion()

func resolveVersion() string {
	if v := strings.TrimSpace(mygo.App.Version()); v != "" {
		return v
	}
	return "dev"
}
