//go:build windows && amd64

package winraw

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/andy-ahmedov/mafia/internal/input"
)

const (
	wmInput                  = 0x00ff
	wmDeviceChange           = 0x00fe
	wmClose                  = 0x0010
	wmDestroy                = 0x0002
	ridInput                 = 0x10000003
	ridiDeviceInfo           = 0x2000000b
	ridiPreparsed            = 0x20000005
	ridevInputSink           = 0x00000100
	ridevDevNotify           = 0x00002000
	rimTypeHID               = 2
	hidpIncompatibleReportID = 0xc011000a
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	hid              = syscall.NewLazyDLL("hid.dll")
	registerClass    = user32.NewProc("RegisterClassExW")
	createWindow     = user32.NewProc("CreateWindowExW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	defWindowProc    = user32.NewProc("DefWindowProcW")
	getMessage       = user32.NewProc("GetMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	postMessage      = user32.NewProc("PostMessageW")
	postQuitMessage  = user32.NewProc("PostQuitMessage")
	registerRaw      = user32.NewProc("RegisterRawInputDevices")
	getRawData       = user32.NewProc("GetRawInputData")
	getRawList       = user32.NewProc("GetRawInputDeviceList")
	getRawInfo       = user32.NewProc("GetRawInputDeviceInfoW")
	getModuleHandle  = kernel32.NewProc("GetModuleHandleW")
	hidMaxUsages     = hid.NewProc("HidP_MaxUsageListLength")
	hidGetCaps       = hid.NewProc("HidP_GetCaps")
	hidGetUsages     = hid.NewProc("HidP_GetUsages")
)

type wndClass struct {
	size       uint32
	style      uint32
	proc       uintptr
	clsExtra   int32
	wndExtra   int32
	instance   uintptr
	icon       uintptr
	cursor     uintptr
	background uintptr
	menu       *uint16
	name       *uint16
	iconSmall  uintptr
}
type msg struct {
	hwnd    uintptr
	message uint32
	_       uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pointX  int32
	pointY  int32
	private uint32
}
type rawDevice struct {
	handle uintptr
	kind   uint32
	_      uint32
}
type rawRegister struct {
	page   uint16
	usage  uint16
	flags  uint32
	target uintptr
}
type rawHeader struct {
	kind   uint32
	size   uint32
	device uintptr
	param  uintptr
}
type deviceInfo struct {
	size    uint32
	kind    uint32
	details [24]byte
}
type hidCaps struct {
	usage               uint16
	page                uint16
	inputReportLength   uint16
	outputReportLength  uint16
	featureReportLength uint16
	reserved            [17]uint16
	counts              [10]uint16
}
type connection struct {
	id           string
	preparsed    []byte
	maxUsages    uint32
	reportLength uint16
}

var (
	_ [64 - int(unsafe.Sizeof(hidCaps{}))]byte
	_ [int(unsafe.Sizeof(hidCaps{})) - 64]byte
	_ [24 - int(unsafe.Sizeof(rawHeader{}))]byte
	_ [int(unsafe.Sizeof(rawHeader{})) - 24]byte
	_ [32 - int(unsafe.Sizeof(deviceInfo{}))]byte
	_ [int(unsafe.Sizeof(deviceInfo{})) - 32]byte
)

type Source struct {
	events      chan input.Event
	errors      chan error
	done        chan struct{}
	mu          sync.Mutex
	hwnd        uintptr
	connections map[uintptr]connection
	sequence    uint64
	failed      bool
	callback    uintptr
}

func New() (input.Source, error) {
	s := &Source{events: make(chan input.Event, 1024), errors: make(chan error, 1), done: make(chan struct{}), connections: map[uintptr]connection{}}
	ready := make(chan error, 1)
	go s.loop(ready)
	if err := <-ready; err != nil {
		<-s.done
		return nil, err
	}
	return s, nil
}
func (s *Source) Events() <-chan input.Event { return s.events }
func (s *Source) Errors() <-chan error       { return s.errors }
func (s *Source) Close() error {
	s.mu.Lock()
	hwnd := s.hwnd
	s.mu.Unlock()
	if hwnd != 0 {
		postMessage.Call(hwnd, wmClose, 0, 0)
	}
	<-s.done
	return nil
}
func (s *Source) loop(ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(s.done)
	defer close(s.events)
	defer close(s.errors)
	instance, _, _ := getModuleHandle.Call(0)
	className, _ := syscall.UTF16PtrFromString(fmt.Sprintf("MafiaHostRawInput%d", time.Now().UnixNano()))
	s.callback = syscall.NewCallback(func(hwnd, msg, wParam, lParam uintptr) uintptr { return s.wndProc(hwnd, msg, wParam, lParam) })
	class := wndClass{size: uint32(unsafe.Sizeof(wndClass{})), proc: s.callback, instance: instance, name: className}
	if result, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class))); result == 0 {
		ready <- fmt.Errorf("RegisterClassExW: %v", err)
		return
	}
	hwnd, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		ready <- fmt.Errorf("CreateWindowExW: %v", err)
		return
	}
	s.mu.Lock()
	s.hwnd = hwnd
	s.mu.Unlock()
	registrations := []rawRegister{{page: 1, usage: 4, flags: ridevInputSink | ridevDevNotify, target: hwnd}, {page: 1, usage: 5, flags: ridevInputSink | ridevDevNotify, target: hwnd}}
	if ok, _, err := registerRaw.Call(uintptr(unsafe.Pointer(&registrations[0])), uintptr(len(registrations)), unsafe.Sizeof(rawRegister{})); ok == 0 {
		destroyWindow.Call(hwnd)
		ready <- fmt.Errorf("RegisterRawInputDevices: %v", err)
		return
	}
	if err := s.enumerate(); err != nil {
		destroyWindow.Call(hwnd)
		ready <- err
		return
	}
	ready <- nil
	var m msg
	for {
		result, _, err := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(result) == -1 {
			s.fail(fmt.Errorf("GetMessageW: %v", err))
			break
		}
		if result == 0 {
			break
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&m)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
	s.mu.Lock()
	s.hwnd = 0
	s.mu.Unlock()
}
func (s *Source) wndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmInput:
		if err := s.readInput(lParam); err != nil {
			s.fail(err)
		}
	case wmDeviceChange:
		if wParam == 1 {
			if err := s.add(lParam); err != nil {
				s.fail(err)
			}
		}
		if wParam == 2 {
			s.remove(lParam)
		}
		return 0
	case wmClose:
		destroyWindow.Call(hwnd)
		return 0
	case wmDestroy:
		postQuitMessage.Call(0)
		return 0
	}
	result, _, _ := defWindowProc.Call(hwnd, msg, wParam, lParam)
	return result
}
func (s *Source) emit(e input.Event) {
	if s.failed {
		return
	}
	select {
	case s.events <- e:
	default:
		s.fail(errors.New("переполнена очередь Raw Input"))
	}
}
func (s *Source) fail(err error) {
	if s.failed {
		return
	}
	s.failed = true
	select {
	case s.errors <- err:
	default:
	}
}
func (s *Source) enumerate() error {
	var count uint32
	result, _, err := getRawList.Call(0, uintptr(unsafe.Pointer(&count)), unsafe.Sizeof(rawDevice{}))
	if uint32(result) == ^uint32(0) {
		return fmt.Errorf("GetRawInputDeviceList: %v", err)
	}
	if count == 0 {
		return nil
	}
	if count > 1024 {
		return fmt.Errorf("слишком много Raw Input устройств: %d", count)
	}
	list := make([]rawDevice, count)
	result, _, err = getRawList.Call(uintptr(unsafe.Pointer(&list[0])), uintptr(unsafe.Pointer(&count)), unsafe.Sizeof(rawDevice{}))
	if uint32(result) == ^uint32(0) {
		return fmt.Errorf("GetRawInputDeviceList: %v", err)
	}
	for i := uint32(0); i < count; i++ {
		if list[i].kind == rimTypeHID {
			if err := s.add(list[i].handle); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *Source) add(handle uintptr) error {
	if _, exists := s.connections[handle]; exists {
		return nil
	}
	info := deviceInfo{size: uint32(unsafe.Sizeof(deviceInfo{}))}
	size := info.size
	result, _, err := getRawInfo.Call(handle, ridiDeviceInfo, uintptr(unsafe.Pointer(&info)), uintptr(unsafe.Pointer(&size)))
	if uint32(result) == ^uint32(0) {
		return fmt.Errorf("GetRawInputDeviceInfoW info: %v", err)
	}
	if info.kind != rimTypeHID {
		return nil
	}
	vendor := *(*uint32)(unsafe.Pointer(&info.details[0]))
	product := *(*uint32)(unsafe.Pointer(&info.details[4]))
	page := *(*uint16)(unsafe.Pointer(&info.details[12]))
	usage := *(*uint16)(unsafe.Pointer(&info.details[14]))
	if page != 1 || (usage != 4 && usage != 5) {
		return nil
	}
	size = 0
	result, _, err = getRawInfo.Call(handle, ridiPreparsed, 0, uintptr(unsafe.Pointer(&size)))
	if uint32(result) == ^uint32(0) || size == 0 || size > 1<<20 {
		return fmt.Errorf("GetRawInputDeviceInfoW size: %v", err)
	}
	prep := make([]byte, size)
	result, _, err = getRawInfo.Call(handle, ridiPreparsed, uintptr(unsafe.Pointer(&prep[0])), uintptr(unsafe.Pointer(&size)))
	if uint32(result) == ^uint32(0) {
		return fmt.Errorf("GetRawInputDeviceInfoW preparsed: %v", err)
	}
	max, _, _ := hidMaxUsages.Call(0, 9, uintptr(unsafe.Pointer(&prep[0])))
	var caps hidCaps
	status, _, _ := hidGetCaps.Call(uintptr(unsafe.Pointer(&prep[0])), uintptr(unsafe.Pointer(&caps)))
	capsValid := int32(status) >= 0
	s.sequence++
	id := fmt.Sprintf("raw-%d", s.sequence)
	descriptor := fmt.Sprintf("hid:%04x:%04x:%04x:%04x", vendor, product, page, usage)
	d := input.Device{ConnectionID: id, Descriptor: descriptor, Label: fmt.Sprintf("HID %04X:%04X", vendor, product), VendorID: uint16(vendor), ProductID: uint16(product), UsagePage: page, Usage: usage, Supported: capsValid && max >= 4 && max <= 256 && caps.inputReportLength > 0}
	if !capsValid {
		d.Reason = "HID-дескриптор не разобран"
	} else if max < 4 {
		d.Reason = "Меньше четырёх цифровых кнопок HID Usage Page 0x09"
	} else if max > 256 {
		d.Reason = "Слишком много кнопок для диагностического профиля"
	} else if caps.inputReportLength == 0 {
		d.Reason = "Нет входных HID-отчётов"
	}
	s.connections[handle] = connection{id: id, preparsed: prep, maxUsages: uint32(max), reportLength: caps.inputReportLength}
	s.emit(input.Event{Kind: "connected", Device: d, At: time.Now()})
	return nil
}
func (s *Source) remove(handle uintptr) {
	c, exists := s.connections[handle]
	if !exists {
		return
	}
	delete(s.connections, handle)
	s.emit(input.Event{Kind: "disconnected", ConnectionID: c.id, At: time.Now()})
}
func (s *Source) readInput(rawHandle uintptr) error {
	headerSize := uint32(unsafe.Sizeof(rawHeader{}))
	var size uint32
	result, _, err := getRawData.Call(rawHandle, ridInput, 0, uintptr(unsafe.Pointer(&size)), uintptr(headerSize))
	if uint32(result) == ^uint32(0) || size < uint32(unsafe.Sizeof(rawHeader{}))+8 || size > 1<<20 {
		return fmt.Errorf("GetRawInputData size: %v", err)
	}
	buf := make([]byte, size)
	result, _, err = getRawData.Call(rawHandle, ridInput, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), uintptr(headerSize))
	if uint32(result) == ^uint32(0) {
		return fmt.Errorf("GetRawInputData: %v", err)
	}
	if result > uintptr(len(buf)) || result < uintptr(headerSize)+8 {
		return errors.New("GetRawInputData returned invalid length")
	}
	buf = buf[:result]
	header := *(*rawHeader)(unsafe.Pointer(&buf[0]))
	if header.size > uint32(len(buf)) || header.size < headerSize+8 {
		return errors.New("RAWINPUT header has invalid size")
	}
	buf = buf[:header.size]
	if header.kind != rimTypeHID {
		return nil
	}
	c, ok := s.connections[header.device]
	if !ok {
		if err := s.add(header.device); err != nil {
			return err
		}
		c, ok = s.connections[header.device]
		if !ok {
			return nil
		}
	}
	if c.maxUsages < 4 || c.maxUsages > 256 || c.reportLength == 0 {
		return nil
	}
	offset := int(headerSize)
	unitSize := *(*uint32)(unsafe.Pointer(&buf[offset]))
	count := *(*uint32)(unsafe.Pointer(&buf[offset+4]))
	reports, err := input.SplitRawHID(buf[offset+8:], unitSize, count)
	if err != nil {
		return err
	}
	for _, report := range reports {
		if len(report) == 0 {
			continue
		}
		if len(report) != int(c.reportLength) {
			return fmt.Errorf("HID report length %d differs from descriptor %d", len(report), c.reportLength)
		}
		usages := make([]uint16, c.maxUsages)
		length := c.maxUsages
		status, _, _ := hidGetUsages.Call(0, 9, 0, uintptr(unsafe.Pointer(&usages[0])), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&c.preparsed[0])), uintptr(unsafe.Pointer(&report[0])), uintptr(len(report)))
		runtime.KeepAlive(c.preparsed)
		if uint32(status) == hidpIncompatibleReportID {
			continue
		}
		if int32(status) < 0 {
			return fmt.Errorf("HidP_GetUsages failed: 0x%x", status)
		}
		if length > uint32(len(usages)) {
			return errors.New("HidP_GetUsages returned invalid count")
		}
		pressed := make([]string, 0, length)
		for _, usage := range usages[:length] {
			pressed = append(pressed, fmt.Sprintf("r%d:u%d", report[0], usage))
		}
		s.emit(input.Event{Kind: "report", ConnectionID: c.id, ReportID: report[0], Pressed: pressed, At: time.Now()})
	}
	return nil
}
