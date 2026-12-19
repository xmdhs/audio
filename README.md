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
