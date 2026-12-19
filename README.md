# LanMic 局域网麦克风

Android 8.0 及以上手机通过局域网充当 Windows 虚拟 USB 麦克风。接收端同一时间只接受一个客户端，也保留了浏览器采集入口。

## 快速使用

1. 按下文安装 ParsecVUD，启动新版 Windows 接收端。仅在可信的专用网络放行 TCP 8443（HTTP/WS 控制）、UDP 8443（音频）和 UDP 5353（mDNS）。不要将端口映射到公网。
2. 手机和电脑连接同一局域网。安装 `lanmic.apk`，选择自动发现的电脑，或手动输入控制台显示的 IPv4 和端口 `8443`。若发现失败，检查访客 Wi-Fi 隔离、组播和防火墙。手动输入能绕过发现限制，但不能绕过设备隔离。
3. 点击“连接并开启麦克风”，允许录音，无需配对。地址在连接成功后保存，可长按移除。
4. 在 Windows 的录音软件中选择新增的麦克风。手机可查看音量、缓冲、收包、丢包和欠载；允许通知后可从通知栏静音或停止。静音期间仍采集但仅发送静音帧，结束时请选择停止。息屏运行受系统电池策略影响。

**仅限可信局域网**：控制和音频均未加密，无身份认证，能访问端口的设备可直接连接。请同时更新手机 APK 和 Windows 接收端；旧版协议不兼容。旧版 `identity.json` 不再读取。

浏览器：在电脑本机访问 `http://127.0.0.1:8080/`，直接开始录音。`/ws` 与原版一样允许任意来源的网页跨域连接，可手动填写 `ws://电脑IPv4:8443/ws`。浏览器仍可能限制远程 HTTP 页面使用麦克风或 HTTPS 页面连接明文 WS，必要时使用支持 WebSocket Upgrade 的 WSS 反向代理。

## 构建

Windows 接收端（Go 1.25+，Linux/macOS 交叉编译示例）：

```sh
GOOS=windows GOARCH=amd64 go build -trimpath -o lanmic-windows-amd64.exe .
```

Android（JDK 17、Android SDK 35、Build Tools 34.0.0）：

```sh
cd android
./gradlew :app:assembleRelease
```

Windows 上使用 `gradlew.bat`。产物位于 `android/app/build/outputs/apk/release/app-release.apk`，也可通过 GitHub Actions 的 Android 工作流构建。Debug 包名带 `.debug`，与 Release 分开安装。

**共享签名提醒：** `android/signing/shared.p12` 与公开口令均随源码分发，无需额外配置。任何拿到源码的人都可以签发同签名更新，签名不代表发布者身份。只安装可信来源的 APK，勿将此签名复用于其他项目。该签名仅用于 APK 安装和更新。

## 传输与排查

- Android：NSD 发现 `_lanmic._tcp`，WS `/control` 协商模式和会话，UDP 每 10 ms 传输 480 个 48 kHz 单声道 PCM16LE 样本。报文为 24 字节头和 960 字节原始 PCM，头字段为 `LMC2`、序号 u32、采样时间戳 u32、公开会话编号 8 字节、样本数 u16、保留 u16（整数大端）。会话编号只用于排除上次连接残留的音频包。
- 低延迟、均衡、稳定模式起始目标水位分别为 20、40、80 ms，不代表端到端延迟。接收端短时重排，过期丢包用衰减波形补偿。欠载后增加 20 ms，最多 120 ms；稳定 30 秒后逐步回落。Wi-Fi 不稳定时建议先选稳定模式。
- 浏览器：Web Worker 发送二进制 PCM，不占用 UDP 通道。浏览器与 APK 共用驱动和音频缓冲。Android 超过 10 秒无有效音频或浏览器超过 15 秒无 PCM 时释放会话；断线后手动重新连接。

# 驱动安装

本项目依赖 **Parsec Virtual USB Adapter Driver (`ParsecVUD`)**，无需运行 Parsec 客户端，选择以下任意一种方式安装即可：

## 方式一：使用 WinGet 安装（推荐）

以管理员身份打开 PowerShell 或命令提示符，执行：

```powershell
winget install --id Parsec.ParsecVUD -e
```

## 方式二：使用官方安装包仅安装驱动

从 [Parsec 官网](https://parsec.app/downloads) 下载 Windows 安装程序（如 `parsec-windows.exe`），带参数运行即可仅安装虚拟 USB 驱动：

```cmd
parsec-windows.exe /opt-vud-installonly
```

## 方式三：通过 Parsec 客户端安装

如果已安装 Parsec 客户端，打开 **Settings → Host**，找到 **Parsec Virtual USB Gamepads**（虚拟 USB 驱动）选项并点击安装。

## 验证安装

打开 Windows **设备管理器 → 通用串行总线控制器**，看到 **Parsec Virtual USB Adapter** 即表示驱动安装成功（如未立即生效可重启一次电脑）。
