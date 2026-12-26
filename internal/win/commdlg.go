//go:build windows

package win

import (
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	comdlg32          = windows.NewLazySystemDLL("comdlg32.dll")
	ole32             = windows.NewLazySystemDLL("ole32.dll")
	pGetOpenFileNameW = comdlg32.NewProc("GetOpenFileNameW")
	pGetSaveFileNameW = comdlg32.NewProc("GetSaveFileNameW")
	pChooseFontW      = comdlg32.NewProc("ChooseFontW")
	pChooseColorW     = comdlg32.NewProc("ChooseColorW")
	pCoCreateInstance = ole32.NewProc("CoCreateInstance")
	pSHCreateItem     = shell32.NewProc("SHCreateItemFromParsingName")
)

type openFileName struct {
	size                uint32
	owner               HWND
	inst                uintptr
	filter              *uint16
	customFilter        *uint16
	maxCustFilter       uint32
	filterIndex         uint32
	file                *uint16
	maxFile             uint32
	fileTitle           *uint16
	maxFileTitle        uint32
	initialDir          *uint16
	title               *uint16
	flags               uint32
	fileOffset, fileExt uint16
	defExt              *uint16
	custData            uintptr
	hook                uintptr
	template            *uint16
	reserved            uintptr
	reserved2, flagsEx  uint32
}

// FileDialog asks for a file to open or, with save, to write. filter is
// pairs of description and pattern: "Logs|*.log|All files|*.*". It returns
// "" if the user cancels.
func FileDialog(owner HWND, save bool, title, dir, name, filter, defExt string) string {
	if save {
		return fileDialog(pGetSaveFileNameW, 0x2, owner, title, dir, name, filter, defExt) // ask before overwriting
	}
	return fileDialog(pGetOpenFileNameW, 0x1000, owner, title, dir, name, filter, defExt) // file must exist
}

// FileNameDialog asks for a file to write like FileDialog, but leaves it to
// the caller to ask about one that exists.
func FileNameDialog(owner HWND, title, dir, name, filter, defExt string) string {
	return fileDialog(pGetSaveFileNameW, 0, owner, title, dir, name, filter, defExt)
}

func fileDialog(proc *windows.LazyProc, flags uint32, owner HWND, title, dir, name, filter, defExt string) string {
	buf := make([]uint16, 32768)
	copy(buf[:len(buf)-1], utf16.Encode([]rune(name)))
	f := append(utf16.Encode([]rune(strings.ReplaceAll(filter, "|", "\x00"))), 0, 0)
	of := openFileName{
		owner: owner, filter: &f[0], filterIndex: 1, file: &buf[0], maxFile: uint32(len(buf)), title: UTF16(title),
		flags: 0x00080000 | 0x4 | 0x8 | 0x800 | flags, // explorer, hide read-only, no chdir, path must exist
	}
	if dir != "" {
		of.initialDir = UTF16(dir)
	}
	if defExt != "" {
		of.defExt = UTF16(defExt)
	}
	of.size = uint32(unsafe.Sizeof(of))
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&of)))
	runtime.KeepAlive(buf)
	runtime.KeepAlive(f)
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

type chooseFont struct {
	size      uint32
	owner     HWND
	dc        HDC
	lf        *LOGFONT
	pointSize int32
	flags     uint32
	color     uint32
	custData  uintptr
	hook      uintptr
	template  *uint16
	inst      uintptr
	style     *uint16
	fontType  uint16
	_         uint16
	min, max  int32
}

// FontDialog asks for a fixed-width font, starting from face and points.
func FontDialog(owner HWND, face string, points int) (string, int, bool) {
	lf := Font(face, points*WindowDPI(owner)/72, false, false)
	cf := chooseFont{owner: owner, lf: &lf, flags: 0x1 | 0x40 | 0x4000 | 0x01000000} // screen, init from lf, fixed pitch, no vertical
	cf.size = uint32(unsafe.Sizeof(cf))
	r, _, _ := pChooseFontW.Call(uintptr(unsafe.Pointer(&cf)))
	runtime.KeepAlive(&lf)
	if r == 0 {
		return "", 0, false
	}
	return windows.UTF16ToString(lf.FaceName[:]), int(cf.pointSize+5) / 10, true
}

// ColorDialog asks for a colour.
func ColorDialog(owner HWND, rgb uint32) (uint32, bool) {
	var custom [16]uint32
	for i := range custom {
		custom[i] = 0xffffff
	}
	cc := struct {
		size     uint32
		owner    HWND
		inst     uintptr
		result   uint32
		custom   *uint32
		flags    uint32
		data     uintptr
		hook     uintptr
		template *uint16
	}{owner: owner, result: BGR(rgb), custom: &custom[0], flags: 0x1 | 0x2} // initial colour, full open
	cc.size = uint32(unsafe.Sizeof(cc))
	r, _, _ := pChooseColorW.Call(uintptr(unsafe.Pointer(&cc)))
	return BGR(cc.result), r != 0
}

// OpenFiles asks for one or more files to open; it returns nil if the user
// cancels.
func OpenFiles(owner HWND, title, dir, filter string) []string {
	buf := make([]uint16, 65536)
	f := append(utf16.Encode([]rune(strings.ReplaceAll(filter, "|", "\x00"))), 0, 0)
	of := openFileName{owner: owner, filter: &f[0], filterIndex: 1, file: &buf[0], maxFile: uint32(len(buf)), title: UTF16(title),
		flags: 0x00080000 | 0x4 | 0x8 | 0x800 | 0x1000 | 0x200} // as FileDialog, with multiple selection
	if dir != "" {
		of.initialDir = UTF16(dir)
	}
	of.size = uint32(unsafe.Sizeof(of))
	r, _, _ := pGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&of)))
	runtime.KeepAlive(f)
	if r == 0 {
		return nil
	}
	return splitFiles(buf)
}

// splitFiles takes apart the result of a multiple selection: one full path,
// or a folder followed by names, each ended by a NUL.
func splitFiles(buf []uint16) []string {
	var parts []string
	for start, i := 0, 0; i < len(buf); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			parts = append(parts, windows.UTF16ToString(buf[start:i]))
			start = i + 1
		}
	}
	if len(parts) < 2 {
		return parts
	}
	for i, name := range parts[1:] {
		parts[i+1] = filepath.Join(parts[0], name)
	}
	return parts[1:]
}

// comObject is a COM object: a pointer to its table of methods.
type comObject struct{ vtbl *[32]uintptr }

var (
	clsidFileOpenDialog = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidFileOpenDialog   = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidShellItem        = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

// FolderDialog asks for a folder, starting at dir; it returns "" if the
// user cancels.
func FolderDialog(owner HWND, title, dir string) string {
	// places of the methods in the tables of IFileOpenDialog and IShellItem
	const (
		release                                               = 2
		show, setOptions, getOptions, setFolder, setTitle     = 3, 9, 10, 12, 17
		getResult                                             = 20
		getDisplayName                                        = 5
		pickFolders, fileSystem, fileSystemPath, apartmentCOM = 0x20, 0x40, 0x80058000, 2
	)
	if windows.CoInitializeEx(0, apartmentCOM) == nil {
		defer windows.CoUninitialize()
	}
	var d *comObject
	if r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, 1,
		uintptr(unsafe.Pointer(&iidFileOpenDialog)), uintptr(unsafe.Pointer(&d))); r != 0 || d == nil {
		return ""
	}
	self := uintptr(unsafe.Pointer(d))
	defer syscall.SyscallN(d.vtbl[release], self)
	var opt uint32
	syscall.SyscallN(d.vtbl[getOptions], self, uintptr(unsafe.Pointer(&opt)))
	syscall.SyscallN(d.vtbl[setOptions], self, uintptr(opt|pickFolders|fileSystem))
	syscall.SyscallN(d.vtbl[setTitle], self, uintptr(unsafe.Pointer(UTF16(title))))
	if dir != "" {
		var at *comObject
		if r, _, _ := pSHCreateItem.Call(uintptr(unsafe.Pointer(UTF16(dir))), 0, uintptr(unsafe.Pointer(&iidShellItem)),
			uintptr(unsafe.Pointer(&at))); r == 0 && at != nil {
			syscall.SyscallN(d.vtbl[setFolder], self, uintptr(unsafe.Pointer(at)))
			syscall.SyscallN(at.vtbl[release], uintptr(unsafe.Pointer(at)))
		}
	}
	if r, _, _ := syscall.SyscallN(d.vtbl[show], self, uintptr(owner)); r != 0 {
		return ""
	}
	var item *comObject
	if r, _, _ := syscall.SyscallN(d.vtbl[getResult], self, uintptr(unsafe.Pointer(&item))); r != 0 || item == nil {
		return ""
	}
	defer syscall.SyscallN(item.vtbl[release], uintptr(unsafe.Pointer(item)))
	var name *uint16
	if r, _, _ := syscall.SyscallN(item.vtbl[getDisplayName], uintptr(unsafe.Pointer(item)), fileSystemPath, uintptr(unsafe.Pointer(&name))); r != 0 {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(name))
	return windows.UTF16PtrToString(name)
}

// Folders of the user.
var (
	Downloads = windows.FOLDERID_Downloads
	Documents = windows.FOLDERID_Documents
)

// KnownFolder is the path of a folder of the user, or "".
func KnownFolder(id *windows.KNOWNFOLDERID) string {
	s, _ := windows.KnownFolderPath(id, 0)
	return s
}
