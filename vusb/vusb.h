#pragma once
#include <stdbool.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct VirtualUSBHub VirtualUSBHub;
typedef struct VirtualUSBDevice VirtualUSBDevice;

VirtualUSBHub* vusb_hub_new();
void vusb_hub_free(VirtualUSBHub* hub);

VirtualUSBDevice* vusb_device_create(VirtualUSBHub* hub);
VirtualUSBDevice* vusb_device_open(VirtualUSBHub* hub, int device_id);
void vusb_device_free(VirtualUSBDevice* device);

bool vusb_device_exists(VirtualUSBHub* hub, int device_id);
bool vusb_is_driver_installed();

void vusb_device_configure_endpoints(VirtualUSBDevice* device, const uint8_t* endpoint_ids, size_t count);
void vusb_device_configure_endpoint_types(VirtualUSBDevice* device, const int32_t* endpoint_types, size_t count);
void vusb_device_plug_in(VirtualUSBDevice* device);
void vusb_device_unplug(VirtualUSBDevice* device);
bool vusb_device_submit_audio_data(VirtualUSBDevice* device, const uint8_t* data, size_t size);
uint32_t vusb_device_get_id(VirtualUSBDevice* device);

#ifdef __cplusplus
}
#endif