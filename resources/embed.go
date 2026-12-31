// Package resources 嵌入应用图标等打包资源，供运行时与打包共用同一份源文件。
package resources

import "embed"

// IconPNG 是应用图标源文件 resources/icon.png（唯一图标源）。
// 窗口/安装包图标由 MyGo 直接使用它，托盘图标由前端按尺寸缩放生成。
//
//go:embed icon.png
var IconPNG []byte

// Skills 是嵌入的内置技能根文件系统（resources/skills/<技能名>/...，每个技能含 SKILL.md）。
// 启动时由 backend/skill.MaterializeBuiltin 落盘到数据目录的只读来源后挂载。
//
//go:embed all:skills
var Skills embed.FS
