use tauri::menu::{Menu, MenuItem, PredefinedMenuItem, Submenu};
use tauri::{Manager, Url};

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    tauri::Builder::default()
        .setup(|app| {
            let switch_server = MenuItem::with_id(
                app,
                "switch_server",
                "切换服务端地址",
                true,
                Some("CmdOrCtrl+Shift+S"),
            )?;
            let reload = MenuItem::with_id(app, "reload_page", "重新加载", true, Some("CmdOrCtrl+R"))?;
            let quit = PredefinedMenuItem::quit(app, Some("退出 Auralis"))?;
            let app_submenu = Submenu::with_items(
                app,
                "Auralis",
                true,
                &[&switch_server, &reload, &PredefinedMenuItem::separator(app)?, &quit],
            )?;
            let edit_submenu = Submenu::with_items(
                app,
                "编辑",
                true,
                &[
                    &PredefinedMenuItem::undo(app, None)?,
                    &PredefinedMenuItem::redo(app, None)?,
                    &PredefinedMenuItem::separator(app)?,
                    &PredefinedMenuItem::cut(app, None)?,
                    &PredefinedMenuItem::copy(app, None)?,
                    &PredefinedMenuItem::paste(app, None)?,
                    &PredefinedMenuItem::select_all(app, None)?,
                ],
            )?;
            let menu = Menu::with_items(app, &[&app_submenu, &edit_submenu])?;
            app.set_menu(menu)?;
            Ok(())
        })
        .on_menu_event(|app, event| {
            if let Some(window) = app.get_webview_window("main") {
                match event.id().as_ref() {
                    "switch_server" => {
                        #[cfg(windows)]
                        const SETUP_URL: &str = "http://tauri.localhost/index.html?setup=1";
                        #[cfg(not(windows))]
                        const SETUP_URL: &str = "tauri://localhost/index.html?setup=1";
                        if let Ok(url) = Url::parse(SETUP_URL) {
                            let _ = window.navigate(url);
                        }
                    }
                    "reload_page" => {
                        let _ = window.eval("window.location.reload()");
                    }
                    _ => {}
                }
            }
        })
        .run(tauri::generate_context!())
        .expect("error while running Auralis desktop application");
}
