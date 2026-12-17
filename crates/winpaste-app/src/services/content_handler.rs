// Content handler module for opening various content types
use base64::{engine::general_purpose, Engine as _};
use std::io::Read;
#[cfg(target_os = "windows")]
use std::os::windows::process::CommandExt;
use std::process::Command;
use winpaste_core::error::AppError;
use winpaste_core::runtime::State;
use winpaste_infra::database::DbState;
use winpaste_infra::infrastructure::repository::clipboard_repo::ClipboardRepository;
use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
use winpaste_infra::infrastructure::windows_api::apps::launch_uwp_with_file;

pub async fn open_content(
    app_handle: winpaste_core::runtime::AppHandle,
    state: State<'_, DbState>,
    id: i64,
    mut content: String,
    content_type: String,
) -> Result<(), AppError> {
    // 0. Resolve full content if ID is provided and content is placeholder/truncated.
    // List payloads carry base64 images with an empty content field (thumbnail
    // only), so this MUST run before any content-based checks below.
    if id != 0 {
        if id > 0 {
            // Fetch from Database
            if let Ok(Some(full_content)) = state.repo.get_entry_content(id) {
                content = full_content;
            }
        } else {
            // Fetch from Session
            let session = app_handle.state::<winpaste_core::app_state::SessionHistory>();
            let session_items = session.0.lock().unwrap();
            if let Some(item) = session_items.iter().find(|i| i.id == id) {
                content = item.content.clone();
            }
        }
    }

    if (content_type == "image" || content_type == "file" || content_type == "video")
        && !content.starts_with("data:image")
    {
        let first_file = content.lines().next().unwrap_or(&content);
        let clean_path = if first_file.starts_with("file://") {
            first_file.strip_prefix("file://").unwrap_or(first_file)
        } else {
            first_file
        };
        if !std::path::Path::new(clean_path).exists() {
            return Err(AppError::IO("File not found".to_string()));
        }
    }

    // Increment use count if ID is provided
    if id > 0 {
        let _ = state.repo.increment_use_count(id);
    }

    let app_path = get_app_path_for_content_type(&state, &content_type)?;
    let mut temp_path = std::env::temp_dir();
    let filename = format!(
        "winpaste_Clip_{}",
        chrono::Utc::now().format("%Y%m%d-%H%M%S")
    );
    let mut use_direct_path = false;

    // Handle links/URLs
    if content_type == "link" || content_type == "url" {
        return handle_url_content(&app_path, &content).await;
    }

    // Check if content points to existing file(s)
    if is_file_type(&content_type) && !content.starts_with("data:image") {
        if let Some(path) = get_existing_file_path(&content) {
            temp_path = path;
            use_direct_path = true;
        }
    }

    // Create temp file if needed
    if !use_direct_path {
        temp_path = create_temp_file(&content, &content_type, &filename, temp_path)?;
    }

    let path_str = temp_path.to_str().unwrap().to_string();
    let file_path_clone = temp_path.clone();

    // Launch the file with appropriate application
    launch_file_with_app(
        &app_path,
        &temp_path,
        &path_str,
        &content_type,
        use_direct_path,
    )
    .await?;

    // Start background watcher ONLY if we created a temp file
    if !use_direct_path {
        start_file_watcher(app_handle, file_path_clone, content_type, id);
    }

    Ok(())
}

fn get_app_path_for_content_type(
    state: &State<'_, DbState>,
    content_type: &str,
) -> Result<Option<String>, AppError> {
    let setting_key = format!("app.{}", content_type);
    let mut val = state
        .settings_repo
        .get(&setting_key)
        .map_err(AppError::from)?
        .filter(|s| !s.trim().is_empty());

    // Fallback: If 'code' app is not set, use 'text' app
    if val.is_none() && content_type == "code" {
        val = state
            .settings_repo
            .get("app.text")
            .map_err(AppError::from)?
            .filter(|s| !s.trim().is_empty());
    }
    Ok(val)
}

async fn handle_url_content(app_path: &Option<String>, content: &str) -> Result<(), AppError> {
    if let Some(app) = app_path {
        let app_ref = resolve_app_ref(app);

        if std::path::Path::new(&app_ref).exists() {
            Command::new(&app_ref)
                .arg(content)
                .spawn()
                .map_err(|e| AppError::Internal(format!("启动程序失败: {}", e)))?;
            return Ok(());
        } else {
            // Check for macOS-style paths on Windows to avoid invalid Start-Process calls
            #[cfg(target_os = "windows")]
            if app_ref.starts_with("/Applications/") || app_ref.contains(".app") {
                return launch_default_handler(content).await;
            }

            winpaste_core::info!("Attempting to launch URL handler: {}", app_ref);
            let ps_script = format!(
                "Start-Process -FilePath 'shell:AppsFolder\\{}' -ArgumentList '{}'",
                app_ref,
                content.replace("'", "''")
            );

            #[cfg(target_os = "windows")]
            {
                let mut cmd = Command::new("powershell");
                cmd.args(["-NoProfile", "-Command", &ps_script])
                    .creation_flags(0x08000000);

                match cmd.spawn() {
                    Ok(_) => return Ok(()),
                    Err(e) => {
                        winpaste_core::info!(
                            "Failed to launch via powershell: {}, falling back to default",
                            e
                        );
                        return launch_default_handler(content).await;
                    }
                }
            }

            #[cfg(not(target_os = "windows"))]
            {
                return launch_default_handler(content).await;
            }
        }
    } else {
        return launch_default_handler(content).await;
    }
}

/// Resolve bare app identifiers (AUMIDs such as "Microsoft.VisualStudioCode",
/// stored when picked from Get-StartApps) to a real executable path.
fn resolve_app_ref(app: &str) -> String {
    if std::path::Path::new(app).exists() {
        return app.to_string();
    }
    winpaste_infra::infrastructure::windows_api::apps::resolve_appid_to_exe(app)
        .unwrap_or_else(|| app.to_string())
}

async fn launch_default_handler(content: &str) -> Result<(), AppError> {
    #[cfg(target_os = "windows")]
    {
        let mut cmd = Command::new("cmd");
        cmd.args(["/C", "start", "", content])
            .creation_flags(0x08000000);
        cmd.spawn()
            .map_err(|e| AppError::Internal(format!("启动默认浏览器失败: {}", e)))?;
    }

    #[cfg(not(target_os = "windows"))]
    {
        Command::new("open")
            .arg(content)
            .spawn()
            .map_err(|e| AppError::Internal(format!("启动默认浏览器失败: {}", e)))?;
    }
    Ok(())
}

fn is_file_type(content_type: &str) -> bool {
    matches!(content_type, "file" | "video" | "image")
}

fn get_existing_file_path(content: &str) -> Option<std::path::PathBuf> {
    let first_line = content.lines().next().unwrap_or(content).trim();
    let path = std::path::Path::new(first_line);
    if path.exists() {
        Some(path.to_path_buf())
    } else {
        None
    }
}

fn create_temp_file(
    content: &str,
    content_type: &str,
    filename: &str,
    mut temp_path: std::path::PathBuf,
) -> Result<std::path::PathBuf, AppError> {
    match content_type {
        "image" => {
            let is_gif = content.contains("image/gif");
            let extension = if is_gif { "gif" } else { "png" };
            temp_path.push(format!("{}.{}", filename, extension));

            let b64_data = if content.starts_with("data:image") {
                content.split(',').nth(1).unwrap_or(content)
            } else {
                content
            };
            let bytes = general_purpose::STANDARD
                .decode(b64_data)
                .map_err(|e| e.to_string())?;

            if is_gif {
                // For GIFs, write raw bytes directly to preserve animation
                std::fs::write(&temp_path, &bytes).map_err(AppError::from)?;
            } else {
                // For other images, use image crate to ensure standard peak format
                let img = image::load_from_memory(&bytes).map_err(AppError::from)?;
                img.save(&temp_path).map_err(AppError::from)?;
            }
        }
        _ => {
            temp_path.push(format!("{}.txt", filename));
            let mut file = std::fs::File::create(&temp_path).map_err(AppError::from)?;
            use std::io::Write;
            file.write_all(content.as_bytes())
                .map_err(|e| AppError::IO(e.to_string()))?;
        }
    }
    Ok(temp_path)
}

async fn launch_file_with_app(
    app_path: &Option<String>,
    temp_path: &std::path::Path,
    path_str: &str,
    content_type: &str,
    use_direct_path: bool,
) -> Result<(), AppError> {
    if let Some(app) = app_path {
        let app_ref = resolve_app_ref(app);

        if std::path::Path::new(&app_ref).exists() {
            Command::new(&app_ref)
                .arg(temp_path)
                .spawn()
                .map_err(|e| format!("启动程序失败: {}", e))?;
        } else {
            // Check for macOS-style paths on Windows to avoid invalid WinRT/Start-Process calls
            #[cfg(target_os = "windows")]
            if app_ref.starts_with("/Applications/") || app_ref.contains(".app") {
                return launch_with_default_app(path_str, content_type, use_direct_path);
            }

            winpaste_core::info!(
                "Attempting to launch UWP app: {} for file: {}",
                app_ref,
                path_str
            );
            if let Err(e) = launch_uwp_with_file(&app_ref, path_str).await {
                winpaste_core::info!("WinRT launch failed: {}, falling back to old method", e);
                let safe_path = path_str.replace("'", "''");
                let ps_script = format!(
                    "Start-Process -FilePath 'shell:AppsFolder\\{}' -ArgumentList '{}'",
                    app_ref, safe_path
                );
                #[cfg(target_os = "windows")]
                {
                    let mut cmd = Command::new("powershell");
                    cmd.args(["-NoProfile", "-Command", &ps_script])
                        .creation_flags(0x08000000);
                    match cmd.spawn() {
                        Ok(_) => return Ok(()),
                        Err(err) => {
                            winpaste_core::info!(
                                "Fallback launch failed: {}, using system default",
                                err
                            );
                            return launch_with_default_app(
                                path_str,
                                content_type,
                                use_direct_path,
                            );
                        }
                    }
                }

                #[cfg(not(target_os = "windows"))]
                Command::new("open").arg(safe_path).spawn().map_err(|e| {
                    AppError::Internal(format!("启动 UWP 程序失败 (Fallback): {}", e))
                })?;
            }
        }
    } else {
        launch_with_default_app(path_str, content_type, use_direct_path)?;
    }
    Ok(())
}

fn launch_with_default_app(
    path_str: &str,
    _content_type: &str,
    _use_direct_path: bool,
) -> Result<(), AppError> {
    #[cfg(target_os = "windows")]
    {
        use windows::core::{HSTRING, PCWSTR};
        use windows::Win32::UI::Shell::ShellExecuteW;
        use windows::Win32::UI::WindowsAndMessaging::SW_SHOW;

        let operation = HSTRING::from("open");
        let file = HSTRING::from(path_str);

        let ret = unsafe {
            ShellExecuteW(
                None,
                PCWSTR::from_raw(operation.as_ptr()),
                PCWSTR::from_raw(file.as_ptr()),
                None,
                None,
                SW_SHOW,
            )
        };

        if (ret.0 as isize) <= 32 {
            return Err(AppError::Internal(format!(
                "Failed to open file (ShellExecute error code: {})",
                ret.0 as isize
            )));
        }
    }

    #[cfg(not(target_os = "windows"))]
    {
        Command::new("open")
            .arg(path_str)
            .spawn()
            .map_err(|e| AppError::Internal(format!("Failed to open file: {}", e)))?;
    }

    Ok(())
}

fn start_file_watcher(
    app_handle: winpaste_core::runtime::AppHandle,
    file_path: std::path::PathBuf,
    content_type: String,
    id: i64,
) {
    std::thread::spawn(move || {
        let mut last_mtime = std::fs::metadata(&file_path)
            .ok()
            .and_then(|m| m.modified().ok());
        let start_time = std::time::Instant::now();

        // Monitor for 1 hour or until file deleted
        while start_time.elapsed().as_secs() < 3600 {
            std::thread::sleep(std::time::Duration::from_secs(2));

            if !file_path.exists() {
                break;
            }

            let current_mtime = std::fs::metadata(&file_path)
                .ok()
                .and_then(|m| m.modified().ok());

            if current_mtime != last_mtime {
                last_mtime = current_mtime;
                winpaste_core::info!("File changed detected: {:?}", file_path);

                if let Some((new_content, preview)) = read_changed_file(&file_path, &content_type) {
                    update_database_with_changes(&app_handle, id, &new_content, &preview);
                }
            }
        }
    });
}

fn read_changed_file(file_path: &std::path::Path, content_type: &str) -> Option<(String, String)> {
    let mut new_content = String::new();
    let success = if content_type == "image" {
        read_image_file(file_path, &mut new_content)
    } else {
        read_text_file(file_path, &mut new_content)
    };

    if success {
        let preview = generate_preview(&new_content);
        Some((new_content, preview))
    } else {
        None
    }
}

fn read_image_file(file_path: &std::path::Path, new_content: &mut String) -> bool {
    if let Ok(mut f) = std::fs::File::open(file_path) {
        let mut buffer = Vec::new();
        if f.read_to_end(&mut buffer).is_ok() {
            // Preserve animated GIFs
            let is_gif_header = buffer.len() >= 6
                && (buffer.starts_with(b"GIF87a") || buffer.starts_with(b"GIF89a"));
            let is_gif_ext = file_path
                .extension()
                .and_then(|s| s.to_str())
                .map(|s| s.eq_ignore_ascii_case("gif"))
                .unwrap_or(false);

            if is_gif_header || is_gif_ext {
                let b64 = general_purpose::STANDARD.encode(&buffer);
                *new_content = format!("data:image/gif;base64,{}", b64);
                return true;
            }

            if let Ok(img) = image::load_from_memory(&buffer) {
                // 与剪贴板位图统一：无损 WebP（更小、编码更快），失败再退回 PNG。
                if let Some(data_url) =
                    crate::services::clipboard::encode_rgba_image_data_url(&img.to_rgba8())
                {
                    *new_content = data_url;
                    return true;
                }
            }
        }
    }
    false
}

fn read_text_file(file_path: &std::path::Path, new_content: &mut String) -> bool {
    if let Ok(mut f) = std::fs::File::open(file_path) {
        f.read_to_string(new_content).is_ok()
    } else {
        false
    }
}

fn generate_preview(content: &str) -> String {
    if content.starts_with("data:image") {
        "[New Image]".to_string()
    } else if content.chars().count() > 500 {
        let preview_text: String = content.chars().take(497).collect();
        format!("{}...", preview_text.replace('\n', " "))
    } else {
        content.replace('\n', " ")
    }
}

fn update_database_with_changes(
    app_handle: &winpaste_core::runtime::AppHandle,
    id: i64,
    new_content: &str,
    preview: &str,
) {
    // The watched file changed: any cached hover preview is now stale.
    crate::app::commands::history_cmd::invalidate_hover_preview(id);

    if id < 0 {
        if let Some(item) = update_session_item(app_handle, id, new_content, preview) {
            let _ = app_handle.emit("clipboard-updated", item);
            winpaste_core::info!(
                "Session item updated and clipboard-updated event emitted for id: {}",
                id
            );
            return;
        }
        let _ = app_handle.emit("clipboard-changed", id);
        return;
    }

    let state = app_handle.state::<DbState>();

    if state
        .repo
        .update_entry_content(id, new_content, preview)
        .is_ok()
    {
        update_session_item(app_handle, id, new_content, preview);

        if let Ok(Some(updated_entry)) = state.repo.get_entry_by_id(id) {
            let _ = app_handle.emit("clipboard-updated", updated_entry);
            winpaste_core::info!(
                "Database updated and clipboard-updated event emitted for id: {}",
                id
            );
        } else {
            let _ = app_handle.emit("clipboard-changed", id);
            winpaste_core::info!("Database updated for id: {}", id);
        }
    }
}

fn update_session_item(
    app_handle: &winpaste_core::runtime::AppHandle,
    id: i64,
    new_content: &str,
    preview: &str,
) -> Option<winpaste_core::domain::models::ClipboardEntry> {
    use winpaste_core::app_state::SessionHistory;

    let session = app_handle.try_state::<SessionHistory>()?;
    let mut history = session.0.lock().unwrap();
    let item = history.iter_mut().find(|i| i.id == id)?;
    item.content = new_content.to_string();
    item.preview = preview.to_string();
    item.html_content = None;
    if item.content_type == "rich_text" {
        item.content_type = "text".to_string();
    }
    Some(item.clone())
}
