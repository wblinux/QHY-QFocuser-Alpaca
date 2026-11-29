# QHY Q-Focuser (High-Precision) — Native Windows Desktop Console & ASCOM Alpaca Driver

**简体中文 | [English](#english-overview) | [下载最新版 Releases](https://github.com/wblinux/QHY-QFocuser-Alpaca/releases/latest) | MIT License**

零外部运行时依赖的 **Windows x64 原生桌面程序（Win32 Native GUI + 系统托盘）** 与一键安装/覆盖更新程序（`Setup.exe`），支持 **中英双语实时切换（自动识别系统语言）**、本机 `127.0.0.1` 安全模式热切换，内置高可靠串口通信引擎与标准 **ASCOM Alpaca (`IFocuserV3` / `IFocuserV4`)** 服务，专为 **QHY Q-Focuser（高精度版 / 标准版，含 `FW 20230710` 等各批次固件）** 在 **N.I.N.A. 3.2 / SharpCap / PHD2** 等天文工控机环境打造。

---

## 一、 安装、更新与双语切换（简体中文）

1. **一键安装与无损覆盖更新（`Setup.exe`）**：
   - 下载 **`QHY-QFocuser-Setup-vX.Y.Z-x64.exe`** 双击运行（用户级安装，无需管理员权限 / 无 UAC 弹窗）；
   - 自动识别 Windows 系统语言显示中文或英文界面（向导左下角可随时点 **`English` / `中文`** 切换）；
   - 升级时自动停服替换旧版程序，并无损保留 `%APPDATA%\QHYQFocuserAlpaca\qfocuser-alpaca.json` 中的全部个人参数（含 N.I.N.A. 设备 `UniqueID`、方向、软限位与 `127.0.0.1` 安全模式）；也支持 `/S` 静默更新。
2. **中英双语零重启实时切换**：
   - 首次启动根据操作系统语言自动选择简体中文或英文；
   - 在 **桌面主窗口（左上区域 `English / 中文` 按钮）**、**右下角系统托盘右键菜单** 或 **内置 Web 控制台右上角** 均可一键实时切换中英文，无需重启程序、不断开串口连接，配置自动持久化保存（也支持命令行 `--lang zh` / `--lang en`）。
3. **核心电调与安全特性**：
   - **默认仅监听 `127.0.0.1`（局域网访问需人为手动开启）**：默认严格仅绑定本机回环地址 `127.0.0.1`（TCP `:32323` 与 UDP `:32227` 同步隔离局域网）；仅当用户在主窗口/托盘菜单主动勾选「**允许局域网访问**」（或传命令行 `--lan`）时才开放 `0.0.0.0`，支持运行期零中断热切换；
   - **根治 `FW 20230710` 3 槽位 FIFO 延迟与握手错位**：流式 `{...}` JSON 成帧器 + 无损 `{"cmd_id":5}` FIFO 推进，消除 N.I.N.A. 移动报错与官方驱动弹窗；
   - **双重反向保障 + 重设当前位置 + 12V 保持力矩**：支持硬件反向与 `驱动坐标反向 (强制反向)`、不转电机直接重设当前步数（含一键「设为中点」）、软限位即时生效及 12V 天顶防溜焦保持电流调节。

---

<a id="english-overview"></a>

## English Overview

A zero-dependency **Native Windows x64 Desktop Console (Win32 GUI + System Tray)**, One-Click Installer/Updater (`Setup.exe`), and **ASCOM Alpaca (`IFocuserV3` / `IFocuserV4`)** driver service engineered for the **QHY Q-Focuser (High-Precision Direct-Drive & Standard editions)**.

### Key Features

- **Bilingual UI (`English` / `简体中文`) with Auto Locale Detection**: Automatically matches your Windows UI language on first launch, and switches instantly at runtime via the **`English` / `中文`** button in the Desktop Console, System Tray menu, Setup Wizard, Web Console, or `--lang en|zh` CLI flag—without restarting or dropping your serial connection.
- **One-Click Setup & Seamless In-Place Updates (`Setup.exe`)**: Per-user installation (`%LOCALAPPDATA%\Programs\QHY-QFocuser`, zero UAC/Admin required) with Desktop & Start Menu shortcuts, Windows *Installed Apps* uninstaller (`Uninstall.exe`), and automatic preservation of user settings in `%APPDATA%\QHYQFocuserAlpaca\qfocuser-alpaca.json` across upgrades (supports `/S` silent mode).
- **`127.0.0.1` Localhost-Only Default (Manual Opt-In LAN Access)**: Listens strictly on `127.0.0.1` (`:32323` HTTP + `:32227` UDP Alpaca Discovery) by default; LAN `0.0.0.0` listening is disabled unless manually opted in via the **"Allow LAN Access"** checkbox or `--lan` CLI flag (zero-downtime live toggling).
- **Rock-Solid Serial Engine for `FW 20230710` & All Batches**: Streaming `{...}` JSON framer + non-destructive `{"cmd_id":5}` 3-slot FIFO pipeline flusher eliminates handshake errors and N.I.N.A. move timeouts (`DTR/RTS` explicitly disabled).
- **Full High-Precision Direct-Drive Controls**: Instant-apply Hardware Reverse & **Software Coordinate Invert (`MaxStep - Pos`)**, **Set Current Position without moving the motor (`cmd_id:11` + Midpoint preset)**, instant `MaxStep` soft limit enforcement, 12V Hold Torque (`cmd_id:12/16/19`), and automatic temperature sensor fallback & TempComp.

### Build from Source

Pure Go standard library (`CGO_ENABLED=0`, zero external dependencies):

```bash
# Linux / macOS cross-build Setup.exe + Portable ZIP
./scripts/build-release.sh

# Windows PowerShell build
powershell -ExecutionPolicy Bypass -File .\scripts\build-release.ps1
```

## License

Released under the [MIT License](./LICENSE).
