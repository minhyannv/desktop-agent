package backend

// Version 是应用版本号。构建时可通过
//
//	go build -ldflags "-X desktop-agent/backend.Version=1.0.0"
//
// 注入；缺省为 dev。
var Version = "dev"
