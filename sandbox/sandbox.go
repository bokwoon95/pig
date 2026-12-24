// Package sandbox implements configuration only. It does not restrict tools yet.
package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/Pi-in-Go/PiG/coding"
	"github.com/Pi-in-Go/PiG/coding/extension"
	"github.com/Pi-in-Go/PiG/coding/extension/host/invocation"
	"github.com/Pi-in-Go/PiG/tui"
	"github.com/Pi-in-Go/PiG/tui/widthx"
	"github.com/gofrs/flock"
)

type folderGrant struct {
	Path   string `json:"path"`
	Access string `json:"access"`
}

type policy struct {
	Version          int           `json:"version"`
	Mode             string        `json:"mode,omitempty"`
	WorkingDirectory string        `json:"workingDirectory,omitempty"`
	NetworkEnabled   *bool         `json:"networkEnabled,omitempty"`
	AllowedFolders   []folderGrant `json:"allowedFolders"`
	DeniedFolders    []string      `json:"deniedFolders,omitempty"`
	LibraryFolders   []string      `json:"libraryFolders,omitempty"`
}

type conversation struct {
	path   string
	mode   string // Fixed for this running conversation, even if the sidecar is edited.
	policy policy
}

// New returns a compiled-in extension factory. PiG rebuilds the factory's
// registrations for /new, /resume, /fork and /reload. Only the conversation
// cache survives those rebuilds; no worker or tool override is installed.
func New() extension.ExtensionFactory {
	var mutex sync.Mutex
	conversations := map[string]*conversation{}
	var forkPolicy *policy
	return func(api extension.API) error {
		api.RegisterFlag("no-sandbox", extension.FlagOptions{
			Type: extension.FlagBoolean, Default: false,
			Description: "Create an unrestricted conversation",
		})
		var active *conversation
		var registered bool
		var uiMutex sync.Mutex
		var cancelUI context.CancelFunc
		api.OnSessionBeforeSwitch(func(ctx context.Context, event extension.SessionBeforeSwitchEvent) (extension.SessionBeforeSwitchResult, error) {
			uiMutex.Lock()
			cancel := cancelUI
			uiMutex.Unlock()
			if cancel != nil {
				cancel()
			}
			return extension.SessionBeforeSwitchResult{}, nil
		})
		api.OnSessionShutdown(func(ctx context.Context, event extension.SessionShutdownEvent) error {
			uiMutex.Lock()
			cancel := cancelUI
			uiMutex.Unlock()
			if cancel != nil {
				cancel()
			}
			return nil
		})
		api.OnSessionBeforeFork(func(ctx context.Context, event extension.SessionBeforeForkEvent) (extension.SessionBeforeForkResult, error) {
			uiMutex.Lock()
			cancel := cancelUI
			uiMutex.Unlock()
			if cancel != nil {
				cancel()
			}
			mutex.Lock()
			defer mutex.Unlock()
			if active != nil {
				copied := active.policy
				copied.AllowedFolders = slices.Clone(copied.AllowedFolders)
				if copied.NetworkEnabled != nil {
					enabled := *copied.NetworkEnabled
					copied.NetworkEnabled = &enabled
				}
				forkPolicy = &copied
			}
			return extension.SessionBeforeForkResult{}, nil
		})
		api.OnSessionStart(func(ctx context.Context, event extension.SessionStartEvent) error {
			extensionContext := extension.FromContext(ctx)
			if extensionContext == nil {
				return errors.New("sandbox: session context unavailable")
			}
			sessionManager, err := extensionContext.SessionManager()
			if err != nil {
				return err
			}
			if sessionManager == nil {
				return errors.New("sandbox: session manager unavailable")
			}
			sessionPath := ""
			if transcript := sessionManager.GetSessionFile(); transcript != nil && *transcript != "" {
				sessionPath = strings.TrimSuffix(*transcript, filepath.Ext(*transcript)) + ".sandbox.json"
			}
			key := sessionManager.GetSessionId() + "\x00" + sessionPath
			noSandbox, _ := extensionContext.GetFlagValue("no-sandbox").(bool)
			mutex.Lock()
			defer mutex.Unlock()
			active = conversations[key]
			if active == nil {
				current, exists, err := readPolicy(sessionPath, true)
				if err != nil {
					return fmt.Errorf("sandbox: %w", err)
				}
				if !exists {
					current.Mode = "sandbox"
					current.WorkingDirectory = sessionManager.GetCwd()
					if !filepath.IsAbs(current.WorkingDirectory) || strings.IndexFunc(current.WorkingDirectory, unicode.IsControl) >= 0 {
						return errors.New("sandbox: unsupported working-directory path")
					}
					if noSandbox {
						current.Mode = "none"
					}
					if event.Reason == "fork" {
						if event.PreviousSessionFile != "" {
							previousPath := strings.TrimSuffix(event.PreviousSessionFile, filepath.Ext(event.PreviousSessionFile)) + ".sandbox.json"
							previous, found, previousErr := readPolicy(previousPath, true)
							if previousErr != nil {
								return previousErr
							}
							if found {
								current = previous
							}
						} else if forkPolicy != nil {
							current = *forkPolicy
						}
						current.AllowedFolders = slices.Clone(current.AllowedFolders)
					}
					if sessionPath != "" {
						// Re-read under the cross-process lock; another PiG may have created
						// this sidecar while this instance was resolving the conversation.
						initial := current
						current, err = changePolicy(ctx, sessionPath, true, func(saved *policy, exists bool) error {
							if !exists {
								*saved = initial
							}
							return nil
						})
						if err != nil {
							return err
						}
					}
				}
				active = &conversation{path: sessionPath, mode: current.Mode, policy: current}
				conversations[key] = active
			}
			forkPolicy = nil
			if event.Reason == "startup" && noSandbox && active.mode != "none" {
				// A launch flag must not rewrite the mode of a resumed conversation.
				_ = extensionContext.Shutdown()
				return errors.New("sandbox: this conversation was created sandboxed; omit --no-sandbox to resume it, or create a new conversation")
			}
			if active.mode == "sandbox" && !registered {
				api.RegisterCommand("sandbox", extension.CommandOptions{
					Description: "Configure folders and networking",
					Handler: func(ctx context.Context, args string) error {
						if strings.TrimSpace(args) != "" {
							return errors.New("use /sandbox without arguments")
						}
						uiMutex.Lock()
						if cancelUI != nil {
							uiMutex.Unlock()
							return errors.New("sandbox settings are already open")
						}
						configurationContext, cancel := context.WithCancel(ctx)
						cancelUI = cancel
						uiMutex.Unlock()
						defer func() {
							cancel()
							uiMutex.Lock()
							cancelUI = nil
							uiMutex.Unlock()
						}()
						mutex.Lock()
						defer mutex.Unlock()
						// Lifecycle changes cancel the UI before awaiting its state
						// lock, including when RPC is waiting for a dialog answer.
						err := configure(configurationContext, active)
						if errors.Is(err, context.Canceled) {
							return nil
						}
						return err
					},
				})
				registered = true
			}
			return nil
		})
		return nil
	}
}

func readPolicy(path string, session bool) (policy, bool, error) {
	current := policy{Version: 1, AllowedFolders: []folderGrant{}}
	if session {
		enabled := true
		current.NetworkEnabled = &enabled
	}
	if path == "" {
		return current, false, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return current, false, nil
	}
	if err != nil {
		return current, false, fmt.Errorf("read %s: %w", path, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return current, false, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1024*1024 {
		return current, false, fmt.Errorf("invalid sandbox settings file: %s", path)
	}
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	// Decode a fresh value: missing mode/version must not silently become a
	// valid existing session policy. A missing network field defaults enabled.
	var saved policy
	if err = decoder.Decode(&saved); err != nil {
		return current, false, fmt.Errorf("parse %s: %w", path, err)
	}
	var extra any
	if err = decoder.Decode(&extra); err != io.EOF {
		return current, false, fmt.Errorf("unexpected trailing data in %s", path)
	}
	if saved.Version != 1 {
		return current, false, fmt.Errorf("unsupported sandbox settings version in %s", path)
	}
	if session {
		if len(saved.DeniedFolders) > 0 || len(saved.LibraryFolders) > 0 {
			return current, false, fmt.Errorf("global lists found in conversation policy %s", path)
		}
		if saved.Mode != "sandbox" && saved.Mode != "none" {
			return current, false, fmt.Errorf("invalid conversation mode in %s", path)
		}
		if !filepath.IsAbs(saved.WorkingDirectory) || strings.IndexFunc(saved.WorkingDirectory, unicode.IsControl) >= 0 {
			return current, false, fmt.Errorf("invalid working directory in %s", path)
		}
		if saved.NetworkEnabled == nil {
			enabled := true
			saved.NetworkEnabled = &enabled
		}
	} else if saved.Mode != "" || saved.WorkingDirectory != "" || saved.NetworkEnabled != nil {
		return current, false, fmt.Errorf("conversation settings found in global policy %s", path)
	}
	for _, grant := range saved.AllowedFolders {
		if !filepath.IsAbs(grant.Path) || (grant.Access != "read" && grant.Access != "write") {
			return current, false, fmt.Errorf("invalid folder grant in %s", path)
		}
		if strings.IndexFunc(grant.Path, unicode.IsControl) >= 0 {
			return current, false, fmt.Errorf("invalid folder path in %s", path)
		}
	}
	allowedPaths := make([]string, 0, len(saved.AllowedFolders))
	for _, grant := range saved.AllowedFolders {
		allowedPaths = append(allowedPaths, grant.Path)
	}
	for _, paths := range [][]string{allowedPaths, saved.DeniedFolders, saved.LibraryFolders} {
		seen := map[string]bool{}
		for _, folder := range paths {
			if !filepath.IsAbs(folder) || strings.IndexFunc(folder, unicode.IsControl) >= 0 {
				return current, false, fmt.Errorf("invalid folder path in %s", path)
			}
			key := filepath.Clean(folder)
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}
			if seen[key] {
				return current, false, fmt.Errorf("duplicate folder in a sandbox list in %s", path)
			}
			seen[key] = true
		}
	}
	if saved.AllowedFolders == nil {
		saved.AllowedFolders = []folderGrant{}
	}
	return saved, true, nil
}

func changePolicy(ctx context.Context, path string, session bool, change func(*policy, bool) error) (policy, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return policy{}, err
	}
	lock := flock.New(path + ".lock")
	lockContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	locked, err := lock.TryLockContext(lockContext, 25*time.Millisecond)
	if err != nil {
		return policy{}, err
	}
	if !locked {
		return policy{}, fmt.Errorf("sandbox settings are busy: %s", path)
	}
	defer lock.Unlock()
	current, exists, err := readPolicy(path, session)
	if err != nil {
		return current, err
	}
	if err = change(&current, exists); err != nil {
		return current, err
	}
	data, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return current, err
	}
	if len(data)+1 > 1024*1024 {
		return current, errors.New("sandbox settings exceed the 1 MiB limit; select fewer folders")
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".sandbox-*.tmp")
	if err != nil {
		return current, err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err = temporary.Chmod(0600); err == nil {
		_, err = temporary.Write(append(data, '\n'))
	}
	if err == nil {
		err = temporary.Sync()
	}
	closeErr := temporary.Close()
	if err != nil {
		return current, err
	}
	if closeErr != nil {
		return current, closeErr
	}
	if err = os.Rename(temporaryPath, path); err != nil {
		return current, err
	}
	return current, nil
}

func configure(ctx context.Context, active *conversation) error {
	extensionContext := extension.FromContext(ctx)
	if extensionContext == nil {
		return errors.New("sandbox: UI context unavailable")
	}
	hasUI, err := extensionContext.HasUI()
	if err != nil {
		return err
	}
	if !hasUI {
		return errors.New("/sandbox requires an interactive UI")
	}
	ui, err := extensionContext.UI()
	if err != nil {
		return err
	}
	mode, err := extensionContext.Mode()
	if err != nil {
		return err
	}
	if mode == extension.ModeRPC {
		// This compiled-in handler awaits external UI answers. Release RPC's
		// invocation admission gate so its reader can accept those answers.
		invocation.AcknowledgeSuspension(ctx)
	}
	globalPath := filepath.Join(coding.DefaultAgentDir(), "sandbox.json")
	selected := "network"
	for ctx.Err() == nil {
		global, _, err := readPolicy(globalPath, false)
		if err != nil {
			return err
		}
		if active.path != "" {
			saved, found, err := readPolicy(active.path, true)
			if err != nil {
				return err
			}
			if !found {
				return fmt.Errorf("conversation policy was removed: %s", active.path)
			}
			if saved.Mode != active.mode {
				return errors.New("conversation mode was changed on disk; it cannot change in a running conversation")
			}
			active.policy = saved
		}
		network := "Disabled"
		if *active.policy.NetworkEnabled {
			network = "Enabled"
		}
		rows := []panelRow{
			{value: "network", label: "Network: " + network}, {},
			{value: "allowed", label: fmt.Sprintf("Globally Allowed Folders (%d)", len(global.AllowedFolders))}, {},
			{value: "denied", label: fmt.Sprintf("Globally Denied Folders (%d)", len(global.DeniedFolders))}, {},
			{value: "session", label: fmt.Sprintf("Session Allowed Folders (%d)", len(active.policy.AllowedFolders))}, {},
			{value: "libraries", label: fmt.Sprintf("Programming language libraries (%d)", len(global.LibraryFolders))}, {},
			{value: "close", label: "Close"},
		}
		choice, err := choosePanel(ctx, ui, mode, "Sandbox settings", rows, &selected, 0)
		if err != nil {
			return err
		}
		if choice == "" || choice == "close" {
			return nil
		}
		switch choice {
		case "network":
			choice, chooseErr := ui.Select(ctx, "Network", []string{"Enabled", "Disabled"}, extension.ExtensionUIDialogOptions{})
			err = chooseErr
			if err == nil && choice != "" {
				if choice != "Enabled" && choice != "Disabled" {
					return errors.New("choose Network Enabled or Disabled")
				}
				enabled := choice == "Enabled"
				err = saveSession(ctx, active, func(current *policy) error { current.NetworkEnabled = &enabled; return nil })
			}
		case "allowed", "denied", "session":
			err = editFolders(ctx, ui, mode, active, globalPath, choice)
		case "libraries":
			err = reviewLibraries(ctx, ui, mode, globalPath)
		default:
			return errors.New("invalid sandbox selection")
		}
		if errors.Is(err, context.Canceled) {
			continue
		}
		if err != nil {
			ui.Notify(err.Error(), "error")
		}
	}
	return ctx.Err()
}

func saveSession(ctx context.Context, active *conversation, change func(*policy) error) error {
	if active.path == "" {
		return change(&active.policy)
	}
	updated, err := changePolicy(ctx, active.path, true, func(current *policy, exists bool) error {
		if !exists {
			return errors.New("conversation policy was removed")
		}
		if current.Mode != active.mode {
			return errors.New("conversation mode cannot change while running")
		}
		return change(current)
	})
	if err == nil {
		active.policy = updated
	}
	return err
}

func addFolder(ctx context.Context, ui extension.UIContext, mode extension.ExtensionMode, active *conversation, globalPath, listKind string) error {
	sources := []string{"Enter path manually", "Cancel"}
	if pickerAvailable && mode == extension.ModeTUI {
		sources = append([]string{"Browse folders…"}, sources...)
	}
	source, err := ui.Select(ctx, "Add folder", sources, extension.ExtensionUIDialogOptions{})
	if err != nil {
		return err
	}
	if source == "Cancel" || source == "" {
		return nil
	}
	if !slices.Contains(sources, source) {
		return errors.New("invalid folder-selection method")
	}
	var paths []string
	if source == "Browse folders…" {
		paths, err = pickFolders(ctx, active.policy.WorkingDirectory)
	} else {
		var path string
		path, err = ui.Input(ctx, "Folder path", "Paste a folder path", extension.ExtensionUIDialogOptions{})
		paths = []string{path}
	}
	if err != nil {
		return err
	}
	normalized := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		if source != "Browse folders…" {
			path = strings.TrimSpace(path)
			if len(path) > 1 && ((path[0] == '"' && path[len(path)-1] == '"') || (path[0] == '\'' && path[len(path)-1] == '\'')) {
				path = path[1 : len(path)-1]
			}
		}
		if path == "" {
			continue
		}
		if strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return errors.New("folder paths cannot contain control characters")
		}
		if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
			home, homeErr := os.UserHomeDir()
			if homeErr != nil {
				return homeErr
			}
			path = filepath.Join(home, strings.TrimLeft(path[1:], `/\`))
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(active.policy.WorkingDirectory, path)
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return err
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return fmt.Errorf("cannot open folder: %w", err)
		}
		if strings.IndexFunc(path, unicode.IsControl) >= 0 {
			return errors.New("folder paths cannot contain control characters")
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return errors.New("choose a folder, not a file")
		}
		key := filepath.Clean(path)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		normalized = append(normalized, path)
	}
	paths = normalized
	if len(paths) == 0 {
		return nil
	}
	if listKind != "allowed" && listKind != "denied" && listKind != "session" {
		return errors.New("invalid folder list")
	}
	access := "Denied"
	if listKind != "denied" {
		selection := paths[0]
		if len(paths) > 1 {
			selection = fmt.Sprintf("%d selected folders", len(paths))
		}
		access, err = ui.Select(ctx, selection+"\nChoose access. Write includes reading, creating, changing and deleting files.", []string{"Read", "Write"}, extension.ExtensionUIDialogOptions{})
		if err != nil || access == "" {
			return err
		}
		if access != "Read" && access != "Write" {
			return errors.New("choose Read or Write access")
		}
	}
	// One access choice commits the whole validated batch. Existing entries
	// keep their permissions; use Edit when intentionally changing those.
	update := func(current *policy) error {
		existingPaths := current.DeniedFolders
		if listKind != "denied" {
			existingPaths = make([]string, 0, len(current.AllowedFolders))
			for _, existing := range current.AllowedFolders {
				existingPaths = append(existingPaths, existing.Path)
			}
		}
		present := map[string]bool{}
		for _, path := range existingPaths {
			key := filepath.Clean(path)
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}
			present[key] = true
		}
		added := 0
		for _, path := range paths {
			key := filepath.Clean(path)
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}
			if present[key] {
				continue
			}
			if listKind == "denied" {
				current.DeniedFolders = append(current.DeniedFolders, path)
			} else {
				current.AllowedFolders = append(current.AllowedFolders, folderGrant{Path: path, Access: strings.ToLower(access)})
			}
			present[key] = true
			added++
		}
		if added == 0 {
			return errors.New("all selected folders are already in this list")
		}
		return nil
	}
	if listKind == "session" {
		return saveSession(ctx, active, update)
	}
	_, err = changePolicy(ctx, globalPath, false, func(current *policy, _ bool) error { return update(current) })
	return err
}

// choosePanel keeps focus by row identity, not its changing checkbox label.
// Both Enter and Space return checkbox choices with advance=true; buttons use Enter.
func choosePanel(ctx context.Context, ui extension.UIContext, mode extension.ExtensionMode, title string, rows []panelRow, focused *string, checkboxCount int) (string, error) {
	value := ""
	advance := false
	if mode == extension.ModeRPC {
		options := []string{}
		for _, row := range rows {
			if row.value != "" {
				options = append(options, row.label)
			}
		}
		label, err := ui.Select(ctx, title, options, extension.ExtensionUIDialogOptions{})
		if err != nil {
			if errors.Is(err, context.Canceled) && ctx.Err() == nil {
				return "", nil
			}
			return "", err
		}
		if label == "" {
			return "", nil
		}
		for _, row := range rows {
			if row.value != "" && row.label == label {
				value = row.value
				break
			}
		}
		if value == "" {
			return "", errors.New("invalid menu selection")
		}
	} else {
		result, err := ui.Custom(ctx, func(screen extension.TUI, theme *tui.Theme, _ extension.KeybindingsManager, done func(any)) (extension.DisposableComponent, error) {
			selection := -1
			for index, row := range rows {
				if row.value == "" {
					continue
				}
				if selection < 0 || row.value == *focused {
					selection = index
				}
				if row.value == *focused {
					break
				}
			}
			if selection < 0 {
				return nil, errors.New("menu has no actions")
			}
			return &panel{title: title, screen: screen, theme: theme, rows: rows, selected: selection, checkboxCount: checkboxCount, done: done}, nil
		}, &extension.CustomOptions{Overlay: true})
		if err != nil {
			if errors.Is(err, context.Canceled) && ctx.Err() == nil {
				return "", nil
			}
			return "", err
		}
		value, _ = result.(string)
		if choice, ok := result.(panelChoice); ok {
			value, advance = choice.value, choice.advance
		}
	}
	if value == "" {
		return "", nil
	}
	for index, row := range rows {
		if row.value != value {
			continue
		}
		*focused = value
		if advance {
			for next := index + 1; next < len(rows); next++ {
				if rows[next].value != "" {
					*focused = rows[next].value
					break
				}
			}
		}
		return value, nil
	}
	return "", errors.New("invalid menu selection")
}

func editFolders(ctx context.Context, ui extension.UIContext, mode extension.ExtensionMode, active *conversation, globalPath, listKind string) error {
	title := map[string]string{"allowed": "Globally Allowed Folders", "denied": "Globally Denied Folders", "session": "Session Allowed Folders"}[listKind]
	if title == "" {
		return errors.New("invalid folder list")
	}
	checked := map[string]bool{}
	focused := ""
	for ctx.Err() == nil {
		var current policy
		var found bool
		var err error
		if listKind == "session" {
			current = active.policy
			if active.path != "" {
				current, found, err = readPolicy(active.path, true)
				if err == nil && (!found || current.Mode != active.mode) {
					return errors.New("conversation policy was removed or its mode changed")
				}
			}
			if err == nil {
				active.policy = current
			}
		} else {
			current, _, err = readPolicy(globalPath, false)
		}
		if err != nil {
			return err
		}
		entries := current.AllowedFolders
		if listKind == "denied" {
			entries = make([]folderGrant, 0, len(current.DeniedFolders))
			for _, path := range current.DeniedFolders {
				entries = append(entries, folderGrant{Path: path, Access: "deny"})
			}
		}
		rows := make([]panelRow, 0, len(entries)+7)
		targets := map[string]folderGrant{}
		for _, grant := range entries {
			key := filepath.Clean(grant.Path)
			if runtime.GOOS == "windows" {
				key = strings.ToLower(key)
			}
			mark := "[ ] "
			if checked[key] {
				mark = "[x] "
				targets[key] = grant
			}
			label := grant.Path
			if listKind != "denied" {
				label = strings.ToUpper(grant.Access[:1]) + grant.Access[1:] + " " + label
			}
			rows = append(rows, panelRow{value: "folder:" + key, label: mark + label, path: grant.Path})
		}
		if len(entries) == 0 {
			rows = append(rows, panelRow{label: "No folders"})
		}
		action := "edit"
		label := "Edit"
		if listKind == "denied" {
			action, label = "remove", "Remove"
		}
		rows = append(rows, panelRow{}, panelRow{value: "add", label: "Add"}, panelRow{value: action, label: label}, panelRow{value: "all", label: "Select all"}, panelRow{value: "clear", label: "Clear selection"}, panelRow{value: "cancel", label: "Cancel"})
		choice, err := choosePanel(ctx, ui, mode, title, rows, &focused, len(entries))
		if err != nil {
			return err
		}
		switch {
		case choice == "" || choice == "cancel":
			return nil
		case strings.HasPrefix(choice, "folder:"):
			key := strings.TrimPrefix(choice, "folder:")
			checked[key] = !checked[key]
			continue
		case choice == "all":
			for _, row := range rows[:len(entries)] {
				checked[strings.TrimPrefix(row.value, "folder:")] = true
			}
			continue
		case choice == "clear":
			clear(checked)
			continue
		case choice == "add":
			err = addFolder(ctx, ui, mode, active, globalPath, listKind)
		default:
			if choice != action {
				return errors.New("invalid folder action")
			}
			if len(targets) == 0 {
				ui.Notify("Select at least one folder first.", "info")
				continue
			}
			operation := "Remove"
			if choice == "edit" {
				operation, err = ui.Select(ctx, "Edit selected folders", []string{"Remove", "Change to read", "Change to write"}, extension.ExtensionUIDialogOptions{})
				if errors.Is(err, context.Canceled) && ctx.Err() == nil {
					continue
				}
				if err != nil {
					return err
				}
				if operation == "" {
					continue
				}
			}
			if operation != "Remove" && operation != "Change to read" && operation != "Change to write" {
				return errors.New("invalid bulk edit")
			}
			paths := []string{}
			for _, grant := range entries {
				key := filepath.Clean(grant.Path)
				if runtime.GOOS == "windows" {
					key = strings.ToLower(key)
				}
				if _, selected := targets[key]; selected {
					paths = append(paths, grant.Path)
				}
			}
			confirmed, confirmErr := ui.Confirm(ctx, operation+"?", title+"\n"+strings.Join(paths, "\n"), extension.ExtensionUIDialogOptions{})
			if confirmErr != nil {
				if errors.Is(confirmErr, context.Canceled) && ctx.Err() == nil {
					continue
				}
				return confirmErr
			}
			if !confirmed {
				continue
			}
			update := func(latest *policy) error {
				live := latest.AllowedFolders
				if listKind == "denied" {
					live = make([]folderGrant, 0, len(latest.DeniedFolders))
					for _, path := range latest.DeniedFolders {
						live = append(live, folderGrant{Path: path, Access: "deny"})
					}
				}
				remaining := make([]folderGrant, 0, len(live))
				matched := 0
				for _, grant := range live {
					key := filepath.Clean(grant.Path)
					if runtime.GOOS == "windows" {
						key = strings.ToLower(key)
					}
					if expected, selected := targets[key]; selected {
						if expected.Access != grant.Access {
							return errors.New("selected folder changed in another instance; reopen the list")
						}
						matched++
						if operation == "Remove" {
							continue
						}
						grant.Access = strings.TrimPrefix(operation, "Change to ")
					}
					remaining = append(remaining, grant)
				}
				if matched != len(targets) {
					return errors.New("selected folder was removed in another instance; reopen the list")
				}
				if listKind == "denied" {
					latest.DeniedFolders = []string{}
					for _, grant := range remaining {
						latest.DeniedFolders = append(latest.DeniedFolders, grant.Path)
					}
				} else {
					latest.AllowedFolders = remaining
				}
				return nil
			}
			if listKind == "session" {
				err = saveSession(ctx, active, update)
			} else {
				_, err = changePolicy(ctx, globalPath, false, func(latest *policy, _ bool) error { return update(latest) })
			}
			if err == nil && operation == "Remove" {
				for key := range targets {
					delete(checked, key)
				}
			}
		}
		if err != nil {
			if errors.Is(err, context.Canceled) {
				if ctx.Err() != nil {
					return err
				}
				continue
			}
			ui.Notify(err.Error(), "error")
		}
	}
	return ctx.Err()
}

// folderAccess resolves user-configured folders; the backend's protected and
// built-in runtime rules are separate. This does not itself restrict I/O.
func folderAccess(globalPolicy, sessionPolicy policy, path string) string {
	if sessionPolicy.Mode == "none" {
		return "write"
	}
	path = filepath.Clean(path)
	access, specificity := "", -1
	for _, grant := range sessionPolicy.AllowedFolders {
		relative, err := filepath.Rel(grant.Path, path)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) && len(filepath.Clean(grant.Path)) > specificity {
			access, specificity = grant.Access, len(filepath.Clean(grant.Path))
		}
	}
	if access == "" {
		for _, root := range globalPolicy.DeniedFolders {
			relative, err := filepath.Rel(root, path)
			if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) {
				return "deny"
			}
		}
		for _, grant := range globalPolicy.AllowedFolders {
			relative, err := filepath.Rel(grant.Path, path)
			if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) && len(filepath.Clean(grant.Path)) > specificity {
				access, specificity = grant.Access, len(filepath.Clean(grant.Path))
			}
		}
		if access == "" && sessionPolicy.WorkingDirectory != "" {
			relative, err := filepath.Rel(sessionPolicy.WorkingDirectory, path)
			if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) {
				access = "write"
			}
		}
	}
	for _, root := range globalPolicy.LibraryFolders {
		relative, err := filepath.Rel(root, path)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative) {
			return "read"
		}
	}
	if access == "" {
		return "deny"
	}
	return access
}

type panelRow struct{ value, label, path string }
type panelChoice struct {
	value   string
	advance bool
}
type panel struct {
	tui.BaseComponent
	title         string
	screen        extension.TUI
	theme         *tui.Theme
	rows          []panelRow
	selected      int
	done          func(any)
	checkboxCount int
	showPath      bool
	pathOffset    int
	loading       *atomic.Uint32
	cancel        context.CancelFunc
}

func (p *panel) Dispose() {
	if p.cancel != nil {
		p.cancel()
	}
}
func (p *panel) HandleInput(data string) {
	if p.showPath {
		switch {
		case tui.MatchesKeyID(data, "escape"), tui.MatchesKeyID(data, "left"):
			p.showPath = false
			p.pathOffset = 0
		case tui.MatchesKeyID(data, "ctrl+c"):
			p.done("")
			return
		case tui.MatchesKeyID(data, "up"):
			p.pathOffset = max(0, p.pathOffset-1)
		case tui.MatchesKeyID(data, "down"):
			p.pathOffset++
		case tui.MatchesKeyID(data, "home"):
			p.pathOffset = 0
		case tui.MatchesKeyID(data, "end"):
			p.pathOffset = int(^uint(0) >> 1)
		default:
			return
		}
		p.Invalidate()
		p.screen.RequestRender()
		return
	}
	switch {
	case tui.MatchesKeyID(data, "escape"), tui.MatchesKeyID(data, "ctrl+c"):
		p.done("")
		return
	case tui.MatchesKeyID(data, "right"):
		if len(p.rows) == 0 || p.rows[p.selected].path == "" {
			return
		}
		p.showPath = true
		p.pathOffset = 0
	case tui.MatchesKeyID(data, "enter"), data == " ", tui.MatchesKeyID(data, "space"):
		if len(p.rows) == 0 {
			return
		}
		if p.selected < p.checkboxCount {
			p.done(panelChoice{value: p.rows[p.selected].value, advance: true})
		} else if tui.MatchesKeyID(data, "enter") && p.rows[p.selected].value != "" {
			p.done(p.rows[p.selected].value)
		}
		return
	case tui.MatchesKeyID(data, "up"), data == "k":
		for index := p.selected - 1; index >= 0; index-- {
			if p.rows[index].value != "" {
				p.selected = index
				break
			}
		}
	case tui.MatchesKeyID(data, "down"), data == "j", tui.MatchesKeyID(data, "tab"):
		for index := p.selected + 1; index < len(p.rows); index++ {
			if p.rows[index].value != "" {
				p.selected = index
				break
			}
		}
	case tui.MatchesKeyID(data, "home"):
		for index, row := range p.rows {
			if row.value != "" {
				p.selected = index
				break
			}
		}
	case tui.MatchesKeyID(data, "end"):
		if len(p.rows) > 0 {
			p.selected = len(p.rows) - 1
		}
	default:
		return
	}
	p.Invalidate()
	p.screen.RequestRender()
}
func (p *panel) Render(width int) []string {
	width = max(1, width)
	if width < 5 {
		return []string{p.theme.Fg("borderAccent", strings.Repeat("─", width))}
	}
	inner := width - 4
	title := p.title
	if title == "" {
		title = "Sandbox settings"
	}
	if p.showPath {
		title = "Full path"
	}
	lines := []string{p.theme.Fg("accent", p.theme.Bold(title)), ""}
	// Keep the border and help visible, including in short terminals.
	available := max(1, min(18, p.screen.Height()-len(lines)-9))
	hint := "↑↓ Move · Enter Select · Esc Close"
	switch {
	case p.loading != nil:
		frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		lines = append(lines, frames[int(p.loading.Load())%len(frames)]+" Detecting programming languages...")
		hint = "Esc Cancel"
	case p.showPath && len(p.rows) > 0:
		wrapped := widthx.WrapTextWithAnsi(p.rows[p.selected].path, inner)
		p.pathOffset = max(0, min(p.pathOffset, len(wrapped)-available))
		end := min(len(wrapped), p.pathOffset+available)
		lines = append(lines, wrapped[p.pathOffset:end]...)
		if len(wrapped) > available {
			lines = append(lines, p.theme.Fg("dim", fmt.Sprintf("%d–%d of %d", p.pathOffset+1, end, len(wrapped))))
		}
		hint = "↑↓ Scroll · ←/Esc Back"
	default:
		start := max(0, min(p.selected-available+1, len(p.rows)-available))
		end := min(len(p.rows), start+available)
		for index := start; index < end; index++ {
			row := p.rows[index]
			label := strings.Map(func(character rune) rune {
				if unicode.IsControl(character) {
					return ' '
				}
				return character
			}, row.label)
			prefix := "  "
			if row.value == "" {
				label = p.theme.Fg("dim", label)
			} else if index == p.selected {
				prefix = "› "
				label = p.theme.Fg("accent", label)
			}
			lines = append(lines, prefix+label)
		}
		if start > 0 || end < len(p.rows) {
			lines = append(lines, p.theme.Fg("dim", fmt.Sprintf("  %d–%d of %d", start+1, end, len(p.rows))))
		}
		if p.checkboxCount > 0 {
			hint = "↑↓ Move · Space/Enter Toggle + Next · → Path · Esc Close"
		} else if len(p.rows) > 0 && p.rows[p.selected].path != "" {
			hint = "↑↓ Move · Enter Edit · → Full path · Esc Close"
		}
	}
	lines = append(lines, "")
	for _, line := range widthx.WrapTextWithAnsi(hint, inner) {
		// Reserve a fixed two-line hint area at normal dialog widths.
		if len(lines) >= max(1, p.screen.Height()-6) {
			break
		}
		lines = append(lines, p.theme.Fg("dim", line))
	}
	border := p.theme.Fg("borderAccent", "│")
	blank := border + strings.Repeat(" ", width-2) + border
	framed := []string{p.theme.Fg("borderAccent", "╭"+strings.Repeat("─", width-2)+"╮"), blank}
	for _, line := range lines {
		// Pad every row to the same cell width so no transcript text shows
		// through the dialog, including after shortening a selected label.
		line = widthx.TruncateToWidth(line, inner, "…", true)
		framed = append(framed, border+" "+line+" "+border)
	}
	return append(framed, blank, p.theme.Fg("borderAccent", "╰"+strings.Repeat("─", width-2)+"╯"))
}
