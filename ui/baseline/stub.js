// The Tauri IPC the page expects, stubbed so the original React UI can be
// rendered in a plain browser at the panel's size: the baseline for a pixel
// diff against the mygo panel.
window.__TAURI_EVENT_PLUGIN_INTERNALS__ = {
  unregisterListener: () => {},
  emit: () => {},
  unregisterAllListeners: () => {}
};
window.__TAURI_INTERNALS__ = {
  metadata: { currentWindow: { label: 'main' }, currentWebview: { windowLabel: 'main', label: 'main' } },
  transformCallback: (cb) => {
    const id = Math.floor(Math.random() * 1e9);
    window['_' + id] = cb;
    return id;
  },
  unregisterCallback: () => {},
  convertFileSrc: (p) => p,
  invoke: async (cmd) => {
    (window.__CALLS__ = window.__CALLS__ || []).push(cmd);
    switch (cmd) {
      case 'get_settings':
        return {
          'app.color_mode': 'light',
          'app.language': 'zh',
          'app.compact_mode': 'false',
          'app.show_source_app_icon': 'true',
          'app.clipboard_item_font_size': '13',
          'app.clipboard_tag_font_size': '10',
          'app.privacy_protection': 'true',
          'app.auto_hide_tags': 'false',
          'app.rich_text_snapshot_preview': 'false',
          'app.pinned_collapsed': 'false',
          'app.window_pinned': 'false',
          'app.theme': 'fluent',
          'app.vibrancy_enabled': 'true',
          'app.language_selected': 'true'
        };
      case 'get_installer_language':
        return 'zh';
      case 'search_clipboard_history':
      case 'get_clipboard_history':
        return window.__ITEMS__;
      case 'get_all_tags_info':
        return { dev: 12, '常用': 5 };
      case 'get_tag_colors':
        return {};
      case 'get_storage_status':
        return null;
      case 'get_all_stickies':
        return [];
      case 'app_search_enabled':
        return false;
      case 'plugin:event|listen':
        return 1;
      default:
        return null;
    }
  }
};
window.__ITEMS__ = [
  {
    id: 1, content_type: 'url', content: 'https://github.com/egoist/mygo',
    preview: 'https://github.com/egoist/mygo', source_app: 'msedge.exe',
    source_app_path: '', timestamp: Date.now() - 60000, is_pinned: true,
    tags: [], is_external: false, file_preview_exists: true, pinned_order: 0
  },
  {
    id: 2, content_type: 'code', content: 'cargo check 2>&1 | Select-Object -Last 12',
    preview: 'cargo check 2>&1 | Select-Object -Last 12', source_app: 'WindowsTerminal.exe',
    source_app_path: '', timestamp: Date.now() - 300000, is_pinned: false,
    tags: ['dev', '常用'], is_external: false, file_preview_exists: true, pinned_order: 0
  },
  {
    id: 3, content_type: 'text',
    content: '那你重启后 Win+V 应该立刻恢复。要我现在 bun run tauri:build 重新出包安装吗？',
    preview: '那你重启后 Win+V 应该立刻恢复。要我现在 bun run tauri:build 重新出包安装吗？',
    source_app: 'opencode.exe', source_app_path: '', timestamp: Date.now() - 900000,
    is_pinned: false, tags: [], is_external: false, file_preview_exists: true, pinned_order: 0
  }
];
