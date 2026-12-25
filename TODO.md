# Sandbox TODO

Design summary from discussion. The configuration-only UI is implemented; enforcement is not. Checked items below describe configuration behaviour only, not OS security guarantees. Do not add unrelated UI or directory structures.

TODO: "Global File Permissions", "Project File Permissions", "Session File Permissions". Values: READ/WRITE/DENY
    File Permission: READ C:/Users/bokwoonchua/Documents/path/to/some/file
    Oh: Network on/off/inherit should be global/project/session level also. With same order of precedence, and it _can_ be unset.
TODO: Programming Language Libraries: WRITE by _default_. So shell sessions in the sandbox _can_ install files into it. Hell, do we even need to expose this to the user? Make it implicit just like with the current working directory as well as pig sessions/prompts/skills/localappdata folders + /tmp/pig as well.

## Session mode and UI

- [x] Record sandbox mode for new conversations by default; add `pig --no-sandbox` for explicitly unrestricted conversations. Neither mode enforces restrictions yet.
- [ ] When enforcement is added, `--no-sandbox` lifts containment for all tools, including standard shell, `pig_python`, its shell commands, and browser descendants. No always-contained tool exception.
- [x] Persist the mode per conversation and preserve it on resume/switch. Do not expose a mode editor; report conflicting launch flags instead of rewriting saved mode.
- [x] Register `/sandbox` only for conversations recorded as sandboxed. No sandbox toggle.
- [x] Leave the footer and existing `pig_python` status row unchanged; no persistent warning. Keep implementation-status disclaimers out of the UI and help text.
- [x] Main menu: Network, Globally Allowed Folders, Globally Denied Folders, Session Allowed Folders, Programming language libraries, Close; saved counts on each folder list.
- [x] Independent allow/deny list editors with bulk selection. Allowlist Edit offers Remove / Change to read / Change to write; denylist has Remove. Both support Add, Select all, Clear selection, Cancel. Confirmed edits apply immediately; Cancel only exits.
- [x] Enter and Space toggle checkboxes and advance; preserve focus, skip separators, and provide a wrapped/scrollable full-path view with Right.
- [x] Native Windows multi-folder picker (Ctrl/Shift) and a manual-path alternative. One Read/Write choice commits the validated batch without extra confirmation; denylist selections commit immediately. Preserve existing entries and reject invalid/oversized batches without partial writes.
- [x] Detect libraries on every opening of their submenu, with a cancellable animated spinner. Restore saved checks; newly found folders start excluded. Save commits independent Read-only membership; Cancel discards unsaved changes. No manual Add/Remove; exclude PiG runtime paths and silently skip failed probes. Keep missing saved paths visible until unchecked.
- [x] Persist a conversation-level Network Enabled / Disabled preference, default Enabled. Preserve explicit saved choices. The preference is not enforced yet.
- [ ] Show useful blocked-access explanations and allow the user to approve a specific folder. Do not automatically replay commands or writes after granting access.
- [ ] Only trusted user interaction may approve permissions; tools and model output cannot approve their own requests.

## Permission model and storage

- [ ] Combine built-in runtime permissions, the conversation's working directory, global folder permissions, and conversation-only folder permissions.
- [x] Store the conversation's selected working folder rather than tracking a tool's `cd`. Actual enforcement remains pending.
- [x] Store folder permissions as Read / Write (`read` / `write` in JSON); Write includes Read. Map execution access to backend permissions during enforcement.
- [x] Store independent global `allowedFolders`, `deniedFolders`, and `libraryFolders` in `<agent directory>/sandbox.json`. Schema version 1 only; no migration or compatibility conversion.
- [x] Resolve configured permissions: session over global; most-specific path within an allowlist; Global Denied over Global Allowed; enabled library folders capped at Read. Unrestricted mode bypasses these configured rules.
- [x] Leave startup roots to stock PiG; use SDK ConfigHome for updates. No executable-location/installer-presence inference or startup PIG_HOME mutation. Accidental repo-local data directories were already absent during implementation; no migration/deletion performed.
- [x] Store conversation settings in `<transcript basename>.sandbox.json` next to the actual transcript, respecting custom session directories. Use cross-process locks and atomic file replacement; never put policy in conversational messages.
- [x] Preserve conversation grants and network preference on resume; inherit settings on forks. Keep `--no-session` conversation preferences in memory.
- [ ] Finalize imported/legacy-conversation trust and cleanup rules before enforcement. Imported transcripts must not silently grant permissions.
- [ ] Allow read-only access to all of `~/.pig/agent/extensions/`, `~/.pig/agent/skills/`, and `~/.pig/agent/prompts/`, not merely selected resources.
- [ ] Keep the rest of `~/.pig` inaccessible to contained tools, particularly credentials, sandbox policy, settings, and conversation history, except any separately justified built-in access.
- [ ] Ensure broad folder grants cannot override protected management paths. Validate actual MXC overlap/deny semantics rather than assuming deny precedence.
- [ ] Do not grant all of `%LOCALAPPDATA%` or the user's entire temp directory. Define narrow runtime/dependency grants and a dedicated writable PiG temp directory.
- [ ] Apply permission changes to running sessions safely. Initially restart affected contained workers rather than promising live revocation; explain loss of Python variables and closure of browser windows before applying changes.
- [ ] Coordinate global policy changes across active PiG instances so execution cannot continue under obsolete permissions.

## MXC feasibility and enforcement

- [ ] Investigate MXC ProcessContainer integration, preferring its supported API over direct, guessed `processmodel.dll` calls. Choose an integration suitable for Go, such as a narrow native helper.
- [ ] Probe actual Windows/backend capabilities. DLL presence or an OS version alone is insufficient. Initial disposable Go probes succeeded on this laptop (PSEC 1.2); that is not a compatibility guarantee for other machines.
- [ ] Run native sandbox creation in a separately terminable helper with a deadline covering creation itself, not only the child workload. Report startup stage/HRESULT; handle the reported MXC startup failures/hangs without falling back to unrestricted execution.
- [x] Disposable native overlap probe on this Windows build: Read-only and Write children override a Denied parent; Write child overrides Read-only parent; restrictive children still override Write parents. Creation ran in an outer deadline-bounded helper.
- [ ] Compile effective rules at every configured path boundary before native launch. Do not simply union raw global/session lists: session ancestors must also override more-specific global descendants.
- [ ] Verify effective filesystem access, including Windows baseline ACL grants, path aliases, reparse points, overlapping grants, and protected paths. An explicit allowlist alone is not proof that everything else is inaccessible.
- [ ] Verify descendant containment: a contained shell launching another PiG, including `--no-sandbox`, must remain inside the outer OS boundary.
- [ ] Fail closed when required containment cannot be enforced. No automatic unrestricted fallback.
- [ ] Keep sandbox policy, trusted launchers, and host-loaded executable code outside tool-writable runtime storage.
- [ ] Protect host management channels. Workers must not request unrestricted launches, change policy, or impersonate user approvals. Assess reachable outside services that could perform privileged work on their behalf.
- [ ] Route all sandboxed filesystem tool execution through containment: read, write, edit, search, and related operations, not just shell commands.
- [ ] Implement enforcement without modifying the PiG library: override the eight built-ins through public extension registration/custom operations, intercept `user_bash`, and integrate the shared containment launcher with `pig_python`. Other extensions must opt in or be excluded; do not claim automatic containment of arbitrary third-party code. Integrate local MCP servers separately and audit host-side execution paths.
- [ ] Distinguish remote MCP services: local OS containment does not constrain the remote server.

## Environment variables

- [ ] Explicitly construct an allowlisted environment; do not inherit the host environment wholesale or rely on automatic MXC secret filtering.
- [ ] Exclude provider API keys and other secrets. Keep useful non-secret discovery variables such as `JAVA_HOME` where appropriate.
- [ ] Supply required Windows variables, including `SYSTEMROOT` and `LOCALAPPDATA`, and configure private `TEMP`/`TMP` paths. Validate backend requirements.
- [ ] Ensure Python/shell children inherit only the restricted environment.
- [ ] Treat environment values as metadata, not filesystem grants. Knowing `JAVA_HOME` must not itself grant access to its target.

## Existing extension runtime storage

Do not invent general-purpose workspace IDs or conversation workspaces. Current `pig_python` already creates its own interpreter-session IDs and artifact directories.

- [x] Move pig_python's default runtime beneath `%LOCALAPPDATA%\pig\pig_python` (matching OS base on other platforms). No migration or deletion of the old runtime; first use provisions a fresh environment. Tool descriptions derive the new root automatically.
- [ ] Consolidate remaining extension runtime roots beneath `%LOCALAPPDATA%\pig\`, with extension-owned subdirectories. Proposed minimal layout:

```text
%LOCALAPPDATA%\pig\
    pig_python\
        .venv\
        profiles\
            chrome\
            camoucat\
            invisible-playwright\
        sessions\
            <python-session-id>\
                screenshots\
                downloads\
                startup.stdout.log
                startup.stderr.log
                <execution-id>.stdout.log
                <execution-id>.stderr.log
                <execution-id>.traceback.txt
        tools\uv\                  # Only if private uv is installed
        bootstrap\<setup-id>\      # Failed/in-progress setup diagnostics
        .bootstrap-lock\           # While provisioning
    pig_sharepoint\
        webview_profile\
        responses\<response-id>\
            body.bin
            response.json
        sessions\<server-run-id>\
            server.log
```

- [ ] Preserve the meanings of IDs: Python session IDs identify interpreters; SharePoint session IDs identify server runs; neither is a conversation ID.
- [ ] Do not move installed extension code or recipes into writable runtime storage. They remain installed under `~/.pig/agent/extensions/` and are read-only to contained tools.
- [ ] Inventory dependencies outside these roots: uv-managed base Python, package caches, installed Chrome, and optional browser assets. Existing `.venv` alone does not contain every dependency.
- [ ] Redirect the Windows shell runner's temporary scripts into allowed temp storage; preserve optional `outputFile` semantics subject to sandbox permissions.
- [ ] Update runtime paths, tool descriptions, and relevant recipes/docs with any actual migration. Preserve existing environments and profiles; do not silently overwrite them.
- [ ] Decide migration behaviour for existing `%LOCALAPPDATA%\pig_sharepoint` data. pig_python deliberately starts fresh at the new root and leaves the old data untouched.
- [ ] Keep layout minimal; no generic `runtimes/`, `private/`, or `workspaces/` hierarchy without a concrete implementation need.

## Writable runtime code and unrestricted mode — decided

The user accepts shared PiG-managed browser profiles and runtime artifacts. Sandboxed tools may read/write `%LOCALAPPDATA%\pig`, including `.venv` and installed Python packages. No separate provisioning approval is required solely because an operation modifies `.venv`; existing task-specific installation authorization rules still apply.

- [ ] Apply the conversation's sandbox mode consistently to every tool. `--no-sandbox` lifts containment for all tools, including `pig_python`; do not implement an always-contained Python exception.
- [ ] Grant sandboxed tools read/write access to `%LOCALAPPDATA%\pig`, including `.venv`. Keep trusted sandbox management state and host-loaded executable code outside that writable root.
- [ ] In sandboxed conversations, contain certificate/provisioning probes, installed-library discovery queries, and every other operation that executes a tool-writable environment. A host-side Python probe can otherwise execute planted startup code outside containment.
- [ ] Document the accepted persistence risk: an explicitly unrestricted conversation can execute files modified by earlier sandboxed conversations. Restarting workers or starting a new conversation does not sanitize those files. Do not add a persistent warning/status row.

## Browsers, Java, registry, and diagnostics

- [ ] Prove visible Patchright Chrome works inside containment, including its normal launch transport, subprocesses, profiles, downloads/uploads, and login/MFA. Preserve Chrome's own sandbox.
- [ ] Keep browser profiles dedicated to PiG; do not automatically use the user's everyday Chrome profile. Avoid concurrent profile use.
- [ ] Keep browser control in the persistent Python interpreter; no requirement to replace direct launch with TCP debugging-port attachment.
- [x] Decide networking preference: Enabled by default, conversation-scoped, editable in `/sandbox`. Store it in the sidecar.
- [ ] Enforce Network Disabled / Enabled, including explicit loopback semantics; separately decide desktop and clipboard policy.
- [ ] Support Java discovery using useful environment metadata and user-approved read/execute access to installations/JARs.
- [ ] Verify ProcessContainer registry behaviour separately from filesystem policy. MXC source contains `registryRead` capability examples, but exact scope, write support, and per-key grants remain unverified.
- [ ] Consider a narrowly scoped, user-approved registry operation if the backend cannot safely grant individual keys. Preview exact key/value changes before writes.
- [ ] Preserve real access errors and use deny-and-record diagnostics where available. Tools may turn access-denied errors into apparent missing paths; do not label every missing file as a confirmed containment denial.
- [ ] Evaluate enumeration-only grants for discovery without granting file-content access, where the host supports them.

## MCP distribution

- [ ] Separate the shared tool runtime from its PiG UI adapter; add an MCP adapter rather than driving a hidden PiG conversation.
- [ ] Start with local stdio MCP and reuse persistent interpreter, stdin, incremental output, and tracked-shell functionality.
- [ ] Scope interpreter/process IDs and ownership to the appropriate client so one agent cannot control another client's processes accidentally.
- [ ] Provide explicit status/read operations; do not rely on PiG-specific background completion delivery or approval UI being supported by other MCP clients.
- [ ] Keep approvals in trusted user interaction; without an approval interface, return a blocked result rather than allowing model self-approval.
- [ ] State that containment covers these MCP tools, not an external agent's separate built-in tools.

## Validation and sequencing

- [ ] First prove the OS boundary, descendant containment, environment filtering, protected paths, persistent Python, and visible browser workflow.
- [ ] Then implement centralized execution/policy management, `/sandbox`, runtime-path changes, and finally the MCP adapter.
- [ ] Use one-off checks during implementation. Do not add permanent tests without explicit request; follow the existing project test policy.
