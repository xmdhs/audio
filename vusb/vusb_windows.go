package vusb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Constants
const (
	IOCTL_VIRTUAL_USB_DEVICE_CREATE = 0x2ae804
	IOCTL_CONFIGURE_ENDPOINTS       = 0x2aa808
	IOCTL_CONFIGURE_ENDPOINT_TYPES  = 0x2aa81c
	IOCTL_PLUG_IN_DEVICE            = 0x2aac04
	IOCTL_UNPLUG_DEVICE             = 0x2aac08
	IOCTL_QUERY_MEDIA               = 0x2af014
	IOCTL_SUBMIT_AUDIO              = 0x2ab018

	EndpointTypeBulkOrInterrupt uint8 = 0x01
	EndpointTypeIsochronous     uint8 = 0x02

	MaxIsochQueryPackets = 64
	BytesPerIsochPacket  = 96 // 48kHz * 16-bit * mono * 1ms

	DIGCF_PRESENT         = 0x00000002
	DIGCF_DEVICEINTERFACE = 0x00000010

	ERROR_NOT_READY           = 21
	ERROR_INSUFFICIENT_BUFFER = 122
	ERROR_MORE_DATA           = 234
	ERROR_NO_MORE_ITEMS       = 259
	ERROR_NOT_FOUND           = 1168

	minCompletionDelayUs = 1
	maxCompletionDelayUs = 1000000
)

// Windows API declarations
var (
	setupapi = windows.NewLazySystemDLL("setupapi.dll")
	winmm    = windows.NewLazySystemDLL("winmm.dll")
	avrt     = windows.NewLazySystemDLL("avrt.dll")

	procSetupDiGetClassDevsW             = setupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces      = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceInterfaceDetailW = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList     = setupapi.NewProc("SetupDiDestroyDeviceInfoList")

	procTimeBeginPeriod = winmm.NewProc("timeBeginPeriod")
	procTimeEndPeriod   = winmm.NewProc("timeEndPeriod")

	procAvSetMmThreadCharacteristicsW   = avrt.NewProc("AvSetMmThreadCharacteristicsW")
	procAvRevertMmThreadCharacteristics = avrt.NewProc("AvRevertMmThreadCharacteristics")
)

// EnableHighResTimer requests 1ms Windows system timer resolution and returns a cleanup function.
func EnableHighResTimer() func() {
	if err := procTimeBeginPeriod.Find(); err != nil {
		return func() {}
	}
	r1, _, _ := procTimeBeginPeriod.Call(1)
	if r1 != 0 {
		return func() {}
	}
	return func() {
		procTimeEndPeriod.Call(1)
	}
}

// BoostAudioThreadPriority registers the current OS thread with Windows MMCSS ("Pro Audio").
// Caller should invoke runtime.LockOSThread() before calling this and defer the returned cleanup.
func BoostAudioThreadPriority() func() {
	if err := procAvSetMmThreadCharacteristicsW.Find(); err != nil {
		return func() {}
	}
	taskName, err := windows.UTF16PtrFromString("Pro Audio")
	if err != nil {
		return func() {}
	}
	var taskIndex uint32
	handle, _, _ := procAvSetMmThreadCharacteristicsW.Call(
		uintptr(unsafe.Pointer(taskName)),
		uintptr(unsafe.Pointer(&taskIndex)),
	)
	if handle == 0 {
		return func() {}
	}
	return func() {
		procAvRevertMmThreadCharacteristics.Call(handle)
	}
}

// DeviceInterfaceData represents SP_DEVICE_INTERFACE_DATA
type DeviceInterfaceData struct {
	Size               uint32
	InterfaceClassGuid windows.GUID
	Flags              uint32
	Reserved           uintptr
}

// DeviceInterfaceDetailData represents SP_DEVICE_INTERFACE_DETAIL_DATA
type DeviceInterfaceDetailData struct {
	Size       uint32
	DevicePath [1]uint16
}

// GUIDs
var (
	VUSB_ADAPTER_GUID = windows.GUID{
		Data1: 0x25efc209,
		Data2: 0x91fe,
		Data3: 0x4460,
		Data4: [8]byte{0xa4, 0xb7, 0x6a, 0x9e, 0x31, 0xc0, 0xd0, 0xf1},
	}
)

// DefaultMicrophoneDescriptor defines a 48kHz 16-bit mono USB Audio Class 1.0 microphone.
var DefaultMicrophoneDescriptor = []byte{
	0x90, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x12, 0x01, 0x10, 0x01, 0x00, 0x00, 0x00, 0x08,
	0x55, 0xF0, 0x55, 0xF0, 0x00, 0x01, 0x01, 0x02, 0x00, 0x01, 0x09, 0x04,
	0x04, 0x03, 0x09, 0x04, 0x00, 0x04, 0x00, 0x00, 0x41, 0x00, 0x75, 0x00,
	0x64, 0x00, 0x76, 0x00, 0x69, 0x00, 0x73, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x0E, 0x00, 0x01, 0x41,
	0x00, 0x75, 0x00, 0x64, 0x00, 0x69, 0x00, 0x76, 0x00, 0x69, 0x00, 0x73,
	0x00, 0x20, 0x00, 0x53, 0x00, 0x74, 0x00, 0x72, 0x00, 0x65, 0x00, 0x61,
	0x00, 0x6D, 0x00, 0x20, 0x00, 0x41, 0x00, 0x75, 0x00, 0x64, 0x00, 0x69,
	0x00, 0x6F, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x2A,
	0x00, 0x02, 0x64, 0x00, 0x09, 0x02, 0x64, 0x00, 0x02, 0x01, 0x00, 0x80,
	0x0A, 0x09, 0x04, 0x00, 0x00, 0x00, 0x01, 0x01, 0x00, 0x00, 0x09, 0x24,
	0x01, 0x00, 0x01, 0x1E, 0x00, 0x01, 0x01, 0x0C, 0x24, 0x02, 0x01, 0x01,
	0x02, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x09, 0x24, 0x03, 0x02, 0x01,
	0x01, 0x00, 0x01, 0x00, 0x09, 0x04, 0x01, 0x00, 0x00, 0x01, 0x02, 0x00,
	0x00, 0x09, 0x04, 0x01, 0x01, 0x01, 0x01, 0x02, 0x00, 0x00, 0x07, 0x24,
	0x01, 0x02, 0x01, 0x01, 0x00, 0x0B, 0x24, 0x02, 0x01, 0x01, 0x02, 0x10,
	0x01, 0x80, 0xBB, 0x00, 0x09, 0x05, 0x81, 0x05, 0x60, 0x00, 0x04, 0x00,
	0x00, 0x07, 0x25, 0x01, 0x00, 0x00, 0x00, 0x00,
}

// VUSBError represents a virtual USB error.
type VUSBError struct {
	Message   string
	ErrorCode uint32
}

func (e *VUSBError) Error() string {
	return fmt.Sprintf("%s (Error code: %d)", e.Message, e.ErrorCode)
}

func NewVUSBError(message string, errorCode ...uint32) *VUSBError {
	code := uint32(0)
	if len(errorCode) > 0 {
		code = errorCode[0]
	}
	return &VUSBError{
		Message:   message,
		ErrorCode: code,
	}
}

func errorCodeFromErr(err error) uint32 {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return uint32(errno)
	}
	return 0
}

// IsochPacketDescriptor corresponds to USBD_ISO_PACKET_DESCRIPTOR.
type IsochPacketDescriptor struct {
	Offset uint32
	Length uint32
	Status uint32
}

// MediaQueryResult holds metadata for a pending Isochronous IN URB returned by IOCTL_QUERY_MEDIA.
type MediaQueryResult struct {
	RequestID            uint32
	TransferFlags        uint32
	TransferBufferLength uint32
	StartFrame           uint32
	PacketCount          uint32
	Packets              []IsochPacketDescriptor
}

// Helper function to write data to buffer
func writeToBuffer(buffer []byte, offset int, data interface{}) error {
	switch v := data.(type) {
	case uint8:
		if offset+1 > len(buffer) {
			return fmt.Errorf("write operation out of buffer bounds")
		}
		buffer[offset] = v
	case uint16:
		if offset+2 > len(buffer) {
			return fmt.Errorf("write operation out of buffer bounds")
		}
		binary.LittleEndian.PutUint16(buffer[offset:], v)
	case uint32:
		if offset+4 > len(buffer) {
			return fmt.Errorf("write operation out of buffer bounds")
		}
		binary.LittleEndian.PutUint32(buffer[offset:], v)
	case uint64:
		if offset+8 > len(buffer) {
			return fmt.Errorf("write operation out of buffer bounds")
		}
		binary.LittleEndian.PutUint64(buffer[offset:], v)
	case int32:
		if offset+4 > len(buffer) {
			return fmt.Errorf("write operation out of buffer bounds")
		}
		binary.LittleEndian.PutUint32(buffer[offset:], uint32(v))
	case int16:
		if offset+2 > len(buffer) {
			return fmt.Errorf("write operation out of buffer bounds")
		}
		binary.LittleEndian.PutUint16(buffer[offset:], uint16(v))
	default:
		return fmt.Errorf("unsupported data type")
	}
	return nil
}

const (
	mediaTimeoutMs   = 250
	controlTimeoutMs = 5000
	cancelGraceMs    = 100
)

// A media caller holds ioMu and lends its event and buffers until completion.
// Control calls own fresh buffers which the caller discards on error.
func vusbIOCTLWithEvent(handle windows.Handle, device *VirtualUSBDevice, code uint32, inBuf, outBuf []byte) (uint32, error) {
	if handle == windows.InvalidHandle {
		return 0, NewVUSBError("Invalid handle", 0)
	}

	var event windows.Handle
	timeout := uint32(controlTimeoutMs)
	if device == nil {
		var err error
		event, err = windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			return 0, NewVUSBError("Failed to create event for DeviceIoControl", errorCodeFromErr(err))
		}
	} else {
		timeout = mediaTimeoutMs
		event = device.ioEvent
		if err := windows.ResetEvent(event); err != nil {
			return 0, NewVUSBError("Failed to reset event for DeviceIoControl", errorCodeFromErr(err))
		}
	}

	overlapped := &windows.Overlapped{HEvent: event}
	var pins runtime.Pinner
	pins.Pin(overlapped)
	var inPtr *byte
	var inLen uint32
	if len(inBuf) > 0 {
		inPtr = &inBuf[0]
		pins.Pin(inPtr)
		inLen = uint32(len(inBuf))
	}

	var outPtr *byte
	var outLen uint32
	if len(outBuf) > 0 {
		outPtr = &outBuf[0]
		if outPtr != inPtr {
			pins.Pin(outPtr)
		}
		outLen = uint32(len(outBuf))
	}

	var bytesReturned uint32
	err := windows.DeviceIoControl(
		handle,
		code,
		inPtr,
		inLen,
		outPtr,
		outLen,
		&bytesReturned,
		overlapped,
	)

	if err == windows.ERROR_IO_PENDING {
		var completed bool
		bytesReturned, completed, err = waitPendingIOCTL(handle, overlapped, timeout)
		if !completed {
			// Cancellation is only a request. Retire the media slot rather than
			// reuse its storage or queue more work on a stuck driver. The private
			// event remains valid even if the hub handle is subsequently closed.
			if device != nil {
				device.ioEvent = 0
			}
			go reapIOCTL(overlapped, &pins)
			return 0, err
		}
	} else if err != nil {
		err = NewVUSBError("DeviceIoControl failed", errorCodeFromErr(err))
	}
	pins.Unpin()
	if device == nil {
		windows.CloseHandle(event)
	}
	return bytesReturned, err
}

// Poll only retired operations so a wedged driver does not tie up an OS
// thread. Check both the private event and HasOverlappedIoCompleted's status
// predicate; the original hub handle may already be closed or recycled.
func reapIOCTL(ov *windows.Overlapped, pins *runtime.Pinner) {
	for {
		status, _ := windows.WaitForSingleObject(ov.HEvent, 0)
		if status == windows.WAIT_OBJECT_0 && atomic.LoadUintptr(&ov.Internal) != uintptr(windows.STATUS_PENDING) {
			windows.CloseHandle(ov.HEvent)
			pins.Unpin()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func waitPendingIOCTL(handle windows.Handle, ov *windows.Overlapped, timeout uint32) (uint32, bool, error) {
	status, waitErr := windows.WaitForSingleObject(ov.HEvent, timeout)
	var failure error
	if status != windows.WAIT_OBJECT_0 {
		failure = NewVUSBError("DeviceIoControl timed out", uint32(windows.ERROR_TIMEOUT))
		if waitErr != nil {
			failure = NewVUSBError("DeviceIoControl wait failed", errorCodeFromErr(waitErr))
		}
		// ERROR_NOT_FOUND can mean completion raced with CancelIoEx. In
		// either case wait for completion before releasing the OVERLAPPED.
		_ = windows.CancelIoEx(handle, ov)
		if status, _ = windows.WaitForSingleObject(ov.HEvent, cancelGraceMs); status != windows.WAIT_OBJECT_0 {
			return 0, false, failure
		}
	}
	var n uint32
	err := windows.GetOverlappedResult(handle, ov, &n, false)
	if err == nil {
		return n, true, nil
	}
	if failure != nil && err == windows.ERROR_OPERATION_ABORTED {
		return 0, true, failure
	}
	return n, err != windows.ERROR_IO_INCOMPLETE, NewVUSBError("GetOverlappedResult failed", errorCodeFromErr(err))
}

// vusbIOCTL performs device IO control with input buffer only.
func vusbIOCTL(handle windows.Handle, code uint32, buffer []byte) error {
	_, err := vusbIOCTLWithEvent(handle, nil, code, buffer, nil)
	return err
}

// vusbIOCTLInOut performs device IO control with shared input/output buffer.
func vusbIOCTLInOut(handle windows.Handle, code uint32, buffer []byte) error {
	_, err := vusbIOCTLWithEvent(handle, nil, code, buffer, buffer)
	return err
}

// setupDiGetClassDevs calls SetupDiGetClassDevsW
func setupDiGetClassDevs(classGUID *windows.GUID, enumerator *uint16, hwndParent uintptr, flags uint32) (windows.Handle, error) {
	ret, _, err := procSetupDiGetClassDevsW.Call(
		uintptr(unsafe.Pointer(classGUID)),
		uintptr(unsafe.Pointer(enumerator)),
		hwndParent,
		uintptr(flags),
	)
	if ret == uintptr(windows.InvalidHandle) {
		return windows.InvalidHandle, err
	}
	return windows.Handle(ret), nil
}

// setupDiEnumDeviceInterfaces calls SetupDiEnumDeviceInterfaces
func setupDiEnumDeviceInterfaces(devInfo windows.Handle, devInfoData uintptr, interfaceGUID *windows.GUID, memberIndex uint32, devInterface *DeviceInterfaceData) error {
	ret, _, err := procSetupDiEnumDeviceInterfaces.Call(
		uintptr(devInfo),
		devInfoData,
		uintptr(unsafe.Pointer(interfaceGUID)),
		uintptr(memberIndex),
		uintptr(unsafe.Pointer(devInterface)),
	)
	if ret == 0 {
		return err
	}
	return nil
}

// setupDiGetDeviceInterfaceDetail calls SetupDiGetDeviceInterfaceDetailW
func setupDiGetDeviceInterfaceDetail(devInfo windows.Handle, devInterface *DeviceInterfaceData, detail *DeviceInterfaceDetailData, detailSize uint32, requiredSize *uint32, devInfoData uintptr) error {
	ret, _, err := procSetupDiGetDeviceInterfaceDetailW.Call(
		uintptr(devInfo),
		uintptr(unsafe.Pointer(devInterface)),
		uintptr(unsafe.Pointer(detail)),
		uintptr(detailSize),
		uintptr(unsafe.Pointer(requiredSize)),
		devInfoData,
	)
	if ret == 0 {
		return err
	}
	return nil
}

// setupDiDestroyDeviceInfoList calls SetupDiDestroyDeviceInfoList
func setupDiDestroyDeviceInfoList(devInfo windows.Handle) error {
	ret, _, err := procSetupDiDestroyDeviceInfoList.Call(uintptr(devInfo))
	if ret == 0 {
		return err
	}
	return nil
}

// openDeviceHandle opens a device handle using the interface GUID
func openDeviceHandle(interfaceGUID *windows.GUID) (windows.Handle, error) {
	devInfo, err := setupDiGetClassDevs(
		interfaceGUID,
		nil,
		0,
		DIGCF_PRESENT|DIGCF_DEVICEINTERFACE,
	)
	if err != nil {
		return windows.InvalidHandle, err
	}
	defer setupDiDestroyDeviceInfoList(devInfo)

	var devInterface DeviceInterfaceData
	devInterface.Size = uint32(unsafe.Sizeof(devInterface))

	for i := uint32(0); ; i++ {
		err = setupDiEnumDeviceInterfaces(
			devInfo,
			0,
			interfaceGUID,
			i,
			&devInterface,
		)
		if err != nil {
			break
		}

		var detailSize uint32
		setupDiGetDeviceInterfaceDetail(
			devInfo,
			&devInterface,
			nil,
			0,
			&detailSize,
			0,
		)

		if detailSize == 0 {
			continue
		}

		detail := make([]byte, detailSize)
		detailPtr := (*DeviceInterfaceDetailData)(unsafe.Pointer(&detail[0]))
		detailPtr.Size = uint32(unsafe.Sizeof(DeviceInterfaceDetailData{}))

		err = setupDiGetDeviceInterfaceDetail(
			devInfo,
			&devInterface,
			detailPtr,
			detailSize,
			&detailSize,
			0,
		)
		if err != nil {
			continue
		}

		// Extract device path from detail structure
		devicePathPtr := (*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(&detail[0])) + unsafe.Sizeof(uint32(0))))
		devicePath := windows.UTF16PtrToString(devicePathPtr)

		handle, err := windows.CreateFile(
			windows.StringToUTF16Ptr(devicePath),
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_NO_BUFFERING|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_WRITE_THROUGH,
			0,
		)
		if err == nil {
			return handle, nil
		}
	}

	return windows.InvalidHandle, fmt.Errorf("no device found")
}

// VirtualUSBHub represents a virtual USB hub
type VirtualUSBHub struct {
	handle windows.Handle
}

// NewVirtualUSBHub creates a new virtual USB hub
func NewVirtualUSBHub() (*VirtualUSBHub, error) {
	handle, err := openDeviceHandle(&VUSB_ADAPTER_GUID)
	if err != nil {
		return nil, NewVUSBError("Failed to open virtual USB hub", errorCodeFromErr(err))
	}

	return &VirtualUSBHub{
		handle: handle,
	}, nil
}

// Close closes the virtual USB hub
func (hub *VirtualUSBHub) Close() {
	if hub.handle != windows.InvalidHandle {
		windows.CloseHandle(hub.handle)
		hub.handle = windows.InvalidHandle
	}
}

// CreateDevice creates a new virtual USB device
func (hub *VirtualUSBHub) CreateDevice(deviceDescriptor []byte) (*VirtualUSBDevice, error) {
	return newVirtualUSBDevice(hub.handle, deviceDescriptor)
}

// OpenDevice opens an existing virtual USB device
func (hub *VirtualUSBHub) OpenDevice(deviceID int) (*VirtualUSBDevice, error) {
	return openVirtualUSBDevice(hub.handle, uint32(deviceID))
}

// UnplugDeviceByID unplugs an existing virtual USB device slot if present.
func (hub *VirtualUSBHub) UnplugDeviceByID(deviceID int) error {
	if hub.handle == windows.InvalidHandle {
		return NewVUSBError("Hub handle is invalid")
	}
	buffer := make([]byte, 8)
	writeToBuffer(buffer, 0, uint32(8))
	writeToBuffer(buffer, 4, uint32(deviceID))
	return vusbIOCTL(hub.handle, IOCTL_UNPLUG_DEVICE, buffer)
}

// DeviceExists checks if a device exists
func (hub *VirtualUSBHub) DeviceExists(deviceID int) bool {
	dev, err := hub.OpenDevice(deviceID)
	if err != nil {
		return false
	}
	defer dev.Close()

	err = dev.ConfigureEndpoints([]uint8{0x81})
	return err == nil
}

// IsDriverInstalled checks if the driver is installed
func IsDriverInstalled() bool {
	handle, err := openDeviceHandle(&VUSB_ADAPTER_GUID)
	if err != nil {
		return false
	}
	windows.CloseHandle(handle)
	return true
}

// VirtualUSBDevice represents a virtual USB device
type VirtualUSBDevice struct {
	hubHandle        windows.Handle
	deviceID         uint32
	controlWaitEvent windows.Handle
	endpointEvents   map[uint8]windows.Handle
	ioMu             sync.Mutex
	ioEvent          windows.Handle
	queryBuf         []byte
	submitBuf        []byte
	queryPackets     []IsochPacketDescriptor
}

// CreateEvent 在命名事件已存在时同时返回可用句柄和 ERROR_ALREADY_EXISTS。
func openNotificationEvent(name string) (windows.Handle, error) {
	h, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(name))
	if h != 0 && errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return h, nil
	}
	return h, err
}

func initVirtualUSBDevice(hubHandle windows.Handle, deviceID uint32) (*VirtualUSBDevice, error) {
	// Control endpoint notification event (opened by driver via ZwOpenEvent)
	eventName := fmt.Sprintf("Global\\PcvudhcControlEndpointRequestAvailableNotification%04X", deviceID)
	controlWaitEvent, err := openNotificationEvent(eventName)
	if err != nil {
		return nil, NewVUSBError("Failed to create control wait event", errorCodeFromErr(err))
	}

	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(controlWaitEvent)
		return nil, NewVUSBError("Failed to create overlapped I/O event", errorCodeFromErr(err))
	}

	return &VirtualUSBDevice{
		hubHandle:        hubHandle,
		deviceID:         deviceID,
		controlWaitEvent: controlWaitEvent,
		endpointEvents:   make(map[uint8]windows.Handle),
		ioEvent:          ioEvent,
		queryBuf:         make([]byte, 29+12*MaxIsochQueryPackets),
		submitBuf:        make([]byte, 41+12*MaxIsochQueryPackets+MaxIsochQueryPackets*BytesPerIsochPacket),
		queryPackets:     make([]IsochPacketDescriptor, 0, MaxIsochQueryPackets),
	}, nil
}

// newVirtualUSBDevice creates a new virtual USB device
func newVirtualUSBDevice(hubHandle windows.Handle, deviceDescriptor []byte) (*VirtualUSBDevice, error) {
	if hubHandle == windows.InvalidHandle {
		return nil, NewVUSBError("Hub handle is invalid")
	}

	buffer := make([]byte, len(deviceDescriptor))
	copy(buffer, deviceDescriptor)

	err := vusbIOCTLInOut(hubHandle, IOCTL_VIRTUAL_USB_DEVICE_CREATE, buffer)
	if err != nil {
		return nil, err
	}

	deviceID := binary.LittleEndian.Uint32(buffer[4:8])
	return initVirtualUSBDevice(hubHandle, deviceID)
}

// openVirtualUSBDevice opens an existing virtual USB device
func openVirtualUSBDevice(hubHandle windows.Handle, deviceID uint32) (*VirtualUSBDevice, error) {
	if hubHandle == windows.InvalidHandle {
		return nil, NewVUSBError("Hub handle is invalid")
	}
	return initVirtualUSBDevice(hubHandle, deviceID)
}

// DeviceID returns the assigned virtual USB device slot ID.
func (device *VirtualUSBDevice) DeviceID() uint32 {
	return device.deviceID
}

// Close releases all event handles owned by the VirtualUSBDevice.
func (device *VirtualUSBDevice) Close() {
	device.ioMu.Lock()
	defer device.ioMu.Unlock()
	if device.controlWaitEvent != 0 {
		windows.CloseHandle(device.controlWaitEvent)
		device.controlWaitEvent = 0
	}
	for ep, h := range device.endpointEvents {
		if h != 0 {
			windows.CloseHandle(h)
		}
		delete(device.endpointEvents, ep)
	}
	if device.ioEvent != 0 {
		windows.CloseHandle(device.ioEvent)
		device.ioEvent = 0
	}
	device.hubHandle = windows.InvalidHandle
}

// ConfigureEndpoints configures device endpoints and creates/retains their driver notification events.
// The driver opens these named events via ZwOpenEvent, so they must remain open for the lifetime of the device.
func (device *VirtualUSBDevice) ConfigureEndpoints(endpointIDs []uint8) error {
	if len(endpointIDs) == 0 {
		return NewVUSBError("Endpoint ID list cannot be empty")
	}

	totalBufferSize := 9 + len(endpointIDs)
	buffer := make([]byte, totalBufferSize)

	writeToBuffer(buffer, 0, uint32(totalBufferSize))
	writeToBuffer(buffer, 4, device.deviceID)
	writeToBuffer(buffer, 8, uint8(len(endpointIDs)))
	copy(buffer[9:], endpointIDs)

	if err := vusbIOCTL(device.hubHandle, IOCTL_CONFIGURE_ENDPOINTS, buffer); err != nil {
		return err
	}

	// Create and keep auto-reset endpoint notification events
	for _, epID := range endpointIDs {
		var eventName string
		if epID&0x80 != 0 {
			eventName = fmt.Sprintf("Global\\PcvudhcInEndpointRequestAvailableNotification%04X%02X", device.deviceID, epID&0xFF)
		} else {
			eventName = fmt.Sprintf("Global\\PcvudhcOutEndpointRequestAvailableNotification%04X%02X", device.deviceID, epID&0xFF)
		}

		if old, ok := device.endpointEvents[epID]; ok && old != 0 {
			windows.CloseHandle(old)
			delete(device.endpointEvents, epID)
		}

		hEvent, err := openNotificationEvent(eventName)
		if err != nil {
			return NewVUSBError(fmt.Sprintf("Failed to create endpoint event %s", eventName), errorCodeFromErr(err))
		}
		device.endpointEvents[epID] = hEvent
	}

	return nil
}

// ConfigureEndpointTypes configures endpoint types (1 byte per endpoint: 1=Bulk/Interrupt, 2=Isochronous).
func (device *VirtualUSBDevice) ConfigureEndpointTypes(endpointTypes []uint8) error {
	if len(endpointTypes) == 0 {
		return NewVUSBError("Endpoint type list cannot be empty")
	}

	totalBufferSize := 9 + len(endpointTypes)
	buffer := make([]byte, totalBufferSize)

	writeToBuffer(buffer, 0, uint32(totalBufferSize))
	writeToBuffer(buffer, 4, device.deviceID)
	writeToBuffer(buffer, 8, uint8(len(endpointTypes)))
	copy(buffer[9:], endpointTypes)

	return vusbIOCTL(device.hubHandle, IOCTL_CONFIGURE_ENDPOINT_TYPES, buffer)
}

// PlugInRequest matches the 16-byte layout expected by IOCTL_PLUG_IN_DEVICE (0x2aac04).
type PlugInRequest struct {
	TotalSize         uint32
	DeviceID          uint32
	PersistToRegistry uint8
	RestoreOnStartup  uint8
	Reserved          uint16
	DeviceType        uint32
}

// PlugIn attaches the virtual USB device to the virtual hub.
func (device *VirtualUSBDevice) PlugIn() error {
	request := PlugInRequest{
		TotalSize:         16,
		DeviceID:          device.deviceID,
		PersistToRegistry: 0, // Do not persist transient virtual mic to registry
		RestoreOnStartup:  0,
		DeviceType:        3, // Audio device
	}

	buffer := make([]byte, 16)
	writeToBuffer(buffer, 0, request.TotalSize)
	writeToBuffer(buffer, 4, request.DeviceID)
	writeToBuffer(buffer, 8, request.PersistToRegistry)
	writeToBuffer(buffer, 9, request.RestoreOnStartup)
	writeToBuffer(buffer, 10, request.Reserved)
	writeToBuffer(buffer, 12, request.DeviceType)

	return vusbIOCTL(device.hubHandle, IOCTL_PLUG_IN_DEVICE, buffer)
}

// Unplug detaches the virtual USB device using IOCTL_UNPLUG_DEVICE (0x2aac08).
func (device *VirtualUSBDevice) Unplug() error {
	buffer := make([]byte, 8)
	writeToBuffer(buffer, 0, uint32(8))
	writeToBuffer(buffer, 4, device.deviceID)

	return vusbIOCTL(device.hubHandle, IOCTL_UNPLUG_DEVICE, buffer)
}

// WaitEndpointRequest waits for the driver to signal a pending URB on the given endpoint.
// Returns (true, nil) if signaled, (false, nil) on timeout.
func (device *VirtualUSBDevice) WaitEndpointRequest(endpoint uint8, timeoutMs uint32) (bool, error) {
	hEvent, ok := device.endpointEvents[endpoint]
	if !ok || hEvent == 0 {
		return false, NewVUSBError("Endpoint notification event not initialized")
	}

	event, err := windows.WaitForSingleObject(hEvent, timeoutMs)
	switch event {
	case windows.WAIT_OBJECT_0:
		return true, nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, nil
	default:
		if err != nil {
			return false, NewVUSBError("WaitForSingleObject failed", errorCodeFromErr(err))
		}
		return false, NewVUSBError(fmt.Sprintf("WaitForSingleObject returned unexpected status %d", event))
	}
}

// WakeEndpoint manually signals the endpoint event to interrupt WaitEndpointRequest during shutdown.
func (device *VirtualUSBDevice) WakeEndpoint(endpoint uint8) {
	if hEvent, ok := device.endpointEvents[endpoint]; ok && hEvent != 0 {
		_ = windows.SetEvent(hEvent)
	}
}

// QueryMedia queries the next pending Isochronous IN URB from the driver's Queue1.
// Returns (nil, false, nil) when no URB is currently pending or the endpoint is not yet active.
func (device *VirtualUSBDevice) QueryMedia(endpoint uint8) (*MediaQueryResult, bool, error) {
	device.ioMu.Lock()
	defer device.ioMu.Unlock()
	if device.ioEvent == 0 {
		return nil, false, NewVUSBError("Media I/O closed", uint32(windows.ERROR_INVALID_HANDLE))
	}
	clear(device.queryBuf)
	writeToBuffer(device.queryBuf, 0, uint32(len(device.queryBuf)))
	writeToBuffer(device.queryBuf, 4, device.deviceID)
	writeToBuffer(device.queryBuf, 8, endpoint)
	writeToBuffer(device.queryBuf, 25, uint32(MaxIsochQueryPackets))

	_, err := vusbIOCTLWithEvent(device.hubHandle, device, IOCTL_QUERY_MEDIA, device.queryBuf, device.queryBuf)
	if err != nil {
		if vusbErr, ok := err.(*VUSBError); ok {
			if vusbErr.ErrorCode == ERROR_NO_MORE_ITEMS || vusbErr.ErrorCode == ERROR_NOT_READY {
				return nil, false, nil
			}
		}
		return nil, false, err
	}

	reqID := binary.LittleEndian.Uint32(device.queryBuf[9:13])
	if reqID == 0 {
		return nil, false, nil
	}

	packetCount := binary.LittleEndian.Uint32(device.queryBuf[25:29])
	if packetCount == 0 || packetCount > MaxIsochQueryPackets {
		return nil, false, fmt.Errorf("无效的等时包数量: %d", packetCount)
	}

	packets := device.queryPackets[:0]
	for i := uint32(0); i < packetCount; i++ {
		off := 29 + int(i)*12
		packets = append(packets, IsochPacketDescriptor{
			Offset: binary.LittleEndian.Uint32(device.queryBuf[off : off+4]),
			Length: binary.LittleEndian.Uint32(device.queryBuf[off+4 : off+8]),
			Status: binary.LittleEndian.Uint32(device.queryBuf[off+8 : off+12]),
		})
	}
	device.queryPackets = packets

	return &MediaQueryResult{
		RequestID:            reqID,
		TransferFlags:        binary.LittleEndian.Uint32(device.queryBuf[13:17]),
		TransferBufferLength: binary.LittleEndian.Uint32(device.queryBuf[17:21]),
		StartFrame:           binary.LittleEndian.Uint32(device.queryBuf[21:25]),
		PacketCount:          packetCount,
		Packets:              packets,
	}, true, nil
}

// SubmitIsochAudio populates the queried URB with PCM audio and moves it to the driver's Queue2
// for timed completion after completionDelayUs microseconds.
func (device *VirtualUSBDevice) SubmitIsochAudio(endpoint uint8, query *MediaQueryResult, pcmData []byte, completionDelayUs uint64) error {
	device.ioMu.Lock()
	defer device.ioMu.Unlock()
	if device.ioEvent == 0 {
		return NewVUSBError("Media I/O closed", uint32(windows.ERROR_INVALID_HANDLE))
	}
	if query == nil || query.RequestID == 0 || query.PacketCount == 0 || query.PacketCount > MaxIsochQueryPackets {
		return NewVUSBError("Invalid MediaQueryResult")
	}

	if completionDelayUs < minCompletionDelayUs {
		completionDelayUs = minCompletionDelayUs
	} else if completionDelayUs > maxCompletionDelayUs {
		completionDelayUs = maxCompletionDelayUs
	}

	packetCount := query.PacketCount
	dataLen := uint32(len(pcmData))
	if query.TransferBufferLength > 0 && dataLen > query.TransferBufferLength {
		dataLen = query.TransferBufferLength
		pcmData = pcmData[:dataLen]
	}

	headerAndPacketsSize := 41 + 12*int(packetCount)
	bufferSize := headerAndPacketsSize + int(dataLen)
	if cap(device.submitBuf) < bufferSize {
		device.submitBuf = make([]byte, bufferSize)
	}
	audioBuffer := device.submitBuf[:bufferSize]
	clear(audioBuffer[:headerAndPacketsSize])

	writeToBuffer(audioBuffer, 0, uint32(bufferSize))
	writeToBuffer(audioBuffer, 4, device.deviceID)
	writeToBuffer(audioBuffer, 8, endpoint)
	writeToBuffer(audioBuffer, 9, query.RequestID)
	// Offset 13 (NtStatus) = 0 (STATUS_SUCCESS), Offset 17 (UsbdStatus) = 0
	writeToBuffer(audioBuffer, 21, completionDelayUs)
	writeToBuffer(audioBuffer, 29, query.StartFrame)
	writeToBuffer(audioBuffer, 33, packetCount)
	writeToBuffer(audioBuffer, 37, dataLen)

	if packetCount > 0 {
		// Fill USBD_ISO_PACKET_DESCRIPTOR array: each 1ms packet carries 96 bytes (48 samples * 2 bytes).
		remaining := dataLen
		cursor := uint32(0)
		for i := uint32(0); i < packetCount; i++ {
			pktLen := uint32(BytesPerIsochPacket)
			if i == packetCount-1 || pktLen > remaining {
				pktLen = remaining
			}

			descOff := 41 + int(i)*12
			writeToBuffer(audioBuffer, descOff, cursor)
			writeToBuffer(audioBuffer, descOff+4, pktLen)
			writeToBuffer(audioBuffer, descOff+8, uint32(0))

			cursor += pktLen
			if remaining >= pktLen {
				remaining -= pktLen
			} else {
				remaining = 0
			}
		}
		copy(audioBuffer[headerAndPacketsSize:], pcmData)
	}

	_, err := vusbIOCTLWithEvent(device.hubHandle, device, IOCTL_SUBMIT_AUDIO, audioBuffer, nil)
	return err
}

// SubmitAudioData is a convenience wrapper that queries one pending URB on 0x81 and submits PCM data.
func (device *VirtualUSBDevice) SubmitAudioData(data []byte) (bool, error) {
	query, ok, err := device.QueryMedia(0x81)
	if err != nil || !ok {
		return false, err
	}
	delayUs := uint64(query.PacketCount) * 1000
	if err := device.SubmitIsochAudio(0x81, query, data, delayUs); err != nil {
		return false, err
	}
	return true, nil
}
