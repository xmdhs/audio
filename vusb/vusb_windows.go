package vusb

import (
	"encoding/binary"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Constants
const (
	IOCTL_VIRTUAL_USB_DEVICE_CREATE = 0x2ae804
	IOCTL_CONFIGURE_ENDPOINTS       = 0x2aa808
	IOCTL_CONFIGURE_ENDPOINT_TYPES  = 0x2aa81c
	IOCTL_PLUG_IN_DEVICE            = 0x2aac04
	IOCTL_QUERY_MEDIA               = 0x2af014
	IOCTL_SUBMIT_AUDIO              = 0x2ab018

	DIGCF_PRESENT         = 0x00000002
	DIGCF_DEVICEINTERFACE = 0x00000010

	ERROR_NO_MORE_ITEMS = 259
)

// Windows API declarations
var (
	setupapi = windows.NewLazySystemDLL("setupapi.dll")

	procSetupDiGetClassDevsW             = setupapi.NewProc("SetupDiGetClassDevsW")
	procSetupDiEnumDeviceInterfaces      = setupapi.NewProc("SetupDiEnumDeviceInterfaces")
	procSetupDiGetDeviceInterfaceDetailW = setupapi.NewProc("SetupDiGetDeviceInterfaceDetailW")
	procSetupDiDestroyDeviceInfoList     = setupapi.NewProc("SetupDiDestroyDeviceInfoList")
)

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

// DefaultMicrophoneDescriptor - to be filled with actual values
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

// VUSBError represents a virtual USB error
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

// vusb_ioctl performs device IO control
func vusbIOCTL(handle windows.Handle, code uint32, buffer []byte) error {
	if handle == windows.InvalidHandle {
		return NewVUSBError("Invalid handle", 0)
	}

	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return NewVUSBError("Failed to create event for DeviceIoControl", uint32(err.(syscall.Errno)))
	}
	defer windows.CloseHandle(event)

	overlapped := &windows.Overlapped{
		HEvent: event,
	}

	var bytesReturned uint32
	err = windows.DeviceIoControl(
		handle,
		code,
		&buffer[0],
		uint32(len(buffer)),
		nil,
		0,
		&bytesReturned,
		overlapped,
	)

	if err != nil {
		if err != windows.ERROR_IO_PENDING {
			return NewVUSBError("DeviceIoControl failed", uint32(err.(syscall.Errno)))
		}
	}

	err = windows.GetOverlappedResult(handle, overlapped, &bytesReturned, true)
	if err != nil {
		return NewVUSBError("GetOverlappedResult failed", uint32(err.(syscall.Errno)))
	}

	return nil
}

// vusbIOCTLInOut performs device IO control with input/output buffer
func vusbIOCTLInOut(handle windows.Handle, code uint32, buffer []byte) error {
	if handle == windows.InvalidHandle {
		return NewVUSBError("Invalid handle", 0)
	}

	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return NewVUSBError("Failed to create event for DeviceIoControl", uint32(err.(syscall.Errno)))
	}
	defer windows.CloseHandle(event)

	overlapped := &windows.Overlapped{
		HEvent: event,
	}

	var bytesReturned uint32
	err = windows.DeviceIoControl(
		handle,
		code,
		&buffer[0],
		uint32(len(buffer)),
		&buffer[0],
		uint32(len(buffer)),
		&bytesReturned,
		overlapped,
	)

	if err != nil {
		if err != windows.ERROR_IO_PENDING {
			return NewVUSBError("DeviceIoControl failed", uint32(err.(syscall.Errno)))
		}
	}

	err = windows.GetOverlappedResult(handle, overlapped, &bytesReturned, true)
	if err != nil {
		// Silently ignore error like the original code
	}

	return nil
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
		return nil, NewVUSBError("Failed to open virtual USB hub", uint32(err.(syscall.Errno)))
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
	hubHandle          windows.Handle
	deviceID           uint32
	controlWaitEvent   windows.Handle
	cancelledWaitEvent windows.Handle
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

	// Create control wait event
	eventName := fmt.Sprintf("Global\\PcvudhcControlEndpointRequestAvailableNotification%04X", deviceID)
	controlWaitEvent, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(eventName))
	if err != nil {
		return nil, NewVUSBError("Failed to create control wait event", uint32(err.(syscall.Errno)))
	}

	// Create cancelled wait event
	eventName = fmt.Sprintf("Global\\PcvudhcInEndpointRequestAvailableNotification%04X", deviceID)
	cancelledWaitEvent, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(eventName))
	if err != nil {
		windows.CloseHandle(controlWaitEvent)
		return nil, NewVUSBError("Failed to create cancelled wait event", uint32(err.(syscall.Errno)))
	}

	return &VirtualUSBDevice{
		hubHandle:          hubHandle,
		deviceID:           deviceID,
		controlWaitEvent:   controlWaitEvent,
		cancelledWaitEvent: cancelledWaitEvent,
	}, nil
}

// openVirtualUSBDevice opens an existing virtual USB device
func openVirtualUSBDevice(hubHandle windows.Handle, deviceID uint32) (*VirtualUSBDevice, error) {
	controlWaitEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, NewVUSBError("Failed to create control wait event", uint32(err.(syscall.Errno)))
	}

	cancelledWaitEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.CloseHandle(controlWaitEvent)
		return nil, NewVUSBError("Failed to create cancelled wait event", uint32(err.(syscall.Errno)))
	}

	return &VirtualUSBDevice{
		hubHandle:          hubHandle,
		deviceID:           deviceID,
		controlWaitEvent:   controlWaitEvent,
		cancelledWaitEvent: cancelledWaitEvent,
	}, nil
}

// Close closes the virtual USB device
func (device *VirtualUSBDevice) Close() {
	if device.controlWaitEvent != 0 {
		windows.CloseHandle(device.controlWaitEvent)
		device.controlWaitEvent = 0
	}
	if device.cancelledWaitEvent != 0 {
		windows.CloseHandle(device.cancelledWaitEvent)
		device.cancelledWaitEvent = 0
	}
	device.hubHandle = windows.InvalidHandle
}

// EndpointRequest structure for endpoint configuration
type EndpointRequest struct {
	TotalSize     uint32
	DeviceID      uint32
	EndpointCount uint8
	// EndpointIDs follow
}

// ConfigureEndpoints configures device endpoints
func (device *VirtualUSBDevice) ConfigureEndpoints(endpointIDs []uint8) error {
	if len(endpointIDs) == 0 {
		return NewVUSBError("Endpoint ID list cannot be empty")
	}

	totalBufferSize := 9 + len(endpointIDs) // sizeof(EndpointRequest) - 1 + endpointIDs
	buffer := make([]byte, totalBufferSize)

	writeToBuffer(buffer, 0, uint32(totalBufferSize))
	writeToBuffer(buffer, 4, device.deviceID)
	writeToBuffer(buffer, 8, uint8(len(endpointIDs)))

	copy(buffer[9:], endpointIDs)

	err := vusbIOCTL(device.hubHandle, IOCTL_CONFIGURE_ENDPOINTS, buffer)
	if err != nil {
		return err
	}

	// Create endpoint events
	for _, epID := range endpointIDs {
		var eventName string
		if epID&0x80 != 0 {
			eventName = fmt.Sprintf("Global\\PcvudhcInEndpointRequestAvailableNotification%04X%02X", device.deviceID, epID&0xFF)
		} else {
			eventName = fmt.Sprintf("Global\\PcvudhcOutEndpointRequestAvailableNotification%04X%02X", device.deviceID, epID&0xFF)
		}

		hEvent, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(eventName))
		if err != nil {
			// Don't throw, just log like the original code
			fmt.Printf("Failed to create endpoint event: %v\n", err)
		} else {
			windows.CloseHandle(hEvent)
		}
	}

	return nil
}

// EndpointTypeRequest structure for endpoint type configuration
type EndpointTypeRequest struct {
	TotalSize uint32
	DeviceID  uint32
	TypeCount uint8
	// Types follow
}

// ConfigureEndpointTypes configures endpoint types
func (device *VirtualUSBDevice) ConfigureEndpointTypes(endpointTypes []int32) error {
	if len(endpointTypes) == 0 {
		return NewVUSBError("Endpoint type list cannot be empty")
	}

	totalBufferSize := 9 + len(endpointTypes)*4 // sizeof(EndpointTypeRequest) - 4 + types
	buffer := make([]byte, totalBufferSize)

	writeToBuffer(buffer, 0, uint32(totalBufferSize))
	writeToBuffer(buffer, 4, device.deviceID)
	writeToBuffer(buffer, 8, uint8(len(endpointTypes)))

	for i, endpointType := range endpointTypes {
		writeToBuffer(buffer, 9+i*4, endpointType)
	}

	return vusbIOCTL(device.hubHandle, IOCTL_CONFIGURE_ENDPOINT_TYPES, buffer)
}

// PlugInRequest structure for plug in/out operations
type PlugInRequest struct {
	TotalSize int32
	DeviceID  int32
	PlugIn    int8
	Reserved1 int8
	Reserved2 int16
	Reserved3 int32
}

// PlugIn plugs in the device
func (device *VirtualUSBDevice) PlugIn() error {
	request := PlugInRequest{
		TotalSize: int32(unsafe.Sizeof(PlugInRequest{})),
		DeviceID:  int32(device.deviceID),
		PlugIn:    1,
		Reserved3: 3,
	}

	buffer := make([]byte, unsafe.Sizeof(request))
	writeToBuffer(buffer, 0, request.TotalSize)
	writeToBuffer(buffer, 4, request.DeviceID)
	writeToBuffer(buffer, 8, uint8(request.PlugIn))
	writeToBuffer(buffer, 9, uint8(request.Reserved1))
	writeToBuffer(buffer, 10, request.Reserved2)
	writeToBuffer(buffer, 12, request.Reserved3)

	return vusbIOCTL(device.hubHandle, IOCTL_PLUG_IN_DEVICE, buffer)
}

// Unplug unplugs the device
func (device *VirtualUSBDevice) Unplug() error {
	request := PlugInRequest{
		TotalSize: int32(unsafe.Sizeof(PlugInRequest{})),
		DeviceID:  int32(device.deviceID),
		PlugIn:    0,
		Reserved3: 3,
	}

	buffer := make([]byte, unsafe.Sizeof(request))
	writeToBuffer(buffer, 0, request.TotalSize)
	writeToBuffer(buffer, 4, request.DeviceID)
	writeToBuffer(buffer, 8, uint8(request.PlugIn))
	writeToBuffer(buffer, 9, uint8(request.Reserved1))
	writeToBuffer(buffer, 10, request.Reserved2)
	writeToBuffer(buffer, 12, request.Reserved3)

	return vusbIOCTL(device.hubHandle, IOCTL_PLUG_IN_DEVICE, buffer)
}

// SubmitAudioData submits audio data to the device
func (device *VirtualUSBDevice) SubmitAudioData(data []byte) (bool, error) {
	if len(data) != 960 {
		return false, NewVUSBError("Audio data must be exactly 960 bytes")
	}

	// Query media
	queryBuffer := make([]byte, 149)
	writeToBuffer(queryBuffer, 0, uint32(149))
	writeToBuffer(queryBuffer, 4, device.deviceID)
	writeToBuffer(queryBuffer, 8, uint8(0x81)) // endpoint
	writeToBuffer(queryBuffer, 25, uint32(10))

	err := vusbIOCTLInOut(device.hubHandle, IOCTL_QUERY_MEDIA, queryBuffer)
	if err != nil {
		if vusbErr, ok := err.(*VUSBError); ok && vusbErr.ErrorCode == ERROR_NO_MORE_ITEMS {
			return false, nil
		}
		return false, err
	}

	field9 := binary.LittleEndian.Uint32(queryBuffer[9:13])
	field19 := binary.LittleEndian.Uint32(queryBuffer[25:29])

	bufferSize := 12*field19 + 1001
	audioBuffer := make([]byte, bufferSize)

	writeToBuffer(audioBuffer, 0, uint32(bufferSize))
	writeToBuffer(audioBuffer, 4, device.deviceID)
	writeToBuffer(audioBuffer, 8, uint8(0x81))
	writeToBuffer(audioBuffer, 9, field9)
	writeToBuffer(audioBuffer, 21, uint64(10000)) // timing
	writeToBuffer(audioBuffer, 33, field19)
	writeToBuffer(audioBuffer, 37, uint32(960))

	if field19 >= 10 {
		remaining := uint32(960)
		for i := uint32(0); i < 10; i++ {
			offset := 41 + i*12
			writeToBuffer(audioBuffer, int(offset), i*96)

			if i == 9 && remaining < 96 {
				writeToBuffer(audioBuffer, int(offset+4), remaining)
				break
			}
			writeToBuffer(audioBuffer, int(offset+4), uint32(96))
			remaining -= 96
		}

		audioDataOffset := 41 + 12*field19
		copy(audioBuffer[audioDataOffset:], data)
	} else {
		writeToBuffer(audioBuffer, 13, uint32(0xC0000001))
		writeToBuffer(audioBuffer, 17, uint32(0xC0000004))
	}

	// Submit audio with null output buffer
	event, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return false, NewVUSBError("Failed to create event for submit audio", uint32(err.(syscall.Errno)))
	}
	defer windows.CloseHandle(event)

	overlapped := &windows.Overlapped{
		HEvent: event,
	}

	var bytesReturned uint32
	err = windows.DeviceIoControl(
		device.hubHandle,
		IOCTL_SUBMIT_AUDIO,
		&audioBuffer[0],
		uint32(len(audioBuffer)),
		nil,
		0,
		&bytesReturned,
		overlapped,
	)

	if err != nil {
		if err != windows.ERROR_IO_PENDING {
			return false, NewVUSBError("Submit audio DeviceIoControl failed", uint32(err.(syscall.Errno)))
		}
	}

	err = windows.GetOverlappedResult(device.hubHandle, overlapped, &bytesReturned, true)
	if err != nil {
		// Silently ignore error like the original code
	}

	return true, nil
}
