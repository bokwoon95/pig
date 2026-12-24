package sandbox

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/Pi-in-Go/PiG/coding/extension"
	"github.com/Pi-in-Go/PiG/tui"
)

type libraryFolder struct {
	label    string
	path     string
	selected bool
}

type libraryProbe struct {
	name       string
	executable string
	args       []string
}

// Tool output is expected to be tiny. Keep a broken executable from filling
// memory while its discovery deadline expires.
type libraryOutput struct {
	data     []byte
	overflow bool
}

func (output *libraryOutput) Write(data []byte) (int, error) {
	length := len(data)
	remaining := 128*1024 - len(output.data)
	if len(data) > remaining {
		output.overflow = true
		data = data[:remaining]
	}
	output.data = append(output.data, data...)
	return length, nil
}

// detectLibraries is called only by the explicit menu action. There is no
// startup scan, background refresh, package installation, or recursive search.
// When enforcement is implemented, tool queries must use its execution boundary
// too: a tool-writable interpreter must never become trusted host-side code.
func detectLibraries(ctx context.Context) ([]libraryFolder, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cache, err := os.UserCacheDir()
	// Match pig_python's runtime base when excluding implicit PiG access.
	if runtime.GOOS == "darwin" {
		cache, err = os.UserConfigDir()
	}
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(cache); err == nil {
		cache = resolved
	}
	folders := []libraryFolder{}
	cargo := os.Getenv("CARGO_HOME")
	if cargo == "" {
		cargo = filepath.Join(home, ".cargo")
	}
	gradle := os.Getenv("GRADLE_USER_HOME")
	if gradle == "" {
		gradle = filepath.Join(home, ".gradle")
	}
	maven := os.Getenv("MAVEN_USER_HOME")
	if maven == "" {
		maven = filepath.Join(home, ".m2")
	}
	repository := filepath.Join(maven, "repository")
	if data, readErr := os.ReadFile(filepath.Join(maven, "settings.xml")); readErr == nil && len(data) <= 1024*1024 {
		// Read only the repository setting; never display/store server credentials.
		var settings struct {
			LocalRepository string `xml:"localRepository"`
		}
		if xml.Unmarshal(data, &settings) == nil && strings.TrimSpace(settings.LocalRepository) != "" {
			configured := strings.ReplaceAll(strings.TrimSpace(settings.LocalRepository), "${user.home}", home)
			if filepath.IsAbs(configured) && !strings.Contains(configured, "${") {
				repository = configured
			}
		}
	}
	conan := os.Getenv("CONAN_HOME")
	if conan == "" {
		conan = filepath.Join(home, ".conan2")
	}
	pub := os.Getenv("PUB_CACHE")
	if pub == "" {
		pub = filepath.Join(home, ".pub-cache")
		if runtime.GOOS == "windows" {
			pub = filepath.Join(cache, "Pub", "Cache")
		}
	}
	folders = append(folders,
		libraryFolder{label: "Rust dependencies", path: filepath.Join(cargo, "registry", "src")},
		libraryFolder{label: "Rust Git dependencies", path: filepath.Join(cargo, "git", "checkouts")},
		libraryFolder{label: "Java Maven dependencies", path: repository},
		libraryFolder{label: "Java Gradle dependencies", path: filepath.Join(gradle, "caches")},
		libraryFolder{label: "C/C++ Conan packages", path: filepath.Join(conan, "p")},
		libraryFolder{label: "C/C++ Conan legacy packages", path: filepath.Join(home, ".conan", "data")},
		libraryFolder{label: "Dart packages", path: pub},
		libraryFolder{label: "Haskell Cabal packages", path: filepath.Join(home, ".cabal", "store")},
		libraryFolder{label: "Haskell Stack packages", path: filepath.Join(home, ".stack", "snapshots")},
	)
	if nuget := os.Getenv("NUGET_PACKAGES"); nuget != "" {
		folders = append(folders, libraryFolder{label: ".NET NuGet packages", path: nuget})
	} else if _, err := exec.LookPath("dotnet"); err != nil {
		folders = append(folders, libraryFolder{label: ".NET NuGet packages", path: filepath.Join(home, ".nuget", "packages")})
	}
	for _, path := range filepath.SplitList(os.Getenv("PSModulePath")) {
		if path != "" {
			folders = append(folders, libraryFolder{label: "PowerShell modules", path: path})
		}
	}
	for _, variable := range []string{"JAVA_HOME", "JDK_HOME"} {
		if root := os.Getenv(variable); root != "" {
			if _, err := os.Stat(filepath.Join(root, "lib", "src.zip")); err == nil {
				folders = append(folders, libraryFolder{label: "Java JDK source archive", path: filepath.Join(root, "lib")})
			}
		}
	}
	if root := os.Getenv("VIRTUAL_ENV"); root != "" {
		pattern := filepath.Join(root, "lib", "python*", "site-packages")
		if runtime.GOOS == "windows" {
			pattern = filepath.Join(root, "Lib", "site-packages")
		}
		matches, _ := filepath.Glob(pattern)
		for _, path := range matches {
			folders = append(folders, libraryFolder{label: "Python active environment", path: path})
		}
	}
	vcpkg := os.Getenv("VCPKG_ROOT")
	if vcpkg == "" {
		if binary, err := exec.LookPath("vcpkg"); err == nil {
			vcpkg = filepath.Dir(binary)
		}
	}
	if vcpkg != "" {
		for _, name := range []string{"installed", "buildtrees"} {
			folders = append(folders, libraryFolder{label: "C/C++ vcpkg " + name, path: filepath.Join(vcpkg, name)})
		}
	}
	if root := os.Getenv("WindowsSdkDir"); root != "" {
		folders = append(folders, libraryFolder{label: "Windows SDK headers", path: filepath.Join(root, "Include")})
	}
	if runtime.GOOS == "windows" {
		if root := os.Getenv("ProgramFiles(x86)"); root != "" {
			folders = append(folders, libraryFolder{label: "Windows SDK headers", path: filepath.Join(root, "Windows Kits", "10", "Include")})
			for _, programFiles := range []string{root, os.Getenv("ProgramFiles")} {
				if programFiles == "" {
					continue
				}
				for _, year := range []string{"2019", "2022", "2026"} {
					matches, _ := filepath.Glob(filepath.Join(programFiles, "Microsoft Visual Studio", year, "*", "VC", "Tools", "MSVC", "*", "include"))
					for _, path := range matches {
						folders = append(folders, libraryFolder{label: "C/C++ MSVC headers", path: path})
					}
				}
			}
		}
	}
	probes := []libraryProbe{
		{name: "go", executable: "go", args: []string{"env", "-json", "GOMODCACHE", "GOROOT"}},
		{name: "python", executable: "python", args: []string{"-I", "-S", "-c", `import json,site,sysconfig; print(json.dumps(dict(sysconfig.get_paths(), userlib=site.getusersitepackages())))`}},
		{name: "python", executable: "python3", args: []string{"-I", "-S", "-c", `import json,site,sysconfig; print(json.dumps(dict(sysconfig.get_paths(), userlib=site.getusersitepackages())))`}},
		{name: "npm", executable: "npm", args: []string{"root", "-g"}},
		{name: "pnpm", executable: "pnpm", args: []string{"store", "path"}},
		{name: "rustc", executable: "rustc", args: []string{"--print", "sysroot"}},
		{name: "powershell", executable: "pwsh", args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", `ConvertTo-Json -Compress -InputObject @($env:PSModulePath -split [IO.Path]::PathSeparator)`}},
		{name: "powershell", executable: "powershell", args: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", `ConvertTo-Json -Compress -InputObject @($env:PSModulePath -split [IO.Path]::PathSeparator)`}},
		{name: "dotnet", executable: "dotnet", args: []string{"nuget", "locals", "global-packages", "--list"}},
		{name: "ruby", executable: "ruby", args: []string{"-rjson", "-rrubygems", "-rrbconfig", "-e", `puts JSON.generate(Gem.path + [RbConfig::CONFIG['rubylibdir']])`}},
		{name: "composer", executable: "composer", args: []string{"--no-plugins", "--no-scripts", "--no-interaction", "config", "--global", "vendor-dir", "--absolute"}},
		{name: "r", executable: "Rscript", args: []string{"--vanilla", "-e", "writeLines(.libPaths())"}},
		{name: "julia", executable: "julia", args: []string{"--startup-file=no", "--history-file=no", "-e", `foreach(println, [joinpath(p, "packages") for p in DEPOT_PATH])`}},
	}
	flutter := os.Getenv("FLUTTER_ROOT")
	if flutter == "" {
		if binary, err := exec.LookPath("flutter"); err == nil {
			if resolved, err := filepath.EvalSymlinks(binary); err == nil {
				flutter = filepath.Dir(filepath.Dir(resolved))
			}
		}
	}
	if flutter != "" {
		folders = append(folders, libraryFolder{label: "Flutter SDK sources", path: filepath.Join(flutter, "packages")}, libraryFolder{label: "Dart standard library", path: filepath.Join(flutter, "bin", "cache", "dart-sdk", "lib")})
	}
	temporary, err := os.MkdirTemp("", "pig-library-detection-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temporary)
	probeContext, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	type probeResult struct {
		probe  libraryProbe
		output string
		err    error
	}
	results := make(chan probeResult, len(probes))
	semaphore := make(chan struct{}, 4)
	var workers sync.WaitGroup
	for _, probe := range probes {
		binary, err := exec.LookPath(probe.executable)
		if err != nil {
			continue
		}
		probe.executable = binary
		workers.Add(1)
		go func() {
			defer workers.Done()
			select {
			case semaphore <- struct{}{}:
			case <-probeContext.Done():
				results <- probeResult{probe: probe, err: probeContext.Err()}
				return
			}
			defer func() { <-semaphore }()
			commandContext, stop := context.WithTimeout(probeContext, 5*time.Second)
			defer stop()
			args := probe.args
			executable := probe.executable
			if runtime.GOOS == "windows" && (strings.EqualFold(filepath.Ext(executable), ".cmd") || strings.EqualFold(filepath.Ext(executable), ".bat")) {
				// These probes use fixed arguments without shell metacharacters. The
				// discovered executable path cannot contain a double quote on Windows.
				args = append([]string{"/d", "/c", executable}, args...)
				executable = filepath.Join(os.Getenv("SYSTEMROOT"), "System32", "cmd.exe")
			}
			command := exec.CommandContext(commandContext, executable, args...)
			command.Dir = temporary // Do not load project-local tool configuration/scripts.
			command.WaitDelay = time.Second
			environment := []string{}
			overrides := map[string]string{"GOTOOLCHAIN": "local", "COREPACK_ENABLE_NETWORK": "0", "npm_config_offline": "true", "RUSTUP_AUTO_INSTALL": "0", "DOTNET_SKIP_FIRST_TIME_EXPERIENCE": "1", "DOTNET_CLI_TELEMETRY_OPTOUT": "1", "DOTNET_CLI_WORKLOAD_UPDATE_NOTIFY_DISABLE": "true", "DOTNET_NOLOGO": "1", "PYTHONDONTWRITEBYTECODE": "1"}
			for _, entry := range os.Environ() {
				key, _, _ := strings.Cut(entry, "=")
				lookup := key
				if runtime.GOOS == "windows" {
					lookup = strings.ToUpper(key)
				}
				replaced := false
				for override := range overrides {
					candidate := override
					if runtime.GOOS == "windows" {
						candidate = strings.ToUpper(candidate)
					}
					if lookup == candidate {
						replaced = true
						break
					}
				}
				if !replaced {
					environment = append(environment, entry)
				}
			}
			for key, value := range overrides {
				environment = append(environment, key+"="+value)
			}
			command.Env = environment
			var output libraryOutput
			command.Stdout = &output
			// Failed queries are skipped silently. No fetch/install is requested.
			err := command.Run()
			if commandContext.Err() != nil {
				err = commandContext.Err()
			}
			text := string(output.data)
			if output.overflow {
				err = errors.New("unexpectedly large discovery response")
				text = ""
			}
			results <- probeResult{probe: probe, output: strings.TrimSpace(text), err: err}
		}()
	}
	workers.Wait()
	close(results)
	for result := range results {
		if result.err != nil {
			continue
		}
		switch result.probe.name {
		case "go":
			var paths map[string]string
			if json.Unmarshal([]byte(result.output), &paths) == nil {
				folders = append(folders, libraryFolder{label: "Go dependencies", path: paths["GOMODCACHE"]})
				if paths["GOROOT"] != "" {
					folders = append(folders, libraryFolder{label: "Go standard library", path: filepath.Join(paths["GOROOT"], "src")})
				}
			}
		case "python":
			var paths map[string]string
			if json.Unmarshal([]byte(result.output), &paths) == nil {
				for _, key := range []string{"stdlib", "platstdlib", "purelib", "platlib", "userlib"} {
					folders = append(folders, libraryFolder{label: "Python " + key, path: paths[key]})
				}
			}
		case "powershell", "ruby":
			var paths []string
			if json.Unmarshal([]byte(result.output), &paths) == nil {
				for _, path := range paths {
					label := "PowerShell modules"
					if result.probe.name == "ruby" {
						label = "Ruby libraries"
					}
					folders = append(folders, libraryFolder{label: label, path: path})
				}
			}
		case "rustc":
			folders = append(folders, libraryFolder{label: "Rust standard library sources", path: filepath.Join(result.output, "lib", "rustlib", "src", "rust", "library")})
		case "dotnet":
			for _, line := range strings.Split(result.output, "\n") {
				if _, path, ok := strings.Cut(line, ": "); ok {
					folders = append(folders, libraryFolder{label: ".NET NuGet packages", path: strings.TrimSpace(path)})
				}
			}
			if binary, err := filepath.EvalSymlinks(result.probe.executable); err == nil {
				folders = append(folders, libraryFolder{label: ".NET reference packs (not implementation source)", path: filepath.Join(filepath.Dir(binary), "packs")})
			}
		default:
			labels := map[string]string{"npm": "JavaScript global packages", "pnpm": "JavaScript pnpm store", "composer": "PHP global Composer packages", "r": "R libraries", "julia": "Julia packages"}
			for _, path := range strings.Split(result.output, "\n") {
				folders = append(folders, libraryFolder{label: labels[result.probe.name], path: strings.TrimSpace(path)})
			}
		}
	}
	sort.Slice(folders, func(left, right int) bool {
		if folders[left].label == folders[right].label {
			return folders[left].path < folders[right].path
		}
		return folders[left].label < folders[right].label
	})
	found := []libraryFolder{}
	seen := map[string]bool{}
	for _, folder := range folders {
		if !filepath.IsAbs(folder.path) || strings.IndexFunc(folder.path, unicode.IsControl) >= 0 {
			continue
		}
		path, err := filepath.EvalSymlinks(filepath.Clean(folder.path))
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		// PiG runtime access is built in, not an optional library grant.
		// Exclude both the current Python root and its planned consolidated root,
		// including when an interpreter query happens to return these paths.
		runtimeFolder := false
		for _, root := range []string{filepath.Join(cache, "pig_python"), filepath.Join(cache, "pig")} {
			relative, err := filepath.Rel(root, path)
			if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) {
				runtimeFolder = true
				break
			}
		}
		if runtimeFolder {
			continue
		}
		key := path
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		folder.path = path
		found = append(found, folder)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return found, nil
}

func reviewLibraries(ctx context.Context, ui extension.UIContext, mode extension.ExtensionMode, globalPath string) error {
	var folders []libraryFolder
	var err error
	if mode == extension.ModeRPC {
		ui.SetWorkingMessage("Detecting programming languages...")
		ui.SetWorkingVisible(true)
		folders, err = detectLibraries(ctx)
		ui.SetWorkingVisible(false)
		if clearer, ok := ui.(extension.WorkingMessageClearer); ok {
			clearer.ClearWorkingMessage()
		} else {
			ui.SetWorkingMessage("")
		}
	} else {
		detectionContext, cancel := context.WithCancel(ctx)
		defer cancel()
		type detectionResult struct {
			folders []libraryFolder
			err     error
		}
		result, customErr := ui.Custom(ctx, func(screen extension.TUI, theme *tui.Theme, _ extension.KeybindingsManager, done func(any)) (extension.DisposableComponent, error) {
			frame := &atomic.Uint32{}
			loader := &panel{title: "Programming language libraries", screen: screen, theme: theme, loading: frame, cancel: cancel, done: done}
			go func() {
				ticker := time.NewTicker(80 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-detectionContext.Done():
						return
					case <-ticker.C:
						frame.Add(1)
						loader.Invalidate()
						screen.RequestRender()
					}
				}
			}()
			go func() {
				found, queryErr := detectLibraries(detectionContext)
				done(detectionResult{folders: found, err: queryErr})
			}()
			return loader, nil
		}, &extension.CustomOptions{Overlay: true})
		if customErr != nil {
			return customErr
		}
		detected, ok := result.(detectionResult)
		if !ok {
			return context.Canceled
		}
		folders, err = detected.folders, detected.err
	}
	if err != nil {
		return err
	}
	globalPolicy, _, err := readPolicy(globalPath, false)
	if err != nil {
		return err
	}
	// Ordinary allow/deny lists never filter or populate this independent list.
	// Keep missing saved folders visible so saving unrelated changes cannot
	// silently revoke them. New detections always start unchecked.
	for _, saved := range globalPolicy.LibraryFolders {
		found := false
		for index := range folders {
			if filepath.Clean(folders[index].path) == filepath.Clean(saved) || (runtime.GOOS == "windows" && strings.EqualFold(filepath.Clean(folders[index].path), filepath.Clean(saved))) {
				folders[index].selected = true
				found = true
				break
			}
		}
		if !found {
			folders = append(folders, libraryFolder{label: "Saved library folder", path: saved, selected: true})
		}
	}
	focused := ""
	for ctx.Err() == nil {
		rows := make([]panelRow, 0, len(folders)+5)
		for _, folder := range folders {
			mark := "[ ] "
			if folder.selected {
				mark = "[x] "
			}
			rows = append(rows, panelRow{value: "folder:" + folder.path, label: mark + folder.label + " — " + folder.path, path: folder.path})
		}
		if len(folders) == 0 {
			rows = append(rows, panelRow{label: "No library folders found"})
		}
		rows = append(rows, panelRow{}, panelRow{value: "save", label: "Save"}, panelRow{value: "all", label: "Select all"}, panelRow{value: "clear", label: "Clear selection"}, panelRow{value: "cancel", label: "Cancel"})
		choice, err := choosePanel(ctx, ui, mode, "Programming language libraries", rows, &focused, len(folders))
		if err != nil {
			return err
		}
		switch choice {
		case "", "cancel":
			return nil
		case "all":
			for index := range folders {
				folders[index].selected = true
			}
		case "clear":
			for index := range folders {
				folders[index].selected = false
			}
		case "save":
			paths := []string{}
			for _, folder := range folders {
				if folder.selected {
					paths = append(paths, folder.path)
				}
			}
			_, err = changePolicy(ctx, globalPath, false, func(current *policy, _ bool) error {
				if !slices.Equal(current.LibraryFolders, globalPolicy.LibraryFolders) {
					return fmt.Errorf("library selection changed in another instance; reopen it before saving")
				}
				current.LibraryFolders = paths
				return nil
			})
			return err
		default:
			for index := range folders {
				if choice == "folder:"+folders[index].path {
					folders[index].selected = !folders[index].selected
					break
				}
			}
		}
	}
	return ctx.Err()
}
