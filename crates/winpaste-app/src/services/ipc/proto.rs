//! Wire contract with the mygo UI process (ui/internal/proto/proto.go).
//! Both sides are newline-delimited JSON over a Windows named pipe; keep the
//! field names in step with the Go file.

use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Item {
    pub id: i64,
    #[serde(rename = "type")]
    pub kind: String,
    pub preview: String,
    pub app: String,
    pub time: i64,
    pub pinned: bool,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub tags: Vec<String>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub has_thumb: bool,
    /// data URL of the image thumbnail, when the engine has it cached.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub thumb: String,
    /// Full path of a file/video entry, for the card subtitle.
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub path: String,
    /// Character count of the content, as the frontend shows it.
    #[serde(default)]
    pub chars: i32,
    /// Source application icon as a data URL (showSourceAppIcon in the frontend).
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub app_icon: String,
    /// 富文本条目的 HTML（已截断），UI 用它渲染样式而不是只显示纯文本。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub html: String,
    /// 使用次数：标签管理页“按频率”排序与卡片角标。
    #[serde(default)]
    pub use_count: i32,
    /// 文本 / 代码 / 链接条目的完整内容，标签页编辑弹窗用。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub content: String,
}

/// 已安装应用 / 指定扩展名的关联应用。
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct AppInfo {
    pub name: String,
    pub path: String,
}

/// 一个 OCR 词的包围盒（像素，相对送入识别的整张截图）。
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct OcrWord {
    pub text: String,
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
    #[serde(default)]
    pub line: i32,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Sticky {
    pub id: i64,
    pub content: String,
    pub kind: String,
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
    pub top: bool,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct Msg {
    pub t: String,

    // engine -> UI
    #[serde(default)]
    pub x: i32,
    #[serde(default)]
    pub y: i32,
    #[serde(default)]
    pub w: i32,
    #[serde(default)]
    pub h: i32,
    #[serde(default)]
    pub dark: bool,
    /// 紧凑模式（app.compact_mode），面板按它用紧凑卡片。
    #[serde(default)]
    pub compact: bool,
    /// Everything 可用时，面板才显示「应用 / 文件搜索」两个分类。
    #[serde(default)]
    pub app_search: bool,
    /// 该构建是否包含剪贴板历史（clipboard feature）。
    #[serde(default)]
    pub clipboard: bool,
    /// 该构建是否包含截图 / 录屏 / OCR（screen-capture feature）。
    #[serde(default)]
    pub screen_capture: bool,
    /// 顺序粘贴队列里的条目 id（空则 UI 不显示队列条）。
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub queue: Vec<i64>,
    /// update 消息为 true 时表示这是翻页，追加而不是替换。
    #[serde(default)]
    pub append: bool,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub items: Vec<Item>,
    #[serde(default)]
    pub total: i32,
    /// 面板最小尺寸（原版 minWidth 250 / minHeight 300）。
    #[serde(default)]
    pub min_w: i32,
    #[serde(default)]
    pub min_h: i32,
    /// 短提示文本（录屏完成后的保存路径等）。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub text: String,
    /// OCR 识别词，供自动马赛克按词框定位；`seq` 对应请求序号。
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub words: Vec<OcrWord>,
    /// 已安装的 OCR 语言标签（ocr_langs 消息）。
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub langs: Vec<String>,
    /// 窗口级录制要绑定的 HWND（十进制字符串，避免 JSON number 丢精度）。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub window_hwnd: String,
    /// region | window；缺省按 region 处理，保持旧 UI 兼容。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub capture_mode: String,
    /// 录制 HUD 显示的目标应用与窗口标题。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub app_name: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub window_title: String,
    /// 录制导出格式：mp4 | gif | webp；空表示沿用旧行为（15 秒内 GIF）。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub export_format: String,
    /// 导出倍速 0.2–2.0；0 表示 1.0。
    #[serde(default)]
    pub export_speed: f64,
    /// 录制音轨：off | system | mic | both（both = 系统声音 + 麦克风）。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub audio_mode: String,
    /// 边录边标注：UI 渲染好的透明 PNG 及其递增版本号。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub annot_path: String,
    #[serde(default)]
    pub annot_version: u64,

    // UI -> engine
    #[serde(default)]
    pub id: i64,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub ids: Vec<i64>,
    #[serde(default)]
    pub mode: String,
    #[serde(default)]
    pub q: String,
    #[serde(default)]
    pub seq: i32,
    /// 完整标签列表（tags 消息）
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub tags: Vec<String>,
    /// UI 进程 pid（ready 消息），引擎用它把前台权限交给面板。
    #[serde(default)]
    pub pid: u32,
    /// 设置读写：set 消息带 key/value，settings 消息带整份快照。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub key: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub value: String,
    #[serde(default, skip_serializing_if = "std::collections::HashMap::is_empty")]
    pub settings: std::collections::HashMap<String, String>,
    /// 标签管理：标签 → 条目数，以及标签 → 自定义颜色。
    #[serde(default, skip_serializing_if = "std::collections::HashMap::is_empty")]
    pub tags_info: std::collections::HashMap<String, i32>,
    #[serde(default, skip_serializing_if = "std::collections::HashMap::is_empty")]
    pub tag_colors: std::collections::HashMap<String, String>,
    /// 桌面便签：sticky 消息带一个，stickies 消息带全部（启动恢复）。
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub sticky: Option<Sticky>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub stickies: Vec<Sticky>,
    /// 默认打开程序：已安装应用与按扩展名关联的应用。
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub apps: Vec<AppInfo>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub related: Vec<AppInfo>,
    /// OCR 请求语言标签；空表示跟随系统语言。ocr / ocr_langs 用。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub lang: String,
    /// 图片路径：ocr / qr 请求带一个由 UI 写好的临时 PNG。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub path: String,
    /// ocr_result / qr_result 的失败原因。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub error: String,
    /// ocr_result 的非致命提示（语言包缺失后回退等）。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub warn: String,
    /// uia_element_result：控件类名与本地化控件类型。
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub class: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub role: String,
}

pub mod t {
    pub const SHOW: &str = "show";
    pub const UPDATE: &str = "update";
    pub const HIDE: &str = "hide";
    pub const PASTED: &str = "pasted";
    pub const PONG: &str = "pong";
    pub const STORAGE: &str = "storage";
    pub const CAPTURE: &str = "capture";
    pub const RECORD: &str = "record";
    pub const RECORD_STARTED: &str = "record_started";
    pub const RECORD_FAILED: &str = "record_failed";
    pub const RECORD_SAVED: &str = "record_saved";

    pub const READY: &str = "ready";
    pub const PASTE: &str = "paste";
    pub const COPY: &str = "copy";
    pub const PIN: &str = "pin";
    pub const DELETE: &str = "delete";
    pub const SEARCH: &str = "search";
    pub const HIDDEN: &str = "hidden";
    pub const PING: &str = "ping";
    pub const OPEN: &str = "open";
    pub const TAGS: &str = "tags";

    pub const GET_APPS: &str = "get_apps";
    pub const ADD_MANUAL: &str = "add_manual_item";
    pub const UPDATE_ITEM: &str = "update_item";
    pub const GET_CLEANUP: &str = "get_cleanup";
    pub const CLEANUP_ITEMS: &str = "cleanup_items";
    pub const APPS: &str = "apps";
    pub const SOUND: &str = "sound";

    pub const RECORD_START: &str = "record_start";
    pub const RECORD_PAUSE: &str = "record_pause";
    pub const RECORD_STOP: &str = "record_stop";
    pub const RECORD_CANCEL: &str = "record_cancel";
    pub const RECORD_CANCELLED: &str = "record_cancelled";
    pub const RECORD_ANNOT: &str = "record_annot";

    pub const OCR: &str = "ocr";
    pub const OCR_RESULT: &str = "ocr_result";
    pub const OCR_LANGS: &str = "ocr_langs";
    pub const QR: &str = "qr";
    pub const QR_RESULT: &str = "qr_result";
    /// Long screenshot: ask for the scrollable UIA container under a point.
    pub const UIA_SCROLL: &str = "uia_scroll";
    pub const UIA_SCROLL_RESULT: &str = "uia_scroll_result";
    /// Screenshot overlay: the UI Automation element under a physical point.
    pub const UIA_ELEMENT: &str = "uia_element";
    pub const UIA_ELEMENT_RESULT: &str = "uia_element_result";
}
