//go:build windows

package main

// Windows service support without golang.org/x/sys: the few advapi32 calls needed to run under the Service
// Control Manager, and -install / -uninstall to register the service (LocalSystem, automatic delayed start,
// restart on failure) plus a firewall rule for the web port.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	svcName    = "LagSleuth"
	svcDisplay = "LagSleuth ping monitor"
	svcDesc    = "Pings the configured targets every second and serves the LagSleuth board (web UI)."

	scManagerAllAccess   = 0xF003F
	serviceAllAccess     = 0xF01FF
	serviceWin32Own      = 0x10
	serviceAutoStart     = 2
	serviceErrorNormal   = 1
	serviceStopped       = 1
	serviceStartPending  = 2
	serviceStopPending   = 3
	serviceRunning       = 4
	acceptStop           = 1
	acceptShutdown       = 4
	controlStop          = 1
	controlInterrogate   = 4
	controlShutdown      = 5
	configDescription    = 1
	configFailureActions = 2
	configDelayedAuto    = 3
	scActionRestart      = 1
	errServiceExists     = 1073
	errServiceNotExist   = 1060
	errAccessDenied      = 5
	errNotService        = 1063 // ERROR_FAILED_SERVICE_CONTROLLER_CONNECT
	deleteAccess         = 0x10000
	serviceQueryStatus   = 0x4
	serviceStopAccess    = 0x20
)

var (
	svcAdvapi                    = syscall.NewLazyDLL("advapi32.dll")
	procStartServiceCtrlDispatch = svcAdvapi.NewProc("StartServiceCtrlDispatcherW")
	procRegisterCtrlHandlerEx    = svcAdvapi.NewProc("RegisterServiceCtrlHandlerExW")
	procSetServiceStatus         = svcAdvapi.NewProc("SetServiceStatus")
	procOpenSCManager            = svcAdvapi.NewProc("OpenSCManagerW")
	procCreateService            = svcAdvapi.NewProc("CreateServiceW")
	procOpenService              = svcAdvapi.NewProc("OpenServiceW")
	procStartService             = svcAdvapi.NewProc("StartServiceW")
	procControlService           = svcAdvapi.NewProc("ControlService")
	procDeleteService            = svcAdvapi.NewProc("DeleteService")
	procCloseServiceHandle       = svcAdvapi.NewProc("CloseServiceHandle")
	procChangeServiceConfig2     = svcAdvapi.NewProc("ChangeServiceConfig2W")
	procQueryServiceStatus       = svcAdvapi.NewProc("QueryServiceStatus")
)

type serviceStatus struct {
	ServiceType             uint32
	CurrentState            uint32
	ControlsAccepted        uint32
	Win32ExitCode           uint32
	ServiceSpecificExitCode uint32
	CheckPoint              uint32
	WaitHint                uint32
}

type serviceTableEntry struct {
	name *uint16
	proc uintptr
}

var (
	svcHandle  uintptr
	svcStart   func()
	svcPrepare func()
)

func setSvcState(state, accepts uint32) {
	st := serviceStatus{ServiceType: serviceWin32Own, CurrentState: state, ControlsAccepted: accepts}
	if state == serviceStartPending || state == serviceStopPending {
		st.WaitHint = 15000
	}
	procSetServiceStatus.Call(svcHandle, uintptr(unsafe.Pointer(&st)))
}

func svcCtrlHandler(ctrl, evType, evData, ctx uintptr) uintptr {
	switch ctrl {
	case controlStop, controlShutdown:
		setSvcState(serviceStopPending, 0)
		go func() {
			svcPrepare() // wipe credentials, save the deviation list
			setSvcState(serviceStopped, 0)
			time.Sleep(200 * time.Millisecond)
			os.Exit(0)
		}()
	case controlInterrogate:
		setSvcState(serviceRunning, acceptStop|acceptShutdown)
	}
	return 0
}

func svcMain(argc uint32, argv **uint16) uintptr {
	name, _ := syscall.UTF16PtrFromString(svcName)
	h, _, err := procRegisterCtrlHandlerEx.Call(uintptr(unsafe.Pointer(name)), syscall.NewCallback(svcCtrlHandler), 0)
	if h == 0 {
		fmt.Fprintln(os.Stderr, "RegisterServiceCtrlHandlerEx:", err)
		return 0
	}
	svcHandle = h
	setSvcState(serviceStartPending, 0)
	go svcStart()
	setSvcState(serviceRunning, acceptStop|acceptShutdown)
	select {} // the service lives until Stop exits the process
}

// runAsService hands the process to the Service Control Manager. start runs the server (blocking is fine);
// prepare is called on Stop/Shutdown before the process exits.
func runAsService(start func(), prepare func()) error {
	runtime.LockOSThread()
	svcStart, svcPrepare = start, prepare
	name, _ := syscall.UTF16PtrFromString(svcName)
	table := []serviceTableEntry{{name, syscall.NewCallback(svcMain)}, {nil, 0}}
	r, _, err := procStartServiceCtrlDispatch.Call(uintptr(unsafe.Pointer(&table[0])))
	if r == 0 {
		if en, ok := err.(syscall.Errno); ok && en == errNotService {
			return errors.New("-service is only for the Windows service manager; run without it, or use -install")
		}
		return err
	}
	return nil
}

func openSCM() (uintptr, error) {
	h, _, err := procOpenSCManager.Call(0, 0, scManagerAllAccess)
	if h == 0 {
		if en, ok := err.(syscall.Errno); ok && en == errAccessDenied {
			return 0, errors.New("access denied - run this from an Administrator command prompt")
		}
		return 0, err
	}
	return h, nil
}

func closeSvc(h uintptr) { procCloseServiceHandle.Call(h) }

func u16(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

func firewallRule(add bool, ports ...int) {
	exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name="+svcName).Run()
	if !add {
		return
	}
	ps := ""
	for i, p := range ports {
		if i > 0 {
			ps += ","
		}
		ps += strconv.Itoa(p)
	}
	out, err := exec.Command("netsh", "advfirewall", "firewall", "add", "rule", "name="+svcName, "dir=in", "action=allow",
		"protocol=TCP", "localport="+ps, "profile=any").CombinedOutput()
	if err != nil {
		fmt.Printf("  Could not add the firewall rule (%v): %s\n", err, out)
	} else {
		fmt.Printf("  Firewall: inbound TCP %s allowed (rule \"%s\")\n", ps, svcName)
	}
}

func installService(port int) int {
	exe, err := os.Executable()
	if err != nil {
		fmt.Println("Cannot find this exe:", err)
		return 1
	}
	// the port must be free now, or the service would start and stop straight away
	if err := portFree(cfg.Host, cfg.Port); err != nil {
		fmt.Printf("Port %d is already in use on this server (%v).\nPick a free one, e.g.:  LagSleuth.exe -install -port 8095\n"+
			"(If it is LagSleuth itself, run -uninstall first.)\n", cfg.Port, err)
		return 1
	}
	scm, err := openSCM()
	if err != nil {
		fmt.Println("Cannot open the service manager:", err)
		return 1
	}
	defer closeSvc(scm)

	if port > 0 { // -port given: keep it in config.json so the service and later runs use it
		cfgMu.Lock()
		saveConfig()
		cfgMu.Unlock()
		fmt.Printf("Port %d saved in %s\n", cfg.Port, cfgPath)
	}

	if !adminConfigured() {
		fmt.Println("No admin password is set yet - set one now (needed to edit targets from other PCs).")
		if setAdminPasswordCLI("admin") != 0 {
			fmt.Println("Continuing without one: targets can then only be edited in a browser on this server.")
		}
		fmt.Println()
	}

	cmd := fmt.Sprintf(`"%s" -service -data "%s"`, exe, dataDir)
	h, _, err := procCreateService.Call(scm, uintptr(unsafe.Pointer(u16(svcName))), uintptr(unsafe.Pointer(u16(serviceDisplayName()))),
		serviceAllAccess, serviceWin32Own, serviceAutoStart, serviceErrorNormal, uintptr(unsafe.Pointer(u16(cmd))), 0, 0, 0, 0, 0)
	if h == 0 {
		if en, ok := err.(syscall.Errno); ok && en == errServiceExists {
			fmt.Println("The LagSleuth service is already installed. Run -uninstall first to reinstall it.")
		} else {
			fmt.Println("CreateService:", err)
		}
		return 1
	}
	defer closeSvc(h)

	desc := struct{ d *uint16 }{u16(strings.ReplaceAll(svcDesc, "LagSleuth", appName()))}
	procChangeServiceConfig2.Call(h, configDescription, uintptr(unsafe.Pointer(&desc)))
	delayed := struct{ on int32 }{1}
	procChangeServiceConfig2.Call(h, configDelayedAuto, uintptr(unsafe.Pointer(&delayed)))
	actions := [3]struct{ typ, delay uint32 }{{scActionRestart, 10000}, {scActionRestart, 30000}, {scActionRestart, 60000}}
	fa := struct {
		resetPeriod uint32
		rebootMsg   *uint16
		command     *uint16
		count       uint32
		actions     unsafe.Pointer
	}{86400, nil, nil, 3, unsafe.Pointer(&actions[0])}
	procChangeServiceConfig2.Call(h, configFailureActions, uintptr(unsafe.Pointer(&fa)))

	fmt.Printf("Installed service \"%s\"\n  Command: %s\n  Data:    %s\n", svcName, cmd, dataDir)
	ports := []int{cfg.Port}
	if cfg.TLS && cfg.HTTPRedirectPort > 0 {
		ports = append(ports, cfg.HTTPRedirectPort)
	}
	firewallRule(true, ports...)
	if r, _, err := procStartService.Call(h, 0, 0); r == 0 {
		fmt.Println("  Could not start it:", err, "- see", dataDir+`\lagsleuth.log`)
		return 1
	}
	scheme := "http"
	if cfg.TLS {
		scheme = "https"
	}
	host, _ := os.Hostname()
	fmt.Printf("  Started. Board: %s://%s:%d\n", scheme, host, cfg.Port)
	return 0
}

func uninstallService() int {
	scm, err := openSCM()
	if err != nil {
		fmt.Println("Cannot open the service manager:", err)
		return 1
	}
	defer closeSvc(scm)
	h, _, err := procOpenService.Call(scm, uintptr(unsafe.Pointer(u16(svcName))), deleteAccess|serviceStopAccess|serviceQueryStatus)
	if h == 0 {
		if en, ok := err.(syscall.Errno); ok && en == errServiceNotExist {
			fmt.Println("The LagSleuth service is not installed.")
			firewallRule(false)
			return 0
		}
		fmt.Println("OpenService:", err)
		return 1
	}
	defer closeSvc(h)
	var st serviceStatus
	procControlService.Call(h, controlStop, uintptr(unsafe.Pointer(&st)))
	for i := 0; i < 30; i++ {
		procQueryServiceStatus.Call(h, uintptr(unsafe.Pointer(&st)))
		if st.CurrentState == serviceStopped {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if r, _, err := procDeleteService.Call(h); r == 0 {
		fmt.Println("DeleteService:", err)
		return 1
	}
	firewallRule(false)
	fmt.Println("Stopped and removed the LagSleuth service and its firewall rule. config.json and data are kept.")
	return 0
}

// serviceDisplayName is what services.msc shows: the board title when one is set.
func serviceDisplayName() string {
	if n := appName(); n != "LagSleuth" {
		return n
	}
	return svcDisplay
}
