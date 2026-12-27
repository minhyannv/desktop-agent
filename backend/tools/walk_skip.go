package tools

// skippedWalkDirs 是 grep / glob 遍历时默认跳过的目录：VCS 元数据与依赖、构建产物。
// 它们不是用户源码，全量扫描会先耗尽 grep 的字节预算（返回「预算内无匹配」，
// 让模型误判源码里没有该符号），也会拖慢 glob。
//
// 行为边界：只有当被跳过的目录位于遍历根之下时才跳过——用户显式把 path 指到
// node_modules 内部时仍会正常搜索该目录。
var skippedWalkDirs = map[string]bool{
	// VCS
	".git": true, ".hg": true, ".svn": true,
	// 依赖
	"node_modules": true, "bower_components": true, "vendor": true,
	".venv": true, "venv": true, "virtualenv": true,
	"__pycache__": true, ".tox": true, ".mypy_cache": true, ".pytest_cache": true, ".ruff_cache": true,
	".gradle": true, ".terraform": true,
	// 构建产物 / 框架缓存
	"target": true, "dist": true, "build": true, "out": true,
	".next": true, ".nuxt": true, ".svelte-kit": true, ".cache": true,
}

// shouldSkipWalkDir 判断遍历中的目录是否应跳过。root 为本次遍历的根目录：
// 根目录自身永不跳过（显式搜索依赖目录时照常生效）。
func shouldSkipWalkDir(name, path, root string) bool {
	return path != root && skippedWalkDirs[name]
}
