package main

import (
	"path/filepath"
	"syscall"
	"unsafe"
)

// The taskbar shows the icon of a Start menu shortcut to the same program in place of the window's
// own, and keeps it when either changes. A window with an identity of its own is shown by its own
// icon. What it is pinned by goes with the identity.

type propertyKey struct {
	set syscall.GUID
	id  uint32
}

type propVariant struct {
	kind uint16
	_    [6]byte
	text *uint16
	_    uintptr
}

const windowIdentity = "ColabYoga.Console"

var (
	appUserModel     = syscall.GUID{Data1: 0x9F4C2855, Data2: 0x9F79, Data3: 0x4B39, Data4: [8]byte{0xA8, 0xD0, 0xE1, 0xD4, 0x2D, 0xE1, 0xD5, 0xF3}}
	iidPropertyStore = syscall.GUID{Data1: 0x886D8EEB, Data2: 0x8CF2, Data3: 0x4446, Data4: [8]byte{0x8D, 0x02, 0xCD, 0xBA, 0x1D, 0xBD, 0xCF, 0x99}}
	propertyStoreOf  = syscall.NewLazyDLL("shell32.dll").NewProc("SHGetPropertyStoreForWindow")
)

func ownTaskbarIcon(window uintptr, p Paths) {
	if window == 0 {
		return
	}
	var store *struct{ calls *[8]uintptr } // IPropertyStore: IUnknown's 3, GetCount, GetAt, GetValue, SetValue, Commit
	if r, _, _ := propertyStoreOf.Call(window, uintptr(unsafe.Pointer(&iidPropertyStore)), uintptr(unsafe.Pointer(&store))); r != 0 || store == nil {
		return
	}
	self := uintptr(unsafe.Pointer(store))
	exe := filepath.Join(p.AppDir, "Colab-yoga.exe")
	for _, v := range []struct {
		id   uint32
		text string
	}{{2, `"` + exe + `"`}, {4, "Colab-yoga"}, {3, exe + ",0"}, {5, windowIdentity}} { // RelaunchCommand, its name and icon, ID
		text, err := syscall.UTF16PtrFromString(v.text)
		if err != nil {
			continue
		}
		key, value := propertyKey{appUserModel, v.id}, propVariant{kind: 31, text: text} // VT_LPWSTR
		syscall.SyscallN(store.calls[6], self, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value)))
	}
	syscall.SyscallN(store.calls[7], self)
	syscall.SyscallN(store.calls[2], self) // Release
}
