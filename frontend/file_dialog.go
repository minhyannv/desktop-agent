package frontend

import "github.com/egoist/mygo"

// chooseSavePathAsync 在后台调起系统保存对话框；done 回到主线程执行。
// path 为空表示用户取消，err 非空表示对话框本身失败（两者互斥）。
func chooseSavePathAsync(a *chatApp, task string, opts mygo.SaveDialogOptions, done func(path string, err error)) {
	var path string
	var derr error
	runAsync(a, task, func() {
		path, derr = mygo.Dialog.Save(opts)
	}, func() {
		done(path, derr)
	})
}

// chooseOpenPathAsync 在后台调起系统打开对话框并取首个选中路径；done 回到主线程执行。
// path 为空表示用户取消，err 非空表示对话框本身失败（两者互斥）。
func chooseOpenPathAsync(a *chatApp, task string, opts mygo.OpenDialogOptions, done func(path string, err error)) {
	var path string
	var derr error
	runAsync(a, task, func() {
		paths, err := mygo.Dialog.Open(opts)
		derr = err
		if err == nil && len(paths) > 0 {
			path = paths[0]
		}
	}, func() {
		done(path, derr)
	})
}

// chooseOpenPathsAsync 在后台调起系统打开对话框并取全部选中路径；done 回到主线程执行。
func chooseOpenPathsAsync(a *chatApp, task string, opts mygo.OpenDialogOptions, done func(paths []string, err error)) {
	var paths []string
	var derr error
	runAsync(a, task, func() {
		paths, derr = mygo.Dialog.Open(opts)
	}, func() {
		done(paths, derr)
	})
}
