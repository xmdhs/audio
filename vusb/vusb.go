package vusb

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -lsetupapi -lole32 -loleaut32

#include "vusb.h"
#include <stdlib.h>
*/
import "C"

type Hub struct {
	hub *C.VirtualUSBHub
}

type Device struct {
	device *C.VirtualUSBDevice
}

func NewHub() (*Hub, error) {
	hub := C.vusb_hub_new()
	if hub == nil {
		return nil, &VUSBError{"Failed to create hub"}
	}
	return &Hub{hub: hub}, nil
}

func (h *Hub) Close() {
	if h.hub != nil {
		C.vusb_hub_free(h.hub)
		h.hub = nil
	}
}

func (h *Hub) CreateDevice() (*Device, error) {
	device := C.vusb_device_create(h.hub)
	if device == nil {
		return nil, &VUSBError{"Failed to create device"}
	}
	return &Device{device: device}, nil
}

func (h *Hub) OpenDevice(deviceID int) (*Device, error) {
	device := C.vusb_device_open(h.hub, C.int(deviceID))
	if device == nil {
		return nil, &VUSBError{"Failed to open device"}
	}
	return &Device{device: device}, nil
}

func (h *Hub) DeviceExists(deviceID int) bool {
	return bool(C.vusb_device_exists(h.hub, C.int(deviceID)))
}

func IsDriverInstalled() bool {
	return bool(C.vusb_is_driver_installed())
}

func (d *Device) Close() {
	if d.device != nil {
		C.vusb_device_free(d.device)
		d.device = nil
	}
}

func (d *Device) ConfigureEndpoints(endpointIDs []uint8) {
	if len(endpointIDs) == 0 {
		return
	}
	cEndpoints := make([]C.uint8_t, len(endpointIDs))
	for i, v := range endpointIDs {
		cEndpoints[i] = C.uint8_t(v)
	}
	C.vusb_device_configure_endpoints(d.device, &cEndpoints[0], C.size_t(len(endpointIDs)))
}

func (d *Device) ConfigureEndpointTypes(endpointTypes []int32) {
	if len(endpointTypes) == 0 {
		return
	}
	cTypes := make([]C.int32_t, len(endpointTypes))
	for i, v := range endpointTypes {
		cTypes[i] = C.int32_t(v)
	}
	C.vusb_device_configure_endpoint_types(d.device, &cTypes[0], C.size_t(len(endpointTypes)))
}

func (d *Device) PlugIn() {
	C.vusb_device_plug_in(d.device)
}

func (d *Device) Unplug() {
	C.vusb_device_unplug(d.device)
}

func (d *Device) SubmitAudioData(data []uint8) bool {
	if len(data) == 0 {
		return false
	}
	return bool(C.vusb_device_submit_audio_data(d.device, (*C.uint8_t)(&data[0]), C.size_t(len(data))))
}

func (d *Device) DeviceID() uint32 {
	return uint32(C.vusb_device_get_id(d.device))
}

type VUSBError struct {
	message string
}

func (e *VUSBError) Error() string {
	return e.message
}
