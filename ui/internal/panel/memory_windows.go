package panel

import "syscall"

var procSetProcessWorkingSetSize = syscall.NewLazyDLL("kernel32.dll").NewProc("SetProcessWorkingSetSize")

// trimWorkingSet hands idle, rarely used pages back to Windows after the panel
// has been hidden and its renderer released. The pages stay in the process
// address space and fault back in on the next Win+V.
func trimWorkingSet() {
	if procSetProcessWorkingSetSize.Find() != nil {
		return
	}
	_, _, _ = procSetProcessWorkingSetSize.Call(^uintptr(0), ^uintptr(0), ^uintptr(0))
}
