package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	_ "github.com/Pi-in-Go/PiG/ai/all"
	"github.com/Pi-in-Go/PiG/coding/cli"
	_ "github.com/Pi-in-Go/PiG/coding/extension/host/lispcell"
)

var version = "dev"

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--distribution-install" {
		if len(args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: pig --distribution-install <payload> <installation-root> <version>")
			os.Exit(1)
		}
		if err := installDistribution(args[1], args[2], args[3]); err != nil {
			fmt.Fprintln(os.Stderr, "pig-install:", err)
			os.Exit(1)
		}
		return
	}
	if len(args) == 1 && args[0] == "--distribution-version" {
		fmt.Println(version)
		return
	}
	args, _, agentDirErr := cli.ApplyAgentDirArg(args)
	if agentDirErr != "" {
		fmt.Fprintln(os.Stderr, agentDirErr)
		os.Exit(1)
	}
	if len(args) > 0 && args[0] == "update" {
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: pig update (updates the complete distribution)")
			os.Exit(1)
		}
		executable, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		executable, err = filepath.EvalSymlinks(executable)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		root := filepath.Dir(filepath.Dir(executable))
		script := filepath.Join(root, "install.sh")
		command := exec.Command("sh", script)
		if runtime.GOOS == "windows" {
			script = filepath.Join(root, "install.ps1")
			command = exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script)
		}
		if _, err := os.Stat(script); err != nil {
			fmt.Fprintln(os.Stderr, "No bundled installer found; rerun the distribution's installation command.")
			os.Exit(1)
		}
		// The installer updates the bundle owning this executable, not an inherited root.
		command.Env = []string{}
		for _, entry := range os.Environ() {
			name, _, _ := strings.Cut(entry, "=")
			if !strings.EqualFold(name, "PIG_HOME") {
				command.Env = append(command.Env, entry)
			}
		}
		command.Env = append(command.Env, "PIG_HOME="+root)
		command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := command.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "pig update:", err)
			os.Exit(1)
		}
		return
	}
	// Never let inherited upstream update sources advertise or replace just the host.
	if os.Getenv("PI_SKIP_VERSION_CHECK") != "" {
		_ = os.Setenv("PIG_DISTRIBUTION_SKIP_VERSION_CHECK", "1")
	}
	_ = os.Setenv("PI_SKIP_VERSION_CHECK", "1")
	_ = os.Setenv("PIG_DISTRIBUTION_VERSION", version)
	if os.Getenv("PIG_HOME") == "" {
		executable, err := os.Executable()
		if err == nil {
			executable, err = filepath.EvalSymlinks(executable)
		}
		if err == nil {
			root := filepath.Dir(filepath.Dir(executable))
			if _, err := os.Stat(filepath.Join(root, "install.sh")); err == nil {
				_ = os.Setenv("PIG_HOME", root)
			}
		}
	}
	cli.Main(args, nil)
}
