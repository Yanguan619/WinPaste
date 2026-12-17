#[cfg(feature = "clipboard")]
pub mod clipboard_cmd;
#[cfg(feature = "clipboard")]
pub mod history_cmd;
pub mod hotkey_cmd;
pub mod settings_cmd;
pub mod sticky_cmd;
pub mod system_cmd;

// Re-exported so the IPC dispatcher and background services can call the
// command modules without long paths.
#[cfg(feature = "clipboard")]
pub use clipboard_cmd::*;
#[cfg(feature = "clipboard")]
pub use history_cmd::*;
pub use hotkey_cmd::*;
pub use settings_cmd::*;
pub use sticky_cmd::*;
pub use system_cmd::*;
