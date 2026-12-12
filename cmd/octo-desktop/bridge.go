package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/open-octo/octo-agent/internal/brand"
	"github.com/open-octo/octo-agent/internal/server"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

// nativeBridge implements server.NativeBridge on top of the Wails runtime. The
// server calls it (from HTTP-handler goroutines) for the capabilities a
// browser can't provide; Wails' own APIs marshal to the UI thread internally,
// so no manual main-thread dispatch is needed here.
type nativeBridge struct {
	app      *application.App
	window   *application.WebviewWindow
	notifier *notifications.NotificationService // nil unless bundled
	// srv is the in-process hub, set once bound. Atomic because startHub (the
	// ApplicationStarted goroutine) writes it while the tray-refresh loop reads it.
	srv atomic.Pointer[server.Server]
	// url is the hub's base URL, "http://127.0.0.1:8088"-style. Written by main
	// and by startHub (the ApplicationStarted goroutine) while notification and
	// window goroutines read it, so it's atomic like srv.
	url atomic.Value // string

	// closeLog releases the rotating serve.log writer that startHub installs once
	// this process owns the port. Written by startHub (the ApplicationStarted
	// goroutine) and read by main's post-Run cleanup on another goroutine, so it's
	// atomic like srv.
	closeLog atomic.Pointer[func()]

	// allowQuit gates the app's ShouldQuit on Windows/Linux, where closing the
	// last window would otherwise terminate the app (and the hub with it). It
	// starts false when KeepRunningInBackground is on, so a window close hides
	// to the tray; requestQuit flips it true for a real quit. On macOS the
	// close behavior itself is the ApplicationShouldTerminateAfterLastWindowClosed
	// option (ShouldQuit there always allows the quit), but the flag still tells
	// the close hook whether the app is staying alive — see closeShouldHide.
	allowQuit atomic.Bool
	// hidden is set when a close was turned into a hide and cleared by the next
	// show. The liveness probe consults it: a window the user just put away
	// must not be replaced — and popped back up — because its page went quiet.
	hidden atomic.Bool

	// windowGen identifies the CURRENT main window. It is stamped into the
	// window's URL (shellURL) and echoed back by every heartbeat, so evidence a
	// replaced window produced can never be judged against its successor: a
	// black corpse keeps beating while the replacement loads, and mixing the
	// two generations is how a healthy replacement gets revived. Bumped on every
	// window creation, never on a show of the same window.
	windowGen atomic.Uint64
	// showEpoch identifies one SHOW of one window. Evidence only vouches for the
	// show that produced it: without an epoch, a quick hide/show could be judged
	// healthy by frames that landed before the second show.
	showEpoch atomic.Uint64
	// windowRecovering marks the current window as a repair replacement (its URL
	// carries nosplash=1). It follows the WINDOW, not the show, so a later route
	// navigation keeps the same query string — a changed query would turn a pure
	// hashchange into a full page load that replays the startup flow.
	windowRecovering atomic.Bool

	// Webview liveness, fed by POST /api/native/heartbeat from the page in
	// nativeShell mode (see startNativeHeartbeat in the frontend). Every sample
	// is a (generation, unix nanos) pair written atomically by HTTP-handler
	// goroutines and read by the show/probe paths.
	// lastBeat is when a beat last arrived (JS provably alive then).
	// lastFrame is when the page last observed a requestAnimationFrame tick
	// (the render pipeline provably alive then). lastHiddenBeat is when the
	// page last reported itself hidden — it owes no frames then, so a missing
	// frame must not read as a black window. lastFocusBeat is when the page
	// last beat while visible AND holding the foreground slot.
	// lastState is the newest heartbeat as a whole (hidden/focused/frame age), so
	// CURRENT visibility is decided from the latest report instead of a
	// historical maximum of hidden timestamps.
	// lastUnknownBeat records a heartbeat whose page did not send its generation:
	// diagnostics only, never evidence for a window under acceptance.
	lastBeat        atomic.Pointer[beatEvidence]
	lastFrame       atomic.Pointer[beatEvidence]
	lastHiddenBeat  atomic.Pointer[beatEvidence]
	lastFocusBeat   atomic.Pointer[beatEvidence]
	lastState       atomic.Pointer[beatState]
	lastUnknownBeat atomic.Pointer[beatEvidence]
	// lastShownAt is when the current window was last shown, so a watchdog never
	// mistakes a still-loading window for a stalled one.
	lastShownAt atomic.Int64
	// lastRevive rate-limits re-creation; reviveAttempts caps how many
	// consecutive replacements may fail before the shell stops trying and says so.
	lastRevive     atomic.Int64
	reviveAttempts atomic.Int32

	// probeMu guards probeOwner: the single acceptance task currently judging a
	// window show. Ownership is keyed by (window, generation, show epoch) so a
	// replacement always gets its own task — a global in-flight boolean used to
	// swallow exactly that task, because the probe that asked for the revive was
	// still holding it when the replacement was created.
	probeMu    sync.Mutex
	probeOwner *probeClaim

	// nudges tracks the repaint nudge in flight for each window. The shell's
	// post-show nudge and the page's visibilitychange nudge would otherwise run
	// their resize/restore pairs over each other, each restoring a captured
	// size that the other has already changed.
	nudgesMu sync.Mutex
	nudges   map[*application.WebviewWindow]bool
	// watchOnce makes the black-window watchdog a single goroutine per app.
	watchOnce sync.Once
	// watchUIOnce makes the UI-thread latency sampler a single goroutine per app.
	watchUIOnce sync.Once

	// creating guards window CREATION (not the pointer, which windowMu covers):
	// two shows racing on a nil window would each build one, leaving an orphan
	// that the frontend's close button can't reach on the frameless platforms.
	// A CAS rather than a mutex on purpose — showWindowAt can run on the UI
	// thread (a notification click), and a lock held across the InvokeSync in
	// window creation would deadlock against it.
	creating atomic.Bool

	// Test seams: testProbeDelay shortens probeAfterShow's sleep, testFirstFrame
	// shortens the replacement acceptance budget, testMismatchWait shortens the
	// hidden-mismatch grace, reviveFn substitutes the whole revive chain,
	// testNativeState states the native window facts a bare
	// &application.WebviewWindow{} cannot report, and testRetire observes window
	// retirement. All zero/nil in production.
	testProbeDelay   time.Duration
	testFirstFrame   time.Duration
	testMismatchWait time.Duration
	reviveFn         func(old *application.WebviewWindow)
	testNativeState  func(w *application.WebviewWindow) nativeWindowState
	testRetire       func(w *application.WebviewWindow)

	// windowMu guards every read and write of b.window that could race the
	// pointer being REPLACED: showWindowAt's snapshot, the liveness probe's
	// background goroutine, the WindowClosing handler that clears it, and the
	// read-only accessors (Minimise, Close, WindowState…), which load through
	// currentWindow now that the probe can swap the pointer autonomously. Held
	// only around the pointer access, never across a window method — those
	// marshal to the UI thread and would deadlock under a lock.
	windowMu sync.Mutex

	// notifySeq makes each Notify call's notification identifier unique. macOS
	// rejects an addNotificationRequest with an empty identifier (its completion
	// handler errors and nothing is delivered), and a shared constant id would
	// make each new toast silently replace the previous one, so every call gets
	// its own.
	notifySeq atomic.Uint64

	// tray is the system-tray handle, stored so a tray rebuild can happen
	// immediately rather than waiting for refreshTrayLoop's next tick.
	tray atomic.Pointer[application.SystemTray]

	// pet is the desktop-pet window, nil while it is down. An auxiliary window
	// with no part in the main window's show/hide/revive machinery — see pet.go.
	pet atomic.Pointer[application.WebviewWindow]
	// petState is the pet's current animation state, published by setPetState
	// and read by the pointer loop, whose hit shapes depend on the pose.
	petState atomic.Pointer[string]

	// webWin is the auxiliary web page window used for "open in app" targets
	// (a music track's Bilibili page, for instance). It is independent of the
	// main window: closing it destroys it, and nothing revives it.
	webWin atomic.Pointer[application.WebviewWindow]

	settingsMu sync.Mutex
	settings   desktopSettings
	// geomTimer debounces the optional window-size write. Guarded by settingsMu.
	geomTimer *time.Timer
	// petGeomTimer debounces persistence of the pet's position — a drag shows up
	petGeomTimer *time.Timer
}

// Built-in window size for a first launch (no saved geometry yet).
const (
	defaultWindowWidth  = 1280
	defaultWindowHeight = 860
)

// Floor on the native window itself. Below this the CSS-level minimums inside
// the webview (sidebarWidth.ts's CENTER_MIN, PANEL_MIN) can't do their job —
// they only stop the resizable columns from squeezing the conversation
// column, not the OS window from shrinking out from under all of them. 704 =
// the rail-mode sidebar (64px, the width the sidebar collapses to below the
// 860px breakpoint) plus CENTER_MIN (640px, see sidebarWidth.ts) with the
// artifacts panel closed — the narrowest state the layout is ever meant to
// reach.
const (
	minWindowWidth  = 704
	minWindowHeight = 480
)

// defaultWindowSizeFor sizes a first launch against the primary screen's work
// area instead of a fixed 1280×860. On a small school laptop that fixed size is
// taller than the screen, which pushes the frameless titlebar buttons above the
// visible area and leaves them unreachable.
func defaultWindowSizeFor(app *application.App) (int, int) {
	const golden = 1.618
	const maxHeight = 980
	if app != nil && app.Screen != nil {
		if s := app.Screen.GetPrimary(); s != nil {
			if s.WorkArea.Width > 0 && s.WorkArea.Height > 0 {
				// Height drives the size, width follows the golden ratio, and both
				// are clamped inside the work area. That keeps the same proportions
				// on every panel instead of the wide "stretched" shape a percentage
				// of both axes produces on a widescreen display.
				h := int(float64(s.WorkArea.Height) * 0.88)
				if h > maxHeight {
					h = maxHeight
				}
				if h < minWindowHeight {
					h = minWindowHeight
				}
				w := int(float64(h) * golden)
				maxW := int(float64(s.WorkArea.Width) * 0.92)
				if w > maxW {
					w = maxW
					h = int(float64(w) / golden)
				}
				return clampToWorkArea(s, w, h)
			}
		}
	}
	return defaultWindowWidth, defaultWindowHeight
}

// clampToWorkArea keeps a remembered geometry inside the current screen. A
// window restored at 1920×1080 on a 1366×768 panel would otherwise open with
// its top edge (and the frameless controls) off screen.
func clampToWorkArea(s *application.Screen, width, height int) (int, int) {
	if s == nil || s.WorkArea.Width <= 0 || s.WorkArea.Height <= 0 {
		return width, height
	}
	maxW := int(float64(s.WorkArea.Width) * 0.95)
	maxH := int(float64(s.WorkArea.Height) * 0.95)
	if width > maxW {
		width = maxW
	}
	if height > maxH {
		height = maxH
	}
	// The floor must not win over a screen smaller than it: an oversized window
	// is exactly the off-screen case this function exists to prevent.
	if width < minWindowWidth && maxW >= minWindowWidth {
		width = minWindowWidth
	}
	if height < minWindowHeight && maxH >= minWindowHeight {
		height = minWindowHeight
	}
	return width, height
}

// desktopShellQuery marks the window's URL so the frontend can tell it is
// running inside the desktop-shell webview rather than an external browser
// pointed at the same hub. The hub reports native=true to every client (the
// NativeBridge is a server-wide capability), but only the shell webview should
// behave as "native" — use the OS file dialog, route notifications through the
// OS, inset the header past the traffic lights. An external browser on this
// machine keys off the absent marker and stays plain web. The frontend reads it
// from location.search (see VersionBadge.svelte).
const desktopShellQuery = "shell=octo-desktop"

// setURL records the hub's base URL; baseURL reads it ("" until set). Both are
// safe from any goroutine — see the url field.
func (b *nativeBridge) setURL(u string) { b.url.Store(u) }

func (b *nativeBridge) baseURL() string {
	if v := b.url.Load(); v != nil {
		return v.(string)
	}
	return ""
}

// shellURL builds the desktop-shell window URL for a frontend route hash,
// always carrying the desktopShellQuery marker. base is b.baseURL(), e.g.
// "http://127.0.0.1:8088". Fresh-window loads and SetURL navigations share it,
// so they produce the identical path+query and a route change stays a pure
// hashchange (no reload).
//
// gen stamps the window generation (b.windowGen): the page echoes it back on
// every heartbeat, which is what keeps a replaced window's evidence out of its
// successor's verdict. recovering marks a replacement window the shell created
// to repair a dead surface — it must skip the startup animation, whose
// sessionStorage marker a fresh webview has lost.
//
// The exact query string is contracted with the frontend reader isDesktopShell
// in web/src/lib/stores.ts — keep both sides in sync (TestShellURL pins the Go
// side).
func shellURL(base, hash string, gen uint64, recovering bool) string {
	u := base + "/?" + desktopShellQuery
	if gen > 0 {
		u += "&wgen=" + strconv.FormatUint(gen, 10)
	}
	if recovering {
		u += "&nosplash=1"
	}
	// The shell webview aligns its titlebar rows to the traffic lights, whose
	// position depends on the host's macOS version (26pt from the window top
	// on macOS 26 for this window style, 20px through macOS 15) — and it
	// needs that version at first paint: waiting for /api/version leaves the
	// rows un-inset under the lights for a second or two at startup. So the
	// version rides in the URL alongside the shell marker; the frontend seeds
	// macosMajor from it (web/src/lib/stores.ts) and re-confirms from
	// /api/version's os_version once that lands.
	if runtime.GOOS == "darwin" {
		if major, _, _ := strings.Cut(server.OSVersion(), "."); major != "" {
			u += "&macos=" + major
		}
	}
	if hash != "" {
		u += "#" + hash
	}
	return u
}

// rememberWindowGeometry stores the window's normal-state size when the user
// opted into remembering it. The window is read here, in the resize handler
// where it is guaranteed alive; maximised/fullscreen/minimised sizes are never
// recorded because they are not the restore size.
func (b *nativeBridge) rememberWindowGeometry(w *application.WebviewWindow) {
	b.settingsMu.Lock()
	enabled := b.settings.RememberWindowSize
	b.settingsMu.Unlock()
	if !enabled {
		return
	}
	maximised := w.IsMaximised()
	fullscreen := w.IsFullscreen()
	minimised := w.IsMinimised()
	width, height := w.Size()

	b.settingsMu.Lock()
	defer b.settingsMu.Unlock()
	if !maximised && !fullscreen && !minimised && width > 0 && height > 0 {
		b.settings.WindowWidth = width
		b.settings.WindowHeight = height
	}
	if b.geomTimer != nil {
		b.geomTimer.Stop()
	}
	b.geomTimer = time.AfterFunc(400*time.Millisecond, b.persistSettings)
}

// WindowSizeRemembered reports the opt-in window-size setting.
func (b *nativeBridge) WindowSizeRemembered() (bool, error) {
	b.settingsMu.Lock()
	defer b.settingsMu.Unlock()
	return b.settings.RememberWindowSize, nil
}

// SetWindowSizeRemembered enables or disables the remembered window size. When
// disabling, the stored geometry is dropped so re-enabling later cannot restore
// a stale size from a different monitor.
func (b *nativeBridge) SetWindowSizeRemembered(enable bool) error {
	// Window methods marshal to the UI thread, so read them BEFORE taking the
	// settings lock (never hold settingsMu across a window call).
	var seedW, seedH int
	if enable {
		if win := b.currentWindow(); win != nil && !win.IsMaximised() && !win.IsFullscreen() && !win.IsMinimised() {
			seedW, seedH = win.Size()
		}
	}
	b.settingsMu.Lock()
	b.settings.RememberWindowSize = enable
	if !enable {
		b.settings.WindowWidth = 0
		b.settings.WindowHeight = 0
	} else if seedW > 0 && seedH > 0 {
		// Seed the first restore point from the window that is on screen now.
		b.settings.WindowWidth, b.settings.WindowHeight = seedW, seedH
	}
	b.settingsMu.Unlock()
	b.persistSettings()
	return nil
}

// persistSettings writes the current settings to disk. It touches no window
// state, so it is safe to call from the debounce timer or the closing window.
func (b *nativeBridge) persistSettings() {
	b.settingsMu.Lock()
	snapshot := b.settings
	b.settingsMu.Unlock()
	_ = saveDesktopSettings(snapshot)
}

// currentWindow loads the window pointer under windowMu. Callers must not
// hold windowMu across any method on the returned window — those marshal to
// the UI thread and would deadlock under the lock. A liveness probe can still
// detach and close the window between the load and the call; that sliver is
// unavoidable without locking across UI-thread marshalling.
func (b *nativeBridge) currentWindow() *application.WebviewWindow {
	b.windowMu.Lock()
	defer b.windowMu.Unlock()
	return b.window
}

// PickFolder opens the OS directory-choose dialog and returns the chosen path.
// PromptForSingleSelection returns "" when the user cancels, which we surface
// as cancelled=true so the caller leaves the working dir untouched.
func (b *nativeBridge) PickFolder(_ context.Context, startDir string) (string, bool, error) {
	dlg := b.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true)
	// Attach to the window so it opens as a sheet. A detached panel (Wails'
	// beginWithCompletionHandler path when no window is set) stops responding
	// to its buttons after the user switches away from the app and back.
	if win := b.currentWindow(); win != nil {
		dlg.AttachToWindow(win)
	}
	if startDir != "" {
		dlg.SetDirectory(startDir)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil {
		return "", false, err
	}
	if path == "" {
		return "", true, nil
	}
	return path, false, nil
}

// PickFile opens the OS file-choose dialog and returns the chosen path,
// cancelled when dismissed.
func (b *nativeBridge) PickFile(_ context.Context, startDir string) (string, bool, error) {
	dlg := b.app.Dialog.OpenFile().
		CanChooseFiles(true).
		CanChooseDirectories(false)
	if win := b.currentWindow(); win != nil { // sheet, not a detached panel — see PickFolder.
		dlg.AttachToWindow(win)
	}
	if startDir != "" {
		dlg.SetDirectory(startDir)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil {
		return "", false, err
	}
	if path == "" {
		return "", true, nil
	}
	return path, false, nil
}

// SaveFile shows the OS save dialog seeded with defaultName, writes content to
// the chosen path, and returns it. cancelled when dismissed. This is how the
// artifact "Download" action lands a file on disk in the desktop shell — the
// octo-served page has no webview download delegate, so an in-page blob
// download does nothing.
func (b *nativeBridge) SaveFile(_ context.Context, defaultName, content string) (string, bool, error) {
	dlg := b.app.Dialog.SaveFile().CanCreateDirectories(true)
	if win := b.currentWindow(); win != nil { // sheet, not a detached panel — see PickFolder.
		dlg.AttachToWindow(win)
	}
	if defaultName != "" {
		dlg.SetFilename(defaultName)
	}
	path, err := dlg.PromptForSingleSelection()
	if err != nil {
		return "", false, err
	}
	if path == "" {
		return "", true, nil
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", false, err
	}
	return path, false, nil
}

// Print opens the OS print dialog for the window's current content — how the
// transcript's PDF export lands a file, since the shell can't be relied on to
// honour an in-page window.print(). Wails prints natively on macOS and forwards
// to window.print() on Windows and Linux.
//
// Non-blocking: on macOS the print panel runs as a window sheet, so this
// returns while it is still open and the page must keep its print layout up.
// No-op before the window exists.
func (b *nativeBridge) Print() error {
	win := b.currentWindow()
	if win == nil {
		return nil
	}
	return win.Print()
}

// Notify raises an OS-native notification. No-op when the notifications service
// isn't available (an unbundled dev binary — the service needs a bundle id).
// Best-effort by contract: a delivery failure (e.g. permission not yet granted)
// is swallowed.
func (b *nativeBridge) Notify(title, body string) {
	if b.notifier == nil {
		return
	}
	_ = b.notifier.SendNotification(notifications.NotificationOptions{
		ID:    fmt.Sprintf("octo-notify-%d", b.notifySeq.Add(1)),
		Title: title,
		Body:  body,
	})
}

// NotifySession raises an OS-native notification that, when clicked, brings the
// user to the given session. The session ID travels in the notification's Data
// payload and is echoed back as UserInfo in the platform response handler.
//
// The notification ID is deterministic per session, not the shared sequence:
// a repeat notification for the same session replaces the previous one instead
// of stacking in the notification center, and DismissSessionNotification can
// address it later once the user has seen the session.
func (b *nativeBridge) NotifySession(title, body, sessionID string) {
	if b.notifier == nil {
		return
	}
	_ = b.notifier.SendNotification(notifications.NotificationOptions{
		ID:    sessionNotificationID(sessionID),
		Title: title,
		Body:  body,
		Data: map[string]any{
			"session_id": sessionID,
		},
	})
}

func sessionNotificationID(sessionID string) string {
	return "octo-notify-session-" + sessionID
}

// DismissSessionNotification retracts the delivered (and any pending)
// notification for a session — the user has opened the session in the app, so
// the OS notification has done its job. Best-effort like NotifySession: on
// Windows RemoveDeliveredNotification is a platform stub (wintoast cannot
// retract from the Action Center), so dismissal is a no-op there.
func (b *nativeBridge) DismissSessionNotification(sessionID string) {
	if b.notifier == nil {
		return
	}
	id := sessionNotificationID(sessionID)
	_ = b.notifier.RemovePendingNotification(id)
	_ = b.notifier.RemoveDeliveredNotification(id)
}

// requestNotificationAuthorization asks the OS for permission to post
// notifications, without which every Notify call silently no-ops. macOS
// requires this at runtime: UNUserNotificationCenter drops delivery (reporting
// no error) until the user has granted authorization, so the first call raises
// the system permission prompt and blocks until they answer — run it off the UI
// thread. Windows/Linux grant immediately. No-op without a notifier.
func (b *nativeBridge) requestNotificationAuthorization() {
	if b.notifier == nil {
		return
	}
	_, _ = b.notifier.RequestNotificationAuthorization()
}

// refreshTray rebuilds and re-publishes the tray menu right now, so a state
// change (e.g. the pet appearing) shows without waiting for refreshTrayLoop's
// next tick. No-op until the tray handle has been stored. SetMenu marshals to
// the UI thread, so it's safe to call from another goroutine.
func (b *nativeBridge) refreshTray() {
	if t := b.tray.Load(); t != nil {
		t.SetMenu(buildTrayMenu(b.app, b))
	}
}

// AutostartEnabled reports whether the app is registered to launch at login.
func (b *nativeBridge) AutostartEnabled() (bool, error) {
	st, err := b.app.Autostart.Status()
	if err != nil {
		return false, err
	}
	return st.Enabled, nil
}

// SetAutostart registers or unregisters the app from launch-at-login.
func (b *nativeBridge) SetAutostart(enable bool) error {
	if enable {
		return b.app.Autostart.Enable()
	}
	return b.app.Autostart.Disable()
}

// ToggleMaximise maximises or restores the window (the double-click-titlebar
// zoom the frontend can't trigger itself). No-op before the window exists.
func (b *nativeBridge) ToggleMaximise() {
	if win := b.currentWindow(); win != nil {
		win.ToggleMaximise()
	}
}

// Minimise minimises the window to the taskbar/dock. No-op before the window exists.
func (b *nativeBridge) Minimise() {
	if win := b.currentWindow(); win != nil {
		win.Minimise()
	}
}

// Close closes the window (sends WindowClosing; the close hook then hides the
// window when the hub keeps running in the tray, otherwise it is destroyed and
// the app's ShouldQuit decides whether the process terminates). No-op before
// the window exists.
func (b *nativeBridge) Close() {
	if win := b.currentWindow(); win != nil {
		win.Close()
	}
}

// WindowState reports whether the window is currently maximised. Returns false
// before the window exists.
func (b *nativeBridge) WindowState() bool {
	win := b.currentWindow()
	if win == nil {
		return false
	}
	return win.IsMaximised()
}

// showWindow brings the hub window to the foreground on the current view.
func (b *nativeBridge) showWindow() { b.showWindowAt("") }

// openSettings brings the window up and opens the Settings modal (tray
// "Settings"). The frontend maps the "settings" hash route to the modal.
func (b *nativeBridge) openSettings() { b.showWindowAt("settings") }

// openNewSession brings the window up and starts a new session (tray
// "New Session" / a keyboard-⌘N-equivalent from the shell side). The frontend
// maps the "new" hash route to createNewSession(), the same action the in-app
// "New Session" button and Cmd/Ctrl+N trigger.
func (b *nativeBridge) openNewSession() { b.showWindowAt("new") }

// showWindowAt brings the hub window to the foreground — un-hiding the one a
// close put in the tray (KeepRunningInBackground) or re-creating it if it was
// destroyed — and navigates to the given frontend hash route (empty = leave it
// where it is). The frontend routes on location.hash, so a fresh window loads
// straight into the view and an existing one navigates via a hashchange — no
// full reload.
func (b *nativeBridge) showWindowAt(hash string) { b.showWindowAtRecovering(hash, false) }

// showWindowAtRecovering is showWindowAt's repair variant. recovering marks the
// window as a replacement created to fix a dead surface, which skips the
// startup animation: a fresh webview has an empty sessionStorage, so the splash
// would replay and wait for the user's clicks on what is supposed to be an
// invisible repair. It returns the show it performed (window, generation, show
// epoch, moment) so the caller can judge exactly this show, plus whether the
// window was created here.
func (b *nativeBridge) showWindowAtRecovering(hash string, recovering bool) (show windowShow, created bool) {
	// Snapshot the pointer once: the frame probe's goroutine can clear it
	// concurrently, and a lock-free re-read mid-function could see that nil and
	// panic. Everything below works off win, then publishes it back.
	win := b.currentWindow()
	created = false
	gen := b.windowGen.Load()
	if win == nil {
		if b.app == nil || b.baseURL() == "" {
			return windowShow{}, false // not bound yet
		}
		// Only one goroutine builds the window. A loser re-reads the pointer:
		// if the winner has already published one it just shows that, otherwise
		// it leaves the work to the winner, which shows the window itself.
		if !b.creating.CompareAndSwap(false, true) {
			win = b.currentWindow()
			if win == nil {
				return windowShow{}, false
			}
			gen = b.windowGen.Load()
		} else {
			defer b.creating.Store(false)
			created = true
			// Bumped before the window exists, so a show racing this creation
			// cannot read the old generation for the new window.
			gen = b.windowGen.Add(1)
		}
	}
	// The marker rides on every navigation the shell performs (fresh window and
	// SetURL alike) so nativeShell stays true across reloads and route changes.
	// A recovery marker belongs to the WINDOW, not to this one call: navigating a
	// repair window to a route must keep the identical query string, or Chromium
	// would treat it as a full page load (replaying the startup flow) instead of
	// a hashchange.
	rec := recovering
	if !created {
		rec = b.windowRecovering.Load()
	}
	target := shellURL(b.baseURL(), hash, gen, rec)
	if created {
		// Size to the current screen by default. If the user opted into
		// remembering the window size, restore the last windowed geometry —
		// clamped to this screen so a size from a bigger monitor cannot open
		// partly off screen.
		b.settingsMu.Lock()
		remember := b.settings.RememberWindowSize
		width, height := b.settings.WindowWidth, b.settings.WindowHeight
		b.settingsMu.Unlock()
		if !remember || width <= 0 || height <= 0 {
			width, height = defaultWindowSizeFor(b.app)
		} else if s := b.app.Screen.GetPrimary(); s != nil {
			width, height = clampToWorkArea(s, width, height)
		}
		w := b.app.Window.NewWithOptions(application.WebviewWindowOptions{
			Title:      brand.Name,
			Width:      width,
			Height:     height,
			MinWidth:   minWindowWidth,
			MinHeight:  minWindowHeight,
			StartState: application.WindowStateNormal,
			URL:        target,
			// Mac keeps its native title bar (hidden, inset traffic lights)
			// instead of Frameless, so the real NSWindow buttons — and their
			// native hover/zoom/tiling-menu behaviour — render for free.
			// InvisibleTitleBarHeight is deliberately left unset: that hack
			// natively swallows every left-mouse-down in its strip (including
			// double-clicks) before the DOM ever sees them, which broke
			// double-click-to-zoom the first time a native title bar was
			// tried. Window dragging instead goes through the same JS gesture
			// detection (framelessDrag.ts) Windows/Linux use — it isn't
			// mac-exclusive, so double-clicks reach the DOM normally there.
			// Windows/Linux stay Frameless with the frontend's own controls.
			Frameless: runtime.GOOS != "darwin",
			Mac: application.MacWindow{
				TitleBar: application.MacTitleBarHiddenInset,
			},
		})
		if w == nil {
			// The revive path reads a nil return as "the replacement was never
			// created"; without this guard the show path below would nil-deref.
			slog.Error("window create: NewWithOptions returned nil")
			return windowShow{}, false
		}
		// Closing while the hub keeps running in the tray hides the window
		// instead of destroying it, so the next show is instant: destroying
		// meant every reopen paid for a new WebContent process, a cold parse of
		// the bundle and the full boot sequence (auth, config, session list,
		// route restore). A hook, not a listener: Wails runs hooks synchronously
		// before its own WindowClosing listener (the one that destroys the
		// window) and skips every listener once the event is cancelled —
		// including ours below — whereas listeners run concurrently and could
		// not reliably veto the destroy. Every reason the window must really
		// go away passes straight through: a quit in progress (allowQuit,
		// updateRestart) and a revive discarding a detached corpse (b.window
		// no longer points here). A fullscreen window also takes the old
		// destroy path: ordering out a fullscreen NSWindow is a known AppKit
		// trap (an empty Space left behind, a confused re-show) — exactly the
		// blank-window class this shell has fought before. Liveness is
		// otherwise unaffected — a hidden window that lost its renderer is
		// reloaded by the terminate handler below, and the next show still
		// runs probeAfterShow.
		w.RegisterHook(events.Common.WindowClosing, func(ev *application.WindowEvent) {
			if !closeShouldHide(b.currentWindow() == w, b.allowQuit.Load()) {
				return
			}
			if w.IsFullscreen() {
				return
			}
			ev.Cancel()
			b.hidden.Store(true)
			w.Hide()
		})
		// Forget the window when it really closes so a later Show re-creates one;
		// the app itself stays alive via ApplicationShouldTerminateAfterLastWindowClosed.
		// Flush settings (the pet position and background-running flag); the window
		// size is not part of them.
		w.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
			b.persistSettings()
			// Guarded: when a revive replaced this window, b.window already
			// points at the successor and must survive the old one's close.
			b.windowMu.Lock()
			replaced := b.window != w
			if !replaced {
				b.window = nil
			}
			b.windowMu.Unlock()
			// Windows only: the framework's own last-window-close quit is
			// suppressed (see DisableQuitOnLastWindowClosed in main.go), so a
			// user who opted out of background running needs the quit performed
			// here. Never for a revive's discarded window — that close is the
			// shell repairing itself, not the user leaving.
			if !replaced && closeShouldQuit(runtime.GOOS, b.allowQuit.Load()) {
				b.app.Quit()
			}
		})
		// Capture the windowed size when the user opted into remembering it.
		w.OnWindowEvent(events.Common.WindowDidResize, func(*application.WindowEvent) {
			b.rememberWindowGeometry(w)
		})
		// macOS kills WKWebView's WebContent process under memory pressure,
		// leaving a permanently blank window — nothing reloads it on its own.
		// Navigate back to the hub root to revive the page (SetURL for the
		// same reason as below: the page is octo-served, so the Wails runtime
		// and ExecJS are unavailable). Windows' equivalent (WebView2
		// ProcessFailed) isn't reachable through Wails — prevention lives in
		// the browser flags set in main.go instead. The b.window guard skips
		// a terminate that races window close: Wails' SetURL has no
		// isDestroyed check, so it could otherwise touch a freed NSWindow.
		if runtime.GOOS == "darwin" {
			w.OnWindowEvent(events.Mac.WebViewWebContentProcessDidTerminate, func(*application.WindowEvent) {
				if b.currentWindow() != w {
					return
				}
				w.SetURL(shellURL(b.baseURL(), "", b.windowGen.Load(), false))
			})
		}
		win = w
		b.windowMu.Lock()
		b.window = w
		b.windowMu.Unlock()
		// The recovery marker belongs to this window for its whole life, so a
		// later route navigation keeps the same query (hashchange, not a reload).
		b.windowRecovering.Store(recovering)
		// A window can go black while it is simply sitting there, with no show
		// to probe after; the watchdog is what repairs that case.
		b.watchBlackWindow()
	} else {
		// Re-validate the snapshot before touching the window: a liveness
		// probe may have detached and closed it meanwhile (its revive path
		// brings up the replacement itself, so there is nothing to do here).
		// SetURL on a destroyed window touches a freed NSWindow on macOS — the
		// hazard the terminate handler in the create path guards against. The
		// check cannot close the race entirely — the corpse is closed outside
		// windowMu, and holding the lock across a window method would deadlock
		// on the UI thread — but it shrinks it to the sliver between this
		// check and the first method call.
		if b.currentWindow() != win {
			return windowShow{}, false
		}
		if hash != "" {
			// Already open — navigate to the route. ExecJS can't be used here:
			// the page is served by octo's own server, not Wails' asset server,
			// so the Wails runtime never loads and ExecJS stays queued forever.
			// SetURL is a native navigation that doesn't depend on it.
			win.SetURL(target)
		}
	}
	// Capture whether this show is a tray restore before clearing the flag: a
	// hidden WebView2 is exactly the case whose compositor surface may be gone.
	wasHidden := b.hidden.Load()
	// Diagnostics for the tray-restore black window: record the window state
	// the shell is restoring FROM (hidden/minimised/maximised, visible flag,
	// size) and the time the UI-thread show calls cost. Without this the
	// restore path leaves no evidence at all when a window comes back black.
	minimisedBefore := win.IsMinimised()
	maximisedBefore := win.IsMaximised()
	visibleBefore := win.IsVisible()
	widthBefore, heightBefore := win.Size()
	// Cleared before Show so the probe below judges a window the user asked for.
	b.hidden.Store(false)
	showStart := time.Now()
	win.Show()
	// Only un-minimise here. Wails' Restore() also un-maximises (and exits
	// fullscreen), so calling it unconditionally on every show/reopen — e.g.
	// clicking the dock icon to return to a maximised window — would shrink the
	// window back to its launch size. Guard on IsMinimised so a visible
	// maximised/fullscreen window keeps its size.
	if win.IsMinimised() {
		win.Restore()
	}
	win.Focus()
	b.lastShownAt.Store(showStart.UnixNano())
	epoch := b.showEpoch.Add(1)
	show = windowShow{win: win, gen: gen, epoch: epoch, shownAt: showStart}
	showCost := time.Since(showStart)
	slog.Info("window show",
		"created", created,
		"recovering", rec,
		"gen", gen,
		"epoch", epoch,
		"was_hidden", wasHidden,
		"visible_before", visibleBefore,
		"minimised_before", minimisedBefore,
		"maximised_before", maximisedBefore,
		"size_before", fmt.Sprintf("%dx%d", widthBefore, heightBefore),
		"ui_cost_ms", showCost.Milliseconds(),
	)
	// A restored WebView2 can come back with a valid page and a dead compositor
	// surface (the black-window report). Nudge it once the window is actually
	// visible so the surface is rebuilt before the heartbeat watchdog has to
	// consider the heavier revive. Only on an existing window: a fresh one has
	// no surface to repair yet and its first paint is on the way.
	if !created && wasHidden {
		time.AfterFunc(60*time.Millisecond, func() { b.nudgeRepaint(win) })
	}
	// Judged for a fresh window too: a replacement has to prove it painted (the
	// old code closed the corpse and called the job done without ever checking),
	// and a window that never loads must be revived, not left as an empty shell.
	b.probeAfterShow(show, created)
	return show, created
}

// Repaint nudges every visible window's surface. The frontend calls this over
// /api/native/repaint when it becomes visible again; the heartbeat probe calls
// nudgeRepaint directly for the window it is judging. All windows are covered
// because the desktop shell stacks several independent WebViews (main, pet,
// in-app browser), and a surface that went stale in the background must not
// leave any of them black.
func (b *nativeBridge) Repaint() {
	if b.app == nil {
		return
	}
	for _, w := range b.app.Window.GetAll() {
		if ww, ok := w.(*application.WebviewWindow); ok && ww != nil {
			b.nudgeRepaint(ww)
		}
	}
}

// nudgeRepaint forces WebView2 to rebuild its compositor surface by changing
// the window size by one pixel and restoring it on the next frame. A same-size
// SetSize is a no-op at the Win32 level, which is why the +1 exists.
//
// One nudge per window at a time: the shell's post-show nudge and the page's
// visibilitychange nudge used to run their +1/restore pairs over each other,
// each restoring a size the other had already changed. And every restore
// re-checks reality first — the user may have resized, minimised or replaced the
// window in the meantime, in which case the captured size is stale and must not
// be written back.
func (b *nativeBridge) nudgeRepaint(w *application.WebviewWindow) {
	if w == nil {
		return
	}
	if w.IsMinimised() || !w.IsVisible() {
		// A minimised or hidden window has no surface to rebuild; the restore
		// path re-shows it. Logged because a nudge that never ran is otherwise
		// indistinguishable from a nudge that ran and failed.
		slog.Debug("nudge repaint skipped",
			"minimised", w.IsMinimised(), "visible", w.IsVisible())
		return
	}
	if w.IsMaximised() {
		// SetSize on a maximised window rewrites its restore geometry (and can
		// drop it out of the maximised state); the post-show probe is the
		// recovery path for that case.
		slog.Debug("nudge repaint skipped: maximised")
		return
	}
	if !b.beginNudge(w) {
		slog.Debug("nudge repaint skipped: one already in flight for this window")
		return
	}
	width, height := w.Size()
	if width <= 0 || height <= 0 {
		b.endNudge(w)
		slog.Debug("nudge repaint skipped: empty size", "size", fmt.Sprintf("%dx%d", width, height))
		return
	}
	gen := b.windowGen.Load()
	slog.Debug("nudge repaint", "size", fmt.Sprintf("%dx%d", width, height), "gen", gen)
	w.SetSize(width, height+1)

	// Restore in several tries, never in one. Wails dispatches SetSize to the UI
	// thread, and right after a tray restore that pump is busy rebuilding the
	// WebView2 surface, so the first read-back can still see the OLD height and
	// skip the restore. That is exactly how every tray cycle used to leave the
	// window 1px taller (observed 915→916→917→918 across three cycles).
	//
	// The tries run in ONE goroutine, in order, and the slot is released only
	// when it exits: independent timers could overlap, and "the 500ms one is last"
	// is an assumption about scheduler timing, not a guarantee. Every attempt
	// re-reads the facts the restore depends on — a window that was minimised,
	// maximised, hidden, resized by the user, or replaced by a new generation must
	// keep its current size, and a detached window is owned by nobody.
	go func() {
		defer b.endNudge(w)
		start := time.Now()
		for _, delay := range []time.Duration{32 * time.Millisecond, 150 * time.Millisecond, 500 * time.Millisecond} {
			if wait := delay - time.Since(start); wait > 0 {
				time.Sleep(wait)
			}
			if !b.nudgeRestoreAllowed(w, gen) {
				slog.Debug("nudge restore skipped: window state changed")
				return
			}
			if cw, ch := w.Size(); cw == width && ch >= height+1 && ch <= height+2 {
				w.SetSize(width, height)
				return
			}
		}
	}()
}

// beginNudge claims the per-window nudge slot, reporting false when one is
// already in flight for that window.
func (b *nativeBridge) beginNudge(w *application.WebviewWindow) bool {
	b.nudgesMu.Lock()
	defer b.nudgesMu.Unlock()
	if b.nudges == nil {
		b.nudges = make(map[*application.WebviewWindow]bool)
	}
	if b.nudges[w] {
		return false
	}
	b.nudges[w] = true
	return true
}

// endNudge releases the per-window nudge slot.
func (b *nativeBridge) endNudge(w *application.WebviewWindow) {
	b.nudgesMu.Lock()
	defer b.nudgesMu.Unlock()
	delete(b.nudges, w)
}

// nudgeRestoreAllowed reports whether a delayed size restore still targets the
// state it was captured in: the same window (and, for the main window, the same
// generation) is still on screen, normal-sized and not minimised. The pointer
// alone does not prove the window the user sees is the one this nudge belongs to
// — a replaced window keeps its pointer while something else takes the desktop.
func (b *nativeBridge) nudgeRestoreAllowed(w *application.WebviewWindow, gen uint64) bool {
	if w.IsMinimised() || !w.IsVisible() || w.IsMaximised() {
		return false
	}
	return b.nudgeWindowOwned(w, gen)
}

// nudgeWindowOwned reports whether w is still a window the shell manages: the
// current main window of that generation, or one of the auxiliary windows (pet,
// in-app browser). A detached/replaced window is owned by nobody, so its stale
// restore callbacks must stand down.
func (b *nativeBridge) nudgeWindowOwned(w *application.WebviewWindow, gen uint64) bool {
	if b.currentWindow() == w {
		return b.windowGen.Load() == gen
	}
	return b.pet.Load() == w || b.webWin.Load() == w
}

// beatEvidence is one liveness sample: when the page reported it and which
// window generation produced it. The generation keeps a replaced window's
// beats and frames out of its successor's verdict.
type beatEvidence struct {
	gen uint64

	at int64 // unix nanos
}

// noteEvidence stores a sample unless the destination already holds newer
// evidence of the same generation, or evidence of a newer generation. A stale
// report (a focus beat whose rAF has not ticked yet, clock skew, a hostile
// local caller) must never erase newer evidence.
func noteEvidence(dst *atomic.Pointer[beatEvidence], gen uint64, at int64) {
	for {
		prev := dst.Load()
		if prev != nil && (gen < prev.gen || (gen == prev.gen && at <= prev.at)) {
			return
		}
		if dst.CompareAndSwap(prev, &beatEvidence{gen: gen, at: at}) {
			return
		}
	}
}

// evidenceAfter reports whether dst holds a sample of gen that landed after
// since (strictly — a sample from the same clock tick predates the show).
func evidenceAfter(dst *atomic.Pointer[beatEvidence], gen uint64, since time.Time) bool {
	ev := dst.Load()
	return ev != nil && ev.gen == gen && ev.at > since.UnixNano()
}

// evidenceAge reports how long ago dst's sample of gen landed, or -1 when that
// generation never produced one.
func evidenceAge(dst *atomic.Pointer[beatEvidence], gen uint64, now time.Time) time.Duration {
	ev := dst.Load()
	if ev == nil || ev.gen != gen {
		return -1
	}
	return now.Sub(time.Unix(0, ev.at))
}

// nativeWindowState is the native shell's own view of a window. It is the fact
// the page cannot report: document.hidden describes Chromium's occlusion model,
// not whether the OS window is on screen.
type nativeWindowState struct {
	visible   bool
	minimised bool
	focused   bool
}

// statesWindow reports whether the native shell currently presents the window.
func (s nativeWindowState) statesWindow() bool { return s.visible && !s.minimised }

// nativeState reads the window's native facts, or the test seam's substitute.
func (b *nativeBridge) nativeState(w *application.WebviewWindow) nativeWindowState {
	if b.testNativeState != nil {
		return b.testNativeState(w)
	}
	if w == nil {
		return nativeWindowState{}
	}
	return nativeWindowState{visible: w.IsVisible(), minimised: w.IsMinimised(), focused: w.IsFocused()}
}

// beatState is a whole heartbeat as received: which generation sent it, when,
// and what it claimed about visibility, focus and the age of its last frame.
// Current visibility is read from the newest of these — never from a historical
// maximum of hidden timestamps, which used to excuse a stalled window forever
// because it had been hidden (or painted once) at some earlier point.
type beatState struct {
	gen      uint64
	at       int64 // unix nanos
	hidden   bool
	focused  bool
	frameAge time.Duration // < 0: the page has never observed a frame
}

// windowShow identifies one show of one window: what was shown, its generation,
// the show epoch (so evidence from an earlier show cannot vouch for a later one),
// and the immutable moment it happened. A probe judges against this, never against
// a global "last shown" that a second show would have overwritten.
type windowShow struct {
	win     *application.WebviewWindow
	gen     uint64
	epoch   uint64
	shownAt time.Time
}

// probeClaim is one window show's acceptance task. Ownership is per show, and a
// superseded claim learns about it through cancelled — releasing the slot is
// keyed on pointer identity, so a finishing task can never clear its successor's
// ownership.
type probeClaim struct {
	show      windowShow
	firstShow bool
	cancelled atomic.Bool
}

// claimProbe takes ownership of judging this show. It returns nil when this exact
// show already has a running task (nothing to add), and supersedes a task that
// belongs to an earlier show or another generation — that task then stops acting
// instead of swallowing the new window's acceptance, which is what a single
// global in-flight flag used to do.
func (b *nativeBridge) claimProbe(show windowShow, firstShow bool) *probeClaim {
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	if cur := b.probeOwner; cur != nil {
		if cur.show == show {
			return nil
		}
		cur.cancelled.Store(true)
	}
	c := &probeClaim{show: show, firstShow: firstShow}
	b.probeOwner = c
	return c
}

// releaseProbe frees the ownership slot if this task still holds it.
func (b *nativeBridge) releaseProbe(c *probeClaim) {
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	if b.probeOwner == c {
		b.probeOwner = nil
	}
}

// probeActive reports whether this task still owns the verdict. A superseded task
// must not detach or replace anything.
func (b *nativeBridge) probeActive(c *probeClaim) bool { return !c.cancelled.Load() }

// probeBusy reports whether any acceptance task is running (test/diagnostic use).
func (b *nativeBridge) probeBusy() bool {
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	return b.probeOwner != nil
}

// Webview liveness timings. Every verdict is reached from evidence produced
// AFTER a show, never from how long the page was quiet before one: a page has
// many legitimate reasons to go silent in the background (system sleep freezes
// it wholesale, Chromium throttles a long-hidden page's timers to ~1/minute)
// and destroying a healthy window is far worse than a few more seconds of
// black. probeDelay therefore only has to outlast two scheduled beats, so a
// page that came back has certainly reported in.
const (
	heartbeatInterval   = 5 * time.Second // matches BEAT_MS in web/src/lib/nativeHeartbeat.ts
	frameProbeDelay     = 3 * heartbeatInterval
	reviveCooldown      = 90 * time.Second
	maxReportedFrameAge = 10 * time.Minute // clamp: a bad/hostile beat must not move lastFrame far
	// firstFrameTimeout is how long a freshly created window gets to produce its
	// first frame. A cold WebView2 start has to load the page before it can
	// beat, so the window is not judged on the restore probe's much shorter
	// timer; a window that still has not painted by then is the failure the
	// replacement itself has to prove away.
	firstFrameTimeout = 30 * time.Second
	// hiddenMismatchGrace is how long a "native window up, page still hidden"
	// state may persist before it is treated as a lost surface. A restore can
	// legitimately lag one visibility beat behind; a surface that never comes
	// back is the blank-shell case this whole mechanism exists for.
	hiddenMismatchGrace = 2 * heartbeatInterval
	// maxConsecutiveRevives bounds a failing repair loop: after this many
	// replacements in a row without a single frame, the shell stops rebuilding and
	// says so, instead of cycling windows every cooldown forever.
	maxConsecutiveRevives = 3
)

// closeShouldQuit reports whether closing the window must terminate the app.
// Only Windows needs this: mac routes last-window-close through
// ApplicationShouldTerminateAfterLastWindowClosed and Linux's
// unregisterWindow consults ShouldQuit, but the Windows backend's own quit is
// suppressed (DisableQuitOnLastWindowClosed) because it fired unconditionally
// — killing a hub the user wanted kept alive. allowQuit is false exactly when
// the user has KeepRunningInBackground on, so closing hides to the tray.
func closeShouldQuit(goos string, allowQuit bool) bool {
	return goos == "windows" && allowQuit
}

// trayClickOpensWindow reports whether a left click on the tray icon should
// bring the window up.
//
// Windows only, and the platform's own convention rather than a preference:
// the menu is on right-click there, so left-click is free and is what every
// tray-resident app opens its window with. Without it a window closed to the
// tray can only be reached through the menu's "Show Octo".
//
// Not macOS: the status item's left click IS how its menu opens, so taking it
// would leave the menu unreachable. Not Linux either, though for a subtler
// reason — its tray runs the click handler when the MENU opens as well, so
// right-clicking to reach the menu would raise the window as a side effect.
func trayClickOpensWindow(goos string) bool {
	return goos == "windows"
}

// closeShouldHide reports whether a WindowClosing should be turned into a hide.
// Only the live window (current) qualifies — a detached corpse a revive is
// discarding must really close — and only while the app is staying alive:
// allowQuit means the close is meant to end the app (or requestQuit already
// decided so). No flag is needed for an ordinary quit:
// Wails' shutdown nils its window map before the closes it issues are
// dispatched, so those never reach the hook.
func closeShouldHide(current, allowQuit bool) bool {
	return current && !allowQuit
}

// reviveAllowed rate-limits automatic window re-creation so a page that is
// broken for a persistent reason (server wedged, port hijacked) can't put the
// shell into a destroy/create loop.
func (b *nativeBridge) reviveAllowed(now time.Time) bool {
	last := b.lastRevive.Load()
	return last == 0 || now.Sub(time.Unix(0, last)) > reviveCooldown
}

// pageVerdict is what the evidence collected after a show says about the page.
type pageVerdict int

const (
	// pageHealthy: it painted, or it reported itself hidden while the native
	// window is not on screen either (so it owes no frames).
	pageHealthy pageVerdict = iota
	// pageBlack: it beats while claiming to be visible but has never painted
	// since the show — the black-window signature. Unambiguous, act at once.
	pageBlack
	// pageHiddenMismatch: the native shell shows the window, but the page still
	// reports itself hidden. That is the state a restore leaves behind when the
	// WebView surface never came back with the window: the user stares at an
	// empty shell while both the old probe and the watchdog called it healthy.
	// Suspicious rather than instantly fatal — a restore can lag one visibility
	// beat — so the probe re-checks after a grace period before reviving.
	pageHiddenMismatch
	// pageSilent: no beat at all. Usually a dead renderer, but a wedged hub or
	// a main thread stuck on a huge render looks identical from here, and both
	// of those recover on their own — so this verdict earns a second look
	// before the window is destroyed.
	pageSilent
)

// verdictLabel names a verdict for logs.
func verdictLabel(v pageVerdict) string {
	switch v {
	case pageHealthy:
		return "healthy"
	case pageBlack:
		return "black"
	case pageHiddenMismatch:
		return "hidden_mismatch"
	default:
		return "silent"
	}
}

// evidenceAttrs renders the heartbeat evidence of one window generation relative
// to shownAt for logs. A negative age means the event landed AFTER the show
// (healthy evidence); a positive age means it predates it (stale), and -1 means
// this generation never produced it.
func (b *nativeBridge) evidenceAttrs(gen uint64, shownAt time.Time) []any {
	age := func(v *atomic.Pointer[beatEvidence]) int64 {
		ev := v.Load()
		if ev == nil || ev.gen != gen {
			return -1
		}
		return shownAt.Sub(time.Unix(0, ev.at)).Milliseconds()
	}
	attrs := []any{
		"gen", gen,
		"beat_age_ms", age(&b.lastBeat),
		"frame_age_ms", age(&b.lastFrame),
		"hidden_beat_age_ms", age(&b.lastHiddenBeat),
		"focus_beat_age_ms", age(&b.lastFocusBeat),
	}
	// A page that cannot state its generation is diagnostics only; surfacing it
	// here is how a stale/older build gets spotted instead of silently ignored.
	if u := b.lastUnknownBeat.Load(); u != nil {
		attrs = append(attrs, "unknown_gen_beat_age_ms", shownAt.Sub(time.Unix(0, u.at)).Milliseconds())
	}
	if st := b.lastState.Load(); st != nil && st.gen == gen {
		attrs = append(attrs, "latest_hidden", st.hidden, "latest_focused", st.focused,
			"latest_frame_age_ms", st.frameAge.Milliseconds())
	}
	return attrs
}

// judgePage reads the post-show evidence of one window generation. Nothing
// before shownAt counts: a page has ordinary reasons to be silent in the
// background (system sleep freezes it, Chromium throttles a long-hidden page's
// timers), and pre-show silence must never cost a healthy window. Evidence from
// another generation is ignored entirely — a replaced window keeps beating while
// its successor loads.
//
// nativeVisible is the shell's own view of the window. It is what separates
// "hidden because minimised/occluded" (legitimate, owes no frames) from "hidden
// while the shell shows it" (the restored-but-blank failure).
func (b *nativeBridge) judgePage(shownAt time.Time, gen uint64, nativeVisible bool) pageVerdict {
	if evidenceAfter(&b.lastFrame, gen, shownAt) {
		return pageHealthy
	}
	if evidenceAfter(&b.lastHiddenBeat, gen, shownAt) {
		if !nativeVisible {
			// The page owes no frames and the native window agrees it is not on
			// screen: ordinary minimise/occlude, never a rebuild.
			return pageHealthy
		}
		return pageHiddenMismatch
	}
	if evidenceAfter(&b.lastBeat, gen, shownAt) {
		return pageBlack
	}
	return pageSilent
}

// detachStalled detaches w when it is still the current window and a revive is
// off cooldown. Identity-keyed so a probe that slept through the user closing
// the window — or through another revive — leaves the successor alone. The
// caller closes the returned window; detaching first is what lets the
// replacement survive the old window's WindowClosing handler.
func (b *nativeBridge) detachStalled(w *application.WebviewWindow, now time.Time) *application.WebviewWindow {
	b.windowMu.Lock()
	defer b.windowMu.Unlock()
	if b.window != w || !b.reviveAllowed(now) {
		return nil
	}
	b.lastRevive.Store(now.UnixNano())
	b.window = nil
	return w
}

// probeAfterShow schedules the liveness verdict for one window show. Two failure
// modes a Show can't fix by itself: a renderer that died (no beats at all) and a
// compositor that died while JS kept running (beats, no frames — WebView2 across
// sleep/wake). A window that never painted at all — including a freshly created
// replacement — counts as the second. The window is replaced rather than reloaded
// because a broken WebView2 surface survives navigation. Runs off the UI thread;
// the window methods it calls marshal themselves.
//
// firstFrame widens the wait: a newly created window has to load the page before
// it can beat, so the restore probe's short timer would judge it too early.
func (b *nativeBridge) probeAfterShow(show windowShow, firstFrame bool) {
	b.startProbe(show, firstFrame, true)
}

// startProbe runs one liveness verdict for one show. Ownership is per show (see
// claimProbe): a replacement created by this very probe gets its own task instead
// of being swallowed by the flag the caller still holds. allowRetry permits a
// single deferred re-probe when the revive cooldown, rather than the window,
// refused the repair — without it a cooldown refusal ended the matter until the
// next show.
func (b *nativeBridge) startProbe(show windowShow, firstFrame, allowRetry bool) {
	if show.win == nil {
		return
	}
	claim := b.claimProbe(show, firstFrame)
	if claim == nil {
		// This exact show already has a task; a second verdict would judge the
		// same evidence twice and could both reach for the window.
		slog.Debug("show probe: already judging this show", "gen", show.gen, "epoch", show.epoch)
		return
	}
	gen, shownAt := show.gen, show.shownAt
	attrs := func(extra ...any) []any {
		return append(extra, b.evidenceAttrs(gen, shownAt)...)
	}
	go func() {
		defer b.releaseProbe(claim)
		delay := b.probeDelay()
		if firstFrame {
			delay = b.firstFrameDelay()
		}
		time.Sleep(delay)
		if !b.probeActive(claim) {
			slog.Debug("show probe: superseded by a newer show before judging", "gen", gen, "epoch", show.epoch)
			return
		}
		if b.currentWindow() != show.win {
			slog.Debug("show probe: window was replaced before judging", "gen", gen, "epoch", show.epoch)
			return
		}
		state := b.nativeState(show.win)
		verdict := b.judgePage(shownAt, gen, state.statesWindow())
		if verdict == pageSilent {
			// Silence is ambiguous — a wedged hub or a blocked main thread
			// recovers by itself, and replacing the window would lose the
			// user's page state for nothing. Give it one more cycle; only
			// persistent silence (or a black verdict by then) is acted on.
			time.Sleep(b.probeDelay())
			if !b.probeActive(claim) {
				return
			}
			state = b.nativeState(show.win)
			verdict = b.judgePage(shownAt, gen, state.statesWindow())
		}
		if verdict == pageHiddenMismatch {
			// The shell shows the window but the page insists it is hidden.
			// A restore can lag one visibility beat, so re-judge after a
			// grace period; only a mismatch that survives it — with the window
			// actually in the foreground — is a lost surface. A merely occluded
			// or backgrounded window reports hidden legitimately.
			time.Sleep(b.mismatchGrace())
			if !b.probeActive(claim) {
				return
			}
			state = b.nativeState(show.win)
			verdict = b.judgePage(shownAt, gen, state.statesWindow())
			if verdict != pageHealthy && !state.focused {
				slog.Warn("show probe: page reports hidden while the native window is up, but the window is not in the foreground; leaving it",
					attrs("verdict", verdictLabel(verdict), "native_focused", state.focused)...)
				return
			}
		}
		if verdict == pageHealthy {
			// Info, not Debug: a healthy verdict is the evidence a black-window
			// report needs ("the shell checked and the page was alive"), and a
			// Debug line is absent from the logs users actually send.
			b.reviveAttempts.Store(0)
			slog.Info("show probe: healthy", attrs()...)
			return
		}
		// The user closed (hid) the window while the probe slept. Replacing it
		// now would pop a fresh window onto their screen for a page they had
		// already put away — and a healthy hidden page can legitimately go
		// quiet. Nothing is lost: the next show probes again from scratch.
		if b.hidden.Load() {
			slog.Debug("show probe: verdict ignored, window was hidden again",
				attrs("verdict", verdictLabel(verdict))...)
			return
		}
		if !b.probeActive(claim) {
			return
		}
		if n := b.reviveAttempts.Load(); n >= maxConsecutiveRevives {
			slog.Error("show probe: revive budget exhausted; leaving the window as-is",
				attrs("verdict", verdictLabel(verdict), "attempts", n)...)
			return
		}
		now := time.Now()
		old := b.detachStalled(show.win, now)
		if old == nil {
			if allowRetry && b.currentWindow() == show.win && !b.reviveAllowed(now) {
				wait := reviveCooldown - now.Sub(time.Unix(0, b.lastRevive.Load())) + time.Second
				slog.Warn("show probe: stalled, revive deferred until the cooldown expires",
					attrs("verdict", verdictLabel(verdict), "retry_in_ms", wait.Milliseconds())...)
				time.AfterFunc(wait, func() { b.startProbe(show, false, false) })
				return
			}
			slog.Warn("show probe: stalled, revive refused (superseded or cooling down)",
				attrs("verdict", verdictLabel(verdict))...)
			return
		}
		slog.Warn("show probe: reviving window", attrs("verdict", verdictLabel(verdict))...)
		b.revive(old, gen)
	}()
}

// revive repairs a window whose page can't be saved, as an explicit
// prepare → accept → commit/rollback sequence:
//
//	prepare  — create the replacement while the old window still exists. Wails'
//	           Windows backend posts a quit message when its window map empties,
//	           so closing first would race the shell's own survival.
//	accept   — wait, bounded, for the replacement's own first frame. Creating a
//	           window only proves a call was made.
//	commit    — on that frame, retire the old window.
//	rollback — if the replacement never paints (or creation failed), close it,
//	           take the old window back under management and log the failure, so
//	           the shell always has exactly one managed window and a later show
//	           can try again.
//
// Indirected through reviveFn so tests can observe the decision without a live
// Wails app.
func (b *nativeBridge) revive(old *application.WebviewWindow, oldGen uint64) {
	if b.reviveFn != nil {
		b.reviveFn(old)
		return
	}
	attempt := b.reviveAttempts.Add(1)
	slog.Warn("revive: creating a replacement window", "attempt", attempt, "old_gen", oldGen)
	show, _ := b.showWindowAtRecovering("", true)
	if show.win == nil {
		slog.Error("revive: replacement window was never created; taking the old window back")
		if !b.reattach(old, oldGen, b.windowGen.Load()) {
			slog.Error("revive: rollback failed — the old window could not be re-attached")
		}
		return
	}
	slog.Info("revive: replacement window requested", "gen", show.gen, "epoch", show.epoch)
	go b.awaitReplacement(show, old, oldGen)
}

// awaitReplacement waits for the replacement's first frame, then commits the
// swap. Acceptance pauses while the user has the window put away: a hidden or
// minimised window is not a failed load, and turning it into one would pop a
// fresh window onto the screen.
func (b *nativeBridge) awaitReplacement(show windowShow, old *application.WebviewWindow, oldGen uint64) {
	deadline := time.Now().Add(b.firstFrameDelay())
	for {
		if b.currentWindow() != show.win {
			// Something else already manages the desktop; this replacement is an
			// orphan, so retire it and leave the old window to that successor.
			slog.Warn("revive: replacement was superseded before it painted", "gen", show.gen)
			b.retireWindow(show.win)
			return
		}
		if evidenceAfter(&b.lastFrame, show.gen, show.shownAt) {
			// The page produced a frame of THIS generation: the surface is back.
			// rAF is not proof that the final pixels reach the screen — see the
			// scene/observation limits in the reports — but it is the strongest
			// signal the page itself can give.
			b.reviveAttempts.Store(0)
			slog.Warn("revive: replacement observed a frame (rAF; not proof of on-screen pixels)",
				"gen", show.gen, "epoch", show.epoch)
			b.retireWindow(old)
			return
		}
		if b.hidden.Load() || !b.nativeState(show.win).statesWindow() {
			// The user put the window away mid-acceptance: pause the budget until
			// it is shown again instead of judging a legitimate hide as a failure.
			pausedAt := time.Now()
			for b.hidden.Load() || !b.nativeState(show.win).statesWindow() {
				time.Sleep(500 * time.Millisecond)
				if b.currentWindow() != show.win {
					b.retireWindow(show.win)
					return
				}
			}
			deadline = deadline.Add(time.Since(pausedAt))
			continue
		}
		if time.Now().After(deadline) {
			b.rollbackReplacement(show, old, oldGen)
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// retireWindow closes a window that is no longer wanted. Seam-friendly so tests
// can count retirements without a live Wails app.
func (b *nativeBridge) retireWindow(w *application.WebviewWindow) {
	if w == nil {
		return
	}
	if b.testRetire != nil {
		b.testRetire(w)
		return
	}
	w.Close()
}

// rollbackReplacement undoes a failed repair: the blank replacement is closed and
// the old window becomes the managed window again (its generation restored, so
// its page's beats keep counting). Failure is logged, and the revive budget keeps
// a genuinely broken hub from cycling windows forever.
func (b *nativeBridge) rollbackReplacement(show windowShow, old *application.WebviewWindow, oldGen uint64) {
	slog.Error("revive: replacement never produced a frame; rolling back",
		"gen", show.gen, "epoch", show.epoch, "old_gen", oldGen,
		"waited_ms", b.firstFrameDelay().Milliseconds())
	if !b.reattach(old, oldGen, show.gen) {
		slog.Error("revive: rollback could not take the old window back; leaving the replacement in place",
			"gen", show.gen)
		b.retireWindow(show.win)
		return
	}
	b.retireWindow(show.win)
}

// reattach installs old as the current window again, provided the shell still
// points at the replacement of newGen. Comparing the generation keeps a newer
// replacement from being overwritten by an older rollback; the pointer check
// would wrongly refuse the normal case, where the failed replacement is still
// the current window.
func (b *nativeBridge) reattach(old *application.WebviewWindow, oldGen, newGen uint64) bool {
	if old == nil {
		return false
	}
	b.windowMu.Lock()
	defer b.windowMu.Unlock()
	if b.windowGen.Load() != newGen {
		return false
	}
	b.window = old
	b.windowGen.Store(oldGen)
	return true
}

// probeDelay is frameProbeDelay unless a test shortened it.
func (b *nativeBridge) probeDelay() time.Duration {
	if d := b.testProbeDelay; d > 0 {
		return d
	}
	return frameProbeDelay
}

// firstFrameDelay is firstFrameTimeout unless a test shortened it.
func (b *nativeBridge) firstFrameDelay() time.Duration {
	if d := b.testFirstFrame; d > 0 {
		return d
	}
	return firstFrameTimeout
}

// mismatchGrace is hiddenMismatchGrace unless a test shortened it.
func (b *nativeBridge) mismatchGrace() time.Duration {
	if d := b.testMismatchWait; d > 0 {
		return d
	}
	return hiddenMismatchGrace
}

// Black-window watchdog.
//
// probeAfterShow only judges a window the user just asked for. A WebView2 can
// also lose its compositor while it sits open and untouched: the window still
// drags, JS keeps beating, but every frame is stale (the reported symptom is a
// window that is there but entirely black). This loop looks for exactly that
// state and replaces the window.
//
// Every condition must hold, so the common legitimate silences never rebuild:
// the native window is on screen and in the foreground RIGHT NOW, the page is
// beating right now, and its own latest report says frames are owed but stale (or
// have never been produced). Everything is read as of NOW — the newest heartbeat
// decides whether the page is hidden or focused, so a historical hidden report (or
// one frame that landed an hour ago) can no longer excuse a stalled window forever.
const (
	blackWatchInterval = 30 * time.Second
	blackFrameStall    = 3 * time.Minute
)

func (b *nativeBridge) watchBlackWindow() {
	b.watchOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(blackWatchInterval)
			defer ticker.Stop()
			for range ticker.C {
				b.checkBlackWindow(time.Now())
			}
		}()
	})
}

func (b *nativeBridge) checkBlackWindow(now time.Time) {
	win := b.currentWindow()
	if win == nil || b.hidden.Load() || b.allowQuit.Load() {
		return
	}
	gen := b.windowGen.Load()
	// Native state is authoritative for "may this window stop painting": a
	// minimised, mask-off or background window is entitled to be quiet, and a
	// historical focus beat proves nothing about the foreground now.
	state := b.nativeState(win)
	if !state.statesWindow() || !state.focused {
		return
	}
	// JS must still be beating, and recently. No beats is a different failure
	// (dead renderer / wedged hub) and belongs to the probe's silence path; the
	// watchdog must not rebuild a window whose page simply stopped reporting.
	beat := b.lastState.Load()
	if beat == nil || beat.gen != gen {
		return
	}
	if age := now.Sub(time.Unix(0, beat.at)); age < 0 || age > 2*heartbeatInterval {
		return
	}
	// A window shown recently is still loading or already under the show probe's
	// verdict — judging it here would race that verdict.
	if shown := b.lastShownAt.Load(); shown == 0 || now.Sub(time.Unix(0, shown)) < blackFrameStall {
		return
	}
	var frameAge time.Duration
	if beat.hidden && !beat.focused {
		// Hidden AND unfocused from the page's own point of view: a locked
		// session, a sleeping display or another app in front. No frames are owed.
		// A page that claims hidden while claiming focus, on a native window that
		// is visible and focused, is the stuck-visibility case and falls through
		// to the repair.
		return
	}
	if beat.frameAge < 0 {
		// The page's newest report says it never produced a frame. Combined with a
		// visible, focused native window and fresh beats, that is black-from-birth.
		frameAge = -1
	} else {
		frameAge = beat.frameAge
		if frameAge < blackFrameStall {
			return // frames are flowing
		}
	}
	// All conditions hold: the current generation has produced no fresh frame for
	// three minutes (or never), while its window is on screen and focused with JS
	// alive. That is the stuck-compositor case.
	attrs := []any{
		"gen", gen,
		"frame_age_s", int64(frameAge.Seconds()),
		"beat_age_s", int64(now.Sub(time.Unix(0, beat.at)).Seconds()),
		"latest_hidden", beat.hidden,
	}
	slog.Warn("black-window watchdog: no fresh frame while visible and focused", attrs...)
	if n := b.reviveAttempts.Load(); n >= maxConsecutiveRevives {
		slog.Error("black-window watchdog: revive budget exhausted; leaving the window as-is",
			append(attrs, "attempts", n)...)
		return
	}
	if !b.reviveAllowed(now) {
		slog.Warn("black-window watchdog: revive refused (cooldown)", attrs...)
		return
	}
	old := b.detachStalled(win, now)
	if old == nil {
		slog.Warn("black-window watchdog: revive refused (superseded)", attrs...)
		return
	}
	b.revive(old, gen)
}

// Heartbeat implements server.NativeBridge: the page beats every
// heartbeatInterval (and on focus/visibilitychange) with the age of the last
// requestAnimationFrame it observed, or -1 while it is hidden and owes no
// frames. The beat proves JS alive; the frame timestamp proves the render
// pipeline alive; the hidden flag says frames aren't expected. windowGen is the
// generation the page read from its own URL, so a replaced window's beats can
// never be attributed to its successor.
func (b *nativeBridge) Heartbeat(frameAgeMS int64, hidden bool, focused bool, windowGen uint64) {
	now := time.Now()
	gen := windowGen
	if gen == 0 {
		// Unknown generation: diagnostics only. Attributing it to the current
		// window would let a stale page (an older build, or one that lost its
		// query) vouch for — or condemn — a window it does not belong to. It is
		// logged through evidenceAttrs instead, which is how such a page gets
		// spotted rather than silently accepted.
		noteEvidence(&b.lastUnknownBeat, b.windowGen.Load(), now.UnixNano())
		return
	}
	noteEvidence(&b.lastBeat, gen, now.UnixNano())
	// The newest whole report decides what the page owes right now: keeping only
	// per-event maxima made a historical hidden beat (or one old frame) excuse a
	// stalled window forever.
	state := &beatState{gen: gen, at: now.UnixNano(), hidden: hidden, focused: focused, frameAge: -1}
	if frameAgeMS >= 0 {
		age := time.Duration(frameAgeMS) * time.Millisecond
		if frameAgeMS > int64(maxReportedFrameAge/time.Millisecond) {
			age = maxReportedFrameAge
		}
		state.frameAge = age
	}
	for {
		prev := b.lastState.Load()
		if prev != nil && gen < prev.gen {
			return // a replaced window's late report never overrides its successor
		}
		if b.lastState.CompareAndSwap(prev, state) {
			break
		}
	}
	if focused && !hidden {
		// The page is visible and holds the foreground slot. Only beats from
		// this state may drive the black-window watchdog: a window behind
		// another app, a locked session, or a sleeping display is allowed to
		// stop painting without being torn down and rebuilt behind the user's
		// back.
		noteEvidence(&b.lastFocusBeat, gen, now.UnixNano())
	}
	if hidden {
		// Not visible, so no frames are owed: record that explicitly, or the
		// probe would read the missing frame as a black window.
		noteEvidence(&b.lastHiddenBeat, gen, now.UnixNano())
		return
	}
	if frameAgeMS < 0 {
		// Visible but has never painted. Deliberately records NO frame
		// evidence — this is the black-window signature, not an excuse.
		return
	}
	// noteEvidence keeps this monotonic: a stale report (a focus beat whose rAF
	// has not ticked yet, clock skew, a hostile local caller) must never erase
	// newer evidence.
	noteEvidence(&b.lastFrame, gen, now.Add(-state.frameAge).UnixNano())
}

// confirm shows a modal question dialog and reports whether the user chose the
// affirmative button. The cancel button is the safe default.
//
// The message must end in a yes/no question. Windows draws the system's own
// Yes/No buttons and takes no custom labels (see confirm_windows.go), so
// okLabel/cancelLabel are what macOS and Linux show, not a promise — a
// question those two words cannot answer ("Save" / "Discard") would read
// wrong there with nothing to catch it.
//
// Both askers reach it while the app may well not be the active one — the
// tray's "Quit Octo", clicked from whatever the user was in, and the
// launch-time takeover prompt — and a dialog that comes up behind the active
// app looks like the click did nothing. Keeping it in sight is a per-platform
// problem, so the dialog itself lives in platformConfirm.
func (b *nativeBridge) confirm(title, message, okLabel, cancelLabel string) bool {
	return platformConfirm(b.app, title, message, okLabel, cancelLabel)
}

// showError shows a modal error dialog with a single OK button.
func (b *nativeBridge) showError(title, message string) {
	dlg := b.app.Dialog.Error().SetTitle(title).SetMessage(message)
	dlg.AddButton(L().dialogOKText).SetAsDefault()
	dlg.Show()
}

// OpenExternal opens url with the OS default handler — chat links, and the
// frontend's "open in browser" actions. The server has already validated the
// scheme (http/https/mailto/tel).
// It shells out to the
// per-platform opener rather than pulling in a third-party helper; the Wails
// runtime's own browser API isn't reachable here because the page is
// octo-served, not served off Wails' asset server (same reason ExecJS is dead
// in showWindowAt).
func (b *nativeBridge) OpenExternal(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}

// OpenWebWindow opens url in an auxiliary in-app window instead of the system
// browser. It exists because the octo-served webview has no working
// `window.open`: Wails does not wire WebView2's NewWindowRequested, so a page
// that calls it gets nothing. The window is reused when it is still open, so
// clicking several tracks navigates one window rather than piling them up.
//
// The server has already validated the scheme (http/https).
func (b *nativeBridge) OpenWebWindow(url string) error {
	if b.app == nil {
		return fmt.Errorf("web window: app not ready")
	}
	if w := b.webWin.Load(); w != nil {
		w.SetURL(url)
		w.Show()
		w.Focus()
		return nil
	}
	w := b.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "哔哩哔哩",
		Width:  1100,
		Height: 760,
		URL:    url,
	})
	if w == nil {
		return fmt.Errorf("web window: could not create window")
	}
	b.webWin.Store(w)
	w.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
		// Wails destroys the window itself once the hook returns; this only
		// clears the pointer so the next request creates a fresh one.
		b.webWin.CompareAndSwap(w, nil)
	})
	w.Show()
	w.Focus()
	return nil
}

// OpenFolder reveals a directory in the OS file manager, backing the sidebar's
// "Open folder" action. It shells out to the platform's own file-manager opener
// rather than reusing OpenExternal with a file:// URL: on Windows the URL
// protocol handler would not necessarily bring up Explorer, and `explorer` is
// the documented way to select a directory. The server has already checked that
// dir exists and is a directory.
//
// Start() rather than Run() throughout: the returned error is about spawning the
// opener, not about what it did. That also sidesteps `explorer` exiting non-zero
// on success, which a Run() here would report as a failure.
func (b *nativeBridge) OpenFolder(dir string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", dir).Start()
	case "windows":
		return exec.Command("explorer", dir).Start()
	default:
		return exec.Command("xdg-open", dir).Start()
	}
}

// confirmTakeover asks whether to stop an already-running backend and become
// the hub. Declining means the app will quit (it won't run windowed without
// its own server to attach the native bridge to).
func (b *nativeBridge) confirmTakeover(pid int) bool {
	return b.confirm(L().takeoverTitle,
		fmt.Sprintf(L().takeoverMsgFmt, pid),
		L().takeoverOK, L().takeoverCancel)
}

// requestQuit is the tray "Quit Octo" action: it fully stops the backend, so it
// confirms first when channels are running (other clients would disconnect).
func (b *nativeBridge) requestQuit() {
	if srv := b.srv.Load(); srv != nil && len(srv.RunningChannels()) > 0 {
		if !b.confirm(L().quitTitle, L().quitMsg, L().quitOK, L().quitCancel) {
			return
		}
	}
	// A real quit: let ShouldQuit (Windows/Linux) allow app termination.
	b.allowQuit.Store(true)
	b.app.Quit()
}

// ── Tray-restore diagnostics ────────────────────────────────────────────────
//
// The probabilistic black window is a state the shell cannot see from the
// outside: the page may be alive with a stalled compositor, or dead, or simply
// hidden again. Every verdict the shell reaches is now logged with the evidence
// it used (see probeAfterShow / checkBlackWindow), and these two samplers add
// the two missing dimensions — how long the Win32 message pump was blocked, and
// a way to run the hide/restore cycle without waiting for a human.

// startUIThreadWatch samples how long a UI-thread round trip takes. Windows'
// "Not Responding" state is exactly a blocked Win32 message pump, and the only
// way to attribute it is to keep measuring: w.Size() marshals to the UI thread
// and blocks until it answers, so a slow sample IS a blocked message pump at
// that moment. Logged only when slow, so a healthy session stays quiet.
//
// At most one sample is outstanding at a time. The 8s timeout only releases
// this loop — the synchronous w.Size() call behind it cannot be cancelled — so
// starting another sample while one is still waiting used to leave a new stuck
// goroutine behind every interval. While a sample is outstanding the loop
// instead reports the cumulative block.
func (b *nativeBridge) startUIThreadWatch() {
	b.watchUIOnce.Do(func() {
		go func() {
			var sampleStart atomic.Int64
			var lastBlockLog atomic.Int64
			for {
				time.Sleep(2 * time.Second)
				w := b.currentWindow()
				if w == nil {
					continue
				}
				startNS := sampleStart.Load()
				if startNS != 0 {
					blocked := time.Since(time.Unix(0, startNS))
					if blocked < 8*time.Second {
						continue
					}
					if seen := lastBlockLog.Load(); seen == 0 || time.Since(time.Unix(0, seen)) > 15*time.Second {
						lastBlockLog.Store(time.Now().UnixNano())
						slog.Error("ui thread still blocked; one probe is outstanding (Windows would show Not Responding)",
							"blocked_s", int64(blocked.Seconds()))
					}
					continue
				}
				if !sampleStart.CompareAndSwap(0, time.Now().UnixNano()) {
					continue
				}
				done := make(chan time.Duration, 1)
				go func() {
					// A window destroyed mid-probe must not kill the sampler.
					defer func() {
						_ = recover()
						sampleStart.Store(0)
					}()
					start := time.Now()
					_, _ = w.Size()
					select {
					case done <- time.Since(start):
					default:
					}
				}()
				select {
				case d := <-done:
					if d > 500*time.Millisecond {
						slog.Warn("ui thread round trip slow", "ms", d.Milliseconds())
					}
				case <-time.After(8 * time.Second):
					slog.Error("ui thread blocked for 8s (Windows would show Not Responding)")
				}
			}
		}()
	})
}

// startTrayStress runs the tray hide/restore cycle on a timer when
// ATLR_TRAY_STRESS is set, so the probabilistic black window can be reproduced
// without a human waiting hours for it.
//
//	ATLR_TRAY_STRESS=<cycles>        number of hide/restore cycles (default 20)
//	ATLR_TRAY_STRESS_HIDE=<seconds>  how long each cycle stays hidden (default 30)
//
// Each cycle records the state before hiding and what the page produced after
// the restore. A new frame is the only signal that proves rendering; beats alone
// prove JS still runs, which a black window does too — so they are reported
// separately instead of OR-ed into a false success.
func startTrayStress(bridge *nativeBridge) {
	if os.Getenv("ATLR_TRAY_STRESS") == "" {
		return
	}
	cycles := 20
	if v, err := strconv.Atoi(os.Getenv("ATLR_TRAY_STRESS")); err == nil && v > 0 {
		cycles = v
	}
	hideFor := 30 * time.Second
	if v, err := strconv.Atoi(os.Getenv("ATLR_TRAY_STRESS_HIDE")); err == nil && v > 0 {
		hideFor = time.Duration(v) * time.Second
	}
	go func() {
		slog.Info("tray stress: start", "cycles", cycles, "hide_for_s", int(hideFor.Seconds()))
		for i := 1; i <= cycles; i++ {
			w := bridge.currentWindow()
			if w == nil {
				time.Sleep(time.Second)
				continue
			}
			minimised, maximised := w.IsMinimised(), w.IsMaximised()
			width, height := w.Size()
			slog.Info("tray stress: hide",
				"cycle", i,
				"minimised", minimised,
				"maximised", maximised,
				"size", fmt.Sprintf("%dx%d", width, height))
			bridge.hidden.Store(true)
			w.Hide()
			time.Sleep(hideFor)
			shownAt := time.Now()
			bridge.showWindow()
			// One full heartbeat interval plus slack: the page beats every 5s and
			// also immediately on visibilitychange, so anything later than this
			// without a signal means the restore produced no rendering.
			time.Sleep(6 * time.Second)
			gen := bridge.windowGen.Load()
			frameFresh := evidenceAfter(&bridge.lastFrame, gen, shownAt)
			beatFresh := evidenceAfter(&bridge.lastBeat, gen, shownAt)
			size := ""
			if w2 := bridge.currentWindow(); w2 != nil {
				width, height := w2.Size()
				size = fmt.Sprintf("%dx%d", width, height)
			}
			switch {
			case frameFresh:
				slog.Info("tray stress: restore produced a new frame", "cycle", i, "gen", gen, "size", size)
			case beatFresh:
				slog.Error("tray stress: restore produced beats but no new frame (black window suspected)",
					"cycle", i, "gen", gen, "size", size)
			default:
				slog.Error("tray stress: no beat or frame after restore (page dead or hidden)",
					"cycle", i, "gen", gen, "size", size)
			}
		}
		slog.Info("tray stress: done")
	}()
}
