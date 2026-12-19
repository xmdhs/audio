package vusb

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// A pending named pipe connection exercises real overlapped cancellation
// without installing the USB driver or opening a microphone.
func TestPendingTimeoutCancelsAndDrains(t *testing.T) {
	name := windows.StringToUTF16Ptr(fmt.Sprintf(`\\.\pipe\AudioPendingTest-%d`, os.Getpid()))
	pipe, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_INBOUND|windows.FILE_FLAG_OVERLAPPED, windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 0, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(pipe)
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(event)
	ov := &windows.Overlapped{HEvent: event}
	if err := windows.ConnectNamedPipe(pipe, ov); err != windows.ERROR_IO_PENDING {
		t.Fatalf("expected pending connection, got %v", err)
	}
	_, completed, err := waitPendingIOCTL(pipe, ov, 1)
	if !completed {
		var n uint32
		windows.GetOverlappedResult(pipe, ov, &n, true)
		t.Fatal("cancellation did not finish within the grace period")
	}
	if e, ok := err.(*VUSBError); !ok || e.ErrorCode != uint32(windows.ERROR_TIMEOUT) {
		t.Fatalf("expected timeout, got %v", err)
	}
	var n uint32
	if err := windows.GetOverlappedResult(pipe, ov, &n, false); err != windows.ERROR_OPERATION_ABORTED {
		t.Fatalf("expected aborted operation, got %v", err)
	}
}

func TestReopenNotificationEvent(t *testing.T) {
	name := fmt.Sprintf(`Local\AudioNotificationTest-%d`, os.Getpid())
	first, err := openNotificationEvent(name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(first)
	second, err := openNotificationEvent(name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(second)
	if err := windows.SetEvent(first); err != nil {
		t.Fatal(err)
	}
	if result, err := windows.WaitForSingleObject(second, 0); err != nil || result != windows.WAIT_OBJECT_0 {
		t.Fatalf("第二个句柄未收到信号: result=%d err=%v", result, err)
	}
}
