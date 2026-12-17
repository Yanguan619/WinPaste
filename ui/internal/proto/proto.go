// Package proto is the wire contract between the Rust engine (server) and this
// UI (client): newline-delimited JSON over a Windows named pipe.
//
// The Rust side mirrors these structs in crates/winpaste-app/src/services/ipc/proto.rs.
// Keep both sides in sync when a field changes.
package proto

// Item is one clipboard entry, already trimmed for rendering by the engine
// (list preview text, no full HTML payload).
type Item struct {
	ID       int64    `json:"id"`
	Type     string   `json:"type"` // text | code | url | rich_text | image | file | gif | video
	Preview  string   `json:"preview"`
	App      string   `json:"app"`
	Time     int64    `json:"time"` // unix ms
	Pinned   bool     `json:"pinned"`
	Tags     []string `json:"tags,omitempty"`
	HasThumb bool     `json:"has_thumb,omitempty"`
	Thumb    string   `json:"thumb,omitempty"`    // data URL of the thumbnail
	Path     string   `json:"path,omitempty"`     // file/video path
	Chars    int      `json:"chars,omitempty"`    // content length
	AppIcon  string   `json:"app_icon,omitempty"` // data URL of the source app icon
	Html     string   `json:"html,omitempty"`     // rich-text HTML for styled preview
	UseCount int      `json:"use_count,omitempty"`
	// Content is the full text of text/code/url entries for the tag editor.
	Content string `json:"content,omitempty"`
}

// AppInfo is one installed application: display name and executable path.
type AppInfo struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// OcrWord is one recognized word's bounding box in screenshot pixels.
// The overlay uses it for "auto mosaic" and for placing OCR hit targets.
type OcrWord struct {
	Text string `json:"text"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
	Line int    `json:"line,omitempty"`
}

// Sticky 是一张桌面便签。
type Sticky struct {
	ID      int64  `json:"id"`
	Content string `json:"content"`
	Kind    string `json:"kind"`
	X       int    `json:"x"`
	Y       int    `json:"y"`
	W       int    `json:"w"`
	H       int    `json:"h"`
	Top     bool   `json:"top"`
}

// Msg is one line of the protocol. Every message carries T; the rest is
// optional and only meaningful for the matching T.
type Msg struct {
	T string `json:"t"`

	// Engine -> UI
	X       int  `json:"x,omitempty"`
	Y       int  `json:"y,omitempty"`
	W       int  `json:"w,omitempty"`
	H       int  `json:"h,omitempty"`
	Dark    bool `json:"dark,omitempty"`
	Compact bool `json:"compact,omitempty"`
	// AppSearch 为真时面板才显示「应用 / 文件搜索」分类（Everything 可用）。
	AppSearch bool `json:"app_search,omitempty"`
	// Clipboard / ScreenCapture 是引擎构建的能力位：false 表示该构建裁掉了
	// 对应功能，面板和托盘据此隐藏入口。
	Clipboard     bool    `json:"clipboard,omitempty"`
	ScreenCapture bool    `json:"screen_capture,omitempty"`
	Queue         []int64 `json:"queue,omitempty"`  // 顺序粘贴队列
	Append        bool    `json:"append,omitempty"` // update 为翻页追加
	Items         []Item  `json:"items,omitempty"`
	Total         int     `json:"total,omitempty"`
	MinW          int     `json:"min_w,omitempty"`
	MinH          int     `json:"min_h,omitempty"`

	// UI -> engine
	ID   int64    `json:"id,omitempty"`
	IDs  []int64  `json:"ids,omitempty"`
	Mode string   `json:"mode,omitempty"` // plain | rich
	Q    string   `json:"q,omitempty"`
	Seq  int      `json:"seq,omitempty"`
	Tags []string `json:"tags,omitempty"` // full tag list for TTags
	// PID is the UI process id, sent with ready so the engine can grant it
	// foreground rights for the panel.
	PID int `json:"pid,omitempty"`

	// Settings
	Key      string            `json:"key,omitempty"`
	Value    string            `json:"value,omitempty"`
	Settings map[string]string `json:"settings,omitempty"`

	// 标签管理
	TagsInfo  map[string]int    `json:"tags_info,omitempty"`
	TagColors map[string]string `json:"tag_colors,omitempty"`

	// Toast 短提示（引擎推来，UI 显示几秒后自动消失）
	Text string `json:"text,omitempty"`
	// OCR / 二维码：words 是识别词框，langs 是已安装语言，path 是临时 PNG。
	Words []OcrWord `json:"words,omitempty"`
	Langs []string  `json:"langs,omitempty"`
	Lang  string    `json:"lang,omitempty"`
	Path  string    `json:"path,omitempty"`
	Error string    `json:"error,omitempty"`
	Warn  string    `json:"warn,omitempty"`
	// uia_element_result：控件类名与本地化控件类型。
	Class string `json:"class,omitempty"`
	Role  string `json:"role,omitempty"`

	// 窗口级录制：hwnd 以十进制字符串传输，避免 JSON number 在跨语言
	// 解析时丢 64 位精度；capture_mode = region | window。
	WindowHwnd  string `json:"window_hwnd,omitempty"`
	CaptureMode string `json:"capture_mode,omitempty"`
	AppName     string `json:"app_name,omitempty"`
	WindowTitle string `json:"window_title,omitempty"`

	// 录制导出：format = mp4 | gif | webp；speed 0.2–2.0（0 = 1.0）。
	ExportFormat string  `json:"export_format,omitempty"`
	ExportSpeed  float64 `json:"export_speed,omitempty"`
	// AudioMode = off | system | mic | both（both = 系统声音 + 麦克风）。
	AudioMode string `json:"audio_mode,omitempty"`
	// 边录边标注：透明 PNG 路径 + 递增版本号。
	AnnotPath    string `json:"annot_path,omitempty"`
	AnnotVersion uint64 `json:"annot_version,omitempty"`

	// 桌面便签
	Sticky   *Sticky  `json:"sticky,omitempty"`
	Stickies []Sticky `json:"stickies,omitempty"`

	// 默认打开程序：已安装应用与按扩展名关联的应用
	Apps    []AppInfo `json:"apps,omitempty"`
	Related []AppInfo `json:"related,omitempty"`
}

// Message types.
const (
	// Engine -> UI
	TShow    = "show"   // pop the panel at the cursor with Items (full snapshot)
	TUpdate  = "update" // replace Items while the panel is open
	THide    = "hide"   // hide (hotkey pressed again)
	TPasted  = "pasted" // paste finished; UI hides
	TPong    = "pong"
	TStorage = "storage" // storage warning: total, x (limit), y (deletable)
	TThumb   = "thumb"   // q = data URL of the thumbnail for ID
	TApps    = "apps"    // installed apps (and related apps for Q type)
	TSound   = "sound"   // q = copy | paste
	TCapture = "capture" // take a screenshot of the monitor under the cursor
	TRecord  = "record"  // open the selection overlay in recording mode

	// Engine -> UI: recording lifecycle (the engine captures and encodes).
	TRecordStarted = "record_started"
	TRecordFailed  = "record_failed"
	TRecordSaved   = "record_saved"

	// UI -> engine
	TReady  = "ready"  // UI connected and painted once
	TPaste  = "paste"  // paste item ID in Mode (plain | rich)
	TCopy   = "copy"   // copy item ID, no paste
	TPin    = "pin"    // toggle pin of ID
	TDelete = "delete" // delete IDs
	TSearch = "search" // Q changed (engine may answer with TUpdate)
	THidden = "hidden" // panel hid itself (blur / escape)
	TPing   = "ping"
	TOpen   = "open" // open ID with its default app
	TTags   = "tags" // replace the tag list of ID with Tags

	// 设置 / 标签管理扩展
	TGetApps      = "get_apps"
	TAddManual    = "add_manual_item"
	TUpdateItem   = "update_item"
	TGetCleanup   = "get_cleanup"
	TCleanupItems = "cleanup_items"

	// UI -> engine: recording session (rect is physical screen pixels).
	TRecordStart     = "record_start"
	TRecordPause     = "record_pause"
	TRecordStop      = "record_stop"
	TRecordCancel    = "record_cancel"
	TRecordCancelled = "record_cancelled"
	TRecordAnnot     = "record_annot"

	// OCR / 二维码（本地，Windows.Media.Ocr / rqrr）
	TOcr             = "ocr"               // q/path = 临时 PNG，lang = 语言标签，seq 对应结果
	TOcrResult       = "ocr_result"        // text, words, warn/error
	TOcrLangs        = "ocr_langs"         // langs = 已安装语言
	TQr              = "qr"                // path = 临时 PNG
	TQrResult        = "qr_result"         // text 或 error
	TUiaScroll       = "uia_scroll"        // x/y = 物理屏幕点
	TUiaScrollResult = "uia_scroll_result" // text = 可滚动容器名（空表示没找到）
	// 截图悬停：x/y = 物理屏幕点；结果回传控件矩形、名称、类名与
	// 本地化控件类型（role）。w/h 为 0 表示没有可用元素。
	TUiaElement       = "uia_element"
	TUiaElementResult = "uia_element_result"
)
