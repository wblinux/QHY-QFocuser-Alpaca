# QHY Q-Focuser (High-Precision) — Windows 原生桌面控制台与 ASCOM Alpaca 驱动

零外部运行时依赖的 **Windows x64 原生桌面程序（Win32 Native GUI + 系统托盘）** 与一键安装/覆盖更新程序（`Setup.exe`），内置高可靠串口通信引擎与标准 **ASCOM Alpaca (`IFocuserV3` / `IFocuserV4`)** 服务，专为 **QHY Q-Focuser（高精度版 / 标准版，含 `FW 20230710` 等各批次固件）** 在 **N.I.N.A. 3.2 / SharpCap / PHD2** 等工控机环境打造。

---

## 一、 安装与后续更新方式（推荐 `Setup.exe`）

### 1. 首次安装或从旧绿色版升级
1. 下载 **`QHY-QFocuser-Setup-vX.Y.Z-x64.exe`** 双击运行（采用当前用户级安装，**无需管理员权限 / 无 UAC 弹窗**）。
2. 向导会自动完成：
   - 若检测到旧绿色版正在运行，**自动无损迁移原有 `qfocuser-alpaca.json` 配置**（保留 N.I.N.A. 设备 `UniqueID`、方向、软限位、`COM16` 与 `127.0.0.1` 安全模式）至 `%APPDATA%\QHYQFocuserAlpaca\qfocuser-alpaca.json`；
   - 平滑关闭旧版后台进程，安装新版 `QHY-QFocuser-Desktop.exe` 与 `Uninstall.exe`（默认路径 `%LOCALAPPDATA%\Programs\QHY-QFocuser`，可自定义）；
   - 自动创建 **桌面快捷方式**、**开始菜单快捷方式**、注册 **Windows「设置 → 应用 → 已安装的应用」卸载入口**，并自动更新开机自启路径。

### 2. 后续版本更新
- 直接下载新版 **`QHY-QFocuser-Setup-vX.Y.Z-x64.exe`** 双击点 **「一键覆盖更新」**（或命令行执行 `.\QHY-QFocuser-Setup-vX.Y.Z-x64.exe /S` 静默更新），自动识别上次安装目录、平滑停服替换并保留 `%APPDATA%` 下全部个人参数。

---

## 二、 核心特性

1. **纯正 Windows 原生桌面软件（零依赖）**：
   - 原生 Win32 高分屏 Per-Monitor v2 DPI 界面 + 暗色实时仪器读数面板 + 暗色串口 JSON 环形日志 + 系统托盘驻留；
   - 点击窗口右上角 `×` 自动隐藏至右下角托盘，确保后台拍摄不中断；无需 `.NET`、无需 WebView2 / 浏览器。
2. **`127.0.0.1` 本机安全监听模式（零中断实时热切换）**：
   - 全新安装默认开启 **`127.0.0.1` 安全模式**；可在主界面或托盘菜单随时切换 `127.0.0.1`（仅本机回环访问，TCP `:32323` 与 UDP `:32227` 同步隔离局域网）与 `0.0.0.0`（局域网开放），切换过程不断开 `COM16` 电调连接。
3. **根治 `FW 20230710` 3 槽位 FIFO 延迟与握手错位**：
   - 内置流式 `{...}` JSON 成帧器与无损 `{"cmd_id":5}` FIFO 流水线推进器，严禁发送裸 `\n` 污染固件缓冲区，彻底消除官方驱动版本检查报错弹窗及 N.I.N.A. 移动超时报错。
4. **高精度版直驱电机全功能控制**：
   - **双重正反转模式（下拉即选即生效）**：支持 `硬件反向 (cmd_id:7)` 与 **`驱动坐标反向 (强制反向)`**（针对忽略 `cmd_id:7` 的固件批次，通过 `MaxStep - Pos` 映射并自动同步硬件计数，保持显示步数不变、100% 强制反转物理转向）；
   - **重设当前位置为任意指定值（电机不动）**：支持输入任意步数点「重设位置」或一键「设为中点 (`MaxStep/2`)」；
   - **软限位 `MaxStep` 即时生效**：点击「应用限位」、按回车或失焦自动生效，且在坐标反向模式下自动无感同步底层硬件计数；
   - 支持 **12V 静止保持力矩开关（`cmd_id:12`）**、**保持/运行电流（`IHOLD`/`IRUN` `cmd_id:16`）**、**PDN 模式（`cmd_id:19`）**、外置探头未插哨兵值自动回退芯片温度与自动温补。

---

## 三、 从源码构建与自动发布

本项目仅使用 Go 标准库（零第三方依赖），在 Linux / macOS / Windows 上均可交叉编译 Windows 安装包与便携包：

```bash
# Linux / macOS 一键构建 Setup 安装程序 + Portable 便携包
./scripts/build-release.sh

# Windows PowerShell 一键构建
powershell -ExecutionPolicy Bypass -File .\scripts\build-release.ps1
```

仓库已内置 GitHub Actions（`.github/workflows/release.yml`）：推送 `v*` 标签（如 `git tag v1.4.1 && git push origin v1.4.1`）即可自动运行测试、构建 `Setup.exe` 安装包并发布 GitHub Release。
