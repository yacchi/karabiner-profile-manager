package main

import (
	"testing"
	"time"
)

// fakeClock drives the state machine synthetically.
type fakeClock struct {
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) advance(d time.Duration) { c.now = c.now.Add(d) }

func testConfig() Config {
	return Config{
		Debounce:        time.Second,
		Settle:          3 * time.Second,
		GuardMax:        5,
		GuardWindow:     time.Minute,
		GuardPause:      5 * time.Minute,
		SwitchOnStartup: false,
	}
}

// observe feeds the machine one sample and asserts the resulting action.
func observe(t *testing.T, m *Machine, present bool, want Action) Result {
	t.Helper()
	res := m.Observe(present)
	if res.Action != want {
		t.Fatalf("Observe(%t) = %v, want %v", present, res.Action, want)
	}
	return res
}

// hold feeds samples at 250ms intervals for the given duration.
func hold(t *testing.T, m *Machine, c *fakeClock, present bool, d time.Duration, want Action) {
	t.Helper()
	for elapsed := time.Duration(0); elapsed < d; elapsed += 250 * time.Millisecond {
		c.advance(250 * time.Millisecond)
		observe(t, m, present, want)
	}
}

func TestStartupWithoutSwitchOnStartupAdoptsBaseline(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)

	if res := m.Start(true); res.Action != ActionNone {
		t.Fatalf("Start = %v, want none", res.Action)
	}
	if !m.Accepted() {
		t.Fatal("baseline not adopted")
	}
	hold(t, m, c, true, 10*time.Second, ActionNone)
}

func TestStartupWithSwitchOnStartupMatchesReality(t *testing.T) {
	c := newFakeClock()
	cfg := testConfig()
	cfg.SwitchOnStartup = true

	m := NewMachine(cfg, c)
	if res := m.Start(true); res.Action != ActionExternal {
		t.Fatalf("Start(true) = %v, want %v", res.Action, ActionExternal)
	}

	m2 := NewMachine(cfg, newFakeClock())
	if res := m2.Start(false); res.Action != ActionBuiltin {
		t.Fatalf("Start(false) = %v, want %v", res.Action, ActionBuiltin)
	}
}

// A connect that does not hold for the debounce window must be ignored.
func TestDebounceRejectsTransient(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)
	m.Start(false)

	// Present for only 750ms, under the 1s debounce.
	hold(t, m, c, true, 750*time.Millisecond, ActionNone)
	hold(t, m, c, false, 5*time.Second, ActionNone)

	if m.Accepted() {
		t.Fatal("transient connect was accepted")
	}
}

func TestDebounceAcceptsSustainedChange(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)
	m.Start(false)

	// First sample arms the pending state; the change is accepted once it
	// has held for the full debounce window.
	c.advance(250 * time.Millisecond)
	observe(t, m, true, ActionNone)
	hold(t, m, c, true, 750*time.Millisecond, ActionNone)
	c.advance(250 * time.Millisecond)
	observe(t, m, true, ActionExternal)
	if !m.Accepted() {
		t.Fatal("sustained connect not accepted")
	}
}

// While Karabiner switches profiles the IORegistry briefly reports no
// keyboards at all. That window must not read as a disconnect.
func TestSwitchTimeEmptyWindowCausesNoSpuriousSwitch(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)
	m.Start(false)

	// Keyboard attached and accepted.
	c.advance(250 * time.Millisecond)
	observe(t, m, true, ActionNone)
	c.advance(time.Second)
	observe(t, m, true, ActionExternal)

	// The registry goes empty for ~1s right after the switch. This falls in
	// the settle window and is ignored outright.
	hold(t, m, c, false, time.Second, ActionNone)
	// The keyboard reappears and remains present.
	hold(t, m, c, true, 10*time.Second, ActionNone)

	if !m.Accepted() {
		t.Fatal("empty window flipped the accepted state")
	}
}

// The same must hold with no settle window at all: a sub-debounce gap is
// still not a disconnect.
func TestEmptyWindowShorterThanDebounceIsIgnoredWithoutSettle(t *testing.T) {
	c := newFakeClock()
	cfg := testConfig()
	cfg.Settle = 0
	cfg.Debounce = 2 * time.Second

	m := NewMachine(cfg, c)
	m.Start(true)

	hold(t, m, c, false, time.Second, ActionNone)
	hold(t, m, c, true, 10*time.Second, ActionNone)
	if !m.Accepted() {
		t.Fatal("sub-debounce gap was treated as a disconnect")
	}
}

// Edge triggered: a steady state must never be re-asserted, so a manual
// profile override by the user survives.
func TestSteadyStateNeverReasserts(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)
	m.Start(true)

	hold(t, m, c, true, 10*time.Minute, ActionNone)
}

func TestManualOverrideIsNotReverted(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)
	m.Start(false)

	// Connect: one switch to the external profile.
	c.advance(250 * time.Millisecond)
	observe(t, m, true, ActionNone)
	c.advance(time.Second)
	observe(t, m, true, ActionExternal)

	// The user now manually selects the built-in profile. Nothing about the
	// device set changed, so the machine must stay silent forever.
	hold(t, m, c, true, 30*time.Minute, ActionNone)

	// It only acts again on a real physical disconnect.
	c.advance(250 * time.Millisecond)
	observe(t, m, false, ActionNone)
	c.advance(time.Second)
	observe(t, m, false, ActionBuiltin)
}

// toggle drives one full accepted transition and returns the result.
func toggle(t *testing.T, m *Machine, c *fakeClock, present bool) Result {
	t.Helper()
	c.advance(250 * time.Millisecond)
	if res := m.Observe(present); res.Action != ActionNone {
		t.Fatalf("first sample of a transition acted: %v", res.Action)
	}
	c.advance(2 * time.Second)
	res := m.Observe(present)
	if res.Action == ActionNone {
		t.Fatalf("transition to present=%t did not produce a switch", present)
	}
	return res
}

func TestGuardTripsAndThenResumes(t *testing.T) {
	c := newFakeClock()
	cfg := testConfig()
	cfg.Settle = 0
	cfg.GuardMax = 5
	cfg.GuardWindow = time.Minute
	cfg.GuardPause = 5 * time.Minute

	m := NewMachine(cfg, c)
	m.Start(false)

	present := false
	// Five switches inside the window are allowed.
	for i := 0; i < 5; i++ {
		present = !present
		if res := toggle(t, m, c, present); res.GuardTripped {
			t.Fatalf("guard tripped early on switch %d", i+1)
		}
	}
	// The sixth is more than guard-max, so the breaker fires.
	present = !present
	res := toggle(t, m, c, present)
	if !res.GuardTripped {
		t.Fatal("guard did not trip on the sixth switch")
	}
	if !res.GuardPausedUntil.After(c.now) {
		t.Fatal("guard pause deadline is not in the future")
	}

	// While paused, no amount of flapping produces a switch.
	for i := 0; i < 10; i++ {
		present = !present
		hold(t, m, c, present, time.Second, ActionNone)
	}

	// Once the pause lifts, switching resumes.
	c.advance(cfg.GuardPause)
	present = !present
	if res := toggle(t, m, c, present); res.Action == ActionNone {
		t.Fatal("switching did not resume after the guard pause")
	}
}

func TestGuardDoesNotTripWhenSwitchesAreSpreadOut(t *testing.T) {
	c := newFakeClock()
	cfg := testConfig()
	cfg.Settle = 0
	cfg.GuardMax = 5
	cfg.GuardWindow = time.Minute

	m := NewMachine(cfg, c)
	m.Start(false)

	present := false
	for i := 0; i < 20; i++ {
		present = !present
		if res := toggle(t, m, c, present); res.GuardTripped {
			t.Fatalf("guard tripped on switch %d despite being spread out", i+1)
		}
		c.advance(2 * time.Minute)
	}
}

// ADVERSARIAL: flicker back to the accepted state partway through the
// debounce window must cancel the pending transition outright, not just
// "not yet accept it". An implementation that only checks elapsed time since
// the pending value was first seen (without re-arming on every mismatch)
// could wrongly accept the transition once total elapsed time crosses the
// debounce threshold even though the state was not held continuously.
func TestFlickerDuringDebounceCancelsPendingTransition(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)
	m.Start(false)

	// Start drifting toward "true".
	c.advance(600 * time.Millisecond)
	observe(t, m, true, ActionNone)
	// Flicker back to "false" (the original, already-accepted value) before
	// debounce elapses.
	c.advance(200 * time.Millisecond)
	observe(t, m, false, ActionNone)
	// This observation (at t=1400ms) is what re-arms the pending "true"
	// transition, since the flicker to false cleared it. It must not accept
	// immediately.
	c.advance(600 * time.Millisecond) // t=1400ms
	res := m.Observe(true)
	if res.Action != ActionNone {
		t.Fatalf("Observe(true) = %v on the re-arming sample, want none", res.Action)
	}
	if m.Accepted() {
		t.Fatal("flickered transition was accepted before a full continuous debounce hold")
	}

	// A partial hold short of a full fresh 1s debounce from the re-arm point
	// (t=1400ms) must still not accept.
	c.advance(600 * time.Millisecond) // t=2000ms, 600ms since re-arm
	if res := m.Observe(true); res.Action != ActionNone {
		t.Fatalf("Observe(true) = %v after only 600ms of the restarted debounce window, want none", res.Action)
	}

	// It does accept once genuinely held continuously for the full window
	// from the re-arm point (need >=1s total since t=1400ms; we are at
	// t=2000ms, so 500ms more crosses the threshold).
	c.advance(500 * time.Millisecond)
	observe(t, m, true, ActionExternal)
}

// ADVERSARIAL: the guard's sliding window must evict individually-expired
// switch timestamps, not just reset in bulk. Drive exactly guard-max switches
// spaced so the first ones fall outside the window by the time later ones
// happen, and confirm the (guard-max+1)th switch inside the live window still
// trips even though guard-max+1 switches never happened within the window
// simultaneously by wall-clock count if eviction were done incorrectly (e.g.
// evicting nothing, or evicting everything on any expiry).
func TestGuardWindowEvictsExpiredSwitchesIndividually(t *testing.T) {
	c := newFakeClock()
	cfg := testConfig()
	cfg.Settle = 0
	cfg.GuardMax = 3
	cfg.GuardWindow = 10 * time.Second
	cfg.GuardPause = time.Minute

	m := NewMachine(cfg, c)
	m.Start(false)

	present := false
	// Two switches near the start of time.
	for i := 0; i < 2; i++ {
		present = !present
		if res := toggle(t, m, c, present); res.GuardTripped {
			t.Fatalf("guard tripped early on warm-up switch %d", i+1)
		}
	}
	// Let those two age out of the 10s window entirely.
	c.advance(15 * time.Second)
	// Now do three more switches in quick succession, all inside a fresh
	// window and all after the old ones expired. These three alone must NOT
	// trip the guard (3 <= GuardMax=3); only a fourth within the same live
	// window should trip it.
	for i := 0; i < 3; i++ {
		present = !present
		if res := toggle(t, m, c, present); res.GuardTripped {
			t.Fatalf("guard tripped on switch %d of the fresh window (only %d so far)", i+1, i+1)
		}
	}
	present = !present
	res := toggle(t, m, c, present)
	if !res.GuardTripped {
		t.Fatal("guard did not trip on the 4th switch within the fresh window despite GuardMax=3")
	}
}

// ADVERSARIAL: combine the switch-time empty-registry window with an active
// guard pause. A naive implementation might check the guard pause before
// updating pending/debounce bookkeeping, or vice versa, in a way that leaks a
// switch out during the pause once a later empty-window artifact is
// misread as a real disconnect edge.
func TestEmptyWindowDuringGuardPauseStillSuppressed(t *testing.T) {
	c := newFakeClock()
	cfg := testConfig()
	cfg.Settle = 0
	cfg.GuardMax = 1
	cfg.GuardWindow = time.Minute
	cfg.GuardPause = time.Minute

	m := NewMachine(cfg, c)
	m.Start(false)

	// First switch is allowed.
	toggle(t, m, c, true)
	// Second switch (within the window) trips the guard.
	res := toggle(t, m, c, false)
	if !res.GuardTripped {
		t.Fatal("guard did not trip on the second rapid switch (GuardMax=1)")
	}

	// While paused, simulate the registry going briefly empty (a Karabiner
	// switch artifact) and then a real keyboard reappearing - none of this
	// should produce an action, since the guard pause suppresses everything.
	hold(t, m, c, true, 500*time.Millisecond, ActionNone)
	hold(t, m, c, false, time.Second, ActionNone)
	hold(t, m, c, true, 2*time.Second, ActionNone)

	if !res.GuardPausedUntil.After(c.now) {
		t.Fatal("guard pause deadline already elapsed mid-test setup, adjust timings")
	}
}

func TestSettleIgnoresInputEntirely(t *testing.T) {
	c := newFakeClock()
	m := NewMachine(testConfig(), c)
	m.Start(false)

	c.advance(250 * time.Millisecond)
	observe(t, m, true, ActionNone)
	c.advance(time.Second)
	observe(t, m, true, ActionExternal)

	// Within the 3s settle window, even a sustained opposite state is
	// ignored.
	hold(t, m, c, false, 2500*time.Millisecond, ActionNone)
	// After it lifts, the disconnect still has to serve its own debounce.
	c.advance(time.Second)
	observe(t, m, false, ActionNone)
	c.advance(time.Second)
	observe(t, m, false, ActionBuiltin)
}
