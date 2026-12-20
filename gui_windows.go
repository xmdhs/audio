//go:build windows

package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxLogLines = 100

type guiApp struct {
	win  *mygo.Window
	tray *mygo.Tray

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	runSeq uint64

	// UI signals (accessed on the main thread)
	portText       *ui.Signal[string]
	browserPortTxt *ui.Signal[string]
	deviceNameTxt  *ui.Signal[string]
	autoStart      *ui.Signal[bool]
	minimizeToTray *ui.Signal[bool]

	running    *ui.Signal[bool]
	statusText *ui.Signal[string]
	clientText *ui.Signal[string]
	lanAddrs   *ui.Signal[string]
	browserURL *ui.Signal[string]
	noticeText *ui.Signal[string]
	logsText   *ui.Signal[string]

	logLines []string
}

func newGUIApp() *guiApp {
	cfg := loadConfig()
	return &guiApp{
		portText:       ui.NewSignal(strconv.Itoa(cfg.Port)),
		browserPortTxt: ui.NewSignal(strconv.Itoa(cfg.BrowserPort)),
		deviceNameTxt:  ui.NewSignal(cfg.DeviceName),
		autoStart:      ui.NewSignal(cfg.AutoStart),
		minimizeToTray: ui.NewSignal(cfg.MinimizeToTray),
		running:        ui.NewSignal(false),
		statusText:     ui.NewSignal("已停止"),
		clientText:     ui.NewSignal("空闲"),
		lanAddrs:       ui.NewSignal("未启动"),
		browserURL:     ui.NewSignal("未启动"),
		noticeText:     ui.NewSignal(""),
		logsText:       ui.NewSignal(""),
	}
}

func (g *guiApp) appendLog(line string) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return
	}
	entry := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), line)
	mygo.RunOnMain(func() {
		g.logLines = append(g.logLines, entry)
		if len(g.logLines) > maxLogLines {
			g.logLines = g.logLines[len(g.logLines)-maxLogLines:]
		}
		g.logsText.Set(strings.Join(g.logLines, "\n"))
	})
}

func (g *guiApp) clearLogs() {
	g.logLines = nil
	g.logsText.Set("")
}

func (g *guiApp) readConfig() (serverConfig, error) {
	lanPort, err := strconv.Atoi(strings.TrimSpace(g.portText.Peek()))
	if err != nil {
		return serverConfig{}, fmt.Errorf("LAN 端口必须是数字")
	}
	browserPort, err := strconv.Atoi(strings.TrimSpace(g.browserPortTxt.Peek()))
	if err != nil {
		return serverConfig{}, fmt.Errorf("浏览器端口必须是数字")
	}
	cfg := serverConfig{
		Port:           lanPort,
		BrowserPort:    browserPort,
		DeviceName:     strings.TrimSpace(g.deviceNameTxt.Peek()),
		AutoStart:      g.autoStart.Peek(),
		MinimizeToTray: g.minimizeToTray.Peek(),
	}
	if err := cfg.validate(); err != nil {
		return serverConfig{}, err
	}
	return cfg, nil
}

func (g *guiApp) saveOnly() {
	cfg, err := g.readConfig()
	if err != nil {
		g.noticeText.Set("配置错误: " + err.Error())
		return
	}
	if err := saveConfig(cfg); err != nil {
		g.noticeText.Set("保存配置失败: " + err.Error())
		return
	}
	g.deviceNameTxt.Set(cfg.DeviceName)
	g.noticeText.Set("配置已保存")
}

func (g *guiApp) startServer() {
	cfg, err := g.readConfig()
	if err != nil {
		g.noticeText.Set("配置错误: " + err.Error())
		g.statusText.Set("配置无效")
		return
	}
	if err := saveConfig(cfg); err != nil {
		g.appendLog("保存配置失败: " + err.Error())
	}
	g.deviceNameTxt.Set(cfg.DeviceName)
	g.noticeText.Set("")

	g.stopServerSync()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	g.mu.Lock()
	g.cancel = cancel
	g.done = done
	g.runSeq++
	seq := g.runSeq
	g.mu.Unlock()

	g.running.Set(true)
	g.statusText.Set("启动中...")
	g.clientText.Set("空闲")
	g.updateTrayMenu()

	hooks := &serverHooks{
		OnReady: func(addrs []string, browser string) {
			joined := "未检测到局域网 IPv4"
			if len(addrs) > 0 {
				joined = strings.Join(addrs, "  |  ")
			}
			mygo.RunOnMain(func() {
				g.mu.Lock()
				current := g.runSeq == seq
				g.mu.Unlock()
				if !current {
					return
				}
				g.statusText.Set("运行中")
				g.lanAddrs.Set(joined)
				g.browserURL.Set(browser)
			})
		},
		OnClient: func(client string) {
			if client == "" {
				client = "空闲"
			}
			mygo.RunOnMain(func() {
				g.mu.Lock()
				current := g.runSeq == seq
				g.mu.Unlock()
				if !current {
					return
				}
				g.clientText.Set(client)
			})
		},
		OnLog: g.appendLog,
	}

	go func() {
		defer close(done)
		err := serve(ctx, cfg, openMicrophone, hooks)
		mygo.RunOnMain(func() {
			g.mu.Lock()
			current := g.runSeq == seq
			if current {
				g.cancel = nil
				g.done = nil
			}
			g.mu.Unlock()
			if !current {
				return
			}
			g.running.Set(false)
			g.clientText.Set("空闲")
			g.lanAddrs.Set("未启动")
			g.browserURL.Set("未启动")
			if err != nil {
				g.statusText.Set("启动失败")
				g.noticeText.Set(err.Error())
				g.appendLog("服务异常退出: " + err.Error())
			} else {
				g.statusText.Set("已停止")
				g.appendLog("服务已停止")
			}
			g.updateTrayMenu()
		})
	}()
}

func (g *guiApp) stopServerSync() {
	g.mu.Lock()
	cancel := g.cancel
	done := g.done
	g.cancel = nil
	g.done = nil
	g.runSeq++
	g.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
	g.running.Set(false)
	g.statusText.Set("已停止")
	g.clientText.Set("空闲")
	g.lanAddrs.Set("未启动")
	g.browserURL.Set("未启动")
	g.updateTrayMenu()
}

func (g *guiApp) toggleServer() {
	if g.running.Peek() {
		g.stopServerSync()
		g.appendLog("服务已停止")
	} else {
		g.startServer()
	}
}

func (g *guiApp) showWindow() {
	if g.win != nil {
		g.win.Show()
		g.win.Focus()
	}
}

func (g *guiApp) toggleWindow() {
	if g.win == nil {
		return
	}
	if g.win.IsVisible() {
		g.win.Hide()
	} else {
		g.showWindow()
	}
}

func (g *guiApp) buildTrayMenu() *mygo.Menu {
	toggleLabel := "启动服务"
	if g.running.Peek() {
		toggleLabel = "停止服务"
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: "显示主窗口", Click: func(*mygo.MenuItem, *mygo.Window) { g.showWindow() }},
		{Label: toggleLabel, Click: func(*mygo.MenuItem, *mygo.Window) { g.toggleServer() }},
		mygo.Separator(),
		{Label: "退出", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	})
}

func (g *guiApp) updateTrayMenu() {
	if g.tray == nil {
		return
	}
	tip := "LanMic - 已停止"
	if g.running.Peek() {
		tip = "LanMic - 运行中"
	}
	g.tray.SetToolTip(tip)
}

var (
	pageStyle = s.Of(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Padding(16),
		s.Gap(12),
		s.Background(s.Palette.Background),
	)
	cardStyle = s.Of(
		s.Width(s.Fill),
		s.Padding(12),
		s.Gap(8),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Radius(8),
	)
	rowCenter = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(8),
	)
	titleStyle = s.Of(
		s.FontSize(20),
		s.FontWeight(s.Bold),
	)
	sectionTitle = s.Of(
		s.FontSize(13),
		s.FontWeight(s.Bold),
	)
	labelStyle = s.Of(
		s.Width(120),
		s.FontSize(12),
		s.TextColor(s.Palette.TextMuted),
	)
	mutedStyle = s.Of(
		s.FontSize(12),
		s.TextColor(s.Palette.TextMuted),
	)
	valueStyle = s.Of(
		s.Grow(1),
		s.FontSize(12),
	)
	inputStyle = s.Of(
		s.Grow(1),
	)
	noticeStyle = s.Of(
		s.FontSize(12),
		s.TextColor(s.Palette.Danger),
	)
	logBoxStyle = s.Of(
		s.Width(s.Fill),
		s.Grow(1),
		s.Height(0),
		s.Padding(8),
		s.Background(s.Palette.Background),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Radius(6),
	)
	logTextStyle = s.Of(
		s.FontSize(11),
		s.TextColor(s.Palette.Text),
	)
)

func (g *guiApp) view() {
	ui.Column().Style(pageStyle).Children(func() {
		// Header
		ui.Row().Style(rowCenter).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.Gap(2))).Children(func() {
				ui.Text("LanMic").Style(titleStyle)
				ui.Text("局域网麦克风接收端（仅限可信局域网）").Style(mutedStyle)
			})
			ui.Text(g.statusText).Style(s.Of(
				s.PaddingX(10),
				s.PaddingY(4),
				s.Radius(12),
				s.FontSize(12),
				s.FontWeight(s.Bold),
				s.TextColor(s.Palette.AccentText),
				s.Background(func() s.Color {
					if g.running.Get() {
						return s.Palette.Success
					}
					return s.Palette.TextMuted
				}),
			))
		})

		// Service status card
		ui.Column().Style(cardStyle).Children(func() {
			ui.Text("运行状态").Style(sectionTitle)
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("局域网地址").Style(labelStyle)
				ui.Text(g.lanAddrs).Style(valueStyle)
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("本地浏览器入口").Style(labelStyle)
				ui.Text(g.browserURL).Style(valueStyle)
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("当前连接").Style(labelStyle)
				ui.Text(g.clientText).Style(valueStyle)
			})
		})

		// Settings card
		ui.Column().Style(cardStyle).Children(func() {
			ui.Text("服务设置").Style(sectionTitle)
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("LAN 端口 (TCP/UDP)").Style(labelStyle)
				ui.TextInput(g.portText).Placeholder("8443").Label("LAN 端口").Style(inputStyle)
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("浏览器端口 (HTTP)").Style(labelStyle)
				ui.TextInput(g.browserPortTxt).Placeholder("8080").Label("浏览器端口").Style(inputStyle)
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("发现名称 (mDNS)").Style(labelStyle)
				ui.TextInput(g.deviceNameTxt).Placeholder("LanMic").Label("发现名称").Style(inputStyle)
			})
			ui.Row().Style(s.Of(s.Direction(s.Horizontal), s.Gap(16), s.Align(s.Center))).Children(func() {
				ui.Checkbox(g.autoStart, "启动时自动开启服务")
				ui.Checkbox(g.minimizeToTray, "关闭窗口时最小化到托盘")
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.PrimaryButton(func() string {
					if g.running.Get() {
						return "停止服务"
					}
					return "启动服务"
				}).OnClick(g.toggleServer)
				ui.Button("应用并重启").Disabled(func() bool { return !g.running.Get() }).OnClick(g.startServer)
				ui.Button("保存配置").OnClick(g.saveOnly)
				ui.Spacer()
				ui.Button("隐藏到托盘").OnClick(func() { g.win.Hide() })
			})
			ui.Text(g.noticeText).Style(noticeStyle)
		})

		// Logs card
		ui.Column().Style(s.Of(
			s.Width(s.Fill),
			s.Grow(1),
			s.Height(0),
			s.Padding(12),
			s.Gap(8),
			s.Background(s.Palette.Surface),
			s.BorderWidth(1),
			s.BorderColor(s.Palette.Border),
			s.Radius(8),
		)).Children(func() {
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("运行日志").Style(sectionTitle)
				ui.Spacer()
				ui.Button("清空").OnClick(g.clearLogs)
			})
			ui.ScrollView().Style(logBoxStyle).Children(func() {
				ui.Text(func() string {
					if t := g.logsText.Get(); t != "" {
						return t
					}
					return "暂无日志"
				}).Style(logTextStyle)
			})
		})
	})
}

func (g *guiApp) ready() {
	var err error
	g.tray, err = mygo.NewTray(mygo.TrayOptions{
		Icon:    trayIcon(),
		ToolTip: "LanMic - 已停止",
	})
	if err != nil {
		log.Printf("创建托盘图标失败: %v", err)
	} else {
		g.tray.OnClick(g.toggleWindow)
		g.tray.OnRightClick(func() {
			g.tray.SetMenu(g.buildTrayMenu())
			defer g.tray.SetMenu(nil)
			g.tray.PopUpMenu()
		})
	}

	g.win = mygo.NewWindow(mygo.WindowOptions{
		Title:     "LanMic",
		Width:     560,
		Height:    620,
		MinWidth:  480,
		MinHeight: 520,
		Content:   ui.View(g.view),
	})
	g.win.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting && g.minimizeToTray.Peek() && g.tray != nil {
			e.PreventDefault()
			g.win.Hide()
		}
	})

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		g.stopServerSync()
		if g.tray != nil {
			g.tray.Destroy()
		}
	})

	if g.autoStart.Peek() {
		g.startServer()
	}
}

// trayIcon draws a simple microphone glyph on a transparent 32x32 PNG.
func trayIcon() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	ink := color.NRGBA{R: 59, G: 130, B: 246, A: 255}
	drawRect := func(x0, y0, x1, y1 int) {
		draw.Draw(img, image.Rect(x0, y0, x1, y1), image.NewUniform(ink), image.Point{}, draw.Src)
	}
	// Mic capsule
	drawRect(12, 4, 20, 17)
	// Side cradle bars
	drawRect(8, 12, 10, 19)
	drawRect(22, 12, 24, 19)
	// Cradle bottom
	drawRect(8, 18, 24, 21)
	// Stand stem
	drawRect(15, 21, 17, 26)
	// Base
	drawRect(10, 26, 22, 29)
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func runGUI() error {
	g := newGUIApp()
	mygo.App.SetName("LanMic")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(g.ready)
	return mygo.App.Run()
}
