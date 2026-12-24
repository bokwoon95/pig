package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "github.com/Pi-in-Go/PiG/ai/all"
	"github.com/Pi-in-Go/PiG/coding/cli"
	"github.com/Pi-in-Go/PiG/coding/extension"
	_ "github.com/Pi-in-Go/PiG/coding/extension/host/lispcell"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/bokwoon95/pig/sandbox"
	"golang.org/x/mod/semver"
	"golang.org/x/term"
)

var version = "dev"

func main() {
	args := os.Args[1:]
	if (len(args) == 1 || len(args) == 2) && args[0] == "--sandbox-folder-picker" {
		initial := ""
		if len(args) == 2 {
			initial = args[1]
		}
		if err := sandbox.RunFolderPicker(initial); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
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
		force := len(args) == 2 && args[1] == "--force"
		if len(args) != 1 && !force {
			fmt.Fprintln(os.Stderr, "usage: pig update [--force] (updates the complete distribution)")
			os.Exit(1)
		}
		targetVersion := strings.TrimPrefix(os.Getenv("PIG_VERSION"), "v")
		if !force {
			if targetVersion == "" {
				// Use the same latest-release redirect as our installers, without
				// downloading an archive or using GitHub's rate-limited API.
				client := http.Client{
					Timeout: 15 * time.Second,
					CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
						return http.ErrUseLastResponse
					},
				}
				interactive := term.IsTerminal(int(os.Stderr.Fd()))
				stopCounter, counterDone := make(chan struct{}), make(chan struct{})
				if interactive {
					fmt.Fprint(os.Stderr, "Checking for updates… 0s")
					started := time.Now()
					go func() {
						defer close(counterDone)
						ticker := time.NewTicker(time.Second)
						defer ticker.Stop()
						for {
							select {
							case <-stopCounter:
								return
							case <-ticker.C:
								fmt.Fprintf(os.Stderr, "\rChecking for updates… %ds", int(time.Since(started)/time.Second))
							}
						}
					}()
				} else {
					fmt.Fprintln(os.Stderr, "Checking for updates…")
					close(counterDone)
				}
				response, err := client.Get("https://github.com/bokwoon95/pig/releases/latest")
				close(stopCounter)
				// Drain the counter before errors or installer output can use the terminal.
				<-counterDone
				if interactive {
					fmt.Fprintln(os.Stderr)
				}
				if err != nil {
					fmt.Fprintln(os.Stderr, "pig update: could not check latest release:", err)
					os.Exit(1)
				}
				_ = response.Body.Close()
				location, err := response.Location()
				if err != nil || response.StatusCode < 300 || response.StatusCode >= 400 {
					fmt.Fprintln(os.Stderr, "pig update: latest release did not name a release tag")
					os.Exit(1)
				}
				_, tag, found := strings.Cut(location.Path, "/releases/tag/")
				if !found {
					fmt.Fprintln(os.Stderr, "pig update: no published release found")
					os.Exit(1)
				}
				targetVersion = strings.TrimPrefix(tag, "v")
			}
			if !semver.IsValid("v" + targetVersion) {
				fmt.Fprintln(os.Stderr, "pig update: invalid release version:", targetVersion)
				os.Exit(1)
			}
			if semver.IsValid("v"+version) && semver.Compare("v"+targetVersion, "v"+version) <= 0 {
				fmt.Printf("pig %s is up to date.\n", version)
				return
			}
		}
		// Use the SDK's stock config-root resolver; executable location never
		// selects configuration or the installation targeted by an update.
		root, err := (sdk.Context{}).ConfigHome()
		if err != nil {
			fmt.Fprintln(os.Stderr, "pig update:", err)
			os.Exit(1)
		}
		script := filepath.Join(root, "install.sh")
		command := exec.Command("sh", script)
		if runtime.GOOS == "windows" {
			script = filepath.Join(root, "install.ps1")
			powerShell, err := exec.LookPath("pwsh.exe")
			if err != nil {
				powerShell, err = exec.LookPath("powershell.exe")
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "pig update: PowerShell was not found. Install PowerShell or rerun the distribution's installation command.")
				os.Exit(1)
			}
			command = exec.Command(powerShell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script)
		}
		if _, err := os.Stat(script); err != nil {
			fmt.Fprintln(os.Stderr, "No bundled installer found; rerun the distribution's installation command.")
			os.Exit(1)
		}
		// Pass the resolved root to the installer without changing this process's environment.
		command.Env = []string{}
		for _, entry := range os.Environ() {
			name, _, _ := strings.Cut(entry, "=")
			// PowerShell must rebuild module paths for its own version rather than
			// inherit incompatible modules from the shell that launched pig.
			if runtime.GOOS == "windows" && strings.EqualFold(name, "PSModulePath") {
				continue
			}
			if !strings.EqualFold(name, "PIG_HOME") && !strings.EqualFold(name, "PIG_VERSION") {
				command.Env = append(command.Env, entry)
			}
		}
		command.Env = append(command.Env, "PIG_HOME="+root)
		if targetVersion != "" {
			// Install exactly the release we checked, even if latest changes meanwhile.
			command.Env = append(command.Env, "PIG_VERSION="+targetVersion)
		}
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
	cli.Main(args, &cli.MainOptions{ExtensionFactories: []extension.InlineExtension{
		extension.NamedInlineExtension{Name: "sandbox", Hidden: true, Factory: sandbox.New()},
	}})
}

type extensionManifest struct {
	SchemaVersion int               `json:"schema_version"`
	Name          string            `json:"name"`
	Version       string            `json:"version"`
	Files         map[string]string `json:"files"`
}

// Extension paths are slash-separated in the manifest on every platform.
// Generated build artifacts and the inventory itself are not shipped-file inputs.
func extensionFiles(directory string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(directory, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(directory, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if relative == ".build" && entry.IsDir() {
			return filepath.SkipDir
		}
		if relative == "manifest.json" || entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("not a regular extension file: %s", path)
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		digest := sha256.New()
		_, hashErr := io.Copy(digest, file)
		closeErr := file.Close()
		if err := errors.Join(hashErr, closeErr); err != nil {
			return err
		}
		files[relative] = hex.EncodeToString(digest.Sum(nil))
		return nil
	})
	return files, err
}

// Any missing/unreadable/invalid inventory or unexpected filesystem entry keeps
// the old extension. This is installer bookkeeping, not a security boundary.
func extensionUnmodified(directory, name string) bool {
	manifestPath := filepath.Join(directory, "manifest.json")
	info, err := os.Lstat(manifestPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return false
	}
	var manifest extensionManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return false
	}
	if manifest.SchemaVersion != 1 || manifest.Name != name || manifest.Version == "" || len(manifest.Files) == 0 {
		return false
	}
	for path, digest := range manifest.Files {
		if !fs.ValidPath(path) || strings.Contains(path, `\`) || path == "." || path == "manifest.json" || path == ".build" || strings.HasPrefix(path, ".build/") {
			return false
		}
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != sha256.Size {
			return false
		}
	}
	files, err := extensionFiles(directory)
	if err != nil || len(files) != len(manifest.Files) {
		return false
	}
	for path, digest := range files {
		if !strings.EqualFold(digest, manifest.Files[path]) {
			return false
		}
	}
	return true
}

// Installation runs in the downloaded host, so the shell installers need no
// Python, jq, Go toolchain, or platform-specific JSON editing code.
func installDistribution(payload, root, release string) (resultErr error) {
	if version != release {
		return fmt.Errorf("payload version %q does not match requested release %q", version, release)
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	extensionRelative := filepath.Join("agent", "extensions", "bundled", "pig_python")
	extensionExecutable := filepath.Join(root, extensionRelative, "pig_python"+suffix)
	for _, relative := range []string{"bin/pig" + suffix, extensionRelative + "/pig_python" + suffix, extensionRelative + "/worker.py", extensionRelative + "/go.mod", "install.sh", "install.ps1"} {
		info, err := os.Lstat(filepath.Join(payload, relative))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("not a regular payload file: %s", relative)
		}
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	lock := filepath.Join(root, ".distribution-install.lock")
	if err := os.Mkdir(lock, 0700); err != nil {
		return fmt.Errorf("cannot acquire install lock %s (another installer may be running; remove a stale lock only after checking): %w", lock, err)
	}
	defer os.Remove(lock)
	stage, err := os.MkdirTemp(root, ".prepared-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	// Reject links/special files, and finish all copying before changing the live installation.
	err = filepath.WalkDir(payload, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(payload, path)
		if err != nil {
			return err
		}
		destination := filepath.Join(stage, relative)
		if entry.IsDir() {
			return os.MkdirAll(destination, 0700)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("links and special files are not allowed in release payloads: %s", relative)
		}
		source, err := os.Open(path)
		if err != nil {
			return err
		}
		defer source.Close()
		target, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(target, source)
		closeErr := target.Close()
		return errors.Join(copyErr, closeErr)
	})
	if err != nil {
		return err
	}
	files, err := extensionFiles(filepath.Join(stage, extensionRelative))
	if err != nil {
		return err
	}
	manifest := extensionManifest{
		SchemaVersion: 1,
		Name:          "pig_python",
		Version:       release,
		Files:         files,
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, extensionRelative, "manifest.json"), append(manifestData, '\n'), 0600); err != nil {
		return err
	}
	settingsRelative := filepath.Join("agent", "settings.json")
	settingsPath := filepath.Join(root, settingsRelative)
	settings := map[string]json.RawMessage{}
	data, err := os.ReadFile(settingsPath)
	if err == nil {
		if err := json.Unmarshal(data, &settings); err != nil || settings == nil {
			return fmt.Errorf("cannot read existing settings as a JSON object; refusing to overwrite %s", settingsPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var extensions []string
	if raw, exists := settings["extensions"]; exists {
		if err := json.Unmarshal(raw, &extensions); err != nil {
			return fmt.Errorf("invalid extensions setting: %w", err)
		}
	}
	// Preserve every entry, including explicit exclusions. Only append a bundled
	// executable when its exact path is neither registered nor disabled.
	extensionListed := false
	for _, extension := range extensions {
		candidate := extension
		if strings.HasPrefix(candidate, "-") || strings.HasPrefix(candidate, "+") {
			candidate = candidate[1:]
		}
		if strings.HasPrefix(candidate, "~/") || strings.HasPrefix(candidate, `~\`) {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			candidate = filepath.Join(home, candidate[2:])
		}
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(root, "agent", candidate)
		}
		candidate = filepath.Clean(candidate)
		if candidate == extensionExecutable || (runtime.GOOS == "windows" && strings.EqualFold(candidate, extensionExecutable)) {
			extensionListed = true
			break
		}
	}
	if !extensionListed {
		extensions = append(extensions, extensionExecutable)
	}
	settings["extensions"], err = json.Marshal(extensions)
	if err != nil {
		return err
	}
	data, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(stage, "agent"), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, settingsRelative), append(data, '\n'), 0600); err != nil {
		return err
	}
	backups := filepath.Join(root, "backups")
	if err := os.MkdirAll(backups, 0700); err != nil {
		return err
	}
	backup, err := os.MkdirTemp(backups, time.Now().UTC().Format("20060102T150405Z")+"-")
	if err != nil {
		return err
	}
	type replacement struct {
		relative            string
		saved               bool
		applied             bool
		discardAfterSuccess bool
	}
	replacements := []replacement{}
	for _, relative := range []string{extensionRelative, "bin/pig" + suffix, "install.ps1", "install.sh", "licenses", settingsRelative} {
		discardAfterSuccess := true
		if relative == extensionRelative {
			discardAfterSuccess = extensionUnmodified(filepath.Join(root, relative), "pig_python")
		}
		replacements = append(replacements, replacement{
			relative:            relative,
			discardAfterSuccess: discardAfterSuccess,
		})
	}
	// Keep even unchanged backups until every replacement has published, so a
	// later failure can still roll back the complete installation.
	defer func() {
		if resultErr == nil {
			return
		}
		for index := len(replacements) - 1; index >= 0; index-- {
			replacement := replacements[index]
			target := filepath.Join(root, replacement.relative)
			if replacement.applied {
				resultErr = errors.Join(resultErr, os.RemoveAll(target))
			}
			if replacement.saved {
				resultErr = errors.Join(resultErr, os.Rename(filepath.Join(backup, replacement.relative), target))
			}
		}
	}()
	for index := range replacements {
		relative := replacements[index].relative
		target := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		info, err := os.Lstat(target)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to replace symlink %s", target)
			}
			saved := filepath.Join(backup, relative)
			if err := os.MkdirAll(filepath.Dir(saved), 0700); err != nil {
				return err
			}
			if err := os.Rename(target, saved); err != nil {
				return fmt.Errorf("backing up %s (close running PiG sessions if needed): %w", target, err)
			}
			replacements[index].saved = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(filepath.Join(stage, relative), target); err != nil {
			return err
		}
		replacements[index].applied = true
	}
	// Publishing has committed. Cleanup must not return an error and trigger a
	// rollback after a previous installation's files have already been deleted.
	retainedChanges := false
	for _, replacement := range replacements {
		if replacement.saved && !replacement.discardAfterSuccess {
			retainedChanges = true
		}
		if replacement.saved && replacement.discardAfterSuccess {
			saved := filepath.Join(backup, replacement.relative)
			// Recheck after publishing so edits made during the transaction also
			// survive. Settings are disposable only when the saved and live bytes match.
			if replacement.relative == settingsRelative {
				previousSettings, previousErr := os.ReadFile(saved)
				installedSettings, installedErr := os.ReadFile(settingsPath)
				if previousErr != nil || installedErr != nil {
					retainedChanges = true
					fmt.Fprintln(os.Stderr, "pig-install: Could not compare settings; retaining their backup:", errors.Join(previousErr, installedErr))
					continue
				}
				if !bytes.Equal(previousSettings, installedSettings) {
					retainedChanges = true
					continue
				}
			}
			if replacement.relative == extensionRelative {
				if !extensionUnmodified(saved, filepath.Base(replacement.relative)) {
					retainedChanges = true
					continue
				}
			}
			if err := os.RemoveAll(saved); err != nil {
				// Running Windows executables can remain locked after a successful
				// replacement. Keeping that disposable backup needs no user action.
				if errors.Is(err, fs.ErrPermission) {
					continue
				}
				fmt.Fprintln(os.Stderr, "pig-install: Installed successfully, but could not fully remove a temporary rollback backup:", err)
			}
		}
	}
	// Remove empty ancestor directories without touching retained settings or
	// modified extensions. A fresh install should leave no empty backup tree.
	directories := []string{}
	err = filepath.WalkDir(backup, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if path == filepath.Join(backup, extensionRelative) {
				return filepath.SkipDir
			}
			directories = append(directories, path)
		}
		return nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "pig-install: Could not inspect remaining backup directories:", err)
	}
	for index := len(directories) - 1; index >= 0; index-- {
		directory := directories[index]
		entries, err := os.ReadDir(directory)
		if err != nil {
			fmt.Fprintln(os.Stderr, "pig-install: Could not inspect backup directory:", err)
			continue
		}
		if len(entries) == 0 {
			if err := os.Remove(directory); err != nil {
				fmt.Fprintln(os.Stderr, "pig-install: Could not remove empty backup directory:", err)
			}
		}
	}
	_, err = os.Lstat(backup)
	if err == nil {
		if retainedChanges {
			fmt.Printf("Previous settings and modified extensions retained in %s\n", backup)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(os.Stderr, "pig-install: Could not inspect backup after cleanup:", err)
	}
	return nil
}
