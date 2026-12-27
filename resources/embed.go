// Package resources 嵌入应用图标等打包资源，供运行时与打包共用同一份源文件。
package resources

import _ "embed"

// IconPNG 是应用图标源文件 resources/icon.png（唯一图标源）。
// 窗口/安装包图标由 MyGo 直接使用它，托盘图标由前端按尺寸缩放生成。
//
//go:embed icon.png
var IconPNG []byte
