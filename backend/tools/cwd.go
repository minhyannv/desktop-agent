package tools

import "os"

// GetCwd 返回当前工作目录，失败时回退为 "."。
func GetCwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}
