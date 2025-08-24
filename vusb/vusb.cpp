#include "vusb.h"
#include "parsec-vusb-api.h"
#include <vector>
#include <memory>

extern "C" {

VirtualUSBHub* vusb_hub_new() {
    try {
        return reinterpret_cast<VirtualUSBHub*>(new parsec::vusb::VirtualUSBHub());
    } catch (...) {
        return nullptr;
    }
}

void vusb_hub_free(VirtualUSBHub* hub) {
    delete reinterpret_cast<parsec::vusb::VirtualUSBHub*>(hub);
}

VirtualUSBDevice* vusb_device_create(VirtualUSBHub* hub) {
    try {
        auto h = reinterpret_cast<parsec::vusb::VirtualUSBHub*>(hub);
        auto device = h->create_device(parsec::vusb::DefaultMicrophoneDescriptor);
        return reinterpret_cast<VirtualUSBDevice*>(device.release());
    } catch (...) {
        return nullptr;
    }
}

VirtualUSBDevice* vusb_device_open(VirtualUSBHub* hub, int device_id) {
    try {
        auto h = reinterpret_cast<parsec::vusb::VirtualUSBHub*>(hub);
        auto device = h->open_device(device_id);
        return reinterpret_cast<VirtualUSBDevice*>(device.release());
    } catch (...) {
        return nullptr;
    }
}

void vusb_device_free(VirtualUSBDevice* device) {
    delete reinterpret_cast<parsec::vusb::VirtualUSBDevice*>(device);
}

bool vusb_device_exists(VirtualUSBHub* hub, int device_id) {
    try {
        auto h = reinterpret_cast<parsec::vusb::VirtualUSBHub*>(hub);
        return h->device_exists(device_id);
    } catch (...) {
        return false;
    }
}

bool vusb_is_driver_installed() {
    try {
        return parsec::vusb::VirtualUSBHub::is_driver_installed();
    } catch (...) {
        return false;
    }
}

void vusb_device_configure_endpoints(VirtualUSBDevice* device, const uint8_t* endpoint_ids, size_t count) {
    try {
        auto d = reinterpret_cast<parsec::vusb::VirtualUSBDevice*>(device);
        std::vector<uint8_t> endpoints(endpoint_ids, endpoint_ids + count);
        d->configure_endpoints(endpoints);
    } catch (...) {
        // Handle exception
    }
}

void vusb_device_configure_endpoint_types(VirtualUSBDevice* device, const int32_t* endpoint_types, size_t count) {
    try {
        auto d = reinterpret_cast<parsec::vusb::VirtualUSBDevice*>(device);
        std::vector<int32_t> types(endpoint_types, endpoint_types + count);
        d->configure_endpoint_types(types);
    } catch (...) {
        // Handle exception
    }
}

void vusb_device_plug_in(VirtualUSBDevice* device) {
    try {
        auto d = reinterpret_cast<parsec::vusb::VirtualUSBDevice*>(device);
        d->plug_in();
    } catch (...) {
        // Handle exception
    }
}

void vusb_device_unplug(VirtualUSBDevice* device) {
    try {
        auto d = reinterpret_cast<parsec::vusb::VirtualUSBDevice*>(device);
        d->unplug();
    } catch (...) {
        // Handle exception
    }
}

bool vusb_device_submit_audio_data(VirtualUSBDevice* device, const uint8_t* data, size_t size) {
    try {
        auto d = reinterpret_cast<parsec::vusb::VirtualUSBDevice*>(device);
        std::vector<uint8_t> audio_data(data, data + size);
        return d->submit_audio_data(audio_data);
    } catch (const std::exception& e) {
        printf("submit_audio_data: %s\n", e.what());
        return false;
    }  catch (...) {
        return false;
    }
}

uint32_t vusb_device_get_id(VirtualUSBDevice* device) {
    try {
        auto d = reinterpret_cast<parsec::vusb::VirtualUSBDevice*>(device);
        return d->device_id();
    } catch (...) {
        return 0;
    }
}

}