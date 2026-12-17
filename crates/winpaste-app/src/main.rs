// 引擎没有控制台窗口：日志写文件（winpaste.log），debug 也不弹黑窗。
#![cfg_attr(windows, windows_subsystem = "windows")]

fn main() {
    winpaste_engine::run_cli();
}
