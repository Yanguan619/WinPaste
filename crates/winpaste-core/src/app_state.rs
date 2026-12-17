use crate::domain::models::ClipboardEntry;
use std::collections::VecDeque;
use std::sync::atomic::AtomicBool;
use std::sync::mpsc::{self, Sender, SyncSender};
use std::sync::Mutex;
use std::time::Duration;

#[derive(Clone, Copy, Debug)]
pub enum EncryptionAction {
    Encrypt,
    Decrypt,
}

#[derive(Clone, Copy, Debug)]
pub struct EncryptionJob {
    pub id: i64,
    pub action: EncryptionAction,
}

pub enum EncryptionCommand {
    Job(EncryptionJob),
    Flush(SyncSender<()>),
}

#[derive(Clone)]
pub struct EncryptionQueue {
    sender: Sender<EncryptionCommand>,
}

impl EncryptionQueue {
    pub fn new(sender: Sender<EncryptionCommand>) -> Self {
        Self { sender }
    }

    pub fn enqueue(&self, job: EncryptionJob) {
        let _ = self.sender.send(EncryptionCommand::Job(job));
    }

    /// Wait until every job queued before this call has been processed.
    pub fn flush(&self) -> bool {
        let (done_tx, done_rx) = mpsc::sync_channel(0);
        if self.sender.send(EncryptionCommand::Flush(done_tx)).is_err() {
            return false;
        }
        done_rx.recv_timeout(Duration::from_secs(3)).is_ok()
    }
}

pub struct SettingsState {
    pub deduplicate: AtomicBool,
    pub persistent: AtomicBool,
    pub color_mode: Mutex<String>,
    pub capture_files: AtomicBool,
    pub capture_rich_text: AtomicBool,
    pub silent_start: AtomicBool,
    pub delete_after_paste: AtomicBool,
    pub privacy_protection: AtomicBool,
    pub privacy_protection_kinds: Mutex<Vec<String>>,
    pub privacy_protection_custom_rules: Mutex<Vec<String>>,
    pub sequential_mode: AtomicBool,
    pub sequential_paste_hotkey: Mutex<String>,
    pub rich_paste_hotkey: Mutex<String>,
    pub search_hotkey: Mutex<String>,
    /// Global shortcut that opens the screenshot overlay (`app.screenshot_hotkey`).
    pub screenshot_hotkey: Mutex<String>,
    /// Global shortcut that opens the screen-recording overlay (`app.record_hotkey`).
    pub record_hotkey: Mutex<String>,
    /// Global shortcut for direct OCR (`app.ocr_hotkey`): select, then OCR.
    pub ocr_hotkey: Mutex<String>,
    pub sound_enabled: AtomicBool,
    pub hide_tray_icon: AtomicBool,
    pub lightweight_mode: AtomicBool,
    pub edge_docking: AtomicBool,
    pub follow_mouse: AtomicBool,
    pub follow_caret: AtomicBool,
    pub arrow_key_selection: AtomicBool,
    pub main_hotkey: Mutex<String>,
    pub quick_paste_enabled: AtomicBool,
    /// Cached `app.paste_method`. The paste pipeline must not touch the DB
    /// between the user's gesture and the synthetic Ctrl+V keystroke: a
    /// running search used to hold the connection mutex and delayed the
    /// keystroke by seconds after the panel was already hidden.
    pub paste_method: Mutex<String>,
}

#[derive(Default)]
pub struct PasteQueueState {
    pub items: VecDeque<i64>,
    pub last_action_was_paste: bool,
    pub last_pasted_content: Option<String>,
}

#[derive(Default)]
pub struct PasteQueue(pub Mutex<PasteQueueState>);

pub struct SessionHistory(pub Mutex<VecDeque<ClipboardEntry>>);

pub struct AppDataDir(pub Mutex<std::path::PathBuf>);

pub struct EncryptionQueueState(pub EncryptionQueue);
