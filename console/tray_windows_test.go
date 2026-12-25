//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
)

func TestMain(m *testing.M) {
	if os.Getenv("COLAB_YOGA_TRAY_LIFECYCLE_TEST") == "1" {
		os.Exit(checkTrayLifecycle())
	}
	switch file := os.Getenv("COLAB_YOGA_KEEPER_PID_FILE"); os.Getenv("COLAB_YOGA_KEEPER_TEST") {
	case "console":
		os.Exit(quitLeavingKeeper(file))
	case "keeper":
		_ = os.WriteFile(file, []byte(strconv.Itoa(os.Getpid())), 0o644)
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// The real native loop must run on the process's main thread, in its own process.
// This exercises makeTray and the same Quit used by the tray menu, without the
// account bridge, settings or GPU loop.
func checkTrayLifecycle() int {
	a := &App{}
	var tray *mygo.Tray
	var failure string
	mygo.App.WhenReady(func() {
		a.makeTray()
		tray = a.tray
		if tray == nil {
			failure = "makeTray did not create a tray"
			mygo.App.Quit()
			return
		}
		go func() {
			time.Sleep(300 * time.Millisecond)
			mygo.RunOnMain(func() {
				if bounds := tray.Bounds(); bounds.Width == 0 || bounds.Height == 0 {
					failure = "tray was not registered with the Windows shell"
				}
				mygo.App.Quit()
			})
		}()
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if tray != nil {
		if bounds := tray.Bounds(); bounds.Width != 0 || bounds.Height != 0 {
			failure = fmt.Sprintf("tray remains registered after Quit: %+v", bounds)
		}
	}
	if failure != "" {
		fmt.Fprintln(os.Stderr, failure)
		return 1
	}
	return 0
}

func TestTrayRemovedOnQuit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(os.Environ(), "COLAB_YOGA_TRAY_LIFECYCLE_TEST=1")
	hideWindow(cmd)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native tray lifecycle: %v\n%s", err, output)
	}
}

// A fixed group icon wins over every later SetIcon. Read back the shell
// properties on a real, hidden window, independent of Explorer's pin cache.
func TestTaskbarUsesTheWindowIcon(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := syscall.NewLazyDLL("user32.dll")
	class, _ := syscall.UTF16PtrFromString("STATIC")
	h, _, err := user.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 1, 1, 0, 0, 0, 0)
	if h == 0 {
		t.Fatal(err)
	}
	defer user.NewProc("DestroyWindow").Call(h)
	ownTaskbarIcon(h, Paths{AppDir: t.TempDir()})
	var store *struct{ calls *[8]uintptr }
	if r, _, _ := propertyStoreOf.Call(h, uintptr(unsafe.Pointer(&iidPropertyStore)), uintptr(unsafe.Pointer(&store))); r != 0 || store == nil {
		t.Fatalf("window property store: %#x", r)
	}
	self := uintptr(unsafe.Pointer(store))
	defer syscall.SyscallN(store.calls[2], self)
	clear := syscall.NewLazyDLL("ole32.dll").NewProc("PropVariantClear")
	for id, want := range map[uint32]uint16{5: 31, 3: 0} { // AppUserModelID is set, RelaunchIconResource absent.
		key, value := propertyKey{appUserModel, id}, propVariant{}
		r, _, _ := syscall.SyscallN(store.calls[5], self, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&value)))
		if int32(r) < 0 || value.kind != want {
			t.Errorf("property %d: HRESULT %#x, type %d, want %d", id, r, value.kind, want)
		}
		clear.Call(uintptr(unsafe.Pointer(&value)))
	}
}

// quitLeavingKeeper is a console that starts its keeper, as Bridge.SpawnKeeper does, and
// quits from its native loop once the keeper runs.
func quitLeavingKeeper(pidFile string) int {
	keeper := exec.Command(os.Args[0])
	keeper.Env = append(os.Environ(), "COLAB_YOGA_KEEPER_TEST=keeper")
	mygo.App.WhenReady(func() {
		if err := startDetached(keeper); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		go func() {
			for i := 0; i < 100 && !fileExists(pidFile); i++ {
				time.Sleep(50 * time.Millisecond)
			}
			mygo.RunOnMain(mygo.App.Quit)
		}()
	})
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// The keeper holds the GPU after the console is gone: whatever MyGo does with the process as
// the app quits (a job object that takes its children along, say) must not reach it.
func TestKeeperOutlivesTheConsole(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "keeper.pid")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	console := exec.CommandContext(ctx, exe)
	console.Env = append(os.Environ(), "COLAB_YOGA_KEEPER_TEST=console", "COLAB_YOGA_KEEPER_PID_FILE="+pidFile)
	hideWindow(console)
	if output, err := console.CombinedOutput(); err != nil {
		t.Fatalf("console: %v\n%s", err, output)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the keeper never ran: %v", err)
	}
	pid, _ := strconv.Atoi(string(b))
	time.Sleep(500 * time.Millisecond)
	if !pidAlive(pid) {
		t.Fatal("the keeper went with the console")
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
	}
}
