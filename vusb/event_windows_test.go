package vusb

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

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
