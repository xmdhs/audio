# LanMic 局域网麦克风

Android 8.0 及以上手机通过局域网充当 Windows 虚拟 USB 麦克风。接收端同一时间只接受一个客户端，也保留了浏览器采集入口。

## 快速使用

1. 按下文安装 ParsecVUD，启动新版 Windows 接收端。仅在可信的专用网络放行 TCP 8443（HTTP/WS 控制）、UDP 8443（音频）和 UDP 5353（mDNS）。不要将端口映射到公网。
2. 手机和电脑连接同一局域网。安装 `lanmic.apk`，选择自动发现的电脑，或手动输入控制台显示的 IPv4 和端口 `8443`。若发现失败，检查访客 Wi-Fi 隔离、组播和防火墙。手动输入能绕过发现限制，但不能绕过设备隔离。
3. 点击“连接并开启麦克风”，允许录音，无需配对。地址在连接成功后保存，可长按移除。
4. 在 Windows 的录音软件中选择 `lanmic` 麦克风。手机可查看音量、缓冲、收包、丢包和欠载；允许通知后可从通知栏静音或停止。静音期间仍采集但仅发送静音帧，结束时请选择停止。息屏运行受系统电池策略影响。

**仅限可信局域网**：控制和音频均未加密，无身份认证，能访问端口的设备可直接连接。请同时更新手机 APK 和 Windows 接收端；旧版协议不兼容。旧版 `identity.json` 不再读取。

浏览器：在电脑本机访问 `http://127.0.0.1:8080/`，直接开始录音。`/ws` 与原版一样允许任意来源的网页跨域连接，可手动填写 `ws://电脑IPv4:8443/ws`。浏览器仍可能限制远程 HTTP 页面使用麦克风或 HTTPS 页面连接明文 WS，必要时使用支持 WebSocket Upgrade 的 WSS 反向代理。

## Android 录音源

连接前点「录音源 → 对比与切换」。选择会立即保存，录音中请先停止再切换。这里选的是 Android 的采集策略，不是指定某个物理麦克风。实际麦克风、指向、增益和预处理由手机厂商及当前连接的音频设备决定。所有模式均按 48 kHz 单声道发送，录音源与传输缓冲模式相互独立。

| 模式 | 建议场景 | 与其他模式的区别 |
|---|---|---|
| 标准麦克风 `MIC`（默认） | 日常聊天、桌面会议 | 通用麦克风配置，作为对比基准，不保证没有系统处理。 |
| 系统默认 `DEFAULT` | 外接设备或兼容性排查 | 由系统决定采集策略，在许多手机上与 `MIC` 没有明显区别。 |
| 视频录音 `CAMCORDER` | 稍远的人声、多人发言 | 可能针对摄像头朝向优化；试着转动手机比较清晰度。不访问摄像头，也不保证提高增益。 |
| 语音识别 `VOICE_RECOGNITION` | 朗读、听写、测试吞字 | 通常减少语音预处理，可能保留更多环境声。它不会识别文字。建议先关闭应用音效。 |
| 语音通话 `VOICE_COMMUNICATION` | 近距离语音、通话 | 通话链路可能带降噪、回声消除或自动增益，也可能削弱远处人声。不能保证消除电脑扬声器的回声。 |
| 原始音频 `UNPROCESSED` | 乐器、环境声、后期处理 | 只在设备声明支持时开放。应用不添加 AGC、NS、AEC，其他模式的开关设置保留。电平可能较低，并非保证硬件逐位直通。 |
| 实时演唱 `VOICE_PERFORMANCE` | 演唱、对采集延迟敏感的场景 | Android 10 起可选，系统尝试减少采集延迟及与播放路径的耦合。不会自动开启耳返或改变网络延迟。 |

**远距离收音对比方法**：固定手机位置、音量和传输模式，先关闭三个音效，用 `MIC`、`CAMCORDER`、`VOICE_RECOGNITION` 各录一遍相同的轻声和正常说话片段。比较句首、句尾、键盘声与房间混响，而不只比较音量。找到合适的录音源后，再逐个开启音效。切换录音源不一定会让系统开放原本不可控的音效。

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

Windows 上使用 `gradlew.bat`。产物位于 `android/app/build/outputs/apk/release/app-release.apk`，也可通过 GitHub Actions 的 Android 工作流构建。Release 包名为 `com.xmdhs.lanmic`，Debug 包名带 `.debug`。新包名与旧版分开安装，不会覆盖旧版。Android 12 及以上支持系统动态配色，Android 13 及以上可在支持的启动器中开启主题图标。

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
