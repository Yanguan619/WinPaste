use crate::services::clipboard::{
    build_entry_preview, derive_rich_text_content, truncate_html_for_preview,
};
use winpaste_core::app_state::{AppDataDir, SessionHistory};
use winpaste_core::domain::models::{starts_with_ci, ClipboardEntry};
use winpaste_core::error::{AppError, AppResult};
use winpaste_core::runtime::State;
use winpaste_infra::database::DbState;
use winpaste_infra::infrastructure::repository::clipboard_repo::{
    ClipboardRepository, StorageUsage,
};
use winpaste_infra::infrastructure::repository::tag_repo::TagRepository;

fn normalize_rich_text_item_content(item: &mut ClipboardEntry) {
    if item.content_type != "rich_text" {
        return;
    }

    let normalized = derive_rich_text_content(&item.content, item.html_content.as_deref());
    if !normalized.trim().is_empty() {
        item.content = normalized;
    }
}

/// Per-session cache of generated list thumbnails (`entry_id -> data URL`).
static IMAGE_THUMB_CACHE: std::sync::OnceLock<std::sync::Mutex<ByteCache>> =
    std::sync::OnceLock::new();

/// Base64 thumbnails are much larger than the decoded 160 px image. Keep the
/// session cache useful without letting hundreds of screenshots pin tens of MB.
const IMAGE_THUMB_CACHE_MAX_BYTES: usize = 8 * 1024 * 1024;

/// Byte-bounded cache with oldest-first eviction. Order is explicit because a
/// plain HashMap gives no eviction order and the previous `len() > N` reset
/// could still retain hundreds of large data URLs.
struct ByteCache {
    values: std::collections::HashMap<i64, String>,
    order: std::collections::VecDeque<i64>,
    bytes: usize,
}

impl ByteCache {
    fn new() -> Self {
        Self {
            values: std::collections::HashMap::new(),
            order: std::collections::VecDeque::new(),
            bytes: 0,
        }
    }

    fn get(&self, entry_id: i64) -> Option<String> {
        self.values.get(&entry_id).cloned()
    }

    fn insert(&mut self, entry_id: i64, value: String, max_bytes: usize) {
        if let Some(old) = self.values.get(&entry_id) {
            self.bytes = self.bytes.saturating_sub(old.len());
            self.bytes += value.len();
            self.values.insert(entry_id, value);
            return;
        }

        self.bytes += value.len();
        self.order.push_back(entry_id);
        self.values.insert(entry_id, value);
        while self.bytes > max_bytes {
            let Some(old_id) = self.order.pop_front() else {
                break;
            };
            if let Some(old) = self.values.remove(&old_id) {
                self.bytes = self.bytes.saturating_sub(old.len());
            }
        }
    }

    fn remove(&mut self, entry_id: i64) {
        if let Some(old) = self.values.remove(&entry_id) {
            self.bytes = self.bytes.saturating_sub(old.len());
            self.order.retain(|id| *id != entry_id);
        }
    }

    fn clear(&mut self) {
        self.values.clear();
        self.order.clear();
        self.bytes = 0;
    }
}

/// Pending thumbnail jobs carry only an entry id. The worker resolves the
/// image from SQLite or the session list when it starts, so a page of
/// screenshots no longer pins their multi-MB base64 payloads in the backlog.
struct ThumbJob {
    entry_id: i64,
}

const IMAGE_THUMB_QUEUE_MAX_JOBS: usize = 256;

/// Queue + bounded worker pool for background thumbnail decoding (multi-MB
/// images). Results are streamed back via `clipboard-thumbnail`, so list and
/// search responses never wait for the image decode.
struct ThumbQueue {
    items: std::collections::VecDeque<ThumbJob>,
    /// Mirrors `items` so de-duping is O(1) instead of a linear scan.
    ids: std::collections::HashSet<i64>,
}

static IMAGE_THUMB_QUEUE: std::sync::OnceLock<std::sync::Mutex<ThumbQueue>> =
    std::sync::OnceLock::new();
static IMAGE_THUMB_WORKERS: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
const IMAGE_THUMB_MAX_WORKERS: usize = 3;

fn thumb_queue() -> &'static std::sync::Mutex<ThumbQueue> {
    IMAGE_THUMB_QUEUE.get_or_init(|| {
        std::sync::Mutex::new(ThumbQueue {
            items: std::collections::VecDeque::new(),
            ids: std::collections::HashSet::new(),
        })
    })
}

fn read_cached_thumbnail(entry_id: i64) -> Option<String> {
    IMAGE_THUMB_CACHE
        .get_or_init(|| std::sync::Mutex::new(ByteCache::new()))
        .lock()
        .unwrap()
        .get(entry_id)
}

fn store_cached_thumbnail(entry_id: i64, thumb: String) -> String {
    IMAGE_THUMB_CACHE
        .get_or_init(|| std::sync::Mutex::new(ByteCache::new()))
        .lock()
        .unwrap()
        .insert(entry_id, thumb.clone(), IMAGE_THUMB_CACHE_MAX_BYTES);
    thumb
}

/// Per-session cache of resized hover-preview images (`entry_id -> data URL`).
/// Generated only when a caller explicitly asks for a hover preview; the Go
/// panel uses list thumbnails directly and never triggers this cache.
static IMAGE_HOVER_PREVIEW_CACHE: std::sync::OnceLock<std::sync::Mutex<ByteCache>> =
    std::sync::OnceLock::new();
const IMAGE_HOVER_PREVIEW_CACHE_MAX_BYTES: usize = 8 * 1024 * 1024;

/// Longest edge of the hover-preview image (physical px). The compact preview
/// displays media at up to ~520 CSS px, so 1024 stays sharp on 2x displays.
pub const HOVER_PREVIEW_MAX_DIM: u32 = 1024;
/// Content below this size is returned as-is: the renderer decodes it fast
/// enough, and passthrough preserves animated GIFs. Anything larger gets the
/// (static, resized) WebP preview instead.
const HOVER_PREVIEW_ORIGINAL_MAX_CHARS: usize = 1_500_000;

fn read_cached_hover_preview(entry_id: i64) -> Option<String> {
    let cache = IMAGE_HOVER_PREVIEW_CACHE.get_or_init(|| std::sync::Mutex::new(ByteCache::new()));
    cache.lock().unwrap().get(entry_id)
}

fn store_cached_hover_preview(entry_id: i64, preview: String) -> String {
    let cache = IMAGE_HOVER_PREVIEW_CACHE.get_or_init(|| std::sync::Mutex::new(ByteCache::new()));
    cache.lock().unwrap().insert(
        entry_id,
        preview.clone(),
        IMAGE_HOVER_PREVIEW_CACHE_MAX_BYTES,
    );
    preview
}

pub fn invalidate_hover_preview(entry_id: i64) {
    let cache = IMAGE_HOVER_PREVIEW_CACHE.get_or_init(|| std::sync::Mutex::new(ByteCache::new()));
    cache.lock().unwrap().remove(entry_id);
}

fn clear_hover_preview_cache() {
    let cache = IMAGE_HOVER_PREVIEW_CACHE.get_or_init(|| std::sync::Mutex::new(ByteCache::new()));
    cache.lock().unwrap().clear();
}

/// Drop image-derived memory when the panel is hidden. The next show rebuilds
/// thumbnails lazily from disk; idle residency matters more than avoiding one
/// decode after reopening.
pub fn clear_image_caches() {
    if let Some(cache) = IMAGE_THUMB_CACHE.get() {
        cache.lock().unwrap().clear();
    }
    if let Some(cache) = IMAGE_HOVER_PREVIEW_CACHE.get() {
        cache.lock().unwrap().clear();
    }
    if let Some(queue) = IMAGE_THUMB_QUEUE.get() {
        let mut q = queue.lock().unwrap();
        q.items.clear();
        q.ids.clear();
    }
}

fn ensure_thumbnail_workers() {
    let Some(app) = crate::GLOBAL_APP_HANDLE.get().cloned() else {
        return;
    };
    if thumb_queue().lock().unwrap().items.is_empty() {
        return;
    }
    let mut spawned = 0;
    while spawned < IMAGE_THUMB_MAX_WORKERS {
        if IMAGE_THUMB_WORKERS.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
            >= IMAGE_THUMB_MAX_WORKERS
        {
            IMAGE_THUMB_WORKERS.fetch_sub(1, std::sync::atomic::Ordering::Relaxed);
            break;
        }
        spawned += 1;
        let app = app.clone();
        std::thread::spawn(move || thumbnail_worker_loop(app));
    }
}

fn thumbnail_worker_loop(app: winpaste_core::runtime::AppHandle) {
    loop {
        let Some(job) = dequeue_thumbnail() else {
            break;
        };
        let entry_id = job.entry_id;
        let content = if entry_id > 0 {
            app.try_state::<DbState>()
                .and_then(|state| state.search_repo.get_entry_content(entry_id).ok().flatten())
        } else {
            app.try_state::<SessionHistory>().and_then(|session| {
                let items = session.0.lock().ok()?;
                items
                    .iter()
                    .find(|i| i.id == entry_id)
                    .map(|i| i.content.clone())
            })
        };
        let Some(content) = content else {
            continue;
        };
        if let Some(thumb) =
            crate::services::clipboard::build_image_thumbnail_data_url(&content, 160)
        {
            let thumb = store_cached_thumbnail(entry_id, thumb);
            let _ = app.emit("clipboard-thumbnail", (entry_id, thumb));
        }
    }
    IMAGE_THUMB_WORKERS.fetch_sub(1, std::sync::atomic::Ordering::Relaxed);
    // Lost-wakeup guard: items may have been queued while we were draining.
    ensure_thumbnail_workers();
}

/// Take the next pending job, keeping the byte/id bookkeeping in sync.
fn dequeue_thumbnail() -> Option<ThumbJob> {
    let mut q = thumb_queue().lock().unwrap();
    let item = q.items.pop_front()?;
    q.ids.remove(&item.entry_id);
    Some(item)
}

/// Push a job, evicting the oldest backlog entries until the queue is back
/// under `max_jobs`. Split out from [`enqueue_thumbnail`] so the eviction
/// policy is testable without mutating global state.
fn push_thumbnail_job(q: &mut ThumbQueue, entry_id: i64, max_jobs: usize) {
    // Dedupe: the same entry may appear in two overlapping list loads.
    if !q.ids.insert(entry_id) {
        return;
    }
    q.items.push_back(ThumbJob { entry_id });

    while q.items.len() > max_jobs {
        match q.items.pop_front() {
            Some(job) => {
                q.ids.remove(&job.entry_id);
            }
            None => break,
        }
    }
}

/// Queue a thumbnail generation. The worker pool streams results via the
/// `clipboard-thumbnail` event, so list/search responses never wait for the
/// (multi-MB) image decode.
fn enqueue_thumbnail(entry_id: i64) {
    {
        let mut q = thumb_queue().lock().unwrap();
        push_thumbnail_job(&mut q, entry_id, IMAGE_THUMB_QUEUE_MAX_JOBS);
    }
    ensure_thumbnail_workers();
}

/// Trim an entry for list display.
///
/// `data:` image payloads are multi-MB base64 — shipping a full default page
/// over IPC made "clear the search box" freeze the panel (a 201-item page with
/// a few screenshots is 20+ MB). The list only needs the thumbnail, which is
/// served via `preview` (from the session cache, or generated in the background
/// and streamed back); the full content is fetched lazily by id through
/// `get_clipboard_content` (copy/paste/open already resolve it server-side).
/// SVG data URLs are tiny and kept as-is (no decoder for them anyway).
fn list_ready_entry(mut entry: ClipboardEntry) -> ClipboardEntry {
    if entry.content_type == "image"
        && starts_with_ci(&entry.content, "data:")
        && !starts_with_ci(&entry.content, "data:image/svg")
    {
        if !entry.preview.starts_with("data:") {
            if let Some(thumb) = read_cached_thumbnail(entry.id) {
                entry.preview = thumb;
            } else {
                // The response uses the placeholder; the worker reloads the
                // payload by id so the multi-MB base64 never sits in the queue.
                enqueue_thumbnail(entry.id);
            }
        }
        entry.content = String::new();
    }
    entry
}

// async: the response carries up to PAGE pages of entries; serde JSON +
// thumbnail generation must not run on the main thread (it used to freeze the
// panel on every default-list load, i.e. whenever the search box was cleared).
pub async fn get_clipboard_history(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    limit: i32,
    offset: i32,
    content_type: Option<String>,
) -> AppResult<Vec<ClipboardEntry>> {
    // 1. Get history from repository
    let mut history = state
        .repo
        .get_history(limit, offset, content_type.as_deref())?;

    // 2. Add session history items (non-persisted) ONLY on the first page
    if offset == 0 {
        let session_items = session.inner().0.lock().unwrap();
        for item in session_items.iter().rev() {
            if let Some(ct) = content_type.as_deref() {
                if item.content_type != ct {
                    continue;
                }
            }
            // Avoid duplicates: if item is already in DB, it will have id > 0
            if !history.iter().any(|h| h.id == item.id && item.id != 0) {
                history.push(item.clone());
            }
        }
    }

    // 3. Apply stable sorting: Pinned -> Pinned Order -> Timestamp -> ID
    // This MUST match the repository's logic to maintain pagination stability
    history.sort_by(|a, b| {
        b.is_pinned
            .cmp(&a.is_pinned)
            .then_with(|| b.pinned_order.cmp(&a.pinned_order))
            .then_with(|| b.timestamp.cmp(&a.timestamp))
            .then_with(|| b.id.cmp(&a.id))
    });

    // 4. Truncate to limit
    if history.len() > limit as usize {
        history.truncate(limit as usize);
    }

    // 5. Truncate content for UI performance
    for item in &mut history {
        normalize_rich_text_item_content(item);

        if (item.content_type == "text"
            || item.content_type == "code"
            || item.content_type == "url"
            || item.content_type == "rich_text")
            && item.content.chars().count() > 2000
        {
            item.content = format!(
                "{}... [Truncated for speed]",
                item.content.chars().take(2000).collect::<String>()
            );
        }

        if let Some(ref html) = item.html_content {
            if html.chars().count() > 5000 {
                item.html_content = truncate_html_for_preview(html);
            }
        }

        if item.content_type == "text"
            || item.content_type == "code"
            || item.content_type == "url"
            || item.content_type == "rich_text"
        {
            item.preview = build_entry_preview(
                &item.content_type,
                &item.content,
                item.html_content.as_deref(),
            );
        }
    }

    // Serve list-safe entries (thumbnails only for base64 images).
    let history: Vec<ClipboardEntry> = history.into_iter().map(list_ready_entry).collect();

    Ok(history)
}

// async: a LIKE '%..%' search is a full table scan. As a non-async command it
// ran on the main thread and froze the whole app (tray included) on large DBs.
// Matching semantics live in ClipboardEntry::searchable_text(): base64 `data:`
// images never match, local file origins (source_file_path) do, and oversized
// content is capped so a keystroke never lowercases/copies hundreds of MB.
pub async fn search_clipboard_history(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    search_term: String,
    limit: i32,
) -> AppResult<Vec<ClipboardEntry>> {
    // New keystroke supersedes any in-flight search: older ones bail out at
    // the next batch boundary instead of piling up on the search connection
    // mutex. Search now runs on its own read-only connection, so it no longer
    // competes with paste/bookkeeping work on the write connection.
    winpaste_infra::infrastructure::repository::clipboard_repo::bump_search_generation();
    let mut history = state.search_repo.search(&search_term, limit)?;

    let term = search_term.to_lowercase();
    let session_items = session.inner().0.lock().unwrap();
    for item in session_items.iter().rev() {
        let matches = item.searchable_text().to_lowercase().contains(&term)
            || item.source_app.to_lowercase().contains(&term)
            || item.tags.iter().any(|t| t.to_lowercase().contains(&term));

        if matches {
            if !history.iter().any(|h| h.id == item.id && item.id != 0) {
                history.push(item.clone());
            }
        }
    }
    history.sort_by(|a, b| b.timestamp.cmp(&a.timestamp).then_with(|| b.id.cmp(&a.id)));
    if history.len() > limit as usize {
        history.truncate(limit as usize);
    }

    for item in &mut history {
        normalize_rich_text_item_content(item);

        if (item.content_type == "text"
            || item.content_type == "code"
            || item.content_type == "url"
            || item.content_type == "rich_text")
            && item.content.chars().count() > 2000
        {
            item.content = format!(
                "{}... [Truncated for speed]",
                item.content.chars().take(2000).collect::<String>()
            );
        }

        if let Some(ref html) = item.html_content {
            if html.chars().count() > 5000 {
                item.html_content = truncate_html_for_preview(html);
            }
        }

        if item.content_type == "text"
            || item.content_type == "code"
            || item.content_type == "url"
            || item.content_type == "rich_text"
        {
            item.preview = build_entry_preview(
                &item.content_type,
                &item.content,
                item.html_content.as_deref(),
            );
        }
    }

    // Serve list-safe entries (thumbnails only for base64 images).
    let history: Vec<ClipboardEntry> = history.into_iter().map(list_ready_entry).collect();

    Ok(history)
}

/// 自绘面板（ui/ 的 mygo 进程）用的列表快照：与前端同口径（富文本归一化、
/// 截断、预览、缩略图），只保留渲染需要的字段。
pub(crate) fn panel_snapshot(
    app: &winpaste_core::runtime::AppHandle,
    limit: i32,
    offset: i32,
) -> (Vec<crate::services::ipc::proto::Item>, i32) {
    let t0 = std::time::Instant::now();

    let state = app.state::<DbState>();
    let session = app.state::<SessionHistory>();

    let mut history = match state.repo.get_history(limit, offset, None) {
        Ok(history) => history,
        Err(e) => {
            winpaste_core::error!("[PANEL] history query failed: {}", e);
            Vec::new()
        }
    };
    let t_query = t0.elapsed();

    // 会话里的未持久化条目只算在第一页，翻页时不能重复插进来。
    if offset == 0 {
        let session_items = session.inner().0.lock().unwrap();
        for item in session_items.iter().rev() {
            if !history.iter().any(|h| h.id == item.id && item.id != 0) {
                history.push(item.clone());
            }
        }
    }
    history.sort_by(|a, b| {
        b.is_pinned
            .cmp(&a.is_pinned)
            .then_with(|| b.pinned_order.cmp(&a.pinned_order))
            .then_with(|| b.timestamp.cmp(&a.timestamp))
            .then_with(|| b.id.cmp(&a.id))
    });
    if history.len() > limit as usize {
        history.truncate(limit as usize);
    }

    for item in &mut history {
        normalize_rich_text_item_content(item);

        if matches!(
            item.content_type.as_str(),
            "text" | "code" | "url" | "rich_text"
        ) && item.content.chars().count() > 2000
        {
            item.content = format!(
                "{}... [Truncated for speed]",
                item.content.chars().take(2000).collect::<String>()
            );
        }

        if let Some(ref html) = item.html_content {
            if html.chars().count() > 5000 {
                item.html_content = truncate_html_for_preview(html);
            }
        }

        if matches!(
            item.content_type.as_str(),
            "text" | "code" | "url" | "rich_text"
        ) {
            item.preview = build_entry_preview(
                &item.content_type,
                &item.content,
                item.html_content.as_deref(),
            );
        }
    }

    let history: Vec<ClipboardEntry> = history.into_iter().map(list_ready_entry).collect();
    let t_post = t0.elapsed();
    // total 必须是库里的真实总数（不是这一页的长度），UI 靠它判断还能不能翻页。
    let total = state.repo.get_count().unwrap_or(history.len() as i64) as i32;
    let t_count = t0.elapsed();
    let items = entries_to_items(history);
    winpaste_core::info!(
        ">>> [PERF] snapshot query={:?} post={:?} count={:?} items={:?} n={}",
        t_query,
        t_post - t_query,
        t_count - t_post,
        t0.elapsed() - t_count,
        items.len()
    );
    (items, total)
}

/// 列表条目 → 面板协议项。快照和搜索共用同一条转换，保证两种列表长得一样。
pub(crate) fn entries_to_items(
    history: Vec<ClipboardEntry>,
) -> Vec<crate::services::ipc::proto::Item> {
    history
        .into_iter()
        .enumerate()
        .map(|(idx, entry)| {
            // 来源应用图标按可执行路径提取，并在 infra 内按路径缓存；路径缺失
            // 或提取失败时留空，面板会回退到条目类型图标。
            #[cfg(feature = "app-search")]
            let app_icon = entry
                .source_app_path
                .as_deref()
                .map(str::trim)
                .filter(|path| !path.is_empty())
                .and_then(|path| {
                    winpaste_infra::infrastructure::windows_api::apps::get_executable_icon(
                        path.to_string(),
                    )
                    .ok()
                    .flatten()
                })
                .unwrap_or_default();
            #[cfg(not(feature = "app-search"))]
            let app_icon = String::new();
            let is_image = matches!(entry.content_type.as_str(), "image" | "gif");
            // list_ready_entry 把「已缓存」的缩略图放进了 preview；没缓存的这里再
            // 查一次磁盘缓存。缩略图是 data URL，几十 KB，只给前 80 条免得快照太重。
            let thumb = if is_image && idx < 80 {
                if entry.preview.starts_with("data:") {
                    entry.preview.clone()
                } else {
                    read_cached_thumbnail(entry.id).unwrap_or_default()
                }
            } else {
                String::new()
            };
            // 图片的预览文本默认是 "[Image Content]"，一屏截图全是同一行；
            // 文件名比这个占位符有用。
            let preview = if is_image {
                match entry.source_file_path.as_deref().and_then(|p| {
                    std::path::Path::new(p)
                        .file_name()
                        .and_then(|n| n.to_str())
                        .map(|n| n.to_string())
                }) {
                    Some(name) => name,
                    None => "图片".to_string(),
                }
            } else {
                entry.preview.clone()
            };
            let path = match entry.content_type.as_str() {
                "file" | "video" => entry.content.clone(),
                _ => String::new(),
            };
            // 视频抽不出首帧（没有解码器），用 Explorer 的缩略图，效果一致。
            let thumb = if thumb.is_empty() && entry.content_type == "video" && idx < 40 {
                winpaste_infra::infrastructure::windows_api::shell_thumb::thumbnail_data_url(
                    &path, 240,
                )
                .unwrap_or_default()
            } else {
                thumb
            };
            // 标签页的编辑弹窗需要可编辑的原文；列表预览会把长文本截到 500 字。
            // 只给纯文本类、且限制长度，避免搜索快照过大。
            let content = if matches!(entry.content_type.as_str(), "text" | "code" | "url")
                && entry.content.chars().count() <= 20_000
            {
                entry.content.clone()
            } else {
                String::new()
            };
            crate::services::ipc::proto::Item {
                id: entry.id,
                kind: entry.content_type.clone(),
                preview,
                app: entry.source_app.clone(),
                time: entry.timestamp,
                pinned: entry.is_pinned,
                tags: entry.tags.clone(),
                has_thumb: is_image,
                thumb,
                path,
                chars: entry.content.chars().count() as i32,
                app_icon,
                html: entry.html_content.clone().unwrap_or_default(),
                use_count: entry.use_count,
                content,
            }
        })
        .collect()
}

/// 存储用量快照（未置顶且无标签的记录数 / 上限 / 建议清理条数）。
pub fn get_storage_status(state: State<'_, DbState>) -> AppResult<Option<StorageUsage>> {
    let conn = state
        .conn
        .lock()
        .map_err(|e| AppError::Internal(e.to_string()))?;
    state
        .repo
        .storage_usage_with_conn(&conn)
        .map_err(AppError::from)
}

/// “清理模式”列表：可清理候选（最旧的 20% 上限条数，未置顶、无标签）。
pub async fn get_cleanup_candidates(state: State<'_, DbState>) -> AppResult<Vec<ClipboardEntry>> {
    let mut entries = {
        let conn = state
            .conn
            .lock()
            .map_err(|e| AppError::Internal(e.to_string()))?;
        let deletable = state
            .repo
            .storage_usage_with_conn(&conn)?
            .map(|usage| usage.deletable)
            .unwrap_or(0);
        state.repo.cleanup_candidates_with_conn(&conn, deletable)?
    };

    // 与 get_clipboard_history 保持一致：富文本归一化 + 截断 + 列表缩略图
    for item in &mut entries {
        normalize_rich_text_item_content(item);

        if matches!(
            item.content_type.as_str(),
            "text" | "code" | "url" | "rich_text"
        ) && item.content.chars().count() > 2000
        {
            item.content = format!(
                "{}... [Truncated for speed]",
                item.content.chars().take(2000).collect::<String>()
            );
        }

        if let Some(ref html) = item.html_content {
            if html.chars().count() > 5000 {
                item.html_content = truncate_html_for_preview(html);
            }
        }

        if matches!(
            item.content_type.as_str(),
            "text" | "code" | "url" | "rich_text"
        ) {
            item.preview = build_entry_preview(
                &item.content_type,
                &item.content,
                item.html_content.as_deref(),
            );
        }
    }

    Ok(entries.into_iter().map(list_ready_entry).collect())
}

/// 批量删除（清理模式的“全部删除”）：逐条删除并通知前端移除。
pub fn delete_clipboard_entries(
    app_handle: winpaste_core::runtime::AppHandle,
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    app_data: State<'_, AppDataDir>,
    ids: Vec<i64>,
) -> AppResult<usize> {
    {
        let mut session_items = session.inner().0.lock().unwrap();
        session_items.retain(|item| !ids.contains(&item.id));
    }

    let mut removed = 0usize;
    let data_dir = app_data.0.lock().unwrap();
    for id in ids {
        if id <= 0 {
            continue;
        }
        invalidate_hover_preview(id);
        if state.repo.delete(id, Some(&data_dir)).is_ok() {
            removed += 1;
            let _ = app_handle.emit("clipboard-removed", id);
        }
    }
    Ok(removed)
}

pub fn delete_clipboard_entry(
    app_handle: winpaste_core::runtime::AppHandle,
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    app_data: State<'_, AppDataDir>,
    id: i64,
) -> AppResult<()> {
    {
        let mut session_items = session.inner().0.lock().unwrap();
        session_items.retain(|item| item.id != id);
    }
    // SQLite rowids are reused after delete; drop the stale preview so a new
    // entry that takes over this id never shows the old image.
    invalidate_hover_preview(id);

    if id > 0 {
        let data_dir = app_data.0.lock().unwrap();
        state.repo.delete(id, Some(&data_dir))?;
    }
    let _ = app_handle.emit("clipboard-removed", id);
    Ok(())
}

pub fn clear_clipboard_history(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    app_data: State<'_, AppDataDir>,
) -> AppResult<()> {
    {
        let mut session_items = session.inner().0.lock().unwrap();
        session_items.retain(|item| item.is_pinned || !item.tags.is_empty());
    }
    clear_hover_preview_cache();
    let data_dir = app_data.0.lock().unwrap();
    state.repo.clear(Some(&data_dir)).map_err(AppError::from)
}

/// 判断外部条目（文件/视频/图片路径）的源文件是否已丢失。
/// 多路径条目中任意一个源文件不存在即视为失效（粘贴时会出错或静默丢文件）。
fn external_entry_paths_missing(content: &str) -> bool {
    let paths: Vec<&str> = content
        .lines()
        .map(|line| line.trim())
        .filter(|line| !line.is_empty())
        .collect();
    if paths.is_empty() {
        return false;
    }
    paths.iter().any(|raw| !external_path_exists(raw))
}

fn external_path_exists(raw: &str) -> bool {
    // data: URL（内嵌内容）不是外部路径，视为有效
    if raw.starts_with("data:") {
        return true;
    }
    let stripped = raw.strip_prefix("file://").unwrap_or(raw);
    let stripped = if stripped.starts_with('/') && stripped.chars().nth(2) == Some(':') {
        &stripped[1..]
    } else {
        stripped
    };
    match urlencoding::decode(stripped) {
        Ok(decoded) => std::path::Path::new(decoded.as_ref()).exists(),
        Err(_) => std::path::Path::new(stripped).exists(),
    }
}

pub fn clear_invalid_file_entries(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    app_data: State<'_, AppDataDir>,
) -> AppResult<usize> {
    let mut removed = 0usize;

    // 1. 清理会话内（未持久化）的失效条目
    {
        let mut session_items = session.inner().0.lock().unwrap();
        let before = session_items.len();
        session_items
            .retain(|item| !item.is_external || !external_entry_paths_missing(&item.content));
        removed += before - session_items.len();
    }

    // 2. 清理数据库中的失效条目
    let data_dir = app_data.0.lock().unwrap().clone();
    let conn = state.conn.lock().unwrap();
    let candidate_ids: Vec<i64> = {
        let mut stmt = conn
            .prepare("SELECT id, content FROM clipboard_history WHERE is_external = 1")
            .map_err(AppError::from)?;
        let rows = stmt
            .query_map([], |row| {
                let id: i64 = row.get(0)?;
                let content: String = row.get(1)?;
                Ok((id, content))
            })
            .map_err(AppError::from)?;
        let mut ids = Vec::new();
        for row in rows {
            let (id, content) = row.map_err(AppError::from)?;
            if external_entry_paths_missing(&content) {
                ids.push(id);
            }
        }
        ids
    };

    for id in candidate_ids {
        if state
            .repo
            .delete_with_conn(&conn, id, Some(&data_dir))
            .is_ok()
        {
            removed += 1;
        }
    }

    Ok(removed)
}

pub async fn get_tag_items(
    state: State<'_, DbState>,
    tag: String,
) -> AppResult<Vec<ClipboardEntry>> {
    let mut history = state
        .tag_repo
        .get_entries_by_tag(&tag)
        .map_err(AppError::from)?;

    for item in &mut history {
        normalize_rich_text_item_content(item);

        if (item.content_type == "text"
            || item.content_type == "code"
            || item.content_type == "url"
            || item.content_type == "rich_text")
            && item.content.chars().count() > 50000
        {
            item.content = format!(
                "{}... [Content Truncated]",
                item.content.chars().take(50000).collect::<String>()
            );
        }

        if item.content_type == "text"
            || item.content_type == "code"
            || item.content_type == "url"
            || item.content_type == "rich_text"
        {
            item.preview = build_entry_preview(
                &item.content_type,
                &item.content,
                item.html_content.as_deref(),
            );
        }
    }

    let history = history.into_iter().map(list_ready_entry).collect();

    Ok(history)
}

pub fn get_all_tags_info(
    state: State<'_, DbState>,
) -> AppResult<std::collections::HashMap<String, i32>> {
    state.tag_repo.get_all_with_counts().map_err(AppError::from)
}

pub fn rename_tag_globally(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    old_name: String,
    new_name: String,
) -> AppResult<()> {
    {
        let mut session_items = session.inner().0.lock().unwrap();
        for item in session_items.iter_mut() {
            for tag in item.tags.iter_mut() {
                if *tag == old_name {
                    *tag = new_name.clone();
                }
            }
            item.tags.sort();
            item.tags.dedup();
        }
    }

    state
        .tag_repo
        .rename(&old_name, &new_name)
        .map_err(AppError::from)
}

pub fn delete_tag_from_all(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    app_data: State<'_, AppDataDir>,
    tag_name: String,
) -> AppResult<()> {
    {
        let mut session_items = session.inner().0.lock().unwrap();
        session_items.retain(|item| !item.tags.contains(&tag_name));
    }

    let data_dir = app_data.0.lock().unwrap();
    state
        .tag_repo
        .delete_globally(&tag_name, Some(&data_dir))
        .map_err(AppError::from)
}

pub fn create_new_tag(state: State<'_, DbState>, tag_name: String) -> AppResult<()> {
    state.tag_repo.create(&tag_name).map_err(AppError::from)
}

// async:同步 command 跑在主线程,悬停补取内容时若共享 DB 锁被长操作
// 占用,整个面板会冻结(#53);挪到异步运行时后只影响单次预览。
pub async fn get_clipboard_content(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    id: i64,
) -> AppResult<String> {
    {
        let session_items = session.inner().0.lock().unwrap();
        if let Some(item) = session_items.iter().find(|i| i.id == id) {
            if item.content_type == "rich_text" {
                let normalized =
                    derive_rich_text_content(&item.content, item.html_content.as_deref());
                if !normalized.trim().is_empty() {
                    return Ok(normalized);
                }
            }
            return Ok(item.content.clone());
        }
    }

    if let Some((content, content_type, html_content)) = state
        .repo
        .get_entry_content_with_html(id)
        .map_err(AppError::from)?
    {
        if content_type == "rich_text" {
            let normalized = derive_rich_text_content(&content, html_content.as_deref());
            if !normalized.trim().is_empty() {
                return Ok(normalized);
            }
        }
        return Ok(content);
    }

    Err(AppError::Validation("Entry not found".to_string()))
}

/// Resized hover-preview image for an image entry (`data:` payload or a local
/// file path).
///
/// The list carries thumbnails only, and `get_clipboard_content` would ship
/// the multi-MB full base64 over IPC — twice (invoke result + preview event) —
/// before the preview panel decodes the full-size image. That is what made
/// hover on large screenshots feel slow. Here the image is decoded and
/// downscaled once (cached per session; the thumbnail worker pre-generates
/// it), so the preview window only receives a ~100-300KB WebP.
///
/// Small embedded payloads (and GIFs, to keep their animation) are returned
/// unchanged — the renderer decodes them fast enough. Returns an empty string
/// for non-image entries; callers then fall back to the original content src.
pub async fn get_hover_preview_image(
    state: State<'_, DbState>,
    session: State<'_, SessionHistory>,
    id: i64,
) -> AppResult<String> {
    if let Some(cached) = read_cached_hover_preview(id) {
        return Ok(cached);
    }

    let content = {
        let session_items = session.inner().0.lock().unwrap();
        session_items
            .iter()
            .find(|i| i.id == id)
            .map(|i| i.content.clone())
    };
    let content = match content {
        Some(c) => c,
        None => match state
            .repo
            .get_entry_content_with_html(id)
            .map_err(AppError::from)?
        {
            Some((c, content_type, _)) if content_type == "image" => c,
            Some(_) => return Ok(String::new()),
            None => return Err(AppError::Validation("Entry not found".to_string())),
        },
    };

    // Small embedded payloads pass through unchanged (fast enough, and it keeps
    // animated GIFs exact). Local file paths are almost always resized: the
    // underlying file can be arbitrarily large and the preview panel would
    // otherwise decode it whole. Small GIF files keep their animation too.
    let is_gif = if content.starts_with("data:") {
        content.starts_with("data:image/gif")
    } else {
        // Local path: ASCII lowercasing on a short string is cheap.
        content.to_ascii_lowercase().ends_with(".gif")
    };
    if content.len() <= HOVER_PREVIEW_ORIGINAL_MAX_CHARS && (content.starts_with("data:") || is_gif)
    {
        return Ok(content);
    }

    // Decode + downscale + encode is CPU heavy; do it off the async runtime so
    // scheduled tasks (events, other commands) are not stalled. On decode
    // failure (SVG, corrupt file) the original src is returned so the preview
    // panel can still try to render it.
    let (preview, original) = winpaste_core::runtime::spawn_blocking(move || {
        let preview = crate::services::clipboard::build_image_preview_data_url(
            &content,
            HOVER_PREVIEW_MAX_DIM,
        );
        (preview, content)
    })
    .await
    .map_err(|err| AppError::Internal(err.to_string()))?;

    Ok(match preview {
        Some(url) => store_cached_hover_preview(id, url),
        None => original,
    })
}

pub fn update_pinned_order(state: State<'_, DbState>, orders: Vec<(i64, i64)>) -> AppResult<()> {
    state
        .repo
        .update_pinned_order(orders)
        .map_err(AppError::from)
}

pub fn get_db_count(state: State<'_, DbState>) -> AppResult<i64> {
    state.repo.get_count().map_err(AppError::from)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn png_data_url() -> String {
        use base64::Engine;
        let mut png_bytes = Vec::new();
        {
            let mut cursor = std::io::Cursor::new(&mut png_bytes);
            image::RgbaImage::from_pixel(2, 2, image::Rgba([255, 0, 0, 255]))
                .write_to(&mut cursor, image::ImageFormat::Png)
                .unwrap();
        }
        format!(
            "data:image/png;base64,{}",
            base64::engine::general_purpose::STANDARD.encode(&png_bytes)
        )
    }

    fn image_entry(id: i64, content: String) -> ClipboardEntry {
        ClipboardEntry {
            id,
            content_type: "image".to_string(),
            content,
            html_content: None,
            source_app: "Test".to_string(),
            source_app_path: None,
            source_file_path: None,
            timestamp: 0,
            preview: "[Image Content]".to_string(),
            is_pinned: false,
            tags: vec![],
            use_count: 0,
            is_external: false,
            pinned_order: 0,
            file_preview_exists: true,
        }
    }

    /// The list payload must swap multi-MB base64 for an empty content field
    /// (thumbnail served from cache when present, else streamed in background).
    #[test]
    fn list_ready_replaces_base64_image_with_thumbnail() {
        let data_url = png_data_url();
        let entry = image_entry(1, data_url.clone());

        // Cold cache: content is emptied right away; preview stays a
        // placeholder until the background task emits the thumbnail.
        let out = list_ready_entry(entry);
        assert_eq!(out.content, "");
        assert!(!out.preview.starts_with("data:image/png;base64,"));

        // Warm cache (as after the background task lands): preview is served.
        let thumb = crate::services::clipboard::build_image_thumbnail_data_url(&data_url, 160)
            .expect("thumb");
        store_cached_thumbnail(1, thumb.clone());
        let out = list_ready_entry(image_entry(1, data_url));
        assert_eq!(out.content, "");
        assert_eq!(out.preview, thumb);
    }

    #[test]
    fn list_ready_keeps_svg_and_external_path_images() {
        let svg = image_entry(2, "data:image/svg+xml;base64,PHN2Zy8+".to_string());
        let out = list_ready_entry(svg.clone());
        assert_eq!(out.content, svg.content); // tiny, kept as-is

        let mut ext = image_entry(3, "C:\\Users\\me\\xx1\\photo.png".to_string());
        ext.is_external = true;
        let out = list_ready_entry(ext.clone());
        assert_eq!(out.content, ext.content); // path content stays
    }

    /// Persisted jobs carry only an id, so the backlog is bounded by count.
    /// Oldest jobs are the ones evicted when the queue exceeds the cap.
    #[test]
    fn thumbnail_backlog_is_capped_by_evicting_oldest() {
        let mut q = ThumbQueue {
            items: std::collections::VecDeque::new(),
            ids: std::collections::HashSet::new(),
        };
        for id in 1..=10 {
            push_thumbnail_job(&mut q, id, 4);
        }

        assert_eq!(q.items.len(), 4);
        // The newest jobs survive; the ones queued first were dropped.
        assert_eq!(
            q.items.iter().map(|job| job.entry_id).collect::<Vec<_>>(),
            vec![7, 8, 9, 10]
        );
        assert!(q.ids.contains(&10));
        assert!(!q.ids.contains(&1));
    }

    /// Re-queueing the same entry must not duplicate it, and an entry
    /// evicted from a full backlog must be accepted again afterwards.
    #[test]
    fn thumbnail_backlog_dedupes_and_reaccepts_evicted_ids() {
        let mut q = ThumbQueue {
            items: std::collections::VecDeque::new(),
            ids: std::collections::HashSet::new(),
        };
        push_thumbnail_job(&mut q, 1, 4);
        push_thumbnail_job(&mut q, 1, 4);
        assert_eq!(q.items.len(), 1);

        for id in 2..=10 {
            push_thumbnail_job(&mut q, id, 4);
        }
        assert!(!q.ids.contains(&1)); // evicted once the cap was reached

        push_thumbnail_job(&mut q, 1, 4);
        assert!(q.ids.contains(&1));
        assert!(q.items.len() <= 4);
    }

    #[test]
    fn thumbnail_cache_evicts_by_bytes() {
        let mut cache = ByteCache::new();
        cache.insert(1, "1234".to_string(), 8);
        cache.insert(2, "5678".to_string(), 8);
        assert_eq!(cache.get(1).as_deref(), Some("1234"));

        cache.insert(3, "abcdefgh".to_string(), 8);
        assert_eq!(cache.get(1), None);
        assert_eq!(cache.get(2), None);
        assert_eq!(cache.get(3).as_deref(), Some("abcdefgh"));
    }

    #[cfg(feature = "app-search")]
    #[test]
    fn entries_to_items_loads_source_app_icon() {
        let mut entry = image_entry(1, String::new());
        entry.source_app_path = Some(r"C:\Windows\explorer.exe".to_string());
        let items = entries_to_items(vec![entry]);
        assert!(
            items[0].app_icon.starts_with("data:image/png;base64,"),
            "expected a PNG data URL for the source app icon"
        );
    }
}
