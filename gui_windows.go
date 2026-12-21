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
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type guiApp struct {
	win  *mygo.Window
	tray *mygo.Tray

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	runSeq uint64

	appReady       atomic.Bool
	flushMu        sync.Mutex
	flushScheduled bool
	logs           *logBuffer

	// UI signals (accessed on the main thread)
	activeTab *ui.Signal[int]
	logFilter *ui.Signal[int]
	logRev    *ui.Signal[uint64]

	portText       *ui.Signal[string]
	deviceNameTxt  *ui.Signal[string]
	autoStart      *ui.Signal[bool]
	minimizeToTray *ui.Signal[bool]

	running        *ui.Signal[bool]
	statusText     *ui.Signal[string]
	clientText     *ui.Signal[string]
	lanAddrs       *ui.Signal[string]
	lanCopyTarget  string
	audioStateText *ui.Signal[string]
	audioWarn      *ui.Signal[bool]
	linkStateText  *ui.Signal[string]
	linkWarn       *ui.Signal[bool]
	noticeText     *ui.Signal[string]
	noticeIsErr    *ui.Signal[bool]

	logScrollEl ui.Element
}

func newGUIApp() *guiApp {
	cfg := loadConfig()
	g := &guiApp{
		activeTab:      ui.NewSignal(0),
		logFilter:      ui.NewSignal(int(logFilterAll)),
		logRev:         ui.NewSignal(uint64(0)),
		portText:       ui.NewSignal(strconv.Itoa(cfg.Port)),
		deviceNameTxt:  ui.NewSignal(cfg.DeviceName),
		autoStart:      ui.NewSignal(cfg.AutoStart),
		minimizeToTray: ui.NewSignal(cfg.MinimizeToTray),
		running:        ui.NewSignal(false),
		statusText:     ui.NewSignal("已停止"),
		clientText:     ui.NewSignal("空闲"),
		lanAddrs:       ui.NewSignal("未启动"),
		audioStateText: ui.NewSignal("空闲（等待客户端连接）"),
		audioWarn:      ui.NewSignal(false),
		linkStateText:  ui.NewSignal("无活动传输"),
		linkWarn:       ui.NewSignal(false),
		noticeText:     ui.NewSignal(""),
		noticeIsErr:    ui.NewSignal(false),
	}
	g.logs = newLogBuffer(g.scheduleLogFlush)
	return g
}

func (g *guiApp) scheduleLogFlush() {
	if !g.appReady.Load() {
		return
	}
	g.flushMu.Lock()
	if g.flushScheduled {
		g.flushMu.Unlock()
		return
	}
	g.flushScheduled = true
	g.flushMu.Unlock()

	time.AfterFunc(80*time.Millisecond, func() {
		g.flushMu.Lock()
		g.flushScheduled = false
		g.flushMu.Unlock()
		if !g.appReady.Load() {
			return
		}
		mygo.RunOnMain(func() {
			g.logRev.Set(g.logRev.Peek() + 1)
		})
	})
}

func (g *guiApp) clearLogs() {
	g.logs.Clear()
	g.logRev.Set(g.logRev.Peek() + 1)
}

func (g *guiApp) setNotice(msg string, isErr bool) {
	g.noticeIsErr.Set(isErr)
	g.noticeText.Set(msg)
}

func (g *guiApp) resetTelemetry() {
	g.audioStateText.Set("空闲（等待客户端连接）")
	g.audioWarn.Set(false)
	g.linkStateText.Set("无活动传输")
	g.linkWarn.Set(false)
}

func (g *guiApp) readConfig() (serverConfig, error) {
	lanPort, err := strconv.Atoi(strings.TrimSpace(g.portText.Peek()))
	if err != nil {
		return serverConfig{}, fmt.Errorf("监听端口必须是数字")
	}
	cfg := serverConfig{
		Port:           lanPort,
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
		g.setNotice("配置错误: "+err.Error(), true)
		return
	}
	if err := saveConfig(cfg); err != nil {
		g.setNotice("保存配置失败: "+err.Error(), true)
		return
	}
	g.deviceNameTxt.Set(cfg.DeviceName)
	g.setNotice("配置已保存", false)
}

func (g *guiApp) copyLanAddrs() {
	if g.lanCopyTarget == "" {
		g.setNotice("服务未启动或未检测到局域网地址", true)
		return
	}
	mygo.Clipboard.WriteText(g.lanCopyTarget)
	g.setNotice("已复制局域网地址: "+g.lanCopyTarget, false)
}

func (g *guiApp) copyFilteredLogs() {
	text, shown, _, _ := g.logs.Snapshot(logFilter(g.logFilter.Peek()))
	if shown == 0 {
		return
	}
	mygo.Clipboard.WriteText(text)
}

func (g *guiApp) scrollLogsToBottom() {
	if g.logScrollEl != (ui.Element{}) {
		g.logScrollEl.ScrollTo(0, 1e9)
	}
}

func (g *guiApp) startServer() {
	cfg, err := g.readConfig()
	if err != nil {
		g.setNotice("配置错误: "+err.Error(), true)
		g.statusText.Set("配置无效")
		return
	}
	if err := saveConfig(cfg); err != nil {
		log.Printf("保存配置失败: %v", err)
	}
	g.deviceNameTxt.Set(cfg.DeviceName)
	g.setNotice("", false)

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
	g.resetTelemetry()
	g.updateTrayMenu()

	isCurrent := func() bool {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.runSeq == seq
	}

	onAudioStats := func(st audioStats) {
		summary := fmt.Sprintf(
			"%s · 缓冲 %.1f / %.0f ms · %d Hz (%+d ppm) · 欠载 %d 溢出 %d",
			st.State, st.BufferedMs, st.TargetMs, st.InputSampleRate, st.SkewPPM, st.Underruns, st.Overflows,
		)
		if st.URBMissed > 0 || st.URBErrors > 0 {
			summary += fmt.Sprintf(" · URB miss=%d err=%d", st.URBMissed, st.URBErrors)
		}
		warn := st.Underruns > 0 || st.Overflows > 0 || st.URBErrors > 0
		mygo.RunOnMain(func() {
			if !isCurrent() {
				return
			}
			g.audioStateText.Set(summary)
			g.audioWarn.Set(warn)
		})
	}

	hooks := &serverHooks{
		OnReady: func(addrs []string) {
			joined := "未检测到局域网 IPv4"
			copyVal := ""
			if len(addrs) > 0 {
				joined = strings.Join(addrs, "  |  ")
				copyVal = strings.Join(addrs, "\n")
			}
			mygo.RunOnMain(func() {
				if !isCurrent() {
					return
				}
				g.statusText.Set("运行中")
				g.lanAddrs.Set(joined)
				g.lanCopyTarget = copyVal
			})
		},
		OnClient: func(client string) {
			mygo.RunOnMain(func() {
				if !isCurrent() {
					return
				}
				if client == "" {
					g.clientText.Set("空闲")
					g.resetTelemetry()
				} else {
					g.clientText.Set(client)
					g.audioStateText.Set("已连接，等待音频流...")
					g.audioWarn.Set(false)
					g.linkStateText.Set("等待链路统计...")
					g.linkWarn.Set(false)
				}
			})
		},
		OnLinkStats: func(st linkStats) {
			mygo.RunOnMain(func() {
				if !isCurrent() {
					return
				}
				if st.Summary == "" {
					g.linkStateText.Set("无活动传输")
					g.linkWarn.Set(false)
				} else {
					g.linkStateText.Set(st.Summary)
					g.linkWarn.Set(st.HasWarn)
				}
			})
		},
	}

	open := func(ab *AudioBuffer) (func(), error) {
		return openMicrophoneWithStats(ab, onAudioStats)
	}

	go func() {
		defer close(done)
		err := serve(ctx, cfg, open, hooks)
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
			g.lanCopyTarget = ""
			g.resetTelemetry()
			if err != nil {
				g.statusText.Set("启动失败")
				g.setNotice(err.Error(), true)
				log.Printf("服务异常退出: %v", err)
			} else {
				g.statusText.Set("已停止")
				log.Println("服务已停止")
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
	g.lanCopyTarget = ""
	g.resetTelemetry()
	g.updateTrayMenu()
}

func (g *guiApp) toggleServer() {
	if g.running.Peek() {
		g.stopServerSync()
		log.Println("服务已停止")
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
		s.Gap(10),
		s.Background(s.Palette.Background),
	)
	cardStyle = s.Of(
		s.Width(s.Fill),
		s.Padding(14),
		s.Gap(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Radius(8),
	)
	tabBodyStyle = s.Of(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Grow(1),
		s.Gap(12),
		s.PaddingTop(4),
	)
	rowCenter = s.Of(
		s.Direction(s.Horizontal),
		s.Align(s.Center),
		s.Gap(8),
	)
	titleStyle = s.Of(
		s.FontSize(18),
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
	logBoxStyle = s.Of(
		s.Width(s.Fill),
		s.Grow(1),
		s.Height(0),
		s.Padding(10),
		s.Background(s.Palette.Surface),
		s.BorderWidth(1),
		s.BorderColor(s.Palette.Border),
		s.Radius(8),
	)
	logTextStyle = s.Of(
		s.Width(s.Fill),
		s.Font("Consolas"),
		s.FontSize(11),
		s.LineHeight(1.5),
		s.TextColor(s.Palette.Text),
	)
)

func (g *guiApp) view() {
	ui.Column().Style(pageStyle).Children(func() {
		// Top persistent header
		ui.Row().Style(rowCenter).Children(func() {
			ui.Column().Style(s.Of(s.Grow(1), s.Gap(2))).Children(func() {
				ui.Row().Style(rowCenter).Children(func() {
					ui.Text("LanMic").Style(titleStyle)
					ui.Text(g.statusText).Style(s.Of(
						s.PaddingX(8),
						s.PaddingY(2),
						s.Radius(10),
						s.FontSize(11),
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
				ui.Text(func() string {
					return "当前连接: " + g.clientText.Get() + " · 仅限可信局域网"
				}).Style(mutedStyle)
			})
			ui.PrimaryButton(func() string {
				if g.running.Get() {
					return "停止服务"
				}
				return "启动服务"
			}).OnClick(g.toggleServer)
			ui.Button("隐藏到托盘").OnClick(func() { g.win.Hide() })
		})

		// Tabs navigation
		ui.Column().Style(s.Of(s.Width(s.Fill), s.Gap(0))).Children(func() {
			ui.Tabs(g.activeTab, "概览与设置", "运行日志")
			ui.Divider()
		})

		// Tab content panels
		ui.TabPanels(g.activeTab, g.overviewTab, g.logsTab)
	})
}

func (g *guiApp) overviewTab() {
	ui.Column().Style(tabBodyStyle).Children(func() {
		// Service & live telemetry card
		ui.Column().Style(cardStyle).Children(func() {
			ui.Text("运行状态").Style(sectionTitle)
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("局域网地址").Style(labelStyle)
				ui.Text(g.lanAddrs).Style(valueStyle)
				ui.Button("复制").Disabled(func() bool { return !g.running.Get() }).OnClick(g.copyLanAddrs)
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("当前连接").Style(labelStyle)
				ui.Text(g.clientText).Style(valueStyle)
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("音频链路").Style(labelStyle)
				ui.Text(g.audioStateText).Style(s.Of(
					s.Grow(1),
					s.FontSize(12),
					s.TextColor(func() s.Color {
						if g.audioWarn.Get() {
							return s.Palette.Warning
						}
						return s.Palette.Text
					}),
				))
			})
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("传输统计").Style(labelStyle)
				ui.Text(g.linkStateText).Style(s.Of(
					s.Grow(1),
					s.FontSize(12),
					s.TextColor(func() s.Color {
						if g.linkWarn.Get() {
							return s.Palette.Warning
						}
						return s.Palette.TextMuted
					}),
				))
			})
		})

		// Settings card
		ui.Column().Style(cardStyle).Children(func() {
			ui.Text("服务设置").Style(sectionTitle)
			ui.Row().Style(rowCenter).Children(func() {
				ui.Text("监听端口 (TCP/UDP)").Style(labelStyle)
				ui.TextInput(g.portText).Placeholder(strconv.Itoa(defaultPort)).Label("监听端口").Style(inputStyle)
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
				ui.Button("应用并重启").Disabled(func() bool { return !g.running.Get() }).OnClick(g.startServer)
				ui.Button("保存配置").OnClick(g.saveOnly)
				ui.Spacer()
				ui.Text(g.noticeText).Style(s.Of(
					s.FontSize(12),
					s.TextColor(func() s.Color {
						if g.noticeIsErr.Get() {
							return s.Palette.Danger
						}
						return s.Palette.Success
					}),
				))
			})
		})
	})
}

func (g *guiApp) logsTab() {
	ui.Column().Style(tabBodyStyle).Children(func() {
		// Log toolbar
		ui.Row().Style(rowCenter).Children(func() {
			ui.Segmented(g.logFilter, "全部", "仅事件", "仅错误").Label("日志筛选")
			ui.Text(func() string {
				_ = g.logRev.Get()
				_, shown, total, errs := g.logs.Snapshot(logFilter(g.logFilter.Get()))
				if errs > 0 {
					return fmt.Sprintf("显示 %d / 共 %d 条 · 错误 %d", shown, total, errs)
				}
				return fmt.Sprintf("显示 %d / 共 %d 条", shown, total)
			}).Style(mutedStyle)
			ui.Spacer()
			ui.Button("回到底部").OnClick(g.scrollLogsToBottom)
			ui.Button("复制").OnClick(g.copyFilteredLogs)
			ui.Button("清空").OnClick(g.clearLogs)
		})

		// Full-height log scroll area
		g.logScrollEl = ui.ScrollView().FollowEnd().Style(logBoxStyle)
		g.logScrollEl.Children(func() {
			ui.Text(func() string {
				_ = g.logRev.Get()
				text, shown, _, _ := g.logs.Snapshot(logFilter(g.logFilter.Get()))
				if shown == 0 {
					return "暂无匹配的日志"
				}
				return text
			}).Style(logTextStyle).Selectable()
		})
	})
}

func (g *guiApp) ready() {
	g.appReady.Store(true)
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
		Width:     700,
		Height:    620,
		MinWidth:  580,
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
		g.appReady.Store(false)
		g.stopServerSync()
		if g.tray != nil {
			g.tray.Destroy()
		}
	})

	g.logRev.Set(g.logRev.Peek() + 1)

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
	log.SetFlags(0)
	log.SetOutput(g.logs)
	mygo.App.SetName("LanMic")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(g.ready)
	return mygo.App.Run()
}
