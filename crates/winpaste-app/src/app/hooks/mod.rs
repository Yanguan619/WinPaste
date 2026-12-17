use std::sync::atomic::Ordering;
#[cfg(target_os = "windows")]
use windows::Win32::Foundation::{LPARAM, LRESULT, WPARAM};
#[cfg(target_os = "windows")]
use windows::Win32::System::SystemInformation::GetTickCount;
#[cfg(target_os = "windows")]
use windows::Win32::UI::Input::KeyboardAndMouse::GetAsyncKeyState;
#[cfg(target_os = "windows")]
use windows::Win32::UI::WindowsAndMessaging::{
    CallNextHookEx, KBDLLHOOKSTRUCT, MSLLHOOKSTRUCT, WM_KEYDOWN, WM_KEYUP, WM_MBUTTONDOWN,
    WM_SYSKEYDOWN, WM_SYSKEYUP,
};
use winpaste_core::runtime::AppHandle;

use crate::app::window_manager::toggle_window;
use winpaste_core::app_state::SettingsState;
use winpaste_core::global_state::*;

// 修饰键位掩码(存于 global_state::MODIFIER_STATE)。
// 不区分左右键:Win+V 只需要知道"有没有按住"。
pub const MODBIT_WIN: i32 = 1 << 0;
pub const MODBIT_SHIFT: i32 = 1 << 1;
pub const MODBIT_CTRL: i32 = 1 << 2;
pub const MODBIT_ALT: i32 = 1 << 3;

#[inline]
fn modifier_bit(vk: u32) -> Option<i32> {
    match vk {
        0x5B | 0x5C => Some(MODBIT_WIN), // LWIN / RWIN
        0x10 | 0xA0 | 0xA1 => Some(MODBIT_SHIFT),
        0x11 | 0xA2 | 0xA3 => Some(MODBIT_CTRL),
        0x12 | 0xA4 | 0xA5 => Some(MODBIT_ALT),
        _ => None,
    }
}

/// 读取按键当前物理状态。只作为事件流状态的兜底,不作为唯一判定依据。
#[cfg(target_os = "windows")]
#[inline]
fn live_key_down(vk: i32) -> bool {
    unsafe { (GetAsyncKeyState(vk) as u16 & 0x8000) != 0 }
}

#[cfg(target_os = "windows")]
#[inline]
fn live_alt_down() -> bool {
    live_key_down(0x12) || live_key_down(0xA4) || live_key_down(0xA5)
}

#[cfg(target_os = "windows")]
#[inline]
fn live_win_down() -> bool {
    live_key_down(0x5B) || live_key_down(0x5C)
}

/// 用系统状态整体重建修饰键掩码(钩子安装/重装、Win 按下时矫正用)。
#[cfg(target_os = "windows")]
pub fn sync_modifier_state_from_os() {
    let mut state = 0i32;
    if live_key_down(0x5B) || live_key_down(0x5C) {
        state |= MODBIT_WIN;
    }
    if live_key_down(0x10) || live_key_down(0xA0) || live_key_down(0xA1) {
        state |= MODBIT_SHIFT;
    }
    if live_key_down(0x11) || live_key_down(0xA2) || live_key_down(0xA3) {
        state |= MODBIT_CTRL;
    }
    if live_key_down(0x12) || live_key_down(0xA4) || live_key_down(0xA5) {
        state |= MODBIT_ALT;
    }
    MODIFIER_STATE.store(state, Ordering::Relaxed);
}

pub fn start_input_worker(
    app_handle: AppHandle,
    mut rx: tokio::sync::mpsc::UnboundedReceiver<InputEvent>,
) {
    use windows::Win32::UI::Input::KeyboardAndMouse::VK_CONTROL;
    use windows::Win32::UI::WindowsAndMessaging::{
        WM_LBUTTONDOWN, WM_LBUTTONUP, WM_MBUTTONDOWN, WM_RBUTTONDOWN, WM_RBUTTONUP,
    };

    winpaste_core::runtime::spawn(async move {
        while let Some(event) = rx.recv().await {
            match event {
                InputEvent::Keyboard { vk_code, is_down } => {
                    // Win+V 的判定与吞键已经在键盘钩子回调里(按键发生的那一刻)完成,
                    // 这里不再用 GetAsyncKeyState 复检:事件排到 worker 时用户可能已经松开 Win,
                    // 复检失败会造成"按键被吞了却什么都没发生"。

                    // 1. Handle Quick Paste via Ctrl+Shift+0..9 (Top Row and Numpad)
                    #[cfg(feature = "clipboard")]
                    if is_down {
                        let is_top_digit = vk_code >= 0x30 && vk_code <= 0x39;
                        let is_numpad_digit = vk_code >= 0x60 && vk_code <= 0x69;
                        if is_top_digit || is_numpad_digit {
                            let ctrl_down = live_key_down(VK_CONTROL.0 as i32);
                            let shift_down = live_key_down(0x10);
                            let alt_down = live_alt_down();
                            let win_down = live_win_down();

                            // Only trigger quick paste if Ctrl+Shift is held without Alt/Win
                            if ctrl_down && shift_down && !alt_down && !win_down {
                                let is_enabled = if let Some(settings) =
                                    app_handle.try_state::<SettingsState>()
                                {
                                    settings.quick_paste_enabled.load(Ordering::Relaxed)
                                } else {
                                    true
                                };

                                if is_enabled {
                                    let digit = if is_top_digit {
                                        vk_code - 0x30
                                    } else {
                                        vk_code - 0x60
                                    };
                                    let index = if digit == 0 { 9 } else { digit - 1 };

                                    let now = std::time::SystemTime::now()
                                        .duration_since(std::time::UNIX_EPOCH)
                                        .unwrap()
                                        .as_millis()
                                        as u64;
                                    let last =
                                        winpaste_core::global_state::LAST_GLOBAL_HOTKEY_TIMESTAMP
                                            .swap(now, Ordering::Relaxed);

                                    if now.saturating_sub(last) > 300 {
                                        winpaste_core::info!(
                                            ">>> [DEBUG] Triggering quick paste for index: {}",
                                            index
                                        );
                                        crate::services::ipc::paste_quick(
                                            &app_handle,
                                            index as usize,
                                        );
                                    }
                                }
                            }
                        }
                    }

                    // 2. Global Paste Sound Trigger (Ctrl+V)
                    if vk_code == 0x56 && is_down {
                        let ctrl_down = live_key_down(VK_CONTROL.0 as i32);
                        let alt_down = live_alt_down();
                        let win_down = live_win_down();

                        if ctrl_down && !alt_down && !win_down {
                            if let Some(settings) = app_handle.try_state::<SettingsState>() {
                                if settings.sound_enabled.load(Ordering::Relaxed) {
                                    crate::services::ipc::link::send(
                                        crate::services::ipc::proto::Msg {
                                            t: "sound".to_string(),
                                            q: "paste".to_string(),
                                            ..Default::default()
                                        },
                                    );
                                }
                            }
                        }
                    }
                }
                InputEvent::ToggleWindow { source } => {
                    // 判定已在钩子回调里完成,这里只负责执行
                    winpaste_core::info!(">>> [DEBUG] {} Hook Trigger activated!", source);
                    if source == "Win+V" && !WIN_V_VIA_HOTKEY.load(Ordering::Relaxed) {
                        crate::services::ipc::link::send(crate::services::ipc::proto::Msg {
                            t: "toast".to_string(),
                            text: "Win+V 接管未完成：设置 → 通用 → 重启资源管理器后生效"
                                .to_string(),
                            ..Default::default()
                        });
                    }
                    toggle_window(&app_handle);
                }
                InputEvent::Mouse { msg, .. } => {
                    if msg == WM_LBUTTONDOWN || msg == WM_RBUTTONDOWN {
                        IS_MOUSE_BUTTON_DOWN.store(true, Ordering::SeqCst);
                    } else if msg == WM_LBUTTONUP || msg == WM_RBUTTONUP {
                        IS_MOUSE_BUTTON_DOWN.store(false, Ordering::SeqCst);
                    } else if msg == WM_MBUTTONDOWN {
                        let current = HOTKEY_STRING.lock().unwrap().to_lowercase();
                        if current == "mousemiddle" || current == "mbutton" {
                            toggle_window(&app_handle);
                        }
                    }
                }
            }
        }
    });
}

// Low-level Keyboard Hook Procedure
#[cfg(target_os = "windows")]
pub unsafe extern "system" fn keyboard_proc(
    n_code: i32,
    w_param: WPARAM,
    l_param: LPARAM,
) -> LRESULT {
    let msg = w_param.0 as u32;
    let is_down = msg == WM_KEYDOWN || msg == WM_SYSKEYDOWN;
    let is_up = msg == WM_KEYUP || msg == WM_SYSKEYUP;

    if n_code >= 0 && (is_down || is_up) {
        let kbd_struct = *(l_param.0 as *const KBDLLHOOKSTRUCT);

        // 钩子看门狗心跳:任何键盘事件都说明钩子还活着
        HOOK_LAST_EVENT_TICK.store(GetTickCount(), Ordering::Relaxed);

        // 跳过本进程注入的按键，避免自己的 SendInput 再次触发钩子逻辑。
        if kbd_struct.dwExtraInfo == 0x57494E50 {
            return CallNextHookEx(None, n_code, w_param, l_param);
        }
        // Our own paste injection: let the key reach the target app, but do
        // not treat it as a fresh user Ctrl+V (that played the sound twice)
        // or feed it back into the modifier state.
        if crate::INJECTING_INPUT.load(Ordering::Relaxed) {
            return CallNextHookEx(None, n_code, w_param, l_param);
        }

        let vk = kbd_struct.vkCode;

        // 用事件流维护修饰键状态,而不是在判定处查实时键态:
        // 钩子回调可能因为排队而延迟,届时 GetAsyncKeyState 已经反映不出按键发生时刻的状态。
        if let Some(bit) = modifier_bit(vk) {
            if is_down {
                MODIFIER_STATE.fetch_or(bit, Ordering::Relaxed);
                if bit == MODBIT_WIN {
                    // Win 按下通常紧邻 Win+V:顺便用系统状态矫正其它修饰键,
                    // 避免漏掉某个 up 事件后状态永久卡死。
                    // 当前事件尚未反映到 GetAsyncKeyState,需要手工补回 Win 位。
                    sync_modifier_state_from_os();
                    MODIFIER_STATE.fetch_or(MODBIT_WIN, Ordering::Relaxed);
                }
            } else {
                MODIFIER_STATE.fetch_and(!bit, Ordering::Relaxed);
            }
        }
        let was_v_down = if vk == 0x56 {
            V_KEY_DOWN.swap(is_down, Ordering::SeqCst)
        } else {
            false
        };

        // Fast path: send to asynchronous channel and return
        if let Some(sender) = INPUT_SENDER.get() {
            let _ = sender.send(InputEvent::Keyboard {
                vk_code: vk,
                is_down,
            });
        }

        // Intercept Win+V if configured as the main hotkey to avoid OS register/hook fights and high CPU.
        // 判定与触发都在这里完成(按键发生的那一刻),worker 只负责执行。
        let is_win_v_configured = {
            let current = HOTKEY_STRING.lock().unwrap();
            is_win_v_hotkey(&current)
        };

        if is_win_v_configured && vk == 0x56 {
            let mods = MODIFIER_STATE.load(Ordering::Relaxed);
            let win_down = (mods & MODBIT_WIN) != 0 || live_key_down(0x5B) || live_key_down(0x5C);
            // 仅识别精确的 Win+V,排除 Ctrl/Alt/Shift 同时按下(Alt+Win+V 等不吞)
            let other_down = (mods & (MODBIT_CTRL | MODBIT_ALT | MODBIT_SHIFT)) != 0
                || live_key_down(0x10)
                || live_key_down(0xA0)
                || live_key_down(0xA1)
                || live_key_down(0x11)
                || live_key_down(0xA2)
                || live_key_down(0xA3)
                || live_key_down(0x12)
                || live_key_down(0xA4)
                || live_key_down(0xA5);
            if win_down && !other_down {
                // 注册表接管生效并成功 RegisterHotKey 后，Win+V 由系统热键投递，
                // 这里必须放行；继续吞键会让 shell 把 Win 当成单击并弹开始菜单。
                // 注册失败（Explorer 还没重启/被别的程序占用）时才退回钩子拦截：
                // 触发面板并吞掉 down/up/自动重复，避免系统剪贴板面板抢响应。
                if !WIN_V_VIA_HOTKEY.load(Ordering::Relaxed) {
                    if is_down && !was_v_down {
                        if let Some(sender) = INPUT_SENDER.get() {
                            let _ = sender.send(InputEvent::ToggleWindow { source: "Win+V" });
                        }
                    }
                    return LRESULT(1);
                }
            }
        }
    }
    CallNextHookEx(None, n_code, w_param, l_param)
}

// Low-level Mouse Hook Procedure
#[cfg(target_os = "windows")]
pub unsafe extern "system" fn mouse_proc(n_code: i32, w_param: WPARAM, l_param: LPARAM) -> LRESULT {
    if n_code >= 0 {
        let msg = w_param.0 as u32;
        let mouse_struct = *(l_param.0 as *const MSLLHOOKSTRUCT);
        // 鼠标移动也会持续刷新,作为钩子存活的最强信号
        HOOK_LAST_EVENT_TICK.store(GetTickCount(), Ordering::Relaxed);

        if let Some(sender) = INPUT_SENDER.get() {
            let _ = sender.send(InputEvent::Mouse {
                msg,
                pt: mouse_struct.pt,
            });
        }

        // Block the middle-click hotkey so it doesn't reach the app underneath.
        if msg == WM_MBUTTONDOWN {
            let current = HOTKEY_STRING.lock().unwrap().to_lowercase();
            if current == "mousemiddle" || current == "mbutton" {
                return LRESULT(1);
            }
        }
    }

    CallNextHookEx(None, n_code, w_param, l_param)
}

pub fn is_win_v_hotkey(hotkey: &str) -> bool {
    let parts: Vec<String> = hotkey
        .split('+')
        .map(|p| p.trim().to_uppercase())
        .filter(|p| !p.is_empty())
        .collect();

    if parts.is_empty() {
        return false;
    }

    let mut has_win = false;
    let mut has_v = false;

    for part in &parts {
        match part.as_str() {
            "WIN" | "SUPER" | "COMMAND" | "META" => has_win = true,
            "V" => has_v = true,
            _ => return false,
        }
    }

    has_win && has_v
}
