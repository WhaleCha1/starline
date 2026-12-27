package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"starline/internal/svcproto"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	sub := strings.ToLower(strings.TrimSpace(os.Args[1]))
	args := os.Args[2:]

	var err error
	switch sub {
	case "run":
		fs := flag.NewFlagSet("run", flag.ExitOnError)
		pipeName := fs.String("pipe", svcproto.DefaultPipeName, "Named Pipe path")
		runDir := fs.String("run-dir", defaultRunDir(), "Exclusive directory for sanitized runtime configs")
		kernelExe := fs.String("kernel-exe", defaultKernelExePath(), "Local Mihomo kernel binary path")
		allowedSID := fs.String("allowed-user-sid", "", "Interactive user SID permitted on the Named Pipe DACL")
		allowedCallerDir := fs.String("allowed-caller-dir", "", "Optional directory prefix restricting caller executable")
		ctrlPort := fs.Int("controller-port", svcproto.DefaultControllerPort, "Preferred loopback controller port")
		allowTUN := fs.Bool("allow-tun", true, "Allow TUN mode inside the privileged service")
		_ = fs.Parse(args)
		err = runService(runConfig{
			PipeName:         *pipeName,
			RunDir:           *runDir,
			KernelExe:        *kernelExe,
			AllowedUserSID:   *allowedSID,
			AllowedCallerDir: *allowedCallerDir,
			ControllerPort:   *ctrlPort,
			AllowTUN:         *allowTUN,
		})
	case "install":
		fs := flag.NewFlagSet("install", flag.ExitOnError)
		runDir := fs.String("run-dir", defaultRunDir(), "Exclusive directory for sanitized runtime configs")
		kernelExe := fs.String("kernel-exe", defaultKernelExePath(), "Local Mihomo kernel binary path")
		allowedSID := fs.String("allowed-user-sid", "", "Interactive user SID recorded for Named Pipe DACL")
		allowedCallerDir := fs.String("allowed-caller-dir", "", "Directory prefix restricting caller executable")
		noStart := fs.Bool("no-start", false, "Register service without starting immediately")
		verifyManaged := fs.Bool("verify-managed-kernel", false, "Verify the pinned managed kernel after staging")
		reinstall := fs.Bool("reinstall", false, "Stop and remove existing service before reinstalling")
		_ = fs.Parse(args)
		err = installService(installConfig{
			RunDir:              *runDir,
			KernelExe:           *kernelExe,
			AllowedUserSID:      *allowedSID,
			AllowedCallerDir:    *allowedCallerDir,
			NoStart:             *noStart,
			Reinstall:           *reinstall,
			VerifyManagedKernel: *verifyManaged,
		})
		if err == nil {
			fmt.Printf("installed %s\n", ServiceName)
		}
	case "uninstall":
		err = uninstallService()
		if err == nil {
			fmt.Printf("uninstalled %s\n", ServiceName)
		}
	case "status":
		var st string
		st, err = queryServiceStatus()
		if err == nil {
			fmt.Printf("%s: %s\n", ServiceName, st)
		}
	case "version":
		fmt.Printf("starline-svc %s\n", ServiceVersion)
	default:
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "starline-svc %s failed: %v\n", sub, err)
		os.Exit(1)
	}
}

func defaultKernelExePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	base := filepath.Dir(exe)
	for _, cand := range []string{
		filepath.Join(base, "core", "mihomo.exe"),
		filepath.Join(base, "mihomo.exe"),
		filepath.Join(base, "core", "mihomo"),
	} {
		if st, statErr := os.Stat(cand); statErr == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func usage() {
	fmt.Fprintf(os.Stderr, "usage: starline-svc <run|install|uninstall|status|version> [flags]\n")
}
