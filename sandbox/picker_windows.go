//go:build windows

package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const pickerAvailable = true

func pickFolder(ctx context.Context, initial string) (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	// A separate STA process owns the modal dialog. Cancellation/reload kills
	// that process instead of leaving an uninterruptible COM call in PiG.
	command := exec.CommandContext(ctx, executable, "--sandbox-folder-picker", initial)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var diagnostic bytes.Buffer
	command.Stderr = &diagnostic
	output, err := command.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("Windows folder picker: %w: %s", err, diagnostic.String())
	}
	var result struct {
		Path string `json:"path"`
	}
	if err = json.Unmarshal(output, &result); err != nil {
		return "", err
	}
	if result.Path == "" {
		return "", context.Canceled
	}
	return result.Path, nil
}

// RunFolderPicker is a private executable entry point, not a policy operation:
// selecting a folder only returns its path; the UI separately confirms a grant.
func RunFolderPicker(initial string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := windows.NewLazySystemDLL("ole32.dll")
	initialize := ole.NewProc("CoInitializeEx")
	uninitialize := ole.NewProc("CoUninitialize")
	create := ole.NewProc("CoCreateInstance")
	free := ole.NewProc("CoTaskMemFree")
	result, _, _ := initialize.Call(0, 6) // COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE
	if int32(result) < 0 {
		return fmt.Errorf("CoInitializeEx: HRESULT 0x%08x", uint32(result))
	}
	defer uninitialize.Call()
	class := windows.GUID{Data1: 0xdc1c5a9c, Data2: 0xe88a, Data3: 0x4dde, Data4: [8]byte{0xa5, 0xa1, 0x60, 0xf8, 0x2a, 0x20, 0xae, 0xf7}}
	iid := windows.GUID{Data1: 0xd57c7288, Data2: 0xd4ad, Data3: 0x4768, Data4: [8]byte{0xbe, 0x02, 0x9d, 0x96, 0x95, 0x32, 0xd9, 0x60}}
	type comObject struct{ vtable *[29]uintptr }
	var dialog *comObject
	result, _, _ = create.Call(uintptr(unsafe.Pointer(&class)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&dialog)))
	if int32(result) < 0 {
		return fmt.Errorf("CoCreateInstance(IFileOpenDialog): HRESULT 0x%08x", uint32(result))
	}
	if dialog == nil {
		return errors.New("Windows returned no folder dialog")
	}
	self := uintptr(unsafe.Pointer(dialog))
	defer syscall.SyscallN(dialog.vtable[2], self) // IUnknown::Release
	// Vtable slots verified against the installed Windows SDK ShObjIdl_core.h.
	var options uint32
	result, _, _ = syscall.SyscallN(dialog.vtable[10], self, uintptr(unsafe.Pointer(&options)))
	if int32(result) < 0 {
		return fmt.Errorf("GetOptions: HRESULT 0x%08x", uint32(result))
	}
	options |= 0x20 | 0x40 | 0x800 | 0x2000000 // PICKFOLDERS | FORCEFILESYSTEM | PATHMUSTEXIST | DONTADDTORECENT
	result, _, _ = syscall.SyscallN(dialog.vtable[9], self, uintptr(options))
	if int32(result) < 0 {
		return fmt.Errorf("SetOptions: HRESULT 0x%08x", uint32(result))
	}
	title, _ := windows.UTF16PtrFromString("Choose a folder for PiG")
	result, _, _ = syscall.SyscallN(dialog.vtable[17], self, uintptr(unsafe.Pointer(title)))
	if int32(result) < 0 {
		return fmt.Errorf("SetTitle: HRESULT 0x%08x", uint32(result))
	}
	if initial != "" {
		initialPath, err := windows.UTF16PtrFromString(initial)
		if err != nil {
			return err
		}
		shellItemIID := windows.GUID{Data1: 0x43826d1e, Data2: 0xe718, Data3: 0x42ee, Data4: [8]byte{0xbc, 0x55, 0xa1, 0xe2, 0x61, 0xc3, 0x7b, 0xfe}}
		var initialItem *comObject
		result, _, _ = windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName").Call(uintptr(unsafe.Pointer(initialPath)), 0, uintptr(unsafe.Pointer(&shellItemIID)), uintptr(unsafe.Pointer(&initialItem)))
		if int32(result) < 0 {
			return fmt.Errorf("Open initial folder: HRESULT 0x%08x", uint32(result))
		}
		if initialItem == nil {
			return errors.New("Windows returned no initial folder")
		}
		result, _, _ = syscall.SyscallN(dialog.vtable[12], self, uintptr(unsafe.Pointer(initialItem)))
		syscall.SyscallN(initialItem.vtable[2], uintptr(unsafe.Pointer(initialItem)))
		if int32(result) < 0 {
			return fmt.Errorf("SetFolder: HRESULT 0x%08x", uint32(result))
		}
	}
	owner, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("GetForegroundWindow").Call()
	result, _, _ = syscall.SyscallN(dialog.vtable[3], self, owner)
	if uint32(result) == 0x800704c7 {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"path": ""})
	}
	if int32(result) < 0 {
		return fmt.Errorf("Show folder dialog: HRESULT 0x%08x", uint32(result))
	}
	var item *comObject
	result, _, _ = syscall.SyscallN(dialog.vtable[20], self, uintptr(unsafe.Pointer(&item)))
	if int32(result) < 0 {
		return fmt.Errorf("GetResult: HRESULT 0x%08x", uint32(result))
	}
	if item == nil {
		return errors.New("Windows returned no selected folder")
	}
	defer syscall.SyscallN(item.vtable[2], uintptr(unsafe.Pointer(item)))
	var path *uint16
	result, _, _ = syscall.SyscallN(item.vtable[5], uintptr(unsafe.Pointer(item)), 0x80058000, uintptr(unsafe.Pointer(&path))) // SIGDN_FILESYSPATH
	if int32(result) < 0 {
		return fmt.Errorf("GetDisplayName: HRESULT 0x%08x", uint32(result))
	}
	if path == nil {
		return errors.New("Windows returned no filesystem path")
	}
	defer free.Call(uintptr(unsafe.Pointer(path)))
	return json.NewEncoder(os.Stdout).Encode(map[string]string{"path": windows.UTF16PtrToString(path)})
}
