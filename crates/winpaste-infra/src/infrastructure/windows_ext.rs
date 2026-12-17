use std::collections::HashMap;
use std::sync::{Mutex, OnceLock};
use std::time::{Duration, Instant};
use windows::core::{implement, Ref};
use windows::core::{IUnknown, Interface};
use windows::Win32::Foundation::{HWND, POINT, RECT};
use windows::Win32::System::Com::{
    CoCreateInstance, CoInitializeEx, CoUninitialize, CLSCTX_ALL, COINIT_APARTMENTTHREADED,
};
use windows::Win32::System::Ole::{SafeArrayAccessData, SafeArrayDestroy, SafeArrayUnaccessData};
use windows::Win32::System::Threading::AttachThreadInput;
use windows::Win32::UI::Accessibility::{
    CUIAutomation, IUIAutomation, IUIAutomationElement, IUIAutomationEventHandler,
    IUIAutomationEventHandler_Impl, IUIAutomationScrollPattern, IUIAutomationTextPattern,
    UIA_AutomationFocusChangedEventId, UIA_EVENT_ID, UIA_PATTERN_ID,
};
use windows::Win32::UI::Accessibility::{
    TreeScope_Subtree, UIA_BoundingRectanglePropertyId, UIA_ClassNamePropertyId,
    UIA_ControlTypePropertyId, UIA_LocalizedControlTypePropertyId, UIA_NamePropertyId,
};
use windows::Win32::UI::Input::KeyboardAndMouse::{
    SendInput, INPUT, INPUT_0, INPUT_KEYBOARD, KEYBDINPUT, KEYEVENTF_KEYUP, VIRTUAL_KEY,
};
use windows::Win32::UI::WindowsAndMessaging::{
    BringWindowToTop, GetForegroundWindow, GetGUIThreadInfo, GetWindowRect,
    GetWindowThreadProcessId, IsIconic, IsWindowVisible, MessageBoxW, SetForegroundWindow,
    SetWindowPos, ShowWindow, GUITHREADINFO, HWND_TOPMOST, MB_ICONERROR, MB_OK, SWP_NOACTIVATE,
    SWP_NOMOVE, SWP_NOSIZE, SWP_SHOWWINDOW, SW_RESTORE, SW_SHOWNA,
};

/// 安全封装的窗口辅助工具
pub struct WindowExt;

/// A no-op UIA event handler. Registering it is what makes
/// `UiaClientsAreListening` true, which is how Chromium apps (Chrome, Edge,
/// VS Code, Electron) decide to build their accessibility tree. Without a
/// registered client they expose only the top-level window to hover probes.
#[implement(IUIAutomationEventHandler)]
struct UiaKeepAlive;

impl IUIAutomationEventHandler_Impl for UiaKeepAlive_Impl {
    fn HandleAutomationEvent(
        &self,
        _sender: Ref<'_, IUIAutomationElement>,
        _event: UIA_EVENT_ID,
    ) -> windows::core::Result<()> {
        Ok(())
    }
}

/// One UI Automation element under a physical screen point.
pub struct ElementHit {
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
    pub name: String,
    pub class: String,
    pub role: String,
}

#[derive(Clone)]
struct ElementItem {
    x: i32,
    y: i32,
    w: i32,
    h: i32,
    name: String,
    class: String,
    role: String,
}

struct ElementCacheEntry {
    at: Instant,
    items: Vec<ElementItem>,
}

/// The control tree of one window changes slowly; a screenshot hover probes
/// it repeatedly, so keep the last walk for a few seconds. Chrome's tree can
/// take a few hundred milliseconds to build the first time.
fn element_cache() -> &'static Mutex<HashMap<isize, ElementCacheEntry>> {
    static CACHE: OnceLock<Mutex<HashMap<isize, ElementCacheEntry>>> = OnceLock::new();
    CACHE.get_or_init(|| Mutex::new(HashMap::new()))
}

/// Windows whose tree is being walked right now. Hover probes arrive every
/// ~90 ms; a Chrome tree walk can take a few hundred, so a second probe for
/// the same window returns empty instead of stacking another walk.
fn element_walking() -> &'static Mutex<std::collections::HashSet<isize>> {
    static WALKING: OnceLock<Mutex<std::collections::HashSet<isize>>> = OnceLock::new();
    WALKING.get_or_init(|| Mutex::new(std::collections::HashSet::new()))
}

impl WindowExt {
    /// Marks this process as a UIA client for its whole lifetime.
    ///
    /// Chromium samples `UiaClientsAreListening()` and only then enables
    /// renderer accessibility, so element hover in Chrome/Electron would
    /// otherwise stop at the window frame. The registration lives on a
    /// dedicated thread and is intentionally never dropped; it only reacts
    /// to focus changes and discards them, so the cost is negligible.
    pub fn keep_uia_client() {
        static STARTED: OnceLock<()> = OnceLock::new();
        if STARTED.set(()).is_err() {
            return;
        }
        std::thread::Builder::new()
            .name("uia-client".into())
            .spawn(|| unsafe {
                let co_init =
                    CoInitializeEx(None, windows::Win32::System::Com::COINIT_MULTITHREADED);
                if co_init.is_err() && co_init != windows::Win32::Foundation::S_FALSE {
                    return;
                }
                let uia: IUIAutomation = match CoCreateInstance(&CUIAutomation, None, CLSCTX_ALL) {
                    Ok(v) => v,
                    Err(_) => {
                        CoUninitialize();
                        return;
                    }
                };
                let desktop = match uia.GetRootElement() {
                    Ok(v) => v,
                    Err(_) => {
                        CoUninitialize();
                        return;
                    }
                };
                let handler: IUIAutomationEventHandler = UiaKeepAlive.into();
                if uia
                    .AddAutomationEventHandler(
                        UIA_AutomationFocusChangedEventId,
                        &desktop,
                        TreeScope_Subtree,
                        None,
                        &handler,
                    )
                    .is_ok()
                {
                    std::mem::forget(handler);
                    loop {
                        std::thread::sleep(Duration::from_secs(3600));
                    }
                }
                CoUninitialize();
            })
            .ok();
    }

    /// The most specific control of `hwnd` under a physical screen point.
    ///
    /// ElementFromPoint on the desktop would return the screenshot overlay
    /// itself, which covers the screen, so the tree is pulled from the target
    /// window and hit-tested locally. Unnamed or tiny leaves are ignored so
    /// hovering a button reports the button rather than one glyph.
    pub fn element_at(hwnd: isize, x: i32, y: i32) -> Option<ElementHit> {
        if hwnd == 0 {
            return None;
        }
        let items = {
            let cache = element_cache();
            let fresh = cache.lock().ok().and_then(|c| {
                c.get(&hwnd)
                    .filter(|e| e.at.elapsed() < Duration::from_secs(3))
                    .map(|e| e.items.clone())
            });
            match fresh {
                Some(v) => v,
                None => {
                    let busy = element_walking()
                        .lock()
                        .map(|mut s| !s.insert(hwnd))
                        .unwrap_or(true);
                    if busy {
                        return None;
                    }
                    let v = Self::walk_elements(hwnd);
                    if let Ok(mut s) = element_walking().lock() {
                        s.remove(&hwnd);
                    }
                    // A tree with only the window in it is the lazy-start
                    // state of Chromium apps; keep retrying instead of
                    // caching that for three seconds.
                    if v.len() > 1 {
                        if let Ok(mut c) = cache.lock() {
                            c.retain(|_, e| e.at.elapsed() < Duration::from_secs(60));
                            c.insert(
                                hwnd,
                                ElementCacheEntry {
                                    at: Instant::now(),
                                    items: v.clone(),
                                },
                            );
                        }
                    } else {
                        if let Ok(mut c) = cache.lock() {
                            c.remove(&hwnd);
                        }
                    }
                    v
                }
            }
        };
        let mut best: Option<&ElementItem> = None;
        for e in &items {
            if x < e.x || y < e.y || x >= e.x + e.w || y >= e.y + e.h {
                continue;
            }
            if e.w < 16 || e.h < 12 || (e.w as i64 * e.h as i64) < 400 {
                continue;
            }
            let area = e.w as i64 * e.h as i64;
            let best_area = best.map(|b| b.w as i64 * b.h as i64);
            if best_area.map(|b| area < b).unwrap_or(true) {
                best = Some(e);
            }
        }
        best.map(|e| ElementHit {
            x: e.x,
            y: e.y,
            w: e.w,
            h: e.h,
            name: e.name.clone(),
            class: e.class.clone(),
            role: e.role.clone(),
        })
    }

    fn walk_elements(hwnd: isize) -> Vec<ElementItem> {
        let first = Self::walk_elements_once(hwnd);
        // Chrome and other Chromium apps build their accessibility tree
        // lazily, after the first UIA client asks. The first walk often sees
        // only the window; a second one shortly after sees the controls.
        if first.len() <= 1 {
            std::thread::sleep(Duration::from_millis(160));
            let second = Self::walk_elements_once(hwnd);
            if second.len() > first.len() {
                return second;
            }
        }
        first
    }

    fn walk_elements_once(hwnd: isize) -> Vec<ElementItem> {
        unsafe {
            let co_init = CoInitializeEx(None, windows::Win32::System::Com::COINIT_MULTITHREADED);
            let need_uninit = co_init.is_ok() || co_init == windows::Win32::Foundation::S_FALSE;
            let result = (|| -> windows::core::Result<Vec<ElementItem>> {
                let uia: IUIAutomation = CoCreateInstance(&CUIAutomation, None, CLSCTX_ALL)?;
                let root: IUIAutomationElement =
                    uia.ElementFromHandle(windows::Win32::Foundation::HWND(hwnd as *mut _))?;
                let cache = uia.CreateCacheRequest()?;
                for id in [
                    UIA_BoundingRectanglePropertyId,
                    UIA_NamePropertyId,
                    UIA_ClassNamePropertyId,
                    UIA_ControlTypePropertyId,
                    UIA_LocalizedControlTypePropertyId,
                ] {
                    let _ = cache.AddProperty(id);
                }
                cache.SetTreeScope(TreeScope_Subtree)?;
                let condition = uia.CreateTrueCondition()?;
                let array = root.FindAllBuildCache(TreeScope_Subtree, &condition, &cache)?;
                let n = array.Length().unwrap_or(0).min(2000);
                let mut out = Vec::with_capacity(n as usize);
                for i in 0..n {
                    let el = match array.GetElement(i) {
                        Ok(el) => el,
                        Err(_) => continue,
                    };
                    let rect = match el.CachedBoundingRectangle() {
                        Ok(r) => r,
                        Err(_) => continue,
                    };
                    let w = rect.right - rect.left;
                    let h = rect.bottom - rect.top;
                    if w <= 0 || h <= 0 || w < 16 || h < 12 {
                        continue;
                    }
                    let name = el.CachedName().map(|v| v.to_string()).unwrap_or_default();
                    if name.trim().is_empty() {
                        continue;
                    }
                    let class = el
                        .CachedClassName()
                        .map(|v| v.to_string())
                        .unwrap_or_default();
                    let role = el
                        .CachedLocalizedControlType()
                        .map(|v| v.to_string())
                        .unwrap_or_default();
                    out.push(ElementItem {
                        x: rect.left,
                        y: rect.top,
                        w,
                        h,
                        name: name.trim().to_string(),
                        class: class.trim().to_string(),
                        role: role.trim().to_string(),
                    });
                }
                Ok(out)
            })();
            if need_uninit {
                CoUninitialize();
            }
            result.unwrap_or_default()
        }
    }

    /// Finds the nearest scrollable UIA container under a physical screen
    /// point. It only reports a hint for the long-screenshot overlay; wheel
    /// messages still go to the app, so scrolling stays native.
    pub fn scroll_container_at(x: i32, y: i32) -> Option<String> {
        unsafe {
            let co_init = CoInitializeEx(None, windows::Win32::System::Com::COINIT_MULTITHREADED);
            let need_uninit = co_init.is_ok() || co_init == windows::Win32::Foundation::S_FALSE;
            let result = (|| -> windows::core::Result<Option<String>> {
                let uia: IUIAutomation = CoCreateInstance(&CUIAutomation, None, CLSCTX_ALL)?;
                let mut element: IUIAutomationElement = uia.ElementFromPoint(POINT { x, y })?;
                let walker = uia.ControlViewWalker()?;
                // UIA_ScrollPatternId = 10003
                let pattern_id = UIA_PATTERN_ID(10003);
                for _ in 0..12 {
                    if let Ok(pattern) = element.GetCurrentPattern(pattern_id) {
                        if let Ok(scroll) = pattern.cast::<IUIAutomationScrollPattern>() {
                            if scroll
                                .CurrentVerticallyScrollable()
                                .map(|v| v.as_bool())
                                .unwrap_or(false)
                            {
                                let name = element
                                    .CurrentName()
                                    .map(|v| v.to_string())
                                    .unwrap_or_default();
                                let class = element
                                    .CurrentClassName()
                                    .map(|v| v.to_string())
                                    .unwrap_or_default();
                                let label = if !name.trim().is_empty() {
                                    name.trim().to_string()
                                } else if !class.trim().is_empty() {
                                    class.trim().to_string()
                                } else {
                                    "滚动区域".to_string()
                                };
                                return Ok(Some(label));
                            }
                        }
                    }
                    element = match walker.GetParentElement(&element) {
                        Ok(parent) => parent,
                        Err(_) => break,
                    };
                }
                Ok(None)
            })();
            if need_uninit {
                CoUninitialize();
            }
            result.ok().flatten()
        }
    }

    /// 尝试通过 UIAutomation 获取自绘引擎(如 Chrome/VSCode)的光标位置
    fn get_uia_caret_pos() -> Option<(i32, i32, i32)> {
        unsafe {
            // 初始化 COM 库
            let co_init = CoInitializeEx(None, COINIT_APARTMENTTHREADED);
            let need_uninit = co_init.is_ok() || co_init == windows::Win32::Foundation::S_FALSE;

            let result = (|| -> windows::core::Result<Option<(i32, i32, i32)>> {
                // 创建 IUIAutomation 实例
                let uia: IUIAutomation = CoCreateInstance(&CUIAutomation, None, CLSCTX_ALL)?;

                // 获取当前具有键盘焦点的元素
                let focused_element = uia.GetFocusedElement()?;

                // 请求 TextPattern 接口
                let pattern_id = UIA_PATTERN_ID(10014); // UIA_TextPatternId is 10014
                let pattern: IUnknown = focused_element.GetCurrentPattern(pattern_id)?;
                let text_pattern: IUIAutomationTextPattern = pattern.cast()?;

                // 获取当前选区数组（对于光标，通常是长度为1的选区）
                let selection = text_pattern.GetSelection()?;

                if selection.Length()? > 0 {
                    let range = selection.GetElement(0)?;

                    // 获取边界矩形数组 SAFEARRAY of doubles [x, y, width, height, x2, y2, ...]
                    let rects = range.GetBoundingRectangles()?;
                    if !rects.is_null() {
                        let lbound =
                            windows::Win32::System::Ole::SafeArrayGetLBound(rects, 1).unwrap_or(0);
                        let ubound =
                            windows::Win32::System::Ole::SafeArrayGetUBound(rects, 1).unwrap_or(-1);
                        let count = ubound - lbound + 1;

                        if count >= 4 {
                            let mut data_ptr: *mut std::ffi::c_void = std::ptr::null_mut();
                            if SafeArrayAccessData(rects, &mut data_ptr).is_ok()
                                && !data_ptr.is_null()
                            {
                                let f64_slice = std::slice::from_raw_parts(
                                    data_ptr as *const f64,
                                    count as usize,
                                );
                                let x = f64_slice[0];
                                let y = f64_slice[1];
                                let _width = f64_slice[2];
                                let height = f64_slice[3];

                                let _ = SafeArrayUnaccessData(rects);
                                let _ = SafeArrayDestroy(rects);

                                if x.is_finite() && y.is_finite() && height.is_finite() {
                                    let x_i32 = x as i32;
                                    let y_i32 = y as i32;
                                    let h_i32 = height as i32;

                                    // 检查坐标是否在合理范围内，防止 UIA 返回异常大数值导致后续计算溢出
                                    if x_i32 > -32000
                                        && x_i32 < 32000
                                        && y_i32 > -32000
                                        && y_i32 < 32000
                                    {
                                        return Ok(Some((
                                            x_i32,
                                            y_i32.saturating_add(h_i32),
                                            y_i32,
                                        )));
                                    }
                                }
                            }
                        }
                        let _ = SafeArrayDestroy(rects);
                    }
                }

                Ok(None)
            })();

            let pos = result.unwrap_or(None);

            if need_uninit {
                CoUninitialize();
            }

            pos
        }
    }

    /// 获取当前活动窗口的输入光标(Caret)屏幕坐标
    pub fn get_caret_pos() -> Option<(i32, i32, i32)> {
        unsafe {
            let hwnd = GetForegroundWindow();
            if hwnd.0.is_null() {
                return None;
            }
            let thread_id = GetWindowThreadProcessId(hwnd, None);
            let mut gui_info = GUITHREADINFO::default();
            gui_info.cbSize = std::mem::size_of::<GUITHREADINFO>() as u32;

            // 第一梯队：传统 GDI 获取
            if GetGUIThreadInfo(thread_id, &mut gui_info).is_ok() {
                if !gui_info.hwndCaret.0.is_null() {
                    let mut pt_bottom = POINT {
                        x: gui_info.rcCaret.left,
                        y: gui_info.rcCaret.bottom,
                    };
                    let mut pt_top = POINT {
                        x: gui_info.rcCaret.left,
                        y: gui_info.rcCaret.top,
                    };
                    if windows::Win32::Graphics::Gdi::ClientToScreen(
                        gui_info.hwndCaret,
                        &mut pt_bottom,
                    )
                    .as_bool()
                        && windows::Win32::Graphics::Gdi::ClientToScreen(
                            gui_info.hwndCaret,
                            &mut pt_top,
                        )
                        .as_bool()
                    {
                        return Some((pt_bottom.x, pt_bottom.y, pt_top.y));
                    }
                }
            }

            // 第二梯队：UIA 辅助功能获取（解决 Chrome/VSCode 等自绘光标）
            if let Some(pos) = Self::get_uia_caret_pos() {
                return Some(pos);
            }

            None
        }
    }

    /// 获取当前前台窗口句柄
    pub fn get_foreground_window() -> HWND {
        unsafe { GetForegroundWindow() }
    }

    /// 检查窗口是否可见
    pub fn is_window_visible(hwnd: HWND) -> bool {
        unsafe { IsWindowVisible(hwnd).as_bool() }
    }

    /// 获取窗口矩形区域
    pub fn get_window_rect(hwnd: HWND) -> Option<RECT> {
        let mut rect = RECT::default();
        unsafe {
            if GetWindowRect(hwnd, &mut rect).is_ok() {
                Some(rect)
            } else {
                None
            }
        }
    }

    /// 释放 Windows 键（通过发送哑键 0xFF 拦截并取消 Windows 开始菜单弹出）
    pub fn release_win_keys() {
        unsafe {
            let dummy_vk = VIRTUAL_KEY(0xFF);
            let inputs = [
                Self::create_key_input(dummy_vk, false),
                Self::create_key_input(dummy_vk, true),
            ];
            SendInput(&inputs, core::mem::size_of::<INPUT>() as i32);
        }
    }

    /// 强力恢复窗口焦点（处理跨线程输入附加）
    pub fn force_focus_window(hwnd: HWND) {
        if hwnd.0.is_null() {
            return;
        }

        unsafe {
            if !IsWindowVisible(hwnd).as_bool() {
                return;
            }
            let should_restore = IsIconic(hwnd).as_bool();

            let fg_hwnd = GetForegroundWindow();
            if fg_hwnd != hwnd {
                let fg_thread_id = GetWindowThreadProcessId(fg_hwnd, None);
                let target_thread_id = GetWindowThreadProcessId(hwnd, None);

                if fg_thread_id != 0 && target_thread_id != 0 && fg_thread_id != target_thread_id {
                    let _ = AttachThreadInput(fg_thread_id, target_thread_id, true);
                    let _ = SetForegroundWindow(hwnd);
                    if should_restore {
                        let _ = ShowWindow(hwnd, SW_RESTORE);
                    }
                    let _ = BringWindowToTop(hwnd);
                    let _ = AttachThreadInput(fg_thread_id, target_thread_id, false);
                } else {
                    let _ = SetForegroundWindow(hwnd);
                    if should_restore {
                        let _ = ShowWindow(hwnd, SW_RESTORE);
                    }
                    let _ = BringWindowToTop(hwnd);
                }
            }
        }
    }

    /// 无感显示置顶窗口（不夺取焦点）
    pub fn show_window_no_activate(hwnd: HWND) {
        unsafe {
            let _ = ShowWindow(hwnd, SW_SHOWNA);
            let _ = SetWindowPos(
                hwnd,
                Some(HWND_TOPMOST),
                0,
                0,
                0,
                0,
                SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW | SWP_NOACTIVATE,
            );
        }
    }

    /// 无激活显示普通窗口（不置顶）
    pub fn show_window_no_activate_normal(hwnd: HWND) {
        unsafe {
            let _ = ShowWindow(hwnd, SW_SHOWNA);
            // Bring to front without activation by temporarily toggling TOPMOST.
            let _ = SetWindowPos(
                hwnd,
                Some(HWND_TOPMOST),
                0,
                0,
                0,
                0,
                SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW | SWP_NOACTIVATE,
            );
            let _ = SetWindowPos(
                hwnd,
                None,
                0,
                0,
                0,
                0,
                SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW | SWP_NOACTIVATE,
            );
        }
    }

    /// 等待指定窗口获得焦点 (使用 usize 避免 HWND 的非 Send 约束)
    pub async fn wait_for_focus_raw(target_ptr: usize, timeout_ms: u64) -> bool {
        let start = std::time::Instant::now();
        while start.elapsed().as_millis() < timeout_ms as u128 {
            if unsafe { GetForegroundWindow().0 as usize == target_ptr } {
                return true;
            }
            tokio::task::yield_now().await;
            tokio::time::sleep(std::time::Duration::from_millis(10)).await;
        }
        unsafe { GetForegroundWindow().0 as usize == target_ptr }
    }

    /// 弹出错误消息框
    pub fn show_error_box(title: &str, msg: &str) {
        use windows::core::PCWSTR;
        let title_w: Vec<u16> = title.encode_utf16().chain(std::iter::once(0)).collect();
        let msg_w: Vec<u16> = msg.encode_utf16().chain(std::iter::once(0)).collect();

        unsafe {
            let _ = MessageBoxW(
                None,
                PCWSTR(msg_w.as_ptr()),
                PCWSTR(title_w.as_ptr()),
                MB_ICONERROR | MB_OK,
            );
        }
    }

    fn create_key_input(vk: VIRTUAL_KEY, is_up: bool) -> INPUT {
        INPUT {
            r#type: INPUT_KEYBOARD,
            Anonymous: INPUT_0 {
                ki: KEYBDINPUT {
                    wVk: vk,
                    dwFlags: if is_up {
                        KEYEVENTF_KEYUP
                    } else {
                        windows::Win32::UI::Input::KeyboardAndMouse::KEYBD_EVENT_FLAGS(0)
                    },
                    ..Default::default()
                },
            },
        }
    }
}
