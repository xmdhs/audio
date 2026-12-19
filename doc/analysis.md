# 爆音与断断续续问题分析及驱动反编译结论

本文档记录对本项目音频链路及 `Parsec Virtual USB Adapter Driver`（`parsec-vud-0.3.10.0.exe` 中的 `parsecvusba.sys`）反汇编核对后的核心结论与修复方案。

---

## 一、`parsecvusba.sys` 驱动反编译接口核对

通过解析 `parsecvusba.sys` `.data` 段中的 IOCTL 分发表（`0x140025290..0x140025520`）及核心处理函数，核对结果如下：

| IOCTL | 十六进制 | Handler | 核对结论 |
| --- | --- | --- | --- |
| `IOCTL_VIRTUAL_USB_DEVICE_CREATE` | `0x2ae804` | `0x140006c10` | 原布局正确（656 字节，输出 `deviceID` 在偏移 `+4`） |
| `IOCTL_CONFIGURE_ENDPOINTS` | `0x2aa808` | `0x140007330` | 原布局正确；但驱动通过 `ZwOpenEvent` 打开用户态创建的命名事件，原代码创建后立刻 `CloseHandle` 导致事件失效 |
| `IOCTL_CONFIGURE_ENDPOINT_TYPES` | `0x2aa81c` | `0x140007680` | **原布局有误**：驱动按 `uint8`（1 字节/端点）读取，而非 `int32`（4 字节/端点）；枚举值 `1=Bulk/Interrupt`、`2=Isochronous` 正确 |
| `IOCTL_PLUG_IN_DEVICE` | `0x2aac04` | `0x1400060b0` | **原理解有误**：仅用于接入设备，偏移 `+8` 为 `PersistToRegistry`（非 0 会写入注册表 `PersistedSlots`），偏移 `+9` 为 `RestoreOnStartup`，偏移 `+12` 为 `DeviceType (3)` |
| `IOCTL_UNPLUG_DEVICE` | `0x2aac08` | `0x1400069b0` | **原代码缺失**：原 `Unplug()` 错调了 `0x2aac04`，实际拔出应调用 `0x2aac08`（8 字节：`{TotalSize: 8, DeviceID}`） |
| `IOCTL_QUERY_MEDIA` | `0x2af014` | `0x140008710` | **原错误处理有误**：`vusbIOCTLInOut` 吞掉了 `GetOverlappedResult` 错误，导致 `ERROR_NO_MORE_ITEMS (259)` / `STATUS_BUFFER_TOO_SMALL (0xC0000023)` 被忽略；且原代码硬编码最多 10 个包 |
| `IOCTL_SUBMIT_AUDIO` | `0x2ab018` | `0x140009590` | 偏移布局正确（`+21` 为 `CompletionDelayUs`，校验范围 `1..1000000` μs）；但原代码吞掉了 `GetOverlappedResult` 错误（如 `STATUS_NOT_FOUND`） |

### 驱动内部 Isochronous IN 音频工作机制（最核心发现）

反汇编 URB 到达处理（`0x14000c950`）、`IOCTL_QUERY_MEDIA`（`0x140008710`）、`IOCTL_SUBMIT_AUDIO`（`0x140009590`）与 `WDFTIMER` 定时完成回调（`0x14000dc50`）表明，驱动内部采用**双队列 + 自带 QPC 高精度定时器**设计：

1. Windows `usbaudio.sys` 提交的 Isoch IN URB 先进入 **`Queue1`（未填充队列）**，驱动启动内置 `WDFTIMER` 并触发事件 `\BaseNamedObjects\PcvudhcInEndpointRequestAvailableNotification%04X%02X`（端点 `0x81`、设备 `1` 对应 `...000181`）。
2. 用户态调用 `IOCTL_QUERY_MEDIA (0x2af014)` 从 `Queue1` 取出队头 URB，分配 `RequestID` 后再通过 `WdfRequestRequeue` 放回 `Queue1`。
3. 用户态调用 `IOCTL_SUBMIT_AUDIO (0x2ab018)` 按 `RequestID` 从 `Queue1` 移出 URB，写入 PCM 与 `CompletionDelayUs` 后转发至 **`Queue2`（已填充队列）**。
4. `0x14000dc50` 定时回调使用 `KeQueryPerformanceCounter + KeDelayExecutionThread` 按 `CompletionDelayUs`（10000μs = 10ms）将 `Queue2` 中的 URB 逐个完成回 Windows。**一旦某次触发时 `Queue2` 为空，驱动不会等待用户态，而是直接从 `Queue1` 抢走一个未填充数据的空 URB 完成给 Windows。**

---

## 二、爆音与断断续续的根因汇总

1. **外部 `time.NewTicker(10ms)` 与驱动内置 QPC 定时器失步**：
   * 只要 Go 定时器比驱动内置定时器晚 0.5ms，`Queue2` 即为空，驱动把未填充空 URB 交回 Windows 产生爆音和断续；随后 Go 提交时 URB 已被抢走。
   * 同时 `vusbIOCTLInOut` 吞掉错误、`main.go` 先弹出帧再提交且忽略返回 `bool`，导致大量音频帧被静默丢弃。
2. **`JitterBuffer` 并发竞争与无平滑保护**：
   * 原 `JitterBuffer.Read()` 直接返回内部环形缓冲切片引用，解锁后并发 `Write()` 可覆写正在提交给驱动的同一块内存（撕裂帧 → 爆音）。
   * 原 `prefilled` 标志欠载后永不重置，网络抖动一次后缓冲长期贴着 `0~1` 帧运行，变成持续断断续续。
   * 欠载直接插全 0 静音、溢出直接硬丢整帧，导致波形振幅阶跃突变（尖锐咔哒/爆音）。
   * 缺少发送端（手机）与接收端（PC）晶振的时钟漂移补偿，长期运行必然周期性欠载或溢出。
3. **前端采样率与传输层隐患**：
   * 未向服务端上报实际的 `audioContext.sampleRate`（若设备实际为 44.1kHz 或 16kHz 而服务端按 48kHz 消费，会持续高速欠载）。
   * 10ms 小包频率过高（100 包/秒），缺少 `ws.bufferedAmount` 背压控制；实时音频线程高频拷贝分配；关闭连接时未等待消费协程退出。

---

## 三、已实施的修复方案

1. **驱动层 (`vusb/vusb_windows.go`)**：
   * 正确返回 `GetOverlappedResult` 错误，拆分为 `QueryMedia` + `SubmitIsochAudio`，支持动态 `PacketCount`（上限 64 包），复用内核 `Event` 句柄与缓冲切片。
   * 保留用户态创建的 `Global\PcvudhcInEndpointRequestAvailableNotification%04X%02X` 句柄并提供 `WaitEndpointRequest` / `WakeEndpoint`。
   * 修正 `ConfigureEndpointTypes` 为 1 字节/端点（`[]uint8`）；修正 `Unplug()` 调用 `IOCTL_UNPLUG_DEVICE (0x2aac08)`，`PlugIn()` 默认不写入注册表持久化。
   * 增加 `EnableHighResTimer()` 与 `BoostAudioThreadPriority()`（MMCSS `"Pro Audio"`）辅助。
2. **服务端管线 (`audio_buffer.go`, `main.go`)**：
   * 移除 `time.NewTicker(10ms)`，改为**驱动事件驱动**：监听内核通知事件，唤醒后立刻排空 `Queue1` 填满 `Queue2`，由驱动内置 QPC 定时器精准完成，仅在 `QueryMedia` 拿到真实 URB 后才消费缓冲。
   * 新建线程安全的样本级自适应缓冲 `AudioBuffer`：
     * `ReadPCM` 在锁内拷贝到调用方缓冲，彻底消除数据竞争。
     * 支持客户端实际采样率重采样至 48kHz，以及基于 EMA 水位的 ±0.5% 自适应微重采样吸收时钟漂移。
     * 欠载时做 4ms 平滑淡出并自动重新预缓冲（60ms 预缓冲 / 80ms 目标水位 / 300ms 上限），恢复及溢出裁剪时做 4ms 交叉淡入，消除阶跃爆音。
   * `TCP_NODELAY`、支持 JSON 采样率握手、使用 `sync.WaitGroup` 保证退出无句柄竞态、改为每 2 秒输出一次低开销状态统计。
3. **前端采集 (`index.html`)**：
   * 建连后发送 `{ type: "config", sampleRate: audioContext.sampleRate }` 握手。
   * 合并为 20ms 打包（50 包/秒）并直接转移缓冲所有权减少音频线程拷贝。
   * 增加 `ws.bufferedAmount` 背压丢帧保护、`audioContext.resume()` 以及 AEC/AGC/NS 页面开关（默认关闭 AEC）。
