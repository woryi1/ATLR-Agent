package main

import (
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-octo/octo-agent/internal/server"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// TestShellURL pins the shell-marker query the frontend keys nativeShell off.
// The string is duplicated across the Go/JS boundary (see desktopShellQuery and
// web/src/components/layout/VersionBadge.svelte); renaming one side without the
// other silently downgrades the desktop shell to a plain-web client — the OS
// file dialog and native header quietly stop working. This test locks the Go
// side of that contract. On darwin the URL also carries the host's macOS major
// version (the titlebar rows need it at first paint — see shellURL), which the
// frontend reads as the macos query param in web/src/lib/stores.ts.
//
// The generation is what the page echoes back on every heartbeat, and nosplash
// is what keeps a repair window from replaying the startup animation; both are
// read by the page, so both are pinned here.
func TestShellURL(t *testing.T) {
	const base = "http://127.0.0.1:8088"

	query := "shell=octo-desktop"
	if runtime.GOOS == "darwin" {
		major, _, _ := strings.Cut(server.OSVersion(), ".")
		if major == "" {
			t.Fatal("OSVersion() empty on darwin — the shell URL would drop the macos param")
		}
		query += "&macos=" + major
	}

	tests := []struct {
		name       string
		hash       string
		gen        uint64
		recovering bool
		want       string
	}{
		{"no hash", "", 0, false, base + "/?" + query},
		{"with hash", "settings", 0, false, base + "/?" + query + "#settings"},
		{"nested route", "chat/abc123", 0, false, base + "/?" + query + "#chat/abc123"},
		{"generation", "", 7, false, base + "/?shell=octo-desktop&wgen=7" + macosSuffix()},
		{"recovering", "settings", 3, true, base + "/?shell=octo-desktop&wgen=3&nosplash=1" + macosSuffix() + "#settings"},
	}
	for _, tt := range tests {
		if got := shellURL(base, tt.hash, tt.gen, tt.recovering); got != tt.want {
			t.Errorf("shellURL(%q, %q, gen=%d, recovering=%v) = %q, want %q",
				base, tt.hash, tt.gen, tt.recovering, got, tt.want)
		}
	}

	// The marker must survive on every variant — it is the sole nativeShell signal.
	if got := shellURL(base, "x", 2, true); !strings.Contains(got, "shell=octo-desktop") {
		t.Fatalf("shellURL dropped the desktop marker: %q", got)
	}
}

// macosSuffix is the darwin-only tail shellURL appends after the generation and
// nosplash params (empty elsewhere).
func macosSuffix() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	major, _, _ := strings.Cut(server.OSVersion(), ".")
	return "&macos=" + major
}

// setEvidence seeds one liveness sample without going through Heartbeat, for
// cases that need a timestamp relative to the show anchor.
func setEvidence(dst *atomic.Pointer[beatEvidence], gen uint64, at time.Time) {
	if at.IsZero() {
		return
	}
	noteEvidence(dst, gen, at.UnixNano())
}

// TestJudgePage covers the feature's central decision, whose two failure
// directions are both expensive: a wrong "healthy" leaves the user staring at a
// black window forever, and a wrong "black" destroys a working one (losing the
// draft, stealing focus). Only post-show evidence counts — pre-show silence is
// legitimate, since system sleep freezes the page and Chromium throttles a
// long-hidden page's timers to roughly once a minute.
//
// The native window state is part of the verdict: a page that reports hidden
// while the native shell is NOT showing it is simply minimized/occluded and owes
// no frames, but the same report while the shell IS showing it is the
// restored-but-blank failure.
func TestJudgePage(t *testing.T) {
	shownAt := time.Now()
	before, after := shownAt.Add(-time.Minute), shownAt.Add(time.Second)
	cases := []struct {
		name     string
		frameAt  time.Time // zero = never
		hiddenAt time.Time // zero = never
		beatAt   time.Time // zero = never
		native   bool      // native window visible on screen
		want     pageVerdict
	}{
		{"painted after the show", after, time.Time{}, after, true, pageHealthy},
		{"hidden after the show, native window down: owes no frames", time.Time{}, after, after, false, pageHealthy},
		{"hidden after the show, native window up: mismatch", time.Time{}, after, after, true, pageHiddenMismatch},
		{"beats, visible, never painted: black", time.Time{}, time.Time{}, after, true, pageBlack},
		{"beats, frames only from before the show: black", before, time.Time{}, after, true, pageBlack},
		{"beats, hidden only from before the show: black", time.Time{}, before, after, true, pageBlack},
		{"nothing at all since the show", time.Time{}, time.Time{}, time.Time{}, true, pageSilent},
		{"only pre-show evidence of everything", before, before, before, true, pageSilent},
	}
	for _, tc := range cases {
		b := &nativeBridge{}
		setEvidence(&b.lastFrame, 0, tc.frameAt)
		setEvidence(&b.lastHiddenBeat, 0, tc.hiddenAt)
		setEvidence(&b.lastBeat, 0, tc.beatAt)
		if got := b.judgePage(shownAt, 0, tc.native); got != tc.want {
			t.Errorf("%s: judgePage = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestJudgePageIgnoresOtherGenerations pins the generation barrier: a replaced
// window (a black corpse) keeps beating while the replacement loads, and judging
// those beats as the successor's is what let a healthy replacement be revived
// and an empty shell pass as healthy.
func TestJudgePageIgnoresOtherGenerations(t *testing.T) {
	shownAt := time.Now().Add(-time.Millisecond)
	b := &nativeBridge{}
	after := time.Now()

	// Evidence belongs to generation 1; the window being judged is generation 2.
	setEvidence(&b.lastBeat, 1, after)
	setEvidence(&b.lastHiddenBeat, 1, after)
	if got := b.judgePage(shownAt, 2, false); got != pageSilent {
		t.Errorf("foreign-generation evidence: judgePage = %v, want pageSilent", got)
	}

	// The current generation's own evidence is honoured.
	setEvidence(&b.lastFrame, 2, after)
	if got := b.judgePage(shownAt, 2, true); got != pageHealthy {
		t.Errorf("current-generation frame: judgePage = %v, want pageHealthy", got)
	}
}

// TestJudgePageBlackFromBirth guards a hole an earlier cut of this protocol
// had: reporting "hidden" and "no frame observed yet" through a single signal
// made a window that was black from its first paint look healthy forever — and
// with it a replacement window that also came up black, which is precisely when
// the retry matters. A visible page that beats without ever painting is black.
func TestJudgePageBlackFromBirth(t *testing.T) {
	// Back off the show anchor: CI clocks (Windows ~0.5ms, virtualised macOS)
	// can return the same time.Now() value for the show and the beats, and
	// judgePage's After() is strict — equal timestamps would read as pre-show
	// evidence. A beat in the same clock tick as the show is a non-case in
	// production (beats arrive seconds later).
	shownAt := time.Now().Add(-time.Millisecond)

	b := &nativeBridge{}
	for i := 0; i < 5; i++ {
		b.Heartbeat(-1, false, false, 0) // visible, rAF never fires
	}
	if got := b.judgePage(shownAt, 0, true); got != pageBlack {
		t.Errorf("visible page that never painted: judgePage = %v, want pageBlack", got)
	}

	b2 := &nativeBridge{}
	for i := 0; i < 5; i++ {
		b2.Heartbeat(-1, true, false, 0) // same beats, but hidden
	}
	if got := b2.judgePage(shownAt, 0, false); got != pageHealthy {
		t.Errorf("hidden page with the native window down: judgePage = %v, want pageHealthy", got)
	}
	// The same hidden beats are a mismatch when the shell shows the window:
	// that is the restored-but-blank state the old judge called healthy.
	if got := b2.judgePage(shownAt, 0, true); got != pageHiddenMismatch {
		t.Errorf("hidden page with the native window up: judgePage = %v, want pageHiddenMismatch", got)
	}
}

// TestJudgePageIgnoresPreShowSilence pins the sleep/wake case explicitly: a page
// frozen for hours (so every timestamp is ancient) that reports in right after
// the show is healthy. Judging the pre-show gap instead would destroy it.
func TestJudgePageIgnoresPreShowSilence(t *testing.T) {
	shownAt := time.Now()
	b := &nativeBridge{}
	setEvidence(&b.lastBeat, 0, shownAt.Add(-8*time.Hour)) // asleep all night
	setEvidence(&b.lastFrame, 0, shownAt.Add(-8*time.Hour))
	if got := b.judgePage(shownAt, 0, true); got != pageSilent {
		t.Fatalf("precondition: judgePage = %v, want pageSilent with only pre-show evidence", got)
	}
	// The page wakes and paints after the show.
	setEvidence(&b.lastBeat, 0, shownAt.Add(200*time.Millisecond))
	setEvidence(&b.lastFrame, 0, shownAt.Add(200*time.Millisecond))
	if got := b.judgePage(shownAt, 0, true); got != pageHealthy {
		t.Errorf("judgePage = %v, want pageHealthy: painting after the show clears it however long it slept", got)
	}
}

// TestReviveAllowed pins the destroy/create rate limit: a first revive is
// always allowed, a second inside the cooldown is not — a persistently broken
// page must not put the shell into a reload loop.
func TestReviveAllowed(t *testing.T) {
	now := time.Now()
	b := &nativeBridge{}
	if !b.reviveAllowed(now) {
		t.Error("first revive should be allowed")
	}
	b.lastRevive.Store(now.Add(-reviveCooldown / 2).UnixNano())
	if b.reviveAllowed(now) {
		t.Error("revive inside the cooldown should be blocked")
	}
	b.lastRevive.Store(now.Add(-2 * reviveCooldown).UnixNano())
	if !b.reviveAllowed(now) {
		t.Error("revive after the cooldown should be allowed")
	}
}

// TestHeartbeatSignals pins the three things a beat can say, including the two
// ways a stale or hostile report must NOT erase good evidence: lastFrame only
// moves forward, and an absurd frame age is clamped rather than trusted (any
// local process can reach this endpoint on loopback).
func TestHeartbeatSignals(t *testing.T) {
	b := &nativeBridge{}

	// Visible beat: records JS liveness and a frame time derived from the age.
	before := time.Now()
	b.Heartbeat(3000, false, false, 0)
	after := time.Now()
	if beat := time.Unix(0, b.lastBeat.Load().at); beat.Before(before) || beat.After(after) {
		t.Errorf("lastBeat = %v, want within [%v, %v]", beat, before, after)
	}
	frame := time.Unix(0, b.lastFrame.Load().at)
	if frame.Before(before.Add(-3*time.Second)) || frame.After(after.Add(-3*time.Second)) {
		t.Errorf("lastFrame = %v, want ~3s before the beat", frame)
	}
	if b.lastHiddenBeat.Load() != nil {
		t.Error("a visible beat must not record a hidden beat")
	}

	// Hidden beat: records liveness + "owes no frames", and leaves the frame
	// evidence untouched.
	frameBefore := b.lastFrame.Load()
	b.Heartbeat(-1, true, false, 0)
	if b.lastHiddenBeat.Load() == nil {
		t.Error("a hidden beat must be recorded so the probe expects no frames")
	}
	if b.lastFrame.Load() != frameBefore {
		t.Error("a hidden beat must not touch lastFrame")
	}

	// Visible with no frame yet: liveness only. It must NOT be filed as
	// "owes no frames" — that is the black-window signature.
	hiddenBefore := b.lastHiddenBeat.Load()
	b.Heartbeat(-1, false, false, 0)
	if b.lastHiddenBeat.Load() != hiddenBefore {
		t.Error("a visible never-painted beat must not count as hidden")
	}
	if b.lastFrame.Load() != frameBefore {
		t.Error("a visible never-painted beat must not invent frame evidence")
	}

	// Monotonic: a stale report (a focus beat whose rAF has not ticked yet,
	// clock skew) must not move lastFrame backwards.
	b.Heartbeat(0, false, false, 0) // fresh frame, now
	newest := b.lastFrame.Load()
	b.Heartbeat(int64(time.Minute/time.Millisecond), false, false, 0) // claims a minute-old frame
	if b.lastFrame.Load() != newest {
		t.Error("a staler frame report must not overwrite newer frame evidence")
	}

	// Clamp: an absurd age can't push lastFrame into the distant past (which,
	// with the monotonic rule, is the only way to fake a stall).
	b2 := &nativeBridge{}
	b2.Heartbeat(1<<62, false, false, 0)
	if age := time.Since(time.Unix(0, b2.lastFrame.Load().at)); age > maxReportedFrameAge+time.Minute {
		t.Errorf("frame age clamp failed: lastFrame is %v old", age)
	}

	// A beat from an older generation must not overwrite the current one's
	// evidence, and the current generation's samples carry their own tag.
	b3 := &nativeBridge{}
	b3.windowGen.Store(5)
	b3.Heartbeat(0, false, true, 5)
	current := b3.lastBeat.Load()
	b3.Heartbeat(0, false, false, 4) // late beat from the replaced window
	if b3.lastBeat.Load() != current {
		t.Error("a replaced window's late beat must not overwrite the current window's evidence")
	}
	if b3.lastFocusBeat.Load() == nil {
		t.Error("a focused visible beat must be recorded for the watchdog")
	}
}

// TestProbeConstants pins the relationship the protocol depends on: the probe
// must outlast at least two scheduled beats, so a page that came back has
// certainly reported in before any verdict. A future tweak to one constant
// that breaks this would otherwise silently start destroying healthy windows.
func TestProbeConstants(t *testing.T) {
	if frameProbeDelay <= 2*heartbeatInterval {
		t.Errorf("frameProbeDelay (%v) must exceed two beats (%v)", frameProbeDelay, 2*heartbeatInterval)
	}
	if reviveCooldown <= frameProbeDelay {
		t.Errorf("reviveCooldown (%v) must exceed one probe cycle (%v)", reviveCooldown, frameProbeDelay)
	}
	if firstFrameTimeout <= frameProbeDelay {
		t.Errorf("firstFrameTimeout (%v) must exceed one restore probe cycle (%v): a cold window has to load before it can beat",
			firstFrameTimeout, frameProbeDelay)
	}
	if hiddenMismatchGrace <= heartbeatInterval {
		t.Errorf("hiddenMismatchGrace (%v) must outlast one beat (%v) so a lagging visibility update is not read as a dead surface",
			hiddenMismatchGrace, heartbeatInterval)
	}
}

// TestDetachStalledGuardsWindowIdentity pins the revive swap's core invariant:
// the pointer is detached BEFORE the old window is closed (so the replacement
// survives the old one's WindowClosing handler), and the detach only fires for
// the exact window the probe judged — never for a successor the user or another
// revive installed meanwhile.
func TestDetachStalledGuardsWindowIdentity(t *testing.T) {
	now := time.Now()
	first := &application.WebviewWindow{}  // identity tokens only: no method is
	second := &application.WebviewWindow{} // called on them in this path

	b := &nativeBridge{window: second}
	if got := b.detachStalled(first, now); got != nil {
		t.Error("detachStalled must not touch a different (successor) window")
	}
	if b.window != second {
		t.Error("successor window must stay attached")
	}
	if got := b.detachStalled(second, now); got != second {
		t.Errorf("detachStalled = %v, want the probed window", got)
	}
	if b.window != nil {
		t.Error("detachStalled must clear b.window before the caller closes it")
	}

	// Cooldown blocks the detach entirely.
	b = &nativeBridge{window: first}
	b.lastRevive.Store(now.Add(-reviveCooldown / 2).UnixNano())
	if got := b.detachStalled(first, now); got != nil {
		t.Error("detach inside the cooldown must not fire")
	}
	if b.window != first {
		t.Error("window must stay attached when the cooldown blocks the revive")
	}
}

// TestProbeAfterShowHealthyPathAndFlag covers the probe goroutine's two
// bookkeeping duties: a healthy page short-circuits without touching the
// window, and probeInFlight is always released — a leak there would silently
// disable every future probe.
func TestProbeAfterShowHealthyPathAndFlag(t *testing.T) {
	win := &application.WebviewWindow{} // identity token; the healthy path calls nothing on it
	b := &nativeBridge{window: win, testProbeDelay: 10 * time.Millisecond}

	// Nil window: no probe, no flag left set.
	b.probeAfterShow(nil, 0, false)
	if b.probeInFlight.Load() {
		t.Error("probeInFlight must not stay set when there is no window to probe")
	}

	// Healthy: a frame lands after the show, so the probe must leave the window
	// attached and clear its flag.
	setEvidence(&b.lastFrame, 0, time.Now().Add(time.Second))
	b.probeAfterShow(win, 0, false)
	deadline := time.Now().Add(2 * time.Second)
	for b.probeInFlight.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if b.probeInFlight.Load() {
		t.Fatal("probeInFlight leaked: future probes would never run")
	}
	if b.window != win {
		t.Error("a healthy window must not be detached by the probe")
	}
	if b.lastRevive.Load() != 0 {
		t.Error("a healthy probe must not consume the revive budget")
	}
}

// TestProbeAfterShowRevivesBlackWindow covers the branch that actually repairs
// a black window, through the reviveFn seam (the real one needs a live Wails
// app). It pins two things the shell's own survival depends on: the window is
// detached from the bridge BEFORE it is handed over for closing, and the revive
// budget is consumed so a still-broken page can't loop.
func TestProbeAfterShowRevivesBlackWindow(t *testing.T) {
	win := &application.WebviewWindow{}
	got := make(chan *application.WebviewWindow, 1)
	var detachedAtHandover bool

	b := &nativeBridge{window: win, testProbeDelay: 10 * time.Millisecond}
	b.reviveFn = func(old *application.WebviewWindow) {
		b.windowMu.Lock()
		detachedAtHandover = b.window == nil
		b.windowMu.Unlock()
		got <- old
	}

	// Beats arrive, the page claims to be visible, no frame ever lands: black.
	b.Heartbeat(-1, false, false, 0)
	b.probeAfterShow(win, 0, false)

	select {
	case old := <-got:
		if old != win {
			t.Errorf("revive got %v, want the probed window", old)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a black window was never revived")
	}
	if !detachedAtHandover {
		t.Error("the window must be detached before it is handed over to be closed, or its close would nil the replacement")
	}
	if b.lastRevive.Load() == 0 {
		t.Error("a revive must consume the budget so a persistently broken page can't loop")
	}
}

// TestProbeAfterShowGivesSilenceASecondChance pins the deliberate asymmetry
// between the two unhealthy verdicts: total silence can also mean a wedged hub
// or a main thread stuck on a huge render, both of which recover on their own,
// so the window is only replaced if the silence persists. A page that reports in
// during the second cycle keeps its state.
func TestProbeAfterShowGivesSilenceASecondChance(t *testing.T) {
	win := &application.WebviewWindow{}
	revived := make(chan struct{}, 1)
	b := &nativeBridge{window: win, testProbeDelay: 30 * time.Millisecond}
	b.reviveFn = func(*application.WebviewWindow) { revived <- struct{}{} }

	b.probeAfterShow(win, 0, false) // no beats at all → pageSilent
	// Report in before the second cycle elapses.
	time.Sleep(40 * time.Millisecond)
	b.Heartbeat(0, false, false, 0)

	select {
	case <-revived:
		t.Error("a page that reported in during the second chance must not be revived")
	case <-time.After(300 * time.Millisecond):
	}
	if b.window != win {
		t.Error("window must stay attached")
	}
}

// TestProbeAfterShowCollapsesConcurrentProbes pins the probeInFlight CAS: a
// second probe requested while one is still running must be skipped, not
// queued — two overlapping probes would judge overlapping windows of evidence
// and could both reach for the window. The test parks the first probe inside
// the revive hand-off, then asks for another probe against a fresh window
// whose evidence would revive it if a second goroutine were actually running
// (the revive cooldown is reset so it couldn't mask the attempt).
func TestProbeAfterShowCollapsesConcurrentProbes(t *testing.T) {
	first := &application.WebviewWindow{}
	second := &application.WebviewWindow{}
	release := make(chan struct{})
	var revives atomic.Int32

	b := &nativeBridge{window: first, testProbeDelay: 10 * time.Millisecond}
	b.reviveFn = func(*application.WebviewWindow) {
		revives.Add(1)
		<-release // park the first probe with probeInFlight still held
	}

	b.probeAfterShow(first, 0, false)
	// Evidence must land AFTER the show to count: visible, never painted → black.
	b.Heartbeat(-1, false, false, 0)

	// Wait until the first probe is parked inside the revive hand-off.
	deadline := time.Now().Add(2 * time.Second)
	for revives.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if revives.Load() != 1 {
		t.Fatal("first probe never reached the revive")
	}
	if !b.probeInFlight.Load() {
		t.Fatal("probeInFlight must stay held while the first probe runs")
	}

	// A second show during the in-flight probe: its window has black evidence
	// and (with the cooldown reset) would be revived IF a second probe
	// goroutine were scheduled. The CAS must collapse it instead.
	b.windowMu.Lock()
	b.window = second
	b.windowMu.Unlock()
	b.lastRevive.Store(0)
	b.probeAfterShow(second, 0, false)
	b.Heartbeat(-1, false, false, 0) // black evidence for the second window, after its show

	close(release) // let the first probe finish
	time.Sleep(100 * time.Millisecond)
	if n := revives.Load(); n != 1 {
		t.Errorf("revives = %d, want 1 — the second probe was not collapsed", n)
	}
	if b.probeInFlight.Load() {
		t.Error("probeInFlight leaked after the first probe finished")
	}
	b.windowMu.Lock()
	if b.window != second {
		t.Error("the collapsed probe must not touch the successor window")
	}
	b.windowMu.Unlock()
}

// TestCloseShouldQuit pins who owns the last-window-close quit on each
// platform. Windows' framework-level quit is suppressed because it fired
// unconditionally — killing a hub the user had asked to keep running — so the
// close path must perform the quit itself, and ONLY when the user opted out of
// background running. mac and Linux already route this through their own hooks
// and must never get a second quit from here.
func TestCloseShouldQuit(t *testing.T) {
	cases := []struct {
		goos      string
		allowQuit bool
		want      bool
	}{
		{"windows", true, true},   // user opted out of background running
		{"windows", false, false}, // keep running in the tray
		{"darwin", true, false},   // ApplicationShouldTerminateAfterLastWindowClosed owns it
		{"darwin", false, false},
		{"linux", true, false}, // unregisterWindow consults ShouldQuit
		{"linux", false, false},
	}
	for _, tc := range cases {
		if got := closeShouldQuit(tc.goos, tc.allowQuit); got != tc.want {
			t.Errorf("closeShouldQuit(%q, allowQuit=%v) = %v, want %v", tc.goos, tc.allowQuit, got, tc.want)
		}
	}
}

// The tray's left click may only be claimed where it is free. macOS opens its
// status menu with it, and Linux runs the click handler when the menu opens
// too — either would cost the user the menu, or raise the window every time
// they went looking for it.
func TestTrayClickOpensWindow(t *testing.T) {
	cases := map[string]bool{"windows": true, "darwin": false, "linux": false}
	for goos, want := range cases {
		if got := trayClickOpensWindow(goos); got != want {
			t.Errorf("trayClickOpensWindow(%q) = %v, want %v", goos, got, want)
		}
	}
}

// Closing the window while the hub keeps running in the tray hides it instead
// of destroying it, so the next show skips the webview cold start. Every reason
// the window must really go must win over that: a detached corpse a revive is
// discarding (not current) and a close meant to end the app (allowQuit).
func TestCloseShouldHide(t *testing.T) {
	cases := []struct {
		name               string
		current, allowQuit bool
		want               bool
	}{
		{"live window, app stays alive", true, false, true},
		{"detached corpse from a revive", false, false, false},
		{"close is meant to quit", true, true, false},
	}
	for _, tc := range cases {
		if got := closeShouldHide(tc.current, tc.allowQuit); got != tc.want {
			t.Errorf("%s: closeShouldHide = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestProbeAfterShowLeavesHiddenWindowAlone pins the interaction between
// hide-on-close and the liveness probe. Before hide-on-close a close cleared
// b.window, so a probe waking up after one found nothing to replace. A hidden
// window is still b.window, so without this guard a probe that judged the page
// black or silent would build a fresh window and pop it onto the user's screen
// seconds after they closed it — a healthy hidden page can go quiet, and a dead
// one the user already dismissed is nobody's problem until the next show.
func TestProbeAfterShowLeavesHiddenWindowAlone(t *testing.T) {
	win := &application.WebviewWindow{}
	revived := make(chan struct{}, 1)

	b := &nativeBridge{window: win, testProbeDelay: 10 * time.Millisecond}
	b.reviveFn = func(*application.WebviewWindow) { revived <- struct{}{} }

	// Black-window evidence, then the user closes (hides) before the verdict.
	b.Heartbeat(-1, false, false, 0)
	b.probeAfterShow(win, 0, false)
	b.hidden.Store(true)

	select {
	case <-revived:
		t.Fatal("a window the user just hid was revived")
	case <-time.After(200 * time.Millisecond):
	}
	if b.currentWindow() != win {
		t.Error("the hidden window must stay attached so the next show reuses it")
	}
	if b.lastRevive.Load() != 0 {
		t.Error("a skipped revive must not consume the revive budget")
	}
}

// TestProbeRepairsHiddenMismatch covers the state the old verdict called healthy:
// the native window is up, but the page keeps reporting hidden. That is a
// restored webview whose surface never came back — the blank shell — so the probe
// must revive it, while an ordinary minimise (native window not shown) must not.
func TestProbeRepairsHiddenMismatch(t *testing.T) {
	win := &application.WebviewWindow{}
	revived := make(chan struct{}, 1)
	state := nativeWindowState{visible: true, focused: true}

	b := &nativeBridge{window: win, testProbeDelay: 10 * time.Millisecond, testMismatchWait: 10 * time.Millisecond}
	b.testNativeState = func(*application.WebviewWindow) nativeWindowState { return state }
	b.reviveFn = func(*application.WebviewWindow) { revived <- struct{}{} }

	b.Heartbeat(-1, true, false, 0) // page claims hidden, native window up
	// The probe anchors its verdict at its own start; evidence seeded in the
	// future is unambiguously "after the show" without sleeping.
	setEvidence(&b.lastHiddenBeat, 0, time.Now().Add(time.Second))
	setEvidence(&b.lastBeat, 0, time.Now().Add(time.Second))
	b.probeAfterShow(win, 0, false)

	select {
	case <-revived:
	case <-time.After(2 * time.Second):
		t.Fatal("a page hidden behind a shown native window was never repaired")
	}

	// Same evidence, but the native window agrees it is not on screen: ordinary
	// minimise/occlude, never a rebuild.
	win2 := &application.WebviewWindow{}
	revived2 := make(chan struct{}, 1)
	b2 := &nativeBridge{window: win2, testProbeDelay: 10 * time.Millisecond, testMismatchWait: 10 * time.Millisecond}
	b2.testNativeState = func(*application.WebviewWindow) nativeWindowState {
		return nativeWindowState{visible: false}
	}
	b2.reviveFn = func(*application.WebviewWindow) { revived2 <- struct{}{} }
	b2.Heartbeat(-1, true, false, 0)
	setEvidence(&b2.lastHiddenBeat, 0, time.Now().Add(time.Second))
	setEvidence(&b2.lastBeat, 0, time.Now().Add(time.Second))
	b2.probeAfterShow(win2, 0, false)
	select {
	case <-revived2:
		t.Error("a legitimately hidden window was revived")
	case <-time.After(200 * time.Millisecond):
	}
}

// TestProbeMismatchRequiresForeground pins the guard that keeps a masked window
// safe: a page can report hidden while the native window is merely covered by
// another app. Only a mismatch with the window actually in the foreground is a
// lost surface.
func TestProbeMismatchRequiresForeground(t *testing.T) {
	win := &application.WebviewWindow{}
	revived := make(chan struct{}, 1)
	b := &nativeBridge{window: win, testProbeDelay: 10 * time.Millisecond, testMismatchWait: 10 * time.Millisecond}
	b.testNativeState = func(*application.WebviewWindow) nativeWindowState {
		return nativeWindowState{visible: true, focused: false}
	}
	b.reviveFn = func(*application.WebviewWindow) { revived <- struct{}{} }

	b.Heartbeat(-1, true, false, 0)
	setEvidence(&b.lastHiddenBeat, 0, time.Now().Add(time.Second))
	setEvidence(&b.lastBeat, 0, time.Now().Add(time.Second))
	b.probeAfterShow(win, 0, false)
	select {
	case <-revived:
		t.Error("a merely occluded window (hidden, visible, not foreground) was revived")
	case <-time.After(200 * time.Millisecond):
	}
	if b.currentWindow() != win {
		t.Error("the window must stay attached")
	}
}

// TestNudgeIsSingleFlight pins the per-window repaint gate: the shell's post-show
// nudge and the page's visibilitychange nudge must not run their resize/restore
// pairs over each other.
func TestNudgeIsSingleFlight(t *testing.T) {
	win := &application.WebviewWindow{}
	b := &nativeBridge{}
	if !b.beginNudge(win) {
		t.Fatal("the first nudge must be admitted")
	}
	if b.beginNudge(win) {
		t.Error("a second nudge for the same window must be collapsed while one is in flight")
	}
	b.endNudge(win)
	if !b.beginNudge(win) {
		t.Error("after the first nudge finished a new one must be admitted")
	}
	b.endNudge(win)
}
