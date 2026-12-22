# Installed Chrome via Patchright

**Always control installed Google Chrome with Patchright, never vanilla Playwright.** Do not silently fall back to Playwright, bundled Chromium, or another browser. Always use `pig_type` at 35 ms per character for ordinary single-line typing and Myuri-driven mouse movement and scrolling. These are required defaults, not opt-in features. Patchright does not provide humanization itself and does not guarantee successful authentication or undetectability.

Read bootstrap.md for environment/package commands. Ensure `patchright` and `myuri` are installed in the target environment; install missing packages with the returned uv executable targeting the returned Python interpreter. Reuse healthy installations without upgrading. Discover installed Chrome using OS paths/commands; if missing, report rather than downloading Chromium or substituting another browser. No browser download or `patchright install` is needed for `channel='chrome'`.

Submit to `execute`; keep these objects alive across calls:

```python
import os
import pathlib
import patchright.sync_api

pw = patchright.sync_api.sync_playwright().start()
context = pw.chromium.launch_persistent_context(
    user_data_dir=os.environ['PIG_PYTHON_CHROME_PROFILE_DIR'],
    channel='chrome', headless=False, no_viewport=True,
    accept_downloads=True,
    downloads_path=os.environ['PIG_PYTHON_DOWNLOADS_DIR'],
)
page = context.pages[0] if context.pages else context.new_page()
```

## Required input behavior

- Use `pig_type(locator, text, delay_ms=35)` for ordinary single-line typing. The helper requests 35 ms per character; browser/OS scheduling can add overhead. Do not use Myuri typing or wrap `press_sequentially` with a humanizer that overrides this delay or injects mistakes. Clear replacements explicitly, verify the exact value, then submit separately. Newlines need editor-appropriate actions.
- Drive mouse movement and scrolling with Myuri, dispatching its planned events through Patchright's page mouse APIs. Do not substitute instantaneous locator clicks, straight-line movement, single wheel jumps, or JavaScript scrolling for ordinary user interactions. Move to the target with Myuri before clicking; recheck its position if layout changes. Myuri's high-level `Cursor` / `PlaywrightDriver` uses the async API; do not pass a sync Patchright page to it. The pure planners below work with the sync API used here.
- Keep all input browser-targeted. Never use OS-global keyboard/mouse injection, which can affect the user's other applications when they switch away. Background operation must not depend on bringing Chrome to the front before every action.
- User handles login/MFA; never share cookies/profiles or launch a profile twice. Human-like input does not guarantee avoiding authentication challenges.

### Myuri movement and scrolling with sync Patchright

Retain the random stream and current mouse position for each page; do not reset the position to (0, 0) between actions. Use Myuri's default movement speed, overshoot/correction behavior, and default trackpad-style scroll model, with a fresh random seed per session. Preserve the planners' timestamps rather than sending the whole path instantly. For unhurried inspection, pause 0.3–1.2 seconds between hover actions and 0.5–1.5 seconds after scroll sequences. Move between intended task targets; random link wandering is only a demonstration, not part of normal task execution. Source-check installed Myuri APIs if the version changes; these planner APIs were verified with Myuri 5.1.1. The examples assume a top-level CSS selector already in view. For off-screen targets, use Myuri scrolling and remeasure rather than teleporting into view.

```python
import myuri
import secrets
import sys
import time

rng = myuri.make_rng(secrets.randbits(32))
mouse_position = myuri.Vector(0, 0)
browser_os = 'linux'
if sys.platform == 'darwin':
    browser_os = 'macos'
elif sys.platform == 'win32':
    browser_os = 'windows'

# Move to an element, then click. Replace selector with the intended target.
selector = 'textarea[name="q"]'
target = page.locator(selector)
box = target.bounding_box()
if box is None:
    raise RuntimeError('Target has no bounding box')
destination = myuri.Vector(box['x'] + box['width'] / 2, box['y'] + box['height'] / 2)
move_plan = myuri.plan_move(mouse_position, destination, rng, os=browser_os)
move_started = time.monotonic()
for point in move_plan:
    time.sleep(max(0.0, point.t / 1000.0 - (time.monotonic() - move_started)))
    page.mouse.move(point.x, point.y)
    mouse_position = myuri.Vector(point.x, point.y)
page.mouse.click(mouse_position.x, mouse_position.y)

# Type through pig_type, not Myuri's typing engine. Submit separately.
pig_type(target, 'banana', delay_ms=35)
if target.input_value() != 'banana':
    raise RuntimeError('Typed value did not match')

# Vertical scrolling: keep the mouse over the intended scrollable region.
scroll_plan = myuri.plan_wheel(0, 500, rng, os=browser_os)
scroll_started = time.monotonic()
for kind, delta_x, delta_y, at_ms in scroll_plan:
    if kind != 'wheel':
        raise RuntimeError('Expected a vertical wheel-only plan')
    time.sleep(max(0.0, at_ms / 1000.0 - (time.monotonic() - scroll_started)))
    page.mouse.wheel(delta_x, delta_y)
```

Horizontal wheel plans can also include modifier-key steps; dispatch those through `page.keyboard` rather than treating every step as a wheel event. Check actual scroll position after a plan: wheel completion does not guarantee the page has finished scrolling.

For stale handles, inspect all live contexts/pages and reacquire by URL/title; a closed tab does not imply the browser is gone. Only relaunch if no usable browser remains. Prefer button locators over nested text; canvas content may require screenshots/coordinates.

```python
page.screenshot(path=str(pathlib.Path(os.environ['PIG_PYTHON_SCREENSHOTS_DIR']) / 'page.png'))
# For an actual Playwright Download object, before context.close():
# download.save_as(str(pathlib.Path(os.environ['PIG_PYTHON_DOWNLOADS_DIR']) / 'report.pdf'))
```

Later cleanup: `context.close(); pw.stop()`, then stop the Python session. Never use a short-lived `with sync_playwright()` block if subsequent calls need the browser.
