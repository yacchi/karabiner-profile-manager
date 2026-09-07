package main

/*
#cgo LDFLAGS: -framework CoreFoundation -framework IOKit

#include <CoreFoundation/CoreFoundation.h>
#include <IOKit/IOKitLib.h>
#include <errno.h>
#include <stdlib.h>
#include <unistd.h>

// The matching callback runs on the CFRunLoop thread. It must not do work:
// it drains the iterator (mandatory, or the notification never fires again)
// and pokes a pipe that the Go side reads.
static int kps_notify_fd = -1;

static void kps_set_notify_fd(int fd) { kps_notify_fd = fd; }

static void kps_drain(io_iterator_t it) {
	io_object_t o;
	while ((o = IOIteratorNext(it)) != 0) {
		IOObjectRelease(o);
	}
}

static void kps_poke(void) {
	unsigned char b = 1;
	ssize_t n;
	if (kps_notify_fd < 0) {
		return;
	}
	do {
		n = write(kps_notify_fd, &b, 1);
	} while (n < 0 && errno == EINTR);
	(void)n;
}

static void kps_callback(void *refcon, io_iterator_t it) {
	(void)refcon;
	kps_drain(it);
	kps_poke();
}

static kern_return_t kps_enumerate(io_iterator_t *it) {
	CFMutableDictionaryRef m = IOServiceMatching("IOHIDDevice");
	if (m == NULL) {
		return KERN_FAILURE;
	}
	return IOServiceGetMatchingServices(0, m, it);
}

static kern_return_t kps_arm(IONotificationPortRef port, const char *type, io_iterator_t *it) {
	CFMutableDictionaryRef m = IOServiceMatching("IOHIDDevice");
	if (m == NULL) {
		return KERN_FAILURE;
	}
	return IOServiceAddMatchingNotification(port, type, m, kps_callback, NULL, it);
}

// The notification-type names are spelled by the SDK macros rather than by
// hand: kIOTerminatedNotification is "IOServiceTerminate", not
// "IOServiceTerminated".
static kern_return_t kps_arm_matched(IONotificationPortRef port, io_iterator_t *it) {
	return kps_arm(port, kIOMatchedNotification, it);
}

static kern_return_t kps_arm_terminated(IONotificationPortRef port, io_iterator_t *it) {
	return kps_arm(port, kIOTerminatedNotification, it);
}

static CFTypeRef kps_prop(io_registry_entry_t e, const char *key) {
	CFStringRef k = CFStringCreateWithCString(kCFAllocatorDefault, key, kCFStringEncodingUTF8);
	CFTypeRef v;
	if (k == NULL) {
		return NULL;
	}
	v = IORegistryEntryCreateCFProperty(e, k, kCFAllocatorDefault, 0);
	CFRelease(k);
	return v;
}

static int kps_prop_int(io_registry_entry_t e, const char *key, long long *out) {
	CFTypeRef v = kps_prop(e, key);
	int ok = 0;
	if (v == NULL) {
		return 0;
	}
	if (CFGetTypeID(v) == CFNumberGetTypeID()) {
		ok = CFNumberGetValue((CFNumberRef)v, kCFNumberLongLongType, out) ? 1 : 0;
	}
	CFRelease(v);
	return ok;
}

static int kps_prop_bool(io_registry_entry_t e, const char *key, int *out) {
	CFTypeRef v = kps_prop(e, key);
	int ok = 0;
	if (v == NULL) {
		return 0;
	}
	if (CFGetTypeID(v) == CFBooleanGetTypeID()) {
		*out = CFBooleanGetValue((CFBooleanRef)v) ? 1 : 0;
		ok = 1;
	}
	CFRelease(v);
	return ok;
}

static int kps_prop_string(io_registry_entry_t e, const char *key, char *buf, int len) {
	CFTypeRef v = kps_prop(e, key);
	int ok = 0;
	if (v == NULL) {
		return 0;
	}
	if (CFGetTypeID(v) == CFStringGetTypeID()) {
		ok = CFStringGetCString((CFStringRef)v, buf, len, kCFStringEncodingUTF8) ? 1 : 0;
	}
	CFRelease(v);
	return ok;
}

static void kps_run_loop(void) { CFRunLoopRun(); }
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// Notification iterators must stay alive for the notifications to keep
// firing, so they are held here for the lifetime of the process.
var (
	watchPort      C.IONotificationPortRef
	matchedIter    C.io_iterator_t
	terminatedIter C.io_iterator_t
	notifyReadFile *os.File
)

const (
	propPrimaryUsagePage = "PrimaryUsagePage"
	propPrimaryUsage     = "PrimaryUsage"
	propBuiltIn          = "Built-In"
	propTransport        = "Transport"
	propVendorID         = "VendorID"
	propProductID        = "ProductID"
	propProduct          = "Product"
)

// Enumerate walks the IORegistry for IOHIDDevice entries and converts them
// into Devices. It only reads the registry, so it needs no TCC permission.
func Enumerate() ([]Device, error) {
	var iter C.io_iterator_t
	if kr := C.kps_enumerate(&iter); kr != 0 {
		return nil, fmt.Errorf("IOServiceGetMatchingServices: kern_return 0x%x", int(kr))
	}
	defer C.IOObjectRelease(C.io_object_t(iter))

	var devices []Device
	for {
		entry := C.IOIteratorNext(iter)
		if entry == 0 {
			break
		}
		devices = append(devices, readDevice(entry))
		C.IOObjectRelease(entry)
	}
	return devices, nil
}

func readDevice(entry C.io_object_t) Device {
	return Device{
		Product:          entryString(entry, propProduct),
		VendorID:         entryInt(entry, propVendorID),
		ProductID:        entryInt(entry, propProductID),
		BuiltIn:          entryBool(entry, propBuiltIn),
		Transport:        entryString(entry, propTransport),
		PrimaryUsagePage: entryInt(entry, propPrimaryUsagePage),
		PrimaryUsage:     entryInt(entry, propPrimaryUsage),
	}
}

func entryInt(entry C.io_object_t, key string) int {
	ckey := C.CString(key)
	defer C.free(unsafe.Pointer(ckey))
	var out C.longlong
	if C.kps_prop_int(entry, ckey, &out) == 0 {
		return 0
	}
	return int(out)
}

func entryBool(entry C.io_object_t, key string) bool {
	ckey := C.CString(key)
	defer C.free(unsafe.Pointer(ckey))
	var out C.int
	if C.kps_prop_bool(entry, ckey, &out) == 0 {
		return false
	}
	return out != 0
}

func entryString(entry C.io_object_t, key string) string {
	ckey := C.CString(key)
	defer C.free(unsafe.Pointer(ckey))
	buf := make([]C.char, 256)
	if C.kps_prop_string(entry, ckey, &buf[0], C.int(len(buf))) == 0 {
		return ""
	}
	return C.GoString(&buf[0])
}

// StartWatcher registers IOKit matched/terminated notifications for
// IOHIDDevice and returns a channel that receives a token whenever the set of
// HID devices may have changed. The callback itself does no work; the caller
// is expected to re-enumerate and decide.
func StartWatcher() (<-chan struct{}, error) {
	var fds [2]int
	if err := syscall.Pipe(fds[:]); err != nil {
		return nil, fmt.Errorf("pipe: %w", err)
	}
	syscall.CloseOnExec(fds[0])
	syscall.CloseOnExec(fds[1])
	if err := syscall.SetNonblock(fds[1], true); err != nil {
		return nil, fmt.Errorf("set nonblocking: %w", err)
	}
	notifyReadFile = os.NewFile(uintptr(fds[0]), "iokit-notify")
	C.kps_set_notify_fd(C.int(fds[1]))

	ready := make(chan error, 1)
	go runLoopThread(ready)
	if err := <-ready; err != nil {
		return nil, err
	}

	events := make(chan struct{}, 1)
	go func() {
		buf := make([]byte, 64)
		for {
			n, err := notifyReadFile.Read(buf)
			if err != nil {
				return
			}
			if n > 0 {
				select {
				case events <- struct{}{}:
				default:
				}
			}
		}
	}()
	return events, nil
}

func runLoopThread(ready chan<- error) {
	// The CFRunLoop is bound to this OS thread for the life of the process.
	runtime.LockOSThread()

	watchPort = C.IONotificationPortCreate(0)
	if watchPort == nil {
		ready <- fmt.Errorf("IONotificationPortCreate failed")
		return
	}
	source := C.IONotificationPortGetRunLoopSource(watchPort)
	C.CFRunLoopAddSource(C.CFRunLoopGetCurrent(), source, C.kCFRunLoopDefaultMode)

	if err := arm(kindMatched, &matchedIter); err != nil {
		ready <- err
		return
	}
	if err := arm(kindTerminated, &terminatedIter); err != nil {
		ready <- err
		return
	}

	ready <- nil
	C.kps_run_loop()
}

type notificationKind int

const (
	kindMatched notificationKind = iota
	kindTerminated
)

func (k notificationKind) String() string {
	if k == kindTerminated {
		return "kIOTerminatedNotification"
	}
	return "kIOMatchedNotification"
}

func arm(kind notificationKind, iter *C.io_iterator_t) error {
	var kr C.kern_return_t
	if kind == kindTerminated {
		kr = C.kps_arm_terminated(watchPort, iter)
	} else {
		kr = C.kps_arm_matched(watchPort, iter)
	}
	if kr != 0 {
		return fmt.Errorf("IOServiceAddMatchingNotification(%s): kern_return 0x%08x", kind, uint32(kr))
	}
	// The arming iterator must be drained too, or the notification never
	// fires again.
	C.kps_drain(*iter)
	return nil
}
